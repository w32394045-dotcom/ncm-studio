package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"ncm-studio/internal/lyric"
	"ncm-studio/internal/pipeline"
	"ncm-studio/internal/store"
)

// TestPickListenerSkipsBusyPort proves the behaviour that keeps a second copy
// of the program from dying on startup: a taken port is stepped over, and the
// listener that comes back is one a browser can actually reach.
func TestPickListenerSkipsBusyPort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy a port: %v", err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port
	if busyPort+9 > 65535 {
		t.Skipf("port %d leaves no room to walk up from", busyPort)
	}

	ln, port, err := pickListener("127.0.0.1", busyPort)
	if err != nil {
		t.Fatalf("pickListener: %v", err)
	}
	defer ln.Close()

	if port == busyPort {
		t.Fatalf("pickListener returned the busy port %d", busyPort)
	}
	if port == 0 {
		t.Fatal("pickListener returned port 0; the caller needs the real one")
	}
	// The port is only useful if the listener is really listening on it: a
	// servable socket is what the URL in the log promises.
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial the listener on %s: %v", ln.Addr(), err)
	}
	conn.Close()
}

// TestPickListenerPortZero checks the "let the OS choose" request, which is how
// the caller asks for any free port rather than a specific one.
func TestPickListenerPortZero(t *testing.T) {
	ln, port, err := pickListener("127.0.0.1", 0)
	if err != nil {
		t.Fatalf("pickListener: %v", err)
	}
	defer ln.Close()

	if port <= 0 {
		t.Fatalf("pickListener reported port %d, want a port the OS assigned", port)
	}
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial the listener on %s: %v", ln.Addr(), err)
	}
	conn.Close()
}

// TestBrowserWanted pins the rules for opening a browser, which is the only
// part of that feature that can be tested without a desktop.
func TestBrowserWanted(t *testing.T) {
	cases := []struct {
		name        string
		noBrowser   bool
		interactive bool
		want        bool
	}{
		{name: "double-clicked", noBrowser: false, interactive: true, want: true},
		{name: "flag says no", noBrowser: true, interactive: true, want: false},
		{name: "started by a service", noBrowser: false, interactive: false, want: false},
		{name: "both", noBrowser: true, interactive: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := browserWanted(tc.noBrowser, tc.interactive); got != tc.want {
				t.Fatalf("browserWanted(%v, %v) = %v, want %v", tc.noBrowser, tc.interactive, got, tc.want)
			}
		})
	}
}

// TestWritableDir checks the probe that decides whether a settings directory is
// really usable: existing and writable must pass, missing must not.
func TestWritableDir(t *testing.T) {
	root := t.TempDir()
	if err := writableDir(root); err != nil {
		t.Fatalf("writableDir(%s) = %v, want it writable", root, err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("writableDir left %d entries behind, want the probe cleaned up", len(entries))
	}
	missing := filepath.Join(root, "gone")
	if err := writableDir(missing); err == nil {
		t.Fatalf("writableDir(%s) = nil, want an error for a directory that does not exist", missing)
	}
}

// TestOpenStoreFallsBackWhenTheRequestedDirectoryIsUnusable is the fallback a
// double-clicked program depends on: the settings directory it derives from the
// home directory may be impossible to use, and starting anyway beats a window
// that closes. A file where the directory should be makes store.Open fail the
// way an unwritable location does, without needing an ACL the test cannot set.
func TestOpenStoreFallsBackWhenTheRequestedDirectoryIsUnusable(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("make the unusable path: %v", err)
	}

	st, dir, err := openStore(blocked, store.DefaultConfig(root), false)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	if st == nil {
		t.Fatal("openStore returned no store")
	}
	if dir == blocked {
		t.Fatalf("openStore stayed on the unusable directory %s", blocked)
	}
	if err := writableDir(dir); err != nil {
		t.Fatalf("fell back to %s, which is not writable: %v", dir, err)
	}
}

// TestPickRandomListenerUsesTheRange covers the no -port case: the UI lands
// inside the documented range, on a listener a browser can reach.
func TestPickRandomListenerUsesTheRange(t *testing.T) {
	ln, port, err := pickRandomListener("127.0.0.1", portRangeLo, portRangeHi)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if port < portRangeLo || port > portRangeHi {
		t.Fatalf("port = %d, want %d..%d", port, portRangeLo, portRangeHi)
	}
}

// TestPickRandomListenerFallsBackWhenTheRangeIsFull proves the last resort: a
// range with nothing free must still start, on whatever the OS assigns.
func TestPickRandomListenerFallsBackWhenTheRangeIsFull(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	_, portStr, err := net.SplitHostPort(busy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	ln, got, err := pickRandomListener("127.0.0.1", port, port)
	if err != nil {
		t.Fatalf("a full range failed to start: %v", err)
	}
	defer ln.Close()
	if got == port {
		t.Fatalf("bound the busy port %d", port)
	}
}

// The conversion row's lyric state is derived here, not from "any warning".
// An explicit no-lyrics answer is "none" and is the only case that may be
// remembered as confirmed none; real lookup failures stay "failed", and a
// conversion that did not ask for lyrics (or found no id) is an unconfirmed
// none.
func TestLyricResultStateSeparatesNoLyricsFromFailure(t *testing.T) {
	cases := []struct {
		name      string
		res       *pipeline.Result
		state     string
		confirmed bool
	}{
		{"nil", nil, "none", false},
		{"lyrics arrived", &pipeline.Result{Lyrics: &lyric.Lyrics{Original: "[00:01.00]hi"}}, "ok", false},
		{"catalogue answered none", &pipeline.Result{LyricsNone: true}, "none", true},
		{"none answer beside an ambiguous-release note", &pipeline.Result{LyricsNone: true, Warnings: []string{"the release is yours to choose"}}, "none", true},
		{"request failed", &pipeline.Result{LyricsFailed: true, Warnings: []string{"lyrics: api code 405"}}, "failed", false},
		{"search refused", &pipeline.Result{SearchLimited: true, Warnings: []string{"no song id; looking it up by name failed: rate-limited"}}, "failed", false},
		{"search unsure, no id", &pipeline.Result{Warnings: []string{"no song id; looked up by name and was not sure"}}, "failed", false},
		{"lyrics were not requested", &pipeline.Result{}, "none", false},
		{"lyrics arrived beside a warning", &pipeline.Result{Lyrics: &lyric.Lyrics{Original: "x"}, Warnings: []string{"release left for you"}}, "ok", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, confirmed := lyricResultState(tc.res)
			if state != tc.state || confirmed != tc.confirmed {
				t.Fatalf("lyricResultState = %q, %v; want %q, %v", state, confirmed, tc.state, tc.confirmed)
			}
		})
	}
}

//go:build windows

package web

import (
	"os"
	"path/filepath"
	"strings"
)

// platformRoots offers every drive the machine has. A Windows user's music is
// rarely on the same partition as their profile, and the browser cannot climb
// above "C:\" on its own, so each partition needs a chip of its own.
//
// Letters are probed instead of asked for through the Win32 API: a letter with
// no media behind it (an empty card reader, a disconnected USB disk) then fails
// the stat and drops out, which is exactly the list a user expects. A: and B:
// are skipped — they exist only for the floppy emulation that no one has had
// for twenty years, and probing them can stall on hardware that emulates one.
func platformRoots() []rootCandidate {
	out := make([]rootCandidate, 0, 10)
	for c := 'C'; c <= 'Z'; c++ {
		path := strings.ToUpper(string(c)) + `:\`
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			continue
		}
		out = append(out, rootCandidate{name: strings.ToUpper(string(c)) + ":", path: path})
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []struct{ name, dir string }{
			{"downloads", "Downloads"},
			{"music", "Music"},
		} {
			out = append(out, rootCandidate{name: sub.name, path: filepath.Join(home, sub.dir)})
		}
	}
	return out
}

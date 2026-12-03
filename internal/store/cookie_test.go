package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newCookieStore(t *testing.T) *Store {
	t.Helper()
	root := t.TempDir()
	st, err := Open(filepath.Join(root, "cfg"), DefaultConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestCookieRoundTrip: a pasted cookie is saved, reported, and cleared.
func TestCookieRoundTrip(t *testing.T) {
	st := newCookieStore(t)
	if st.HasCookie() {
		t.Fatal("a fresh store already reports a login")
	}

	if err := st.SetCookie("MUSIC_U=abc; __csrf=def"); err != nil {
		t.Fatal(err)
	}
	if got, want := st.Cookie(), "MUSIC_U=abc; __csrf=def"; got != want {
		t.Errorf("cookie = %q, want %q", got, want)
	}
	if !st.HasCookie() {
		t.Error("a saved cookie is not reported")
	}

	// A bare value is the MUSIC_U cookie's value; a nameless pair would be sent
	// as no login at all.
	if err := st.SetCookie("  just-a-value  "); err != nil {
		t.Fatal(err)
	}
	if got, want := st.Cookie(), "MUSIC_U=just-a-value"; got != want {
		t.Errorf("bare value = %q, want %q", got, want)
	}

	if err := st.SetCookie(""); err != nil {
		t.Fatal(err)
	}
	if st.HasCookie() {
		t.Error("clearing left a cookie behind")
	}
	if _, err := os.Stat(st.cookiePath()); !os.IsNotExist(err) {
		t.Errorf("the cookie file is still on disk: %v", err)
	}
}

// TestCookieIsNotInTheSettings: the settings file is sent to the browser on
// every request, so a credential must not live in it.
func TestCookieIsNotInTheSettings(t *testing.T) {
	st := newCookieStore(t)
	if err := st.SetCookie("MUSIC_U=secret-value"); err != nil {
		t.Fatal(err)
	}
	// The settings file is written on a budget, so make a change and force it
	// out: the assertion needs the file that would carry a leaked credential.
	if err := st.Update(func(c *Config) { c.Workers = 2 }); err != nil {
		t.Fatal(err)
	}
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(st.dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret-value") {
		t.Error("the login cookie leaked into config.json")
	}
	if !strings.Contains(string(data), "\"config\"") && !strings.Contains(string(data), "\"dir\"") {
		t.Errorf("config.json does not look like the settings file: %.80s", data)
	}
}

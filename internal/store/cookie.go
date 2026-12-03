package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The NetEase login cookie.
//
// It lives in a file of its own for the same reason the AI keys do — see
// ai.go: the settings file is sent to the browser on every /api/config, and a
// credential must not ride along with it. Nothing here is ever returned by the
// API; the page is told only whether one is set.
//
// A signed-in client is allowed far more searches than an anonymous one, and
// the search endpoint is what refuses first when a folder is being tagged, so
// this is the one credential worth having.

// cookieFile is the shape on disk. An empty cookie removes the file.
type cookieFile struct {
	Cookie string `json:"cookie"`
}

func (s *Store) cookiePath() string {
	return filepath.Join(s.dir, "netease-cookie.json")
}

// Cookie returns the saved login cookie, or "" when there is none.
func (s *Store) Cookie() string {
	data, err := os.ReadFile(s.cookiePath())
	if err != nil {
		return ""
	}
	var f cookieFile
	if err := json.Unmarshal(data, &f); err != nil {
		return ""
	}
	return strings.TrimSpace(f.Cookie)
}

// HasCookie reports whether a login cookie is set. It is what the settings page
// is allowed to know.
func (s *Store) HasCookie() bool { return s.Cookie() != "" }

// SetCookie saves the login cookie, or removes the file when it is empty.
//
// The value is what the user pasted from their browser: usually the whole
// Cookie header ("MUSIC_U=…; __csrf=…"), sometimes just the MUSIC_U value. A
// bare value gets its name back, because "MUSIC_U" is the cookie that carries
// the login and a value without one would be sent as a nameless pair.
func (s *Store) SetCookie(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		if err := os.Remove(s.cookiePath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if !strings.Contains(v, "=") {
		v = "MUSIC_U=" + v
	}
	data, err := json.Marshal(cookieFile{Cookie: v})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	// Readable by this user only: it is a session credential.
	if err := os.WriteFile(s.cookiePath(), data, 0o600); err != nil {
		return fmt.Errorf("save login cookie: %w", err)
	}
	return nil
}

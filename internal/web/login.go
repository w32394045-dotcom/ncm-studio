package web

import (
	"encoding/json"
	"io"
	"net/http"
)

// The optional NetEase login, from the settings page.
//
// It exists because the search endpoint allows an anonymous client only a
// handful of requests before refusing it for minutes, and tagging a folder is
// mostly searches. A session cookie raises that allowance. The cookie is a
// credential, so the API never returns it: the page is told whether one is set
// and can set or clear it, and that is all.

// handleLoginState says whether a login cookie is saved.
func (s *Server) handleLoginState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"set": s.store.HasCookie()})
}

// handleLoginSave stores the cookie the user pasted.
//
// The value may be the whole Cookie header from their browser ("MUSIC_U=…;
// __csrf=…") or just the MUSIC_U value; see store.SetCookie.
func (s *Server) handleLoginSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cookie string `json:"cookie"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if err := s.store.SetCookie(req.Cookie); err != nil {
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"set": s.store.HasCookie()})
}

// handleLoginClear forgets the saved cookie.
func (s *Server) handleLoginClear(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetCookie(""); err != nil {
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"set": false})
}

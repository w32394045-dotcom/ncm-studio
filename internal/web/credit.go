package web

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"path/filepath"

	"ncm-studio/internal/job"
)

// The "fill in the tags" page: match each file to its catalogue track and write
// the parts of the identity it is missing — id, title, artists, album — without
// fetching lyrics.
//
// It exists because the missing pieces are what every later lookup depends on: a
// file with no id cannot be given a cover, checked on the info page, or found
// again by anything. The lyrics page writes them as a side effect of a match,
// but only for files whose track has lyrics; this page is for the rest, and for
// the files where the id is there and the album is what is wrong.

// handleCreditState is what the page asks on load: whether a batch is running
// and what it has done so far.
func (s *Server) handleCreditState(w http.ResponseWriter, r *http.Request) {
	if s.credit == nil {
		writeJSON(w, http.StatusOK, map[string]any{"running": false, "items": []job.Item{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"running": s.credit.Running(),
		"items":   s.credit.Snapshot(),
	})
}

// handleCreditStart queues one batch.
//
// The body is the paths the page ticked and, optionally, which parts of the
// identity to write ("id", "title", "artist", "album"). No fields means all of
// them. The write itself only ever fills a field the file leaves empty, so a
// file that already carries everything is skipped instead of rewritten.
func (s *Server) handleCreditStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths  []string `json:"paths"`
		Fields []string `json:"fields"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if s.credit == nil {
		writeError(w, http.StatusServiceUnavailable, "tag filling is not available in this build")
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "no files selected")
		return
	}

	items := make([]*job.Item, 0, len(req.Paths))
	for _, p := range req.Paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		items = append(items, &job.Item{
			ID:     abs,
			Path:   abs,
			Name:   filepath.Base(abs),
			Fields: req.Fields,
		})
	}
	if len(items) == 0 {
		writeError(w, http.StatusBadRequest, "no usable paths")
		return
	}

	s.credit.Start(items)
	log.Printf("started a tag batch of %d file(s)", len(items))
	writeJSON(w, http.StatusOK, map[string]int{"queued": len(items)})
}

// handleCreditCancel stops a running batch: the files already being written
// finish, the rest are left for the next run.
func (s *Server) handleCreditCancel(w http.ResponseWriter, r *http.Request) {
	if s.credit != nil {
		s.credit.Cancel()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
}

// handleCreditEvents streams this pool on its own URL, for anything that asks
// for it directly. The page uses the shared /api/stream; see handleStream.
func (s *Server) handleCreditEvents(w http.ResponseWriter, r *http.Request) {
	if s.credit == nil {
		writeError(w, http.StatusServiceUnavailable, "tag filling is not available in this build")
		return
	}
	s.streamPool(w, r, s.credit)
}

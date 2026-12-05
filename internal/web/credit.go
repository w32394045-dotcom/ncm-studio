package web

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"ncm-studio/internal/backfill"
	"ncm-studio/internal/job"
	"ncm-studio/internal/tag"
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
//
// A search cannot settle every file on its own: the same recording is released
// on several albums, and which edition a library holds is the owner's knowledge,
// not the catalogue's. So a file the batch cannot settle stops with its
// candidates, and the page asks. The handlers below are that half: search again,
// write the candidate a person picked, and write a whole selection onto one
// album.

// creditView is what the page reads back after a chosen write: the identity the
// file now carries, in the order the row shows it.
type creditView struct {
	MusicID int64  `json:"musicId"`
	AlbumID int64  `json:"albumId,omitempty"`
	Album   string `json:"album,omitempty"`
	Year    int    `json:"year,omitempty"`
	Track   int    `json:"track,omitempty"`
	Disc    int    `json:"disc,omitempty"`
	Label   string `json:"label,omitempty"`
}

func viewOfCredit(c tag.Credit) creditView {
	return creditView{
		MusicID: c.MusicID,
		AlbumID: c.AlbumID,
		Album:   c.Album,
		Year:    c.Year,
		Track:   c.Track,
		Disc:    c.Disc,
		Label:   c.Label,
	}
}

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
		// Overwrite re-identifies a file even when it already carries an id and
		// an album: a library tagged by an older tool can be complete and wrong,
		// and this is the way to have it looked at again. It is the user's
		// answer on the page, off by default only because the ordinary batch is
		// about what is missing, not about what is there.
		Overwrite bool `json:"overwrite"`
		// Fast is the page's quick mode: a file the matcher cannot settle is
		// written from its first candidate instead of being parked for a person
		// to choose. Off by default — the question exists because the choice is
		// the owner's — and a batch that turns it on is accepting that some
		// releases may be written wrong and corrected later.
		Fast bool `json:"fast"`
		// FillOnly is the page's "只补缺的" mode: the batch works out for itself
		// what each file is missing and fills exactly that, and it never touches
		// a value the file already carries. It therefore overrides both of the
		// switches beside it — the field boxes (every gap is in scope, the page
		// need not know which) and overwrite (a replace is not a fill) — which is
		// the promise that makes it safe to run over a library that is only
		// partly right.
		FillOnly bool `json:"fillOnly"`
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
		// Fill-only decides the two switches that would narrow or widen what it
		// may do, rather than sharing the decision with them: every gap is in
		// scope, and nothing is replaced. An overwrite asked for beside it is
		// dropped here so the promise holds no matter what the page sent.
		fields := req.Fields
		overwrite := req.Overwrite
		if req.FillOnly {
			fields = nil
			overwrite = false
		}
		items = append(items, &job.Item{
			ID:       abs,
			Path:     abs,
			Name:     filepath.Base(abs),
			Fields:   fields,
			Force:    overwrite,
			Fast:     req.Fast,
			FillOnly: req.FillOnly,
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

// handleCreditSearch answers the page's "search other keywords" for one file.
//
// It never writes. The query is optional: with none, the file's own tags build
// it, which is exactly what the batch would have asked — and what the pool has
// already cached, so asking again costs nothing.
func (s *Server) handleCreditSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path  string `json:"path"`
		Query string `json:"query"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "no path")
		return
	}
	client := s.lyricClient()
	if s.searcher == nil || client == nil {
		writeError(w, http.StatusServiceUnavailable, "searching is not available in this build")
		return
	}
	abs, err := filepath.Abs(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	info, err := tag.Inspect(abs)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	sug, err := s.searcher.Suggest(r.Context(), client, info, filepath.Base(abs), req.Query)
	if err != nil {
		writeError(w, http.StatusBadGateway, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, sug)
}

// handleCreditApply writes one candidate a person picked.
//
// This is the one write in the program that may replace a value the file already
// has: the user looked at the releases and said which one this file is. It goes
// through the ordinary writers, so the file is still rewritten in one streaming
// pass and an interrupted write leaves the original intact.
func (s *Server) handleCreditApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		MusicID int64  `json:"musicId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if strings.TrimSpace(req.Path) == "" || req.MusicID <= 0 {
		writeError(w, http.StatusBadRequest, "a path and a music id are required")
		return
	}
	client := s.lyricClient()
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "the catalogue is not available in this build")
		return
	}
	abs, err := filepath.Abs(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	info, err := tag.Inspect(abs)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}

	release, ok := s.acquireWrite(r)
	if !ok {
		return
	}
	defer release()

	credit, err := backfill.ApplyChoice(r.Context(), client, info, req.MusicID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "%v", err)
		return
	}
	s.noteChosenCredit(abs, info.Path, credit)
	writeJSON(w, http.StatusOK, map[string]any{"credit": viewOfCredit(*credit)})
}

// handleCreditAlbum writes a selection of files onto one album.
//
// Each file is given its own track on that album — a folder of twelve movements
// is twelve different track numbers, which is the whole point of choosing the
// album rather than one song. A file whose track cannot be found on the album
// with confidence is left exactly as it was, and the answer says why.
func (s *Server) handleCreditAlbum(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths   []string `json:"paths"`
		AlbumID int64    `json:"albumId"`
		Album   string   `json:"album"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "no files selected")
		return
	}
	if req.AlbumID <= 0 && strings.TrimSpace(req.Album) == "" {
		writeError(w, http.StatusBadRequest, "an album is required")
		return
	}
	client := s.lyricClient()
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "the catalogue is not available in this build")
		return
	}
	choice := backfill.AlbumChoice{ID: req.AlbumID, Name: req.Album}

	type written struct {
		Path   string      `json:"path"`
		OK     bool        `json:"ok"`
		Reason string      `json:"reason,omitempty"`
		Credit *creditView `json:"credit,omitempty"`
	}
	out := make([]written, 0, len(req.Paths))
	for _, p := range req.Paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			out = append(out, written{Path: p, Reason: err.Error()})
			continue
		}
		info, err := tag.Inspect(abs)
		if err != nil {
			out = append(out, written{Path: p, Reason: err.Error()})
			continue
		}
		// The semaphore is taken per file rather than for the whole selection:
		// a dozen files one after another would otherwise hold the only write
		// slots for minutes and stall every other page.
		release, ok := s.acquireWrite(r)
		if !ok {
			return
		}
		credit, err := backfill.ApplyAlbum(r.Context(), client, info, choice)
		release()
		if err != nil {
			// The album was asked for and the file's own track was not found on
			// it with confidence: the file is untouched and the row says why.
			out = append(out, written{Path: abs, Reason: err.Error()})
			s.noteChosenCredit(abs, info.Path, nil)
			continue
		}
		s.noteChosenCredit(abs, info.Path, credit)
		v := viewOfCredit(*credit)
		out = append(out, written{Path: abs, OK: true, Credit: &v})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// noteChosenCredit records a decided write on the batch's row, so a page that is
// open — this one, or another tab — shows the file as settled without re-reading
// it. A nil credit means "the file was left alone", which is still worth saying:
// the row must not keep claiming a write that did not happen.
func (s *Server) noteChosenCredit(abs, path string, credit *tag.Credit) {
	if s.credit == nil {
		return
	}
	s.credit.Mutate(abs, func(it *job.Item) {
		it.State = job.Done
		it.Reason = ""
		it.Candidates = nil
		if credit == nil {
			it.State = job.Skipped
			it.Reason = "left as it was"
			return
		}
		it.MusicID = credit.MusicID
		it.CreditTitle = credit.Title
		it.CreditArtists = credit.Artists
		it.CreditAlbum = credit.Album
		it.CreditYear = credit.Year
		it.CreditTrack = credit.Track
		it.CreditDisc = credit.Disc
		it.CreditLabel = credit.Label
	})
}

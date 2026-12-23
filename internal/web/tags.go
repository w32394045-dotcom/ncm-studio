package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"ncm-studio/internal/cover"
	"ncm-studio/internal/tag"
)

// The manual half of the tag editor: read every field a file carries, and write
// back the ones a person edited.
//
// It exists because the automatic writers are deliberately conservative 鈥?they
// fill gaps and never overwrite 鈥?and there are things only the owner of a
// library knows: a title the catalogue spells differently, a composer, a genre,
// a comment. This endpoint pair is the one place where the program takes a
// person at their word instead of checking it against a search result.

// tagsView is what the editor renders itself from.
type tagsView struct {
	Path    string      `json:"path"`
	Format  string      `json:"format"`
	Entries []tag.Entry `json:"entries"`
	// Editable is false for a container this build cannot rewrite, so the page
	// can say so instead of offering a form that will fail.
	Editable bool `json:"editable"`
}

// handleTagEntries answers the editor's first question: what does this file say?
func (s *Server) handleTagEntries(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if err := requireFile(path); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	format, entries, err := tag.Entries(path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if entries == nil {
		entries = []tag.Entry{}
	}
	writeJSON(w, http.StatusOK, tagsView{
		Path:     path,
		Format:   string(format),
		Entries:  entries,
		Editable: format == tag.FormatFLAC || format == tag.FormatMP3,
	})
}

// handleTagSet writes the entries the form sends, exactly as sent.
//
// The write replaces the tag block: an entry the form no longer lists is gone,
// and one whose value was emptied is removed. That is what a manual editor
// means, and it is why the page asks before it sends 鈥?every automatic write in
// this program fills gaps, this one is the opposite.
func (s *Server) handleTagSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string      `json:"path"`
		Entries []tag.Entry `json:"entries"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if err := requireFile(req.Path); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	release, ok := s.acquireWrite(r)
	if !ok {
		return
	}
	defer release()

	if err := tag.SetEntries(req.Path, req.Entries); err != nil {
		writeError(w, http.StatusInternalServerError, "write the tags: %v", err)
		return
	}
	format, entries, err := tag.Entries(req.Path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if entries == nil {
		entries = []tag.Entry{}
	}
	writeJSON(w, http.StatusOK, tagsView{
		Path:     req.Path,
		Format:   string(format),
		Entries:  entries,
		Editable: true,
	})
}

// coverBatchResult is one file's outcome in a batch cover write.
//
// FellBack says the file had no original artwork left in its library, so the
// NetEase image was written instead 鈥?which is what the page promises for a
// restore: go back to the original, and if it is gone, go to the catalogue's.
type coverBatchResult struct {
	Path     string `json:"path"`
	OK       bool   `json:"ok"`
	Reason   string `json:"reason,omitempty"`
	FellBack bool   `json:"fellBack,omitempty"`
}

// The three batch cover actions, named by the page and the form.
const (
	coverBatchUpload   = "upload"
	coverBatchNetease  = "netease"
	coverBatchOriginal = "original"
)

// errSameSong is the refusal for a second file the batch would give the same
// image as another, different track. See the used map in handleCoverBatch.
var errSameSong = errors.New("this file was taken to be the same song as another file in the batch, so it was left as it was")

// handleCoverBatch writes artwork into many files with one request.
//
// Three actions, because the covers page offers three answers to "what should
// these tracks show":
//
//   - upload: the image the page picked, written into every selected file;
//   - netease: the catalogue's official artwork, fetched per track (by its song
//     id when it has one, by a confident name match when it does not);
//   - original: whatever the track carried the first time this program saw it.
//     A track whose library has no original left 鈥?the file was opened by an
//     older build, or the library entry was lost 鈥?falls back to the NetEase
//     image, which is the best answer still available and is reported as such.
//
// Every file is written on its own and its outcome reported on its own, and no
// two different tracks are given the same image: the restore reads each file's
// own library, the catalogue fetch asks about each file's own song, and a batch
// that would have matched two different tracks to one song leaves the second
// alone rather than making the folder share a cover.
func (s *Server) handleCoverBatch(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		writeError(w, http.StatusBadRequest, "a batch cover write needs a form upload")
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "parse upload: %v", err)
		return
	}
	defer r.MultipartForm.RemoveAll()

	paths := r.MultipartForm.Value["paths"]
	if len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "no files selected")
		return
	}
	action := strings.TrimSpace(r.FormValue("action"))
	if action == "" {
		action = coverBatchUpload
	}
	if action != coverBatchUpload && action != coverBatchNetease && action != coverBatchOriginal {
		writeError(w, http.StatusBadRequest, "unknown batch action %q", action)
		return
	}

	var (
		data  []byte
		mime  string
		label string
	)
	if action == coverBatchUpload {
		f, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "no image was uploaded: %v", err)
			return
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, maxCoverUpload+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "read the image: %v", err)
			return
		}
		if len(data) > maxCoverUpload {
			writeError(w, http.StatusRequestEntityTooLarge, "image is larger than %d MB", maxCoverUpload>>20)
			return
		}
		if !looksLikeImage(data) {
			writeError(w, http.StatusBadRequest, "that file is not a JPEG, PNG, WebP or GIF image")
			return
		}
		mime = header.Header.Get("Content-Type")
		if !strings.HasPrefix(mime, "image/") {
			mime = ""
		}
		label = filepath.Base(header.Filename)
	}

	out := make([]coverBatchResult, 0, len(paths))
	// used maps a song id to the audio fingerprint of the file it was first used
	// for. It is the guard against the failure this batch would otherwise allow:
	// a folder of tracks that carry no title of their own can all be matched to
	// one song, and writing that song's image into eleven different tracks would
	// replace eleven covers with one. Copies of the same audio (same
	// fingerprint) may share the image, because that is what they are.
	used := make(map[int64]string)

	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			out = append(out, coverBatchResult{Path: p, Reason: err.Error()})
			continue
		}
		if err := requireFile(abs); err != nil {
			out = append(out, coverBatchResult{Path: p, Reason: err.Error()})
			continue
		}

		// Every action files the file's current artwork as its original first,
		// upload included — that is the promise "restore original" rests on. A
		// track that has never been opened in the editor has no original in its
		// library yet, and overwriting it now would destroy the only copy of the
		// artwork it came with.
		if err = s.rememberOriginal(abs); err != nil {
			out = append(out, batchOutcome(abs, err, false))
			continue
		}

		switch action {
		case coverBatchUpload:
			// Locked per file: a hundred-file batch must not hold the one cover
			// lock for the whole run and stall the editor.
			s.coverMu.Lock()
			err = s.writeOneCover(abs, data, mime, label)
			s.coverMu.Unlock()

		case coverBatchNetease:
			err = s.writeCatalogueCover(r.Context(), abs, used)

		case coverBatchOriginal:
			var restored bool
			restored, err = s.restoreOriginalCover(abs)
			if err == nil && !restored {
				// Nothing original left: the catalogue's image is the best
				// answer still available, still fetched for this file's own
				// track, and the row says it was a fallback.
				err = s.writeCatalogueCover(r.Context(), abs, used)
				out = append(out, batchOutcome(abs, err, true))
				continue
			}
		}
		out = append(out, batchOutcome(abs, err, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func batchOutcome(path string, err error, fellBack bool) coverBatchResult {
	if err != nil {
		return coverBatchResult{Path: path, Reason: err.Error(), FellBack: fellBack}
	}
	return coverBatchResult{Path: path, OK: true, FellBack: fellBack}
}

// rememberOriginal files the artwork a file carries right now as its original,
// if its library does not already have one.
//
// It is the same first-contact rule the editor relies on 鈥?the first time a
// track is opened, whatever it carries is the original 鈥?applied by the batch
// before it writes anything. Without it a batch is a one-way door: the file's
// own artwork would be overwritten before anything recorded it, and "restore
// original" would have nothing of its own to restore.
//
// It takes the cover lock itself, per file.
func (s *Server) rememberOriginal(path string) error {
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	_, err := s.inspectCover(path)
	return err
}

// writeOneCover files the image in this track's cover library and writes it into
// the file. The caller holds s.coverMu.
func (s *Server) writeOneCover(path string, data []byte, mime, label string) error {
	hash, err := tag.AudioFingerprint(path)
	if err != nil {
		return err
	}
	lib, err := s.libraryFor(hash)
	if err != nil {
		return err
	}
	entry, err := lib.Add(cover.KindHistory, data, mime, label)
	if err != nil {
		return err
	}
	if err := tag.SetCover(path, data, mime, nil); err != nil {
		return err
	}
	lib.SetCurrent(entry.ID)
	lib.RememberPath(path)
	return nil
}

// writeCatalogueCover fetches the official artwork of this file's own song and
// writes it in, refusing when the batch has already used that song's image for
// a different track.
func (s *Server) writeCatalogueCover(ctx context.Context, path string, used map[int64]string) error {
	musicID, fingerprint, err := s.officialCoverFor(ctx, path)
	if err != nil {
		return err
	}
	if prev, ok := used[musicID]; ok && prev != fingerprint {
		return errSameSong
	}
	used[musicID] = fingerprint

	data, mime, err := cover.FetchOfficial(ctx, s.ipPoolHTTPClient(), musicID)
	if err != nil {
		return err
	}

	hash, err := tag.AudioFingerprint(path)
	if err != nil {
		return err
	}
	lib, err := s.libraryFor(hash)
	if err != nil {
		return err
	}

	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	entry, err := lib.Add(cover.KindNetease, data, mime, "NetEase")
	if err != nil {
		return err
	}
	if err := tag.SetCover(path, data, mime, nil); err != nil {
		return err
	}
	lib.SetMusicID(musicID)
	lib.SetCurrent(entry.ID)
	lib.RememberPath(path)
	return nil
}

// officialCoverFor resolves which song a file is, without fetching anything: the
// song id the file (or its record) carries, or a name match the matcher is
// certain about. It also returns the audio fingerprint, which is what tells two
// copies of one track from two different tracks that were matched alike.
func (s *Server) officialCoverFor(ctx context.Context, path string) (int64, string, error) {
	hash, err := tag.AudioFingerprint(path)
	if err != nil {
		return 0, "", err
	}
	lib, err := s.libraryFor(hash)
	if err != nil {
		return 0, "", err
	}
	if musicID := s.resolveMusicID(lib, path); musicID > 0 {
		return musicID, hash, nil
	}
	info, err := tag.Inspect(path)
	if err != nil {
		return 0, "", err
	}
	sug, err := s.matchTrack(ctx, info, filepath.Base(path), "")
	if err != nil {
		return 0, "", err
	}
	if !sug.Found || !sug.Auto || sug.Best <= 0 {
		return 0, "", errors.New("no match was certain enough to fetch a cover")
	}
	return sug.Best, hash, nil
}

// restoreOriginalCover puts the artwork the file carried when this program first
// saw it back into the file. It reports false when the library has no original 鈥?// the caller then falls back to the catalogue's image 鈥?and takes the cover lock
// for the write.
func (s *Server) restoreOriginalCover(path string) (bool, error) {
	hash, err := tag.AudioFingerprint(path)
	if err != nil {
		return false, err
	}
	lib, err := s.libraryFor(hash)
	if err != nil {
		return false, err
	}

	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	entry, ok := lib.Find(cover.IDOriginal)
	if !ok {
		return false, nil
	}
	blob, e, err := lib.Read(entry.ID)
	if err != nil {
		return false, err
	}
	if err := tag.SetCover(path, blob, e.MIME, nil); err != nil {
		return false, err
	}
	lib.SetCurrent(entry.ID)
	lib.RememberPath(path)
	return true, nil
}

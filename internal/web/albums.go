package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"ncm-studio/internal/tag"
)

// The albums page exists for one failure a player shows very plainly: a folder
// that is one album comes back as several cards. The file's ALBUM tag is the
// same on every track and so is the NetEase album id — what differs is
// ALBUMARTIST, because that field was filled from each track's own artist list
// (the soloist, the composer, the orchestra on a soundtrack) instead of from
// the release's credit. A player groups by (album, album artist), so the album
// is split exactly as many ways as the artist lists differ.
//
// The repair is to put the release's own artist credit — the catalogue's
// album.artists — into ALBUMARTIST (TPE2 for MP3) of every file that shares the
// album id. Nothing is inferred from file names or folders: the grouping key is
// the album id the files already carry, and the value written is the
// catalogue's album-level credit. Track-level ARTIST is never touched.

// albumArtistCount is one observed ALBUMARTIST value and how many files of the
// album carry it. The empty string counts too: an album artist that was never
// written is its own variant, and is repaired like any other.
type albumArtistCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// albumGroup is one release as the files on disk describe it.
type albumGroup struct {
	AlbumID int64 `json:"albumId"`
	// Album is the name the files agree on. It is empty only when none of
	// them carries a name (in which case the repair fills it from the album).
	Album  string `json:"album"`
	Tracks int    `json:"tracks"`
	// Artists lists the distinct ALBUMARTIST values found, the most common
	// first. One entry with a non-empty value means the album is already
	// grouped as one.
	Artists []albumArtistCount `json:"albumArtists"`
	// NeedsFix is true when the files of this album disagree on the album
	// artist, or none of them has one. A one-track release cannot be split
	// and is not flagged.
	NeedsFix bool `json:"needsFix"`
}

// albumScan is what GET /api/albums answers.
type albumScan struct {
	Albums []albumGroup `json:"albums"`
	// Orphans counts files without an album id (or without readable tags).
	// They cannot be grouped by release and the page says so.
	Orphans    int `json:"orphans"`
	Unreadable int `json:"unreadable"`
	Total      int `json:"total"`
}

// albumFixResult is what happened to one album in a repair run.
type albumFixResult struct {
	AlbumID int64  `json:"albumId"`
	Album   string `json:"album"`
	Artist  string `json:"artist"`
	Total   int    `json:"total"`
	// Changed is the number of files rewritten, Already the number that
	// already matched, Failed the number whose rewrite returned an error.
	Changed int      `json:"changed"`
	Already int      `json:"already"`
	Failed  int      `json:"failed"`
	Errors  []string `json:"errors,omitempty"`
	// Error says the whole album was left alone (no catalogue entry, no
	// artist credit, ...). A file-level refusal is in Errors instead.
	Error string `json:"error,omitempty"`
}

// albumFixResponse is the answer to POST /api/albums/unify.
type albumFixResponse struct {
	Results []albumFixResult `json:"results"`
	Changed int              `json:"changed"`
	Already int              `json:"already"`
	Failed  int              `json:"failed"`
}

// albumFile is what one file contributes to its album's group.
type albumFile struct {
	path        string
	album       string
	albumArtist string
	musicID     int64
}

// scanAlbums reads every audio file under dir and groups them by the NetEase
// album id they carry. A file whose tags cannot be read is counted and skipped;
// it never fails the scan, because one corrupt file in a folder must not hide
// the other nineteen.
func scanAlbums(dir string, recursive bool) (*albumScan, map[int64][]albumFile, error) {
	paths, err := scanAudio(dir, recursive)
	if err != nil {
		return nil, nil, err
	}
	scan := &albumScan{Total: len(paths)}
	byID := make(map[int64][]albumFile)
	for _, path := range paths {
		info, err := tag.Inspect(path)
		if err != nil {
			scan.Unreadable++
			continue
		}
		if info.AlbumID <= 0 {
			scan.Orphans++
			continue
		}
		byID[info.AlbumID] = append(byID[info.AlbumID], albumFile{
			path:        path,
			album:       strings.TrimSpace(info.Album),
			albumArtist: strings.TrimSpace(info.AlbumArtist),
			musicID:     info.MusicID,
		})
	}

	ids := make([]int64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		files := byID[id]
		g := albumGroup{AlbumID: id, Tracks: len(files)}

		names := make(map[string]int)
		artists := make(map[string]int)
		for _, f := range files {
			if f.album != "" {
				names[f.album]++
			}
			artists[f.albumArtist]++
		}
		g.Album = mostCommon(names)
		for value, n := range artists {
			g.Artists = append(g.Artists, albumArtistCount{Value: value, Count: n})
		}
		// Most files first; ties alphabetical so the order does not depend on
		// Go's map iteration.
		sort.Slice(g.Artists, func(i, j int) bool {
			if g.Artists[i].Count != g.Artists[j].Count {
				return g.Artists[i].Count > g.Artists[j].Count
			}
			return g.Artists[i].Value < g.Artists[j].Value
		})
		g.NeedsFix = g.Tracks >= 2 && (len(g.Artists) != 1 || g.Artists[0].Value == "")
		scan.Albums = append(scan.Albums, g)
	}
	sort.SliceStable(scan.Albums, func(i, j int) bool {
		a, b := strings.ToLower(scan.Albums[i].Album), strings.ToLower(scan.Albums[j].Album)
		if a != b {
			return a < b
		}
		return scan.Albums[i].AlbumID < scan.Albums[j].AlbumID
	})
	return scan, byID, nil
}

// mostCommon returns the most frequent non-empty key of a count map, breaking
// ties alphabetically.
func mostCommon(counts map[string]int) string {
	best := ""
	bestN := 0
	for k, n := range counts {
		if n > bestN || (n == bestN && (best == "" || k < best)) {
			best, bestN = k, n
		}
	}
	return best
}

func (s *Server) handleAlbums(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if strings.TrimSpace(dir) == "" {
		dir = s.store.Config().Output
	}
	scan, _, err := scanAlbums(dir, r.URL.Query().Get("recursive") == "1")
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, scan)
}

// albumFixRequest is the body of POST /api/albums/unify. With no AlbumIDs the
// server repairs every album whose files disagree; with AlbumIDs it repairs
// exactly those albums (the page's per-album button).
type albumFixRequest struct {
	Dir       string  `json:"dir"`
	Recursive bool    `json:"recursive"`
	AlbumIDs  []int64 `json:"albumIds,omitempty"`
}

func (s *Server) handleAlbumUnify(w http.ResponseWriter, r *http.Request) {
	var req albumFixRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	if strings.TrimSpace(req.Dir) == "" {
		req.Dir = s.store.Config().Output
	}
	scan, byID, err := scanAlbums(req.Dir, req.Recursive)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}

	var wanted []int64
	if len(req.AlbumIDs) > 0 {
		seen := make(map[int64]bool)
		for _, id := range req.AlbumIDs {
			if id > 0 && !seen[id] {
				seen[id] = true
				wanted = append(wanted, id)
			}
		}
	} else {
		for _, g := range scan.Albums {
			if g.NeedsFix {
				wanted = append(wanted, g.AlbumID)
			}
		}
	}

	name := make(map[int64]string, len(scan.Albums))
	for _, g := range scan.Albums {
		name[g.AlbumID] = g.Album
	}

	client := s.lyricClient()
	resp := albumFixResponse{Results: []albumFixResult{}}
	// The request may outlive the browser tab that started it: a library on a
	// slow disk takes minutes to rewrite, and stopping half way because the
	// page navigated would leave the album half repaired for no reason. This
	// is a repair the user asked for, so it runs to completion.
	ctx := context.WithoutCancel(r.Context())
	for _, id := range wanted {
		files := byID[id]
		res := albumFixResult{AlbumID: id, Album: name[id], Total: len(files)}
		if len(files) == 0 {
			res.Error = "no files of this album were found under the folder now"
			resp.Results = append(resp.Results, res)
			continue
		}
		if client == nil {
			res.Error = "no catalogue client is available; nothing was written"
			resp.Results = append(resp.Results, res)
			continue
		}
		album, err := client.Album(ctx, id)
		if err != nil {
			res.Error = fmt.Sprintf("asking the catalogue about album %d failed: %v", id, err)
			resp.Results = append(resp.Results, res)
			continue
		}
		if album == nil {
			res.Error = fmt.Sprintf("the catalogue has no album with id %d", id)
			resp.Results = append(resp.Results, res)
			continue
		}
		res.Artist = album.ArtistText()
		if res.Artist == "" {
			res.Error = "the catalogue names no album-level artist for this release; left unchanged"
			resp.Results = append(resp.Results, res)
			continue
		}
		if album.Name != "" {
			res.Album = album.Name
		}
		for _, f := range files {
			credit := tag.AlbumCredit{
				Artist: res.Artist,
				Album:  album.Name,
				Year:   album.Year,
			}
			if t, ok := album.Tracks[f.musicID]; ok {
				credit.Disc = t.Disc
			}
			changed, err := tag.SetAlbumCredit(f.path, credit)
			if err != nil {
				res.Failed++
				res.Errors = append(res.Errors, filepath.Base(f.path)+": "+err.Error())
				continue
			}
			if changed {
				res.Changed++
			} else {
				res.Already++
			}
		}
		resp.Changed += res.Changed
		resp.Already += res.Already
		resp.Failed += res.Failed
		resp.Results = append(resp.Results, res)
	}
	writeJSON(w, http.StatusOK, resp)
}

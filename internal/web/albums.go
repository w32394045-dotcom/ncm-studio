package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"ncm-studio/internal/cover"
	"ncm-studio/internal/lyric"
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

	// The fields below are filled only when the scan asks for cover alignment
	// (coverAlign=1), and only for albums whose name occurs under more than
	// one album id.
	//
	// OriginalCover is the digest of the artwork the cover library recorded
	// for this album's files the first time it saw them (the "true original");
	// it is never the picture the audio carries now. It is present only when
	// every recorded original of the album agrees on one picture.
	OriginalCover     string `json:"originalCover,omitempty"`
	OriginalCoverPath string `json:"originalCoverPath,omitempty"`
	// OriginalCoverCount is how many files of the album have an original
	// recorded; the rest simply contribute no evidence either way.
	OriginalCoverCount int `json:"originalCoverCount,omitempty"`
	// OriginalCoverConflict is true when the recorded originals disagree
	// among themselves. Such an album is not treated as matching anything.
	OriginalCoverConflict bool `json:"originalCoverConflict,omitempty"`
}

// albumScan is what GET /api/albums answers.
type albumScan struct {
	Albums []albumGroup `json:"albums"`
	// Orphans counts files without an album id (or without readable tags).
	// They cannot be grouped by release and the page says so.
	Orphans    int `json:"orphans"`
	Unreadable int `json:"unreadable"`
	Total      int `json:"total"`
	// CoverAlign is true when the original-cover evidence was gathered for
	// this scan.
	CoverAlign bool `json:"coverAlign,omitempty"`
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
	title       string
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
			title:       strings.TrimSpace(info.Title),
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
	scan, byID, err := scanAlbums(dir, r.URL.Query().Get("recursive") == "1")
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if r.URL.Query().Get("coverAlign") == "1" {
		if err := s.attachOriginalCovers(scan, byID); err != nil {
			writeError(w, http.StatusInternalServerError, "read the cover library: %v", err)
			return
		}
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

// foldTextKey reduces a text to its letters and numbers, lower-cased, with
// full-width ASCII folded. It is how "the same name" is decided both for album
// names and for matching a track title across duplicate catalogue entries:
// "Beethoven: Symphonies Nos. 5 & 7" and "Beethoven: Symphonies Nos.5 & 7"
// are the same name with different punctuation spacing. A blank key never
// groups.
func foldTextKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0 // full-width ASCII
		case r == 0x3000:
			r = ' ' // ideographic space
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// albumNameKey is how two album names are compared when looking for "the same
// name under several album ids". Case, spacing and punctuation are the things
// that differ without naming a different album; a blank name never groups.
func albumNameKey(name string) string {
	return foldTextKey(name)
}

// targetTrackFor finds where a source file sits on the target release.
//
// Normally the catalogue lists the recording under the same song id on both
// album entries. NetEase also carries duplicate album entries for one release
// with different track orders and different song ids; when the target does not
// list this music id, the title with punctuation and spacing folded is the
// fallback. It is only accepted for a unique, numbered track: an ambiguous or
// missing title leaves the file's own position alone instead of guessing.
func targetTrackFor(album *lyric.Album, f albumFile) (id int64, track lyric.AlbumTrack, ok bool) {
	if t, exists := album.Tracks[f.musicID]; exists && t.No != 0 {
		return f.musicID, t, true
	}
	key := foldTextKey(f.title)
	if key == "" {
		return 0, lyric.AlbumTrack{}, false
	}
	for trackID, t := range album.Tracks {
		if t.No == 0 || foldTextKey(t.Title) != key {
			continue
		}
		if ok {
			return 0, lyric.AlbumTrack{}, false // more than one track with this title: ambiguous
		}
		id, track, ok = trackID, t, true
	}
	return id, track, ok
}

// albumCoverEvidence is the original artwork the cover library remembers for
// the files under one album id. Digest is empty when there is no usable
// single picture: either nothing was recorded, or the recorded originals
// disagree (Conflict).
type albumCoverEvidence struct {
	Digest   string
	Path     string
	Files    int
	Conflict bool
}

// originalCoverEvidence reads the true-original entries for the files of one
// album. It only looks at the cover library's "original" slot — the artwork
// captured the first time this tool saw each track, not what the audio
// currently carries. A track without an original contributes no evidence; it
// is not guessed at from its current picture.
func originalCoverEvidence(st *cover.Store, files []albumFile) albumCoverEvidence {
	var ev albumCoverEvidence
	reps := make(map[string]string)
	for _, f := range files {
		hash, err := tag.AudioFingerprint(f.path)
		if err != nil {
			continue
		}
		entry, ok := st.OriginalForAudio(hash)
		if !ok || entry.Digest == "" {
			continue
		}
		ev.Files++
		if _, seen := reps[entry.Digest]; !seen {
			reps[entry.Digest] = f.path
		}
	}
	switch len(reps) {
	case 0:
	case 1:
		for digest, path := range reps {
			ev.Digest, ev.Path = digest, path
		}
	default:
		ev.Conflict = true
	}
	return ev
}

// attachOriginalCovers fills the original-cover fields of every album that
// shares its name with another album id. Fingerprinting is the expensive part
// and this is opt-in: only names that actually collide are read, and only
// when the page asked for cover alignment.
func (s *Server) attachOriginalCovers(scan *albumScan, byID map[int64][]albumFile) error {
	counts := make(map[string]int)
	for _, g := range scan.Albums {
		if k := albumNameKey(g.Album); k != "" {
			counts[k]++
		}
	}
	st, err := s.coverStore()
	if err != nil {
		return err
	}
	for i := range scan.Albums {
		g := &scan.Albums[i]
		k := albumNameKey(g.Album)
		if k == "" || counts[k] < 2 {
			continue
		}
		ev := originalCoverEvidence(st, byID[g.AlbumID])
		g.OriginalCover = ev.Digest
		g.OriginalCoverPath = ev.Path
		g.OriginalCoverCount = ev.Files
		g.OriginalCoverConflict = ev.Conflict
	}
	scan.CoverAlign = true
	return nil
}

// albumCoverMergeRequest is the body of POST /api/albums/cover-align.
//
// AlbumIDs are the albums the user selected, in selection order. They must
// all carry the same album name; the first is the picture every later pick
// was compared with by the page. At least two are required.
type albumCoverMergeRequest struct {
	Dir       string  `json:"dir"`
	Recursive bool    `json:"recursive"`
	AlbumIDs  []int64 `json:"albumIds"`
	// Force accepts a selection whose recorded original covers are not all
	// the same. The page sends it only after the user confirmed the warning
	// that the pictures differ (or that no original was recorded).
	Force bool `json:"force,omitempty"`
	// AlignTrack additionally rewrites each source file's track identity from
	// the target release's corresponding track: NETEASE_MUSIC_ID, TITLE, ARTIST
	// and NETEASE_ARTIST_IDS. It is the page's opt-in checkbox, off by default;
	// without it only the release-level fields are touched.
	AlignTrack bool `json:"alignTrack,omitempty"`
}

// albumCoverMergeResult is what one selected set did: the target the others
// were moved onto and how many files were rewritten.
type albumCoverMergeResult struct {
	Album          string   `json:"album"`
	TargetID       int64    `json:"targetId"`
	TargetTracks   int      `json:"targetTracks"`
	Sources        []int64  `json:"sources"`
	Artist         string   `json:"artist,omitempty"`
	Changed        int      `json:"changed"`
	Already        int      `json:"already"`
	Failed         int      `json:"failed"`
	TrackAligned   int      `json:"trackAligned,omitempty"`
	TrackUnmatched int      `json:"trackUnmatched,omitempty"`
	Errors         []string `json:"errors,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type albumCoverMergeResponse struct {
	Results        []albumCoverMergeResult `json:"results"`
	Changed        int                     `json:"changed"`
	Already        int                     `json:"already"`
	Failed         int                     `json:"failed"`
	TrackAligned   int                     `json:"trackAligned,omitempty"`
	TrackUnmatched int                     `json:"trackUnmatched,omitempty"`
}

// handleAlbumCoverAlign moves the selected minority album ids onto the one
// with the most files (ties go to the album selected first).
//
// The cover is evidence for a choice the user made, not a trigger of its own:
// the selected ids must share one album name, and unless Force says otherwise
// their recorded original covers must all be the same picture. Every file of a
// source id is then moved to the target release in one tag-only rewrite:
// album id, album artist, album name, year, label and — when the catalogue
// lists this song on the target — track and disc. The target's own files are
// not touched here. Audio, lyrics, artwork and the track's own ARTIST list
// are carried through untouched.
func (s *Server) handleAlbumCoverAlign(w http.ResponseWriter, r *http.Request) {
	var req albumCoverMergeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	if strings.TrimSpace(req.Dir) == "" {
		req.Dir = s.store.Config().Output
	}
	var ids []int64
	seen := make(map[int64]bool)
	for _, id := range req.AlbumIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		writeError(w, http.StatusBadRequest, "select at least two albums to merge")
		return
	}

	scan, byID, err := scanAlbums(req.Dir, req.Recursive)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	groups := make(map[int64]*albumGroup, len(scan.Albums))
	for i := range scan.Albums {
		groups[scan.Albums[i].AlbumID] = &scan.Albums[i]
	}
	nameKey := ""
	for i, id := range ids {
		g, ok := groups[id]
		if !ok || len(byID[id]) == 0 {
			writeError(w, http.StatusBadRequest, "album %d no longer has files under this folder", id)
			return
		}
		k := albumNameKey(g.Album)
		if k == "" {
			writeError(w, http.StatusBadRequest, "album %d has no album name to align by", id)
			return
		}
		if i == 0 {
			nameKey = k
		} else if k != nameKey {
			writeError(w, http.StatusBadRequest, "the selected albums do not share one album name")
			return
		}
	}

	st, err := s.coverStore()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read the cover library: %v", err)
		return
	}
	evidence := make(map[int64]albumCoverEvidence, len(ids))
	for _, id := range ids {
		evidence[id] = originalCoverEvidence(st, byID[id])
	}
	if !req.Force {
		anchor := evidence[ids[0]]
		for _, id := range ids[1:] {
			ev := evidence[id]
			if anchor.Digest == "" || ev.Digest == "" || ev.Digest != anchor.Digest {
				writeError(w, http.StatusConflict,
					"the recorded original covers of these albums are not all the same; confirm to merge anyway")
				return
			}
		}
	}

	// Majority: the album id with the most files. A tie keeps the album that
	// was selected first.
	target := ids[0]
	for _, id := range ids[1:] {
		if len(byID[id]) > len(byID[target]) {
			target = id
		}
	}
	sources := make([]int64, 0, len(ids)-1)
	for _, id := range ids {
		if id != target {
			sources = append(sources, id)
		}
	}

	resp := albumCoverMergeResponse{Results: []albumCoverMergeResult{}}
	res := albumCoverMergeResult{
		Album:        groups[target].Album,
		TargetID:     target,
		TargetTracks: len(byID[target]),
		Sources:      sources,
	}
	fail := func(msg string) {
		res.Error = msg
		resp.Results = append(resp.Results, res)
		writeJSON(w, http.StatusOK, resp)
	}

	client := s.lyricClient()
	if client == nil {
		fail("no catalogue client is available; nothing was written")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	album, err := client.Album(ctx, target)
	if err != nil {
		fail(fmt.Sprintf("asking the catalogue about album %d failed: %v", target, err))
		return
	}
	if album == nil {
		fail(fmt.Sprintf("the catalogue has no album with id %d", target))
		return
	}
	artist := album.ArtistText()
	if artist == "" {
		fail("the catalogue names no album-level artist for this release; left unchanged")
		return
	}
	res.Artist = artist

	targetName := groups[target].Album
	for _, sourceID := range sources {
		for _, f := range byID[sourceID] {
			// Duplicate NetEase album entries may use different song ids for
			// the same recording; targetTrackFor falls back to a unique,
			// folded-title match so the file lands on the right number.
			targetTrackID, targetTrack, matched := targetTrackFor(album, f)
			membership := tag.AlbumMembership{
				AlbumID: target,
				Artist:  artist,
				Album:   targetName,
				Year:    album.Year,
				Label:   album.Label,
				Track:   targetTrack.No,
				Disc:    targetTrack.Disc,
			}
			if req.AlignTrack {
				// Only the opt-in path touches the track's own identity, and
				// only when a unique corresponding track was found. Without
				// one the old song id / title / artists stay: no guessing.
				if matched {
					membership.MusicID = targetTrackID
					membership.Title = targetTrack.Title
					membership.Artists = targetTrack.Artists
					membership.ArtistIDs = targetTrack.ArtistIDs
				}
			}
			release, ok := s.acquireWrite(r)
			if !ok {
				return
			}
			changed, err := tag.SetAlbumMembership(f.path, membership)
			release()
			if err != nil {
				res.Failed++
				res.Errors = append(res.Errors, filepath.Base(f.path)+": "+err.Error())
				continue
			}
			if req.AlignTrack {
				if matched {
					res.TrackAligned++
				} else {
					res.TrackUnmatched++
				}
			}
			if changed {
				res.Changed++
			} else {
				res.Already++
			}
		}
	}
	resp.Changed += res.Changed
	resp.Already += res.Already
	resp.Failed += res.Failed
	resp.TrackAligned += res.TrackAligned
	resp.TrackUnmatched += res.TrackUnmatched
	resp.Results = append(resp.Results, res)
	writeJSON(w, http.StatusOK, resp)
}

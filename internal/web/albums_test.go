package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ncm-studio/internal/cover"
	"ncm-studio/internal/lyric"
	"ncm-studio/internal/tag"
)

// albumStubCatalog serves the album-detail call for the two releases the tests
// build, in the /api/v1/album shape that is read first. The artist credit is at
// the album level (album.artists), different from any track's own list.
func albumStubCatalog(t *testing.T) *lyric.Client {
	t.Helper()
	const body = `{"code":200,"album":{"id":%d,"name":%q,"artists":[%s],"publishTime":%d,"company":"Test"},"songs":[%s]}`
	yoSongs := `{"id":1001,"no":1,"disc":1},{"id":1002,"no":2,"disc":1},{"id":1003,"no":3,"disc":1}`
	yo := fmt.Sprintf(body, 172240, "Yo-Yo Ma Plays Ennio Morricone", `{"id":1,"name":"马友友"}`, 1279468800000, yoSongs)
	martynas := fmt.Sprintf(body, 2627983, "Martynas", `{"id":2,"name":"Martynas"}`, 1325376000000,
		`{"id":2001,"no":1,"disc":1},{"id":2002,"no":2,"disc":1}`)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/172240"):
			io.WriteString(w, yo)
		case strings.HasSuffix(r.URL.Path, "/2627983"):
			io.WriteString(w, martynas)
		default:
			io.WriteString(w, `{"code":200,"album":null,"songs":[]}`)
		}
	}))
	t.Cleanup(stub.Close)
	oldPrimary, oldFallback := lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint
	lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint = stub.URL+"/api/v1/album", stub.URL+"/api/album"
	t.Cleanup(func() { lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint = oldPrimary, oldFallback })

	c := lyric.NewClient(t.TempDir())
	c.HTTP = &http.Client{Timeout: 5 * time.Second}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// writeAlbumFixture writes one FLAC whose tags are the fixture's, with an audio
// payload unique to name so a before/after fingerprint means something.
func writeAlbumFixture(t *testing.T, dir, name string, tags *tag.Tags) string {
	t.Helper()
	audio := make([]byte, 120_000)
	seed := 0
	for _, c := range name {
		seed += int(c)
	}
	for i := range audio {
		audio[i] = byte(i*11) + byte(seed)
	}
	streamInfo := append([]byte{0, 0, 0, 34}, make([]byte, 34)...)
	prefix := tag.BuildFLACMetadata(&tag.FLACSource{StreamInfo: streamInfo}, tags)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, append(prefix, audio...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// albumFixture builds the library the bug report describes: three tracks of
// one release whose ALBUMARTIST is the per-track artist list (three different
// lists), one of which also lacks ALBUM/DATE/DISC; a second release that is
// already consistent; and one file with no album id.
type albumFixture struct {
	coverServer
	albums   map[string]string
	martynas string
	orphan   string
}

func newAlbumFixture(t *testing.T) albumFixture {
	t.Helper()
	c := newCoverServer(t)
	c.app.clients = func(string) *lyric.Client { return albumStubCatalog(t) }

	f := albumFixture{coverServer: c, albums: map[string]string{}}
	common := func(music, track int, artists []string, aa, album string, year, disc int) *tag.Tags {
		return &tag.Tags{
			Title:       fmt.Sprintf("Track %d", track),
			Artists:     artists,
			AlbumArtist: aa,
			Album:       album,
			Year:        year,
			Track:       track,
			Disc:        disc,
			MusicID:     int64(music),
			AlbumID:     172240,
		}
	}
	// Same album, three different ALBUMARTIST strings - the three cards.
	f.albums["a"] = writeAlbumFixture(t, c.dir, "a.flac", common(1001, 1,
		[]string{"马友友", "Ennio Morricone"}, "马友友,Ennio Morricone", "Yo-Yo Ma Plays Ennio Morricone", 2010, 1))
	f.albums["b"] = writeAlbumFixture(t, c.dir, "b.flac", common(1002, 2,
		[]string{"马友友", "Ennio Morricone", "Roma Sinfonietta"}, "马友友,Ennio Morricone,Roma Sinfonietta", "Yo-Yo Ma Plays Ennio Morricone", 2010, 1))
	// The third one also has no ALBUM/DATE/DISCNUMBER: the repair fills those
	// from the catalogue, only because they are missing.
	f.albums["c"] = writeAlbumFixture(t, c.dir, "c.flac", common(1003, 3,
		[]string{"马友友", "Roma Sinfonietta", "Ennio Morricone"}, "马友友,Roma Sinfonietta,Ennio Morricone", "", 0, 0))

	// A second album that is already grouped as one: it must not be rewritten.
	for i, name := range []string{"m1.flac", "m2.flac"} {
		tags := &tag.Tags{Title: fmt.Sprintf("Martynas %d", i+1), Artists: []string{"Martynas"},
			AlbumArtist: "Martynas", Album: "Martynas", Year: 2012, Track: i + 1, Disc: 1,
			MusicID: int64(2001 + i), AlbumID: 2627983}
		path := writeAlbumFixture(t, c.dir, name, tags)
		if i == 0 {
			f.martynas = path
		}
	}
	// No album id: cannot be grouped and must be reported as an orphan.
	f.orphan = writeAlbumFixture(t, c.dir, "orphan.flac", &tag.Tags{Title: "No Album", Artists: []string{"Somebody"}})
	return f
}

func (f albumFixture) scan(t *testing.T) albumScan {
	t.Helper()
	resp, err := http.Get(f.URL + "/api/albums?dir=" + strings.ReplaceAll(f.dir, "\\", "%5C") + "&recursive=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/albums: %d %s", resp.StatusCode, body)
	}
	var scan albumScan
	if err := json.Unmarshal(body, &scan); err != nil {
		t.Fatal(err)
	}
	return scan
}

func (f albumFixture) unify(t *testing.T, ids ...int64) albumFixResponse {
	t.Helper()
	payload, _ := json.Marshal(albumFixRequest{Dir: f.dir, Recursive: true, AlbumIDs: ids})
	resp, err := http.Post(f.URL+"/api/albums/unify", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/albums/unify: %d %s", resp.StatusCode, body)
	}
	var out albumFixResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func findAlbum(scan albumScan, id int64) *albumGroup {
	for i := range scan.Albums {
		if scan.Albums[i].AlbumID == id {
			return &scan.Albums[i]
		}
	}
	return nil
}

// The scan works out which albums are split without asking the network: the
// album id groups the files, and the distinct ALBUMARTIST values show why the
// player draws more than one card.
func TestAlbumsScanFindsTheSplitByAlbumID(t *testing.T) {
	f := newAlbumFixture(t)
	scan := f.scan(t)

	if scan.Total != 6 || scan.Orphans != 1 || scan.Unreadable != 0 {
		t.Errorf("total/orphans/unreadable = %d/%d/%d, want 6/1/0", scan.Total, scan.Orphans, scan.Unreadable)
	}
	g := findAlbum(scan, 172240)
	if g == nil {
		t.Fatalf("album 172240 missing from %+v", scan.Albums)
	}
	if g.Tracks != 3 || g.Album != "Yo-Yo Ma Plays Ennio Morricone" {
		t.Errorf("group = %+v, want 3 tracks under the album's name", g)
	}
	if !g.NeedsFix {
		t.Error("needsFix = false, want true for an album with three album-artist values")
	}
	if len(g.Artists) != 3 {
		t.Errorf("albumArtists = %+v, want the three distinct values", g.Artists)
	}
	if g.Artists[0].Count != 1 || g.Artists[1].Count != 1 || g.Artists[2].Count != 1 {
		t.Errorf("albumArtists counts = %+v, want three values of one file each", g.Artists)
	}

	ok := findAlbum(scan, 2627983)
	if ok == nil || ok.NeedsFix || len(ok.Artists) != 1 || ok.Artists[0].Value != "Martynas" {
		t.Errorf("consistent album = %+v, want one ALBUMARTIST value and needsFix=false", ok)
	}
}

// The repair writes the catalogue's album-level artist credit to every file of
// the chosen album (ALBUMARTIST on FLAC), and nothing else: the track's own
// ARTIST list, the album name it already has, its year and disc stay as they
// were. Missing album fields are filled from the same release. A second pass
// rewrites nothing, and the next scan sees one album artist.
func TestAlbumUnifyWritesOneAlbumArtistForEveryTrack(t *testing.T) {
	f := newAlbumFixture(t)
	before := map[string]string{}
	for k, p := range f.albums {
		fp, err := tag.AudioFingerprint(p)
		if err != nil {
			t.Fatal(err)
		}
		before[k] = fp
	}
	otherBefore, _ := tag.AudioFingerprint(f.martynas)
	orphanBefore, _ := tag.AudioFingerprint(f.orphan)

	out := f.unify(t, 172240)
	if out.Changed != 3 || out.Failed != 0 || out.Already != 0 || len(out.Results) != 1 {
		t.Fatalf("result = %+v, want 3 changed, 0 failed", out)
	}
	r := out.Results[0]
	if r.Artist != "马友友" || r.Album != "Yo-Yo Ma Plays Ennio Morricone" || r.Error != "" {
		t.Errorf("album result = %+v, want artist 马友友 and no error", r)
	}

	for k, p := range f.albums {
		info, err := tag.Inspect(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.AlbumArtist != "马友友" {
			t.Errorf("%s: AlbumArtist = %q, want 马友友", k, info.AlbumArtist)
		}
		fp, _ := tag.AudioFingerprint(p)
		if fp != before[k] {
			t.Errorf("%s: audio changed", k)
		}
		if info.Title == "" || len(info.Artists) == 0 {
			t.Errorf("%s: title/artist were lost", k)
		}
	}
	// a keeps its own credit list and album fields exactly; b likewise.
	a, _ := tag.Inspect(f.albums["a"])
	if strings.Join(a.Artists, "|") != "马友友|Ennio Morricone" || a.Album != "Yo-Yo Ma Plays Ennio Morricone" || a.Year != 2010 || a.Disc != 1 {
		t.Errorf("a: track-level fields changed: %+v", a)
	}
	// c had no album fields: they are filled from the release.
	c, _ := tag.Inspect(f.albums["c"])
	if c.Album != "Yo-Yo Ma Plays Ennio Morricone" || c.Year != 2010 || c.Disc != 1 {
		t.Errorf("c: missing album fields were not filled: album=%q year=%d disc=%d", c.Album, c.Year, c.Disc)
	}
	if strings.Join(c.Artists, "|") != "马友友|Roma Sinfonietta|Ennio Morricone" {
		t.Errorf("c: track artists = %q, want the original list", c.Artists)
	}

	// The consistent album and the orphan were not touched.
	if fp, _ := tag.AudioFingerprint(f.martynas); fp != otherBefore {
		t.Error("a different, already consistent album was rewritten")
	}
	if fp, _ := tag.AudioFingerprint(f.orphan); fp != orphanBefore {
		t.Error("a file with no album id was rewritten")
	}

	// Next scan: the split is gone.
	scan := f.scan(t)
	g := findAlbum(scan, 172240)
	if g == nil || g.NeedsFix || len(g.Artists) != 1 || g.Artists[0].Value != "马友友" || g.Artists[0].Count != 3 {
		t.Errorf("after repair group = %+v, want one ALBUMARTIST value on all 3 files", g)
	}

	// Running it again rewrites nothing.
	again := f.unify(t, 172240)
	if again.Changed != 0 || again.Already != 3 || again.Failed != 0 {
		t.Errorf("second run = %+v, want 0 changed, 3 already, 0 failed", again)
	}
}

// With no album ids the endpoint repairs every album whose files disagree,
// and only those: the already-consistent release keeps its bytes and its place.
func TestAlbumUnifyAllRepairsOnlyTheSplitAlbums(t *testing.T) {
	f := newAlbumFixture(t)
	otherBefore, _ := tag.AudioFingerprint(f.martynas)

	out := f.unify(t)
	if len(out.Results) != 1 || out.Results[0].AlbumID != 172240 || out.Changed != 3 || out.Failed != 0 {
		t.Fatalf("result = %+v, want only album 172240 with 3 changed files", out)
	}
	if fp, _ := tag.AudioFingerprint(f.martynas); fp != otherBefore {
		t.Error("the consistent album was rewritten")
	}
	scan := f.scan(t)
	for _, g := range scan.Albums {
		if g.NeedsFix {
			t.Errorf("album %d still needs repair: %+v", g.AlbumID, g.Artists)
		}
	}
}

// An album the catalogue cannot name an artist for is left alone and says why;
// it is never "repaired" with a value this program made up from the files.
func TestAlbumUnifyLeavesAnAlbumWithoutCatalogueCreditAlone(t *testing.T) {
	f := newAlbumFixture(t)
	out := f.unify(t, 999999)
	if len(out.Results) != 1 || out.Results[0].Error == "" || out.Changed != 0 || out.Failed != 0 {
		t.Fatalf("result = %+v, want a whole-album error and no writes", out)
	}
}

// coverAlignCatalog answers the album detail call for the releases the cover
// alignment fixture builds. 910001 carries every song the merged files use
// except the two that are deliberately not on it, and is the majority target.
func coverAlignCatalog(t *testing.T) *lyric.Client {
	t.Helper()
	const body = `{"code":200,"album":{"id":%d,"name":%q,"artists":[%s],"publishTime":%d,"company":%q},"songs":[%s]}`
	target := fmt.Sprintf(body, 910001, "Shared Title", `{"id":1,"name":"Target Album Artist"}`, 1514764800000, "Target Label",
		`{"id":9101,"no":1,"disc":1},{"id":9102,"no":2,"disc":1},{"id":9103,"no":3,"disc":1},{"id":9201,"no":4,"disc":1},{"id":9301,"no":5,"disc":1}`)
	tie := fmt.Sprintf(body, 910007, "Tie Album", `{"id":2,"name":"Tie Artist"}`, 1577836800000, "Tie Label",
		`{"id":9701,"no":1,"disc":1}`)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/910001"):
			io.WriteString(w, target)
		case strings.HasSuffix(r.URL.Path, "/910007"):
			io.WriteString(w, tie)
		default:
			io.WriteString(w, `{"code":200,"album":null,"songs":[]}`)
		}
	}))
	t.Cleanup(stub.Close)
	oldPrimary, oldFallback := lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint
	lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint = stub.URL+"/api/v1/album", stub.URL+"/api/album"
	t.Cleanup(func() { lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint = oldPrimary, oldFallback })

	c := lyric.NewClient(t.TempDir())
	c.HTTP = &http.Client{Timeout: 5 * time.Second}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

func (f albumFixture) scanWithCoverAlign(t *testing.T) albumScan {
	t.Helper()
	resp, err := http.Get(f.URL + "/api/albums?dir=" + strings.ReplaceAll(f.dir, "\\", "%5C") + "&recursive=1&coverAlign=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/albums?coverAlign=1: %d %s", resp.StatusCode, body)
	}
	var scan albumScan
	if err := json.Unmarshal(body, &scan); err != nil {
		t.Fatal(err)
	}
	return scan
}

func (f albumFixture) postCoverAlign(t *testing.T, ids []int64, force bool) (int, albumCoverMergeResponse, string) {
	t.Helper()
	return f.postCoverAlignFull(t, ids, force, false)
}

func (f albumFixture) postCoverAlignFull(t *testing.T, ids []int64, force, alignTrack bool) (int, albumCoverMergeResponse, string) {
	t.Helper()
	payload, _ := json.Marshal(albumCoverMergeRequest{
		Dir: f.dir, Recursive: true, AlbumIDs: ids, Force: force, AlignTrack: alignTrack,
	})
	resp, err := http.Post(f.URL+"/api/albums/cover-align", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out albumCoverMergeResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
	}
	return resp.StatusCode, out, string(body)
}

// The cover-alignment promise, end to end on disk:
//   - the scan reports only the recorded "true original" artwork of each album
//     id, never the picture the audio currently carries;
//   - selecting several ids with the same name merges the minority into the
//     id with the most files, even when the minority was selected first;
//   - every field of the target release is written in one pass, while audio,
//     the current cover, lyrics and the track's own ARTIST list stay;
//   - ids whose originals differ (or are missing) are refused unless forced;
//   - a tie keeps the id selected first; ids with different names are refused.
func TestAlbumCoverAlignMergesOnlyByRecordedOriginalCover(t *testing.T) {
	f := newAlbumFixture(t)
	f.app.clients = func(string) *lyric.Client { return coverAlignCatalog(t) }

	// The fixture from newAlbumFixture has a dir we replace with our own
	// library so the ids and names are exactly the ones the stub knows.
	dir := t.TempDir()
	f.dir = dir

	origA := append([]byte{0xFF, 0xD8, 0xFF}, bytes.Repeat([]byte("original-A"), 60)...)
	origB := append([]byte{0xFF, 0xD8, 0xFF}, bytes.Repeat([]byte("original-B"), 60)...)
	curC := append([]byte{0xFF, 0xD8, 0xFF}, bytes.Repeat([]byte("current-C"), 60)...)
	curD := append([]byte{0xFF, 0xD8, 0xFF}, bytes.Repeat([]byte("current-D"), 60)...)

	write := func(name string, albumID, musicID int64, album, artist, aa string, year, track, disc int) string {
		return writeAlbumFixture(t, dir, name, &tag.Tags{
			Title:       name[:len(name)-len(filepath.Ext(name))],
			Artists:     []string{"Performer " + name},
			AlbumArtist: aa,
			Album:       album,
			Year:        year,
			Track:       track,
			Disc:        disc,
			Label:       "Old Label " + name,
			Lyrics:      "[00:00.00] " + name,
			MusicID:     musicID,
			AlbumID:     albumID,
		})
	}
	paths := map[string]string{}
	// Target: 3 files under 910001.
	paths["t1"] = write("t1.flac", 910001, 9101, "Shared Title", "", "Old Target AA", 2010, 1, 1)
	paths["t2"] = write("t2.flac", 910001, 9102, "Shared Title", "", "Old Target AA", 2010, 2, 1)
	paths["t3"] = write("t3.flac", 910001, 9103, "Shared Title", "", "Old Target AA", 2010, 3, 1)
	// Two minority ids with the same original cover A as the target.
	paths["m1"] = write("m1.flac", 910002, 9201, "Shared Title", "", "Minority AA", 2005, 9, 2)
	paths["p1"] = write("p1.flac", 910008, 9801, "Shared Title", "", "Other Minority AA", 2006, 7, 2)
	// Same name, different original cover.
	paths["o1"] = write("o1.flac", 910003, 9301, "Shared Title", "", "Other AA", 2007, 8, 2)
	// Same name, no original cover recorded.
	// The writer seeds its audio from the name's rune sum, so z1 avoids the
	// same fingerprint as t2 while still being a different track.
	paths["u1"] = write("z1.flac", 910004, 9401, "Shared Title", "", "Unknown AA", 2008, 6, 2)
	// A different name, so it can never be merged with the above.
	paths["n1"] = write("n1.flac", 910005, 9501, "Another Title", "", "Another AA", 2009, 1, 1)
	// Two ids with one file each and the same original: a tie.
	paths["e1"] = write("e1.flac", 910006, 9601, "Tie Album", "", "Old Tie AA", 2011, 1, 1)
	paths["e2"] = write("e2.flac", 910007, 9701, "Tie Album", "", "Old Tie AA", 2011, 1, 1)

	// Only these files have a recorded original. The target's recorded
	// originals are A (t1, t2); t3 has none. m1 and p1 recorded A; o1 B.
	record := func(keys ...string) {
		for _, k := range keys {
			art := origA
			if k == "o1" {
				art = origB
			}
			hash, err := tag.AudioFingerprint(paths[k])
			if err != nil {
				t.Fatal(err)
			}
			lib, err := f.app.libraryFor(hash)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := lib.Add(cover.KindOriginal, art, "image/jpeg", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	record("t1", "t2", "m1", "p1", "o1", "n1", "e1", "e2")

	// Now change the pictures the audio carries: they must be irrelevant to
	// the judgement and must survive the merge untouched.
	setCover := func(k string, data []byte) {
		if err := tag.SetCover(paths[k], data, "image/jpeg", nil); err != nil {
			t.Fatal(err)
		}
	}
	setCover("t1", curC)
	setCover("m1", curD)
	setCover("u1", origA) // looks like A, but there is no original record

	beforeFingerprint := map[string]string{}
	targetBefore := map[string][]byte{}
	for k, p := range paths {
		fp, err := tag.AudioFingerprint(p)
		if err != nil {
			t.Fatal(err)
		}
		beforeFingerprint[k] = fp
		if k == "t1" || k == "t2" || k == "t3" {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			targetBefore[k] = raw
		}
	}

	// Without coverAlign nothing is fingerprinted or reported.
	plain := f.scan(t)
	if plain.CoverAlign {
		t.Error("plain scan says coverAlign=1")
	}
	if g := findAlbum(plain, 910001); g == nil || g.OriginalCover != "" || g.OriginalCoverCount != 0 {
		t.Errorf("plain scan carries cover evidence: %+v", g)
	}

	scan := f.scanWithCoverAlign(t)
	if !scan.CoverAlign {
		t.Fatal("cover-aligned scan did not say so")
	}
	wantA, wantB := cover.Digest(origA), cover.Digest(origB)
	checks := []struct {
		id       int64
		digest   string
		files    int
		conflict bool
	}{
		{910001, wantA, 2, false}, // t1+t2 recorded A; t3 contributes nothing
		{910002, wantA, 1, false}, // m1
		{910008, wantA, 1, false}, // p1
		{910003, wantB, 1, false}, // o1
		{910004, "", 0, false},    // current cover looks like A, but no original
		{910005, "", 0, false},    // one id under this name: not a candidate
		{910006, wantA, 1, false},
		{910007, wantA, 1, false},
	}
	for _, c := range checks {
		g := findAlbum(scan, c.id)
		if g == nil {
			t.Fatalf("album %d missing from scan", c.id)
		}
		if g.OriginalCover != c.digest || g.OriginalCoverCount != c.files || g.OriginalCoverConflict != c.conflict {
			t.Errorf("album %d cover evidence = %q/%d/%v, want %q/%d/%v",
				c.id, g.OriginalCover, g.OriginalCoverCount, g.OriginalCoverConflict, c.digest, c.files, c.conflict)
		}
		if c.digest != "" && g.OriginalCoverPath == "" {
			t.Errorf("album %d has a digest but no representative path", c.id)
		}
	}
	if g := findAlbum(scan, 910001); g.OriginalCoverPath != paths["t1"] && g.OriginalCoverPath != paths["t2"] {
		t.Errorf("album 910001 cover path = %q, want a file whose original was recorded", g.OriginalCoverPath)
	}

	// Reading originals must not create cover libraries for files without one.
	entries, err := os.ReadDir(filepath.Join(f.workspace, "covers"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 8 {
		t.Errorf("cover store has %d track dirs after the scan, want the 8 with a recorded original", len(entries))
	}

	// Merge the minority into the majority. The minority is listed first, and
	// the target has more files, so the majority still wins.
	status, out, body := f.postCoverAlign(t, []int64{910008, 910002, 910001}, false)
	if status != http.StatusOK {
		t.Fatalf("merge: %d %s", status, body)
	}
	if out.Changed != 2 || out.Failed != 0 || out.Already != 0 || len(out.Results) != 1 {
		t.Fatalf("merge result = %+v, want 2 changed and no failures", out)
	}
	r := out.Results[0]
	if r.TargetID != 910001 || r.TargetTracks != 3 || r.Artist != "Target Album Artist" ||
		len(r.Sources) != 2 || r.Sources[0] != 910008 || r.Sources[1] != 910002 || r.Error != "" {
		t.Errorf("merge target = %+v, want target 910001 with sources [910008 910002]", r)
	}

	// m1 was listed on the target (track 4, disc 1): its release fields all
	// move to the target, and only those.
	m1, err := tag.Inspect(paths["m1"])
	if err != nil {
		t.Fatal(err)
	}
	if m1.AlbumID != 910001 || m1.AlbumArtist != "Target Album Artist" || m1.Album != "Shared Title" ||
		m1.Year != 2018 || m1.Label != "Target Label" || m1.Track != 4 || m1.Disc != 1 {
		t.Errorf("m1 release = id %d artist %q album %q year %d label %q track %d disc %d",
			m1.AlbumID, m1.AlbumArtist, m1.Album, m1.Year, m1.Label, m1.Track, m1.Disc)
	}
	if m1.MusicID != 9201 || len(m1.Artists) != 1 || m1.Artists[0] != "Performer m1.flac" ||
		m1.Lyrics.Merged == "" {
		t.Errorf("m1 identity was lost: %+v", m1)
	}
	if art, err := tag.ReadCover(paths["m1"]); err != nil || !bytes.Equal(art.Data, curD) {
		t.Errorf("m1 current cover was changed or lost: err=%v", err)
	}
	// p1 is not listed on the target album's track list (music 9801): its
	// release-level fields change but its old track/disc are kept, not zeroed.
	p1, err := tag.Inspect(paths["p1"])
	if err != nil {
		t.Fatal(err)
	}
	if p1.AlbumID != 910001 || p1.AlbumArtist != "Target Album Artist" || p1.Year != 2018 || p1.Label != "Target Label" {
		t.Errorf("p1 release fields = %+v, want the target's", p1)
	}
	if p1.Track != 7 || p1.Disc != 2 {
		t.Errorf("p1 track/disc = %d/%d, want the old 7/2 kept when the target does not list it", p1.Track, p1.Disc)
	}
	// The target's own files were not rewritten at all.
	for _, k := range []string{"t1", "t2", "t3"} {
		raw, err := os.ReadFile(paths[k])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, targetBefore[k]) {
			t.Errorf("%s (target) was rewritten", k)
		}
	}
	// Audio is untouched on the merged files too.
	for _, k := range []string{"m1", "p1"} {
		if fp, _ := tag.AudioFingerprint(paths[k]); fp != beforeFingerprint[k] {
			t.Errorf("%s audio fingerprint changed", k)
		}
	}

	// The next scan sees one id where there were two.
	after := f.scanWithCoverAlign(t)
	if g := findAlbum(after, 910002); g != nil {
		t.Errorf("910002 still exists after the merge: %+v", g)
	}
	if g := findAlbum(after, 910008); g != nil {
		t.Errorf("910008 still exists after the merge: %+v", g)
	}
	if g := findAlbum(after, 910001); g == nil || g.Tracks != 5 || g.OriginalCover != wantA {
		t.Errorf("910001 after merge = %+v, want 5 tracks and its recorded original", g)
	}

	// A different original cover: refused without Force, nothing written.
	oBefore, _ := os.ReadFile(paths["o1"])
	oFP := beforeFingerprint["o1"]
	status, _, body = f.postCoverAlign(t, []int64{910001, 910003}, false)
	if status != http.StatusConflict {
		t.Fatalf("differing covers without force: %d %s, want 409", status, body)
	}
	if raw, _ := os.ReadFile(paths["o1"]); !bytes.Equal(raw, oBefore) {
		t.Error("a refused merge rewrote the source file")
	}
	status, out, body = f.postCoverAlign(t, []int64{910001, 910003}, true)
	if status != http.StatusOK || out.Changed != 1 || len(out.Results) != 1 || out.Results[0].TargetID != 910001 {
		t.Fatalf("forced merge: %d %s", status, body)
	}
	o1, _ := tag.Inspect(paths["o1"])
	if o1.AlbumID != 910001 || o1.AlbumArtist != "Target Album Artist" || o1.Track != 5 || o1.Disc != 1 || o1.Year != 2018 {
		t.Errorf("forced o1 = %+v, want the target's release fields", o1)
	}
	if fp, _ := tag.AudioFingerprint(paths["o1"]); fp != oFP {
		t.Error("forced merge changed the audio")
	}
	if art, err := tag.ReadCover(paths["o1"]); err != nil || art != nil {
		t.Errorf("o1 cover changed by the merge: art=%v err=%v", art, err)
	}

	// No original recorded: also refused without Force (the current picture
	// looking identical does not count), accepted with it.
	uBefore, _ := os.ReadFile(paths["u1"])
	status, _, body = f.postCoverAlign(t, []int64{910001, 910004}, false)
	if status != http.StatusConflict {
		t.Fatalf("missing original without force: %d %s, want 409", status, body)
	}
	if raw, _ := os.ReadFile(paths["u1"]); !bytes.Equal(raw, uBefore) {
		t.Error("a refused merge rewrote the file without an original record")
	}
	status, out, body = f.postCoverAlign(t, []int64{910001, 910004}, true)
	if status != http.StatusOK || out.Changed != 1 {
		t.Fatalf("forced merge without original: %d %s", status, body)
	}
	u1, _ := tag.Inspect(paths["u1"])
	if u1.AlbumID != 910001 || u1.Track != 6 || u1.Disc != 2 {
		t.Errorf("forced u1 = %+v, want id 910001 and old track/disc (not on target)", u1)
	}

	// A different album name is refused even though the original covers match.
	nBefore, _ := os.ReadFile(paths["n1"])
	status, _, body = f.postCoverAlign(t, []int64{910001, 910005}, false)
	if status != http.StatusBadRequest {
		t.Fatalf("different names: %d %s, want 400", status, body)
	}
	if raw, _ := os.ReadFile(paths["n1"]); !bytes.Equal(raw, nBefore) {
		t.Error("a differently named album was rewritten")
	}

	// Fewer than two albums is not a merge.
	if status, _, _ = f.postCoverAlign(t, []int64{910001}, false); status != http.StatusBadRequest {
		t.Errorf("single album merge: %d, want 400", status)
	}

	// A tie on file count keeps the album selected first, not the lower id.
	status, out, body = f.postCoverAlign(t, []int64{910007, 910006}, false)
	if status != http.StatusOK || out.Changed != 1 || len(out.Results) != 1 {
		t.Fatalf("tie merge: %d %s", status, body)
	}
	if r := out.Results[0]; r.TargetID != 910007 || len(r.Sources) != 1 || r.Sources[0] != 910006 {
		t.Errorf("tie target = %+v, want the first-selected 910007", r)
	}
	e1, _ := tag.Inspect(paths["e1"])
	if e1.AlbumID != 910007 || e1.AlbumArtist != "Tie Artist" || e1.Year != 2020 || e1.Label != "Tie Label" {
		t.Errorf("tie loser = %+v, want the tie target release", e1)
	}
}

// duplicateAlbumCatalog models the real NetEase shape the Kleiber Beethoven
// files carry: two album ids for the same recording, with different title
// spacing, a different track order and different song ids on each entry.
func duplicateAlbumCatalog(t *testing.T) *lyric.Client {
	t.Helper()
	const ar = `[{"id":11,"name":"Orchestra"},{"id":12,"name":"Conductor"},{"id":13,"name":"Composer"}]`
	track := func(id int64, no int, name string) string {
		return fmt.Sprintf(`{"id":%d,"no":%d,"disc":1,"cd":"01","name":%q,"ar":%s}`, id, no, name, ar)
	}
	songs := strings.Join([]string{
		track(9300101, 5, "Symphony No. 5 in C Minor, Op. 67:I. Allegro con brio"),
		track(9300102, 6, "Symphony No. 5 in C Minor, Op. 67:II. Andante con moto"),
		track(9300103, 7, "Symphony No. 5 in C Minor, Op. 67:III. Allegro"),
		track(9300104, 8, "Symphony No. 5 in C Minor, Op. 67:IV. Allegro"),
	}, ",")
	body := fmt.Sprintf(`{"code":200,"album":{"id":930001,"name":"Symphony: Nos. 5 & 7","artists":[{"id":1,"name":"Target Album Artist"}],"publishTime":788918400000,"company":"Target Label"},"songs":[%s]}`, songs)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/930001") {
			io.WriteString(w, body)
			return
		}
		io.WriteString(w, `{"code":200,"album":null,"songs":[]}`)
	}))
	t.Cleanup(stub.Close)
	oldPrimary, oldFallback := lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint
	lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint = stub.URL+"/api/v1/album", stub.URL+"/api/album"
	t.Cleanup(func() { lyric.AlbumEndpoint, lyric.AlbumFallbackEndpoint = oldPrimary, oldFallback })

	c := lyric.NewClient(t.TempDir())
	c.HTTP = &http.Client{Timeout: 5 * time.Second}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// newDuplicateAlbumFixture builds three majority files under album 930001
// ("Nos. 5 & 7") and one minority file under 930002 ("Nos.5 & 7"). No cover
// library records exist: current covers are identical but are not evidence.
func newDuplicateAlbumFixture(t *testing.T) (albumFixture, map[string]string) {
	t.Helper()
	f := newAlbumFixture(t)
	f.app.clients = func(string) *lyric.Client { return duplicateAlbumCatalog(t) }
	f.dir = t.TempDir()
	art := append([]byte{0xFF, 0xD8, 0xFF}, bytes.Repeat([]byte("current-cover"), 40)...)
	paths := map[string]string{}
	write := func(key, name, title string, albumID, musicID int64, album, aa string, year, track, disc int, artists []string, artistIDs []int64) string {
		p := writeAlbumFixture(t, f.dir, name, &tag.Tags{
			Title: title, Artists: artists, ArtistIDs: artistIDs, AlbumArtist: aa, Album: album,
			Year: year, Track: track, Disc: disc, Label: "Old Label", Lyrics: "[00:00.00] keep me",
			Cover: art, CoverMIME: "image/jpeg", MusicID: musicID, AlbumID: albumID,
		})
		paths[key] = p
		return p
	}
	write("t1", "t1.flac", "Symphony No. 5 in C Minor, Op. 67:I. Allegro con brio", 930001, 9300101,
		"Symphony: Nos. 5 & 7", "Target Album Artist", 1995, 5, 1, []string{"Orchestra", "Conductor", "Composer"}, []int64{11, 12, 13})
	write("t2", "t2.flac", "Symphony No. 5 in C Minor, Op. 67:III. Allegro", 930001, 9300103,
		"Symphony: Nos. 5 & 7", "Target Album Artist", 1995, 7, 1, []string{"Orchestra", "Conductor", "Composer"}, []int64{11, 12, 13})
	write("t3", "t3.flac", "Symphony No. 5 in C Minor, Op. 67:IV. Allegro", 930001, 9300104,
		"Symphony: Nos. 5 & 7", "Target Album Artist", 1995, 8, 1, []string{"Orchestra", "Conductor", "Composer"}, []int64{11, 12, 13})
	write("src", "src.flac", "Symphony No. 5 in C Minor, Op. 67II. Andante con moto", 930002, 9400001,
		"Symphony: Nos.5 & 7", "Old Minority AA", 2001, 2, 2, []string{"Old Artist"}, []int64{999})
	return f, paths
}

// The album name comparison folds spacing/punctuation/full-width forms, so
// "Nos. 5 & 7" and "Nos.5 & 7" are candidates. Without recorded originals the
// server still refuses unless the user confirmed Force. Once forced, the
// minority file gets the target release fields and its track number from the
// target entry's unique folded-title match — the source song id 9400001 is not
// on the target at all. Without AlignTrack the file's own song id, title,
// artists and artist ids stay; with AlignTrack they are rewritten from that
// target track in the same pass.
func TestAlbumCoverAlignFoldsNamesAndOptionallyAlignsTrackIdentity(t *testing.T) {
	keyCases := [][2]string{
		{"Beethoven: Symphonies Nos. 5 & 7", "Beethoven: Symphonies Nos.5 & 7"},
		{"Beethoven: Symphonies Nos. 5 & 7", "Beethoven：Symphonies Nos．5 ＆ 7"},
		{"  A  Title ", "atitle"},
	}
	for _, c := range keyCases {
		if a, b := albumNameKey(c[0]), albumNameKey(c[1]); a != b || a == "" {
			t.Errorf("albumNameKey(%q)=%q and albumNameKey(%q)=%q, want one non-empty key", c[0], a, c[1], b)
		}
	}
	if albumNameKey("Symphony No. 5") == albumNameKey("Symphony No. 7") {
		t.Error("different symphonies got the same folded key")
	}

	for _, alignTrack := range []bool{false, true} {
		name := "release only"
		if alignTrack {
			name = "release and track identity"
		}
		t.Run(name, func(t *testing.T) {
			f, paths := newDuplicateAlbumFixture(t)
			beforeFingerprint, err := tag.AudioFingerprint(paths["src"])
			if err != nil {
				t.Fatal(err)
			}
			beforeBytes, _ := os.ReadFile(paths["src"])
			scan := f.scanWithCoverAlign(t)
			if !scan.CoverAlign {
				t.Fatal("coverAlign scan flag missing")
			}
			for _, id := range []int64{930001, 930002} {
				g := findAlbum(scan, id)
				if g == nil {
					t.Fatalf("album %d missing", id)
				}
				if g.OriginalCover != "" || g.OriginalCoverCount != 0 || g.OriginalCoverConflict {
					t.Errorf("album %d unexpectedly has cover evidence: %+v", id, g)
				}
			}

			// Missing original-cover records still refuse unforced merges.
			status, _, body := f.postCoverAlignFull(t, []int64{930001, 930002}, false, alignTrack)
			if status != http.StatusConflict {
				t.Fatalf("missing-original merge without force: %d %s, want 409", status, body)
			}
			if raw, _ := os.ReadFile(paths["src"]); !bytes.Equal(raw, beforeBytes) {
				t.Fatal("a refused merge rewrote the source file")
			}

			status, out, body := f.postCoverAlignFull(t, []int64{930002, 930001}, true, alignTrack)
			if status != http.StatusOK || out.Changed != 1 || out.Failed != 0 || len(out.Results) != 1 {
				t.Fatalf("forced merge: %d %s", status, body)
			}
			r := out.Results[0]
			if r.TargetID != 930001 || r.TargetTracks != 3 || len(r.Sources) != 1 || r.Sources[0] != 930002 {
				t.Errorf("target = %+v, want majority 930001 absorbing 930002 even when source first", r)
			}
			if alignTrack {
				if r.TrackAligned != 1 || r.TrackUnmatched != 0 || out.TrackAligned != 1 || out.TrackUnmatched != 0 {
					t.Errorf("track aligned/unmatched = %d/%d (%d/%d), want 1/0", r.TrackAligned, r.TrackUnmatched, out.TrackAligned, out.TrackUnmatched)
				}
			} else if r.TrackAligned != 0 || r.TrackUnmatched != 0 {
				t.Errorf("track identity counters set while option off: %+v", r)
			}

			info, err := tag.Inspect(paths["src"])
			if err != nil {
				t.Fatal(err)
			}
			// The release fields move to the majority target.
			if info.AlbumID != 930001 || info.Album != "Symphony: Nos. 5 & 7" || info.AlbumArtist != "Target Album Artist" ||
				info.Year != 1995 || info.Label != "Target Label" || info.Track != 6 || info.Disc != 1 {
				t.Errorf("release = id %d album %q artist %q year %d label %q track %d disc %d",
					info.AlbumID, info.Album, info.AlbumArtist, info.Year, info.Label, info.Track, info.Disc)
			}
			if !info.HasCover || info.Lyrics.Merged == "" {
				t.Errorf("cover or lyrics lost: cover=%v lyrics=%q", info.HasCover, info.Lyrics.Merged)
			}
			if fp, _ := tag.AudioFingerprint(paths["src"]); fp != beforeFingerprint {
				t.Error("audio fingerprint changed")
			}

			if alignTrack {
				if info.MusicID != 9300102 || info.Title != "Symphony No. 5 in C Minor, Op. 67:II. Andante con moto" {
					t.Errorf("track identity = id %d title %q, want target track 9300102 and its title", info.MusicID, info.Title)
				}
				if strings.Join(info.Artists, "|") != "Orchestra|Conductor|Composer" {
					t.Errorf("ARTIST = %v, want the target track's three names", info.Artists)
				}
				if len(info.ArtistIDs) != 3 || info.ArtistIDs[0] != 11 || info.ArtistIDs[1] != 12 || info.ArtistIDs[2] != 13 {
					t.Errorf("ArtistIDs = %v, want [11 12 13]", info.ArtistIDs)
				}
			} else {
				if info.MusicID != 9400001 || info.Title != "Symphony No. 5 in C Minor, Op. 67II. Andante con moto" {
					t.Errorf("release-only merge changed track identity: id %d title %q", info.MusicID, info.Title)
				}
				if strings.Join(info.Artists, "|") != "Old Artist" || len(info.ArtistIDs) != 1 || info.ArtistIDs[0] != 999 {
					t.Errorf("release-only merge changed artists: %v / %v", info.Artists, info.ArtistIDs)
				}
			}
		})
	}
}

func TestTargetTrackForPrefersTheMusicIDAndRejectsAmbiguousTitles(t *testing.T) {
	album := &lyric.Album{Tracks: map[int64]lyric.AlbumTrack{
		1: {No: 1, Disc: 1, Title: "Same Title"},
		2: {No: 2, Disc: 1, Title: "Same Title"},
		3: {No: 3, Disc: 1, Title: "Other: Movement"},
		4: {No: 0, Disc: 0, Title: "Unnumbered"},
	}}
	if id, tr, ok := targetTrackFor(album, albumFile{musicID: 99, title: "Same Title"}); ok {
		t.Errorf("ambiguous title matched: id=%d track=%+v", id, tr)
	}
	if id, tr, ok := targetTrackFor(album, albumFile{musicID: 2, title: "Same Title"}); !ok || id != 2 || tr.No != 2 {
		t.Errorf("same music id = %d/%+v/%v, want track 2", id, tr, ok)
	}
	if id, tr, ok := targetTrackFor(album, albumFile{musicID: 99, title: "other movement"}); !ok || id != 3 || tr.No != 3 {
		t.Errorf("folded title = %d/%+v/%v, want track 3", id, tr, ok)
	}
	if id, tr, ok := targetTrackFor(album, albumFile{musicID: 99, title: "Unnumbered"}); ok {
		t.Errorf("unnumbered track matched: id=%d track=%+v", id, tr)
	}
	if id, tr, ok := targetTrackFor(album, albumFile{musicID: 99, title: "..."}); ok {
		t.Errorf("empty folded title matched: id=%d track=%+v", id, tr)
	}
}

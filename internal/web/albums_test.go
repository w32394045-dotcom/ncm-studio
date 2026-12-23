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

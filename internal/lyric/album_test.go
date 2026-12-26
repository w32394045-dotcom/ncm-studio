package lyric

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// albumStub runs one local endpoint and points both album spellings at it, so a
// lookup never leaves the machine: the newer call is the one asked first, and
// the older one has to answer the same way or a failure test would reach the
// real API through the fallback.
func albumStub(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return albumClient(t, srv.URL, srv.URL)
}

// albumClient points the two album calls at two local endpoints and returns a
// client with pacing off. That is what the two variables are for: this call has
// to be reachable from a test without a network, and the packages that write
// tags can only redirect it through this package.
func albumClient(t *testing.T, primary, fallback string) *Client {
	t.Helper()
	oldPrimary, oldFallback := AlbumEndpoint, AlbumFallbackEndpoint
	AlbumEndpoint, AlbumFallbackEndpoint = primary, fallback
	t.Cleanup(func() { AlbumEndpoint, AlbumFallbackEndpoint = oldPrimary, oldFallback })

	c := NewClient(t.TempDir())
	c.HTTP = &http.Client{Timeout: 5 * time.Second}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// albumRecorder remembers what the local endpoint was asked. The handler runs
// on the server's goroutine, so the request is copied under a mutex rather than
// into variables the test reads directly.
type albumRecorder struct {
	mu   sync.Mutex
	last *http.Request
}

func (r *albumRecorder) record(req *http.Request) {
	r.mu.Lock()
	r.last = req.Clone(req.Context())
	r.mu.Unlock()
}

func (r *albumRecorder) request() *http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// albumBody is the older spelling's shape, trimmed to the fields that are read.
// The impossible position is there on purpose: the catalogue reports numbers a
// track cannot have.
const albumBody = `{
  "code": 200,
  "album": {
    "id": 18905,
    "name": "叶惠美",
    "company": "杰威尔",
    "publishTime": 1059580800000,
    "subType": "录音室版"
  },
  "songs": [
    {"id": 186016, "no": 3, "disc": 1, "name": "东风破", "ar": [{"id": 100, "name": "周杰伦"}, {"id": 200, "name": "方文山"}]},
    {"id": 186017, "no": 1000, "disc": -1, "name": "impossible position"},
    {"id": 0, "no": 1, "disc": 1, "name": "no id, must be dropped"}
  ]
}`

// albumV1Body is the newer spelling's shape, which was the one measured to keep
// working when the older one was walled: the disc arrives as a zero-padded
// string in "cd" rather than a number in "disc", and the album object is the
// same otherwise.
const albumV1Body = `{
  "code": 200,
  "resourceState": true,
  "album": {
    "id": 157092944,
    "name": "ひめごと*クライシスターズ",
    "company": "PONY CANYON INC.",
    "publishTime": 1672934400000,
    "subType": "录音室版"
  },
  "songs": [
    {"id": 2008993850, "no": 1, "cd": "01"},
    {"id": 2008993851, "no": 2, "cd": "02"}
  ]
}`

// TestAlbumParsesTheCatalogueEntry covers everything one request has to yield:
// the album's year, label and edition, and every track's position keyed by song
// id. It also pins the request itself — the id as a path segment and the headers
// the other calls send — because a working parse from the wrong URL would be a
// test that never touches the real API.
func TestAlbumParsesTheCatalogueEntry(t *testing.T) {
	var rec albumRecorder
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		_, _ = io.WriteString(w, albumBody)
	})
	c.SetCookie("MUSIC_U=abc123")

	a, err := c.Album(context.Background(), 18905)
	if err != nil {
		t.Fatalf("Album: %v", err)
	}
	if a == nil {
		t.Fatal("Album returned nil for a readable answer")
	}
	if a.ID != 18905 || a.Name != "叶惠美" {
		t.Errorf("id/name = %d/%q", a.ID, a.Name)
	}
	if a.Year != 2003 {
		t.Errorf("Year = %d, want 2003", a.Year)
	}
	if a.Label != "杰威尔" {
		t.Errorf("Label = %q, want 杰威尔", a.Label)
	}
	if a.SubType != "录音室版" {
		t.Errorf("SubType = %q, want 录音室版", a.SubType)
	}
	if tr, ok := a.Tracks[186016]; !ok || tr.No != 3 || tr.Disc != 1 {
		t.Errorf("track 186016 = %+v (present %v), want 3/1", tr, ok)
	}
	if tr := a.Tracks[186016]; tr.Title != "东风破" {
		t.Errorf("track 186016 title = %q, want 东风破", tr.Title)
	}
	if tr := a.Tracks[186016]; len(tr.Artists) != 2 || tr.Artists[0] != "周杰伦" || tr.Artists[1] != "方文山" ||
		len(tr.ArtistIDs) != 2 || tr.ArtistIDs[0] != 100 || tr.ArtistIDs[1] != 200 {
		t.Errorf("track 186016 artists = %v / %v, want the track's own ar", tr.Artists, tr.ArtistIDs)
	}
	// A number the catalogue invented is "unknown", not the number it claimed.
	if tr, ok := a.Tracks[186017]; !ok || tr.No != 0 || tr.Disc != 0 {
		t.Errorf("track 186017 = %+v (present %v), want 0/0", tr, ok)
	}
	if _, ok := a.Tracks[0]; ok {
		t.Error("a song with no id was kept")
	}

	req := rec.request()
	if req == nil {
		t.Fatal("the album endpoint was never asked")
	}
	if req.URL.Path != "/api/v1/album/18905" && req.URL.Path != "/18905" {
		t.Errorf("path = %q, want the album id as a path segment", req.URL.Path)
	}
	if req.URL.RawQuery != "" {
		t.Errorf("query = %q, want none: the id is a path segment", req.URL.RawQuery)
	}
	if req.Header.Get("User-Agent") == "" || req.Header.Get("Accept") == "" ||
		req.Header.Get("Referer") != "https://music.163.com/" {
		t.Errorf("headers = %v", req.Header)
	}
	if got := req.Header.Get("Cookie"); got != "MUSIC_U=abc123" {
		t.Errorf("cookie = %q, want the saved session", got)
	}
}

// TestAlbumReadsTheNewerSpelling: the spelling this program asks first sends the
// disc as "cd": "01". Reading it is what makes the disc number available at all
// — the older spelling was the only one that used a numeric "disc" field.
func TestAlbumReadsTheNewerSpelling(t *testing.T) {
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, albumV1Body)
	})
	a, err := c.Album(context.Background(), 157092944)
	if err != nil {
		t.Fatalf("Album: %v", err)
	}
	if a == nil {
		t.Fatal("Album returned nil for a readable answer")
	}
	if a.Year != 2023 {
		t.Errorf("Year = %d, want 2023", a.Year)
	}
	if a.Label != "PONY CANYON INC." {
		t.Errorf("Label = %q", a.Label)
	}
	if tr, ok := a.Tracks[2008993851]; !ok || tr.No != 2 || tr.Disc != 2 {
		t.Errorf("track 2008993851 = %+v (present %v), want 2/2 from no/cd", tr, ok)
	}
}

// TestAlbumFallsBackToTheOlderSpelling: one spelling refusing is not the album
// being unavailable. The wall measured on this device (code -462) answers 200
// with no album, which is an error here, and the other path is then asked.
func TestAlbumFallsBackToTheOlderSpelling(t *testing.T) {
	v1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"code":-462,"data":{"blockText":"绑定手机后，可进行下一步操作哦~"}}`)
	}))
	t.Cleanup(v1.Close)
	var fallbackCalls int32
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fallbackCalls, 1)
		_, _ = io.WriteString(w, albumBody)
	}))
	t.Cleanup(old.Close)

	c := albumClient(t, v1.URL, old.URL)
	a, err := c.Album(context.Background(), 18905)
	if err != nil {
		t.Fatalf("Album: %v", err)
	}
	if a == nil || a.Year != 2003 || a.Label != "杰威尔" {
		t.Fatalf("album = %+v, want the older spelling's answer", a)
	}
	if got := atomic.LoadInt32(&fallbackCalls); got != 1 {
		t.Errorf("the fallback was asked %d times, want 1", got)
	}
}

// TestAlbumSharesThePacingBudget: the album call is a third kind of request on
// the same client, and the floor exists because the server sees one client. A
// batch that looks up albums between lyric fetches must not double the rate it
// asks at.
func TestAlbumSharesThePacingBudget(t *testing.T) {
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, albumBody)
	})
	c.MinInterval = 120 * time.Millisecond

	start := time.Now()
	for _, id := range []int64{1, 2} {
		if _, err := c.Album(context.Background(), id); err != nil {
			t.Fatalf("Album(%d): %v", id, err)
		}
	}
	if elapsed := time.Since(start); elapsed < c.MinInterval {
		t.Errorf("two album requests took %v, less than the %v floor", elapsed, c.MinInterval)
	}
}

// TestAlbumIsCachedInMemory is the reason the cache exists: a folder from one
// album is many files, and the album carries the year and label for all of
// them, so the second file must cost nothing. A different id is a different
// question and must reach the endpoint.
func TestAlbumIsCachedInMemory(t *testing.T) {
	var calls int32
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, albumBody)
	})
	ctx := context.Background()

	first, err := c.Album(ctx, 18905)
	if err != nil {
		t.Fatalf("first Album: %v", err)
	}
	second, err := c.Album(ctx, 18905)
	if err != nil {
		t.Fatalf("cached Album: %v", err)
	}
	if first != second {
		t.Error("the cached lookup returned a different album")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("two lookups of one album made %d requests, want 1", got)
	}

	if _, err := c.Album(ctx, 18906); err != nil {
		t.Fatalf("Album for another id: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("a second album id made %d requests in total, want 2", got)
	}
}

// TestAlbumCachesAnUnreadableAnswer: code 200 with no album object is the
// endpoint saying it has no entry for that id. That is an answer — there is
// nothing to wait for — so a batch that walks the same bad id must not pay for
// it once per file, and the other spelling is not asked either.
func TestAlbumCachesAnUnreadableAnswer(t *testing.T) {
	var calls int32
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{"code":200,"album":null,"songs":[]}`)
	})
	ctx := context.Background()

	for range 2 {
		a, err := c.Album(ctx, 404404)
		if err != nil {
			t.Fatalf("Album: %v", err)
		}
		if a != nil {
			t.Fatalf("Album = %+v, want nil for an id the catalogue lacks", a)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("two lookups of a missing album made %d requests, want 1", got)
	}
}

// TestAlbumInvalidIDMakesNoRequest: a zero or negative id names no album, so
// asking the endpoint about it would spend a request on a question nobody asked.
func TestAlbumInvalidIDMakesNoRequest(t *testing.T) {
	var calls int32
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, albumBody)
	})

	for _, id := range []int64{0, -3} {
		a, err := c.Album(context.Background(), id)
		if a != nil || err != nil {
			t.Errorf("Album(%d) = %+v, %v; want nil, nil", id, a, err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Errorf("an invalid id made %d requests, want 0", got)
	}
}

// TestAlbumFailuresAreNotCachedAsAnswers proves the other half of the cache
// rule: a 500, an error code or a body that is not JSON says nothing about the
// album. Caching one would leave a whole folder without year and label for the
// rest of the process; each attempt has to ask again — both spellings, every
// time.
func TestAlbumFailuresAreNotCachedAsAnswers(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"http 500":       {status: http.StatusInternalServerError, body: "boom"},
		"api error code": {status: http.StatusOK, body: `{"code":404,"msg":"no such album"}`},
		"garbage body":   {status: http.StatusOK, body: "<html>the API changed shape</html>"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var calls int32
			c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&calls, 1)
				if tc.status != http.StatusOK {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			})
			ctx := context.Background()
			for range 2 {
				if _, err := c.Album(ctx, 9); err == nil {
					t.Fatal("a failed lookup was reported as a success")
				}
			}
			// Two spellings per attempt, two attempts: nothing may be cached.
			if got := atomic.LoadInt32(&calls); got != 4 {
				t.Errorf("two attempts made %d request(s), want 4: a failure must not be cached", got)
			}
		})
	}
}

// TestAlbumYearSanity covers the dates the catalogue actually reports. The 1965
// value is measured and negative because publishTime is milliseconds since the
// epoch; the far-future and pre-1900 ones are what a mis-entered record looks
// like, and neither may reach a file as a year.
func TestAlbumYearSanity(t *testing.T) {
	cases := map[string]struct {
		publishTime int64
		want        int
	}{
		"measured 2003 release":                   {1059580800000, 2003},
		"measured 1965 release, before the epoch": {-139017600000, 1965},
		"bogus far future":                        {4102444800000, 0},
		"before a release could exist":            {-3000000000000, 0},
		"not reported":                            {0, 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body := fmt.Sprintf(`{"code":200,"album":{"id":1,"publishTime":%d},"songs":[]}`, tc.publishTime)
			c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, body)
			})
			a, err := c.Album(context.Background(), 1)
			if err != nil {
				t.Fatalf("Album: %v", err)
			}
			if a == nil {
				t.Fatal("Album returned nil for a readable answer")
			}
			if a.Year != tc.want {
				t.Errorf("Year = %d, want %d", a.Year, tc.want)
			}
		})
	}
}

// TestAlbumTrackListFallback: the track list is not always beside the album
// object. When the top-level one is absent the album's own list is the same
// data, and the top-level list wins when both arrive because it is the one the
// measured shape uses.
func TestAlbumTrackListFallback(t *testing.T) {
	const nestedOnly = `{"code":200,"album":{"id":7,"name":"x",
	  "songs":[{"id":70,"no":2,"disc":1}]}}`
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, nestedOnly)
	})
	a, err := c.Album(context.Background(), 7)
	if err != nil {
		t.Fatalf("Album: %v", err)
	}
	if a == nil {
		t.Fatal("Album returned nil for a readable answer")
	}
	if tr, ok := a.Tracks[70]; !ok || tr.No != 2 || tr.Disc != 1 {
		t.Errorf("track 70 = %+v (present %v), want 2/1 from album.songs", tr, ok)
	}

	const both = `{"code":200,
	  "album":{"id":8,"name":"x","songs":[{"id":81,"no":9,"disc":9}]},
	  "songs":[{"id":80,"no":1,"disc":1}]}`
	c = albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, both)
	})
	a, err = c.Album(context.Background(), 8)
	if err != nil {
		t.Fatalf("Album: %v", err)
	}
	if tr, ok := a.Tracks[80]; !ok || tr.No != 1 || tr.Disc != 1 {
		t.Errorf("track 80 = %+v (present %v), want the top-level list", tr, ok)
	}
	if _, ok := a.Tracks[81]; ok {
		t.Error("the album's own list was used even though the top-level one was present")
	}
}

// The release's own artist credit is what ALBUMARTIST is written from. It must
// come from album.artists — not from any track's performer list — and fall back
// to album.artist only when no array is present.
func TestAlbumReadsTheReleaseArtistCredit(t *testing.T) {
	body := `{
	  "code": 200,
	  "album": {
	    "id": 158330259, "name": "Soundtrack", "publishTime": 1672934400000,
	    "artists": [{"id": 1, "name": " 阿知波大輔 "}, {"id": 2, "name": "桶狭間ありさ"}]
	  },
	  "songs": [{"id": 1, "no": 1, "disc": 1}]
	}`
	c := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	})
	a, err := c.Album(context.Background(), 158330259)
	if err != nil || a == nil {
		t.Fatalf("Album: %v, %v", a, err)
	}
	if got := a.ArtistText(); got != "阿知波大輔, 桶狭間ありさ" {
		t.Errorf("ArtistText() = %q", got)
	}

	fallback := `{
	  "code": 200,
	  "album": {"id": 172240, "name": "Yo-Yo Ma Plays Ennio Morricone", "artist": {"id": 38858, "name": "马友友"}}
	}`
	c2 := albumStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, fallback)
	})
	b, err := c2.Album(context.Background(), 172240)
	if err != nil || b == nil {
		t.Fatalf("Album fallback: %v, %v", b, err)
	}
	if got := b.ArtistText(); got != "马友友" {
		t.Errorf("ArtistText() fallback = %q", got)
	}
}

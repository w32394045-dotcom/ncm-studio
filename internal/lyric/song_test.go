package lyric

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// songStub runs a local per-song endpoint and points the package's
// SongDetailEndpoint at it. The call is reachable only through that variable, so
// a test needs it for the same reason the album test needs its own.
func songStub(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	old := SongDetailEndpoint
	SongDetailEndpoint = srv.URL
	t.Cleanup(func() { SongDetailEndpoint = old })

	c := NewClient(t.TempDir())
	c.HTTP = srv.Client()
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// songBody is the shape the endpoint answers with, measured on this device: the
// album object inside the song carries the release date and the company, the
// song carries "no" as a number and "disc" as a string.
const songBody = `{
  "code": 200,
  "songs": [{
    "id": 186016,
    "name": "晴天",
    "no": 3,
    "disc": "1",
    "album": {
      "id": 18905,
      "name": "叶惠美",
      "company": "杰威尔",
      "publishTime": 1059580800000,
      "subType": "录音室版"
    }
  }]
}`

// TestSongParsesTheRelease is the fallback path in one test: a file with a song
// id and no album id must be able to get the release id, the year, the label and
// its own position from one call.
func TestSongParsesTheRelease(t *testing.T) {
	c := songStub(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("ids"); got != "[186016]" {
			t.Errorf("ids = %q, want [186016]", got)
		}
		_, _ = io.WriteString(w, songBody)
	})
	c.SetCookie("MUSIC_U=abc")

	s, err := c.Song(context.Background(), 186016)
	if err != nil {
		t.Fatalf("Song: %v", err)
	}
	if s == nil {
		t.Fatal("Song returned nil for a readable answer")
	}
	if s.MusicID != 186016 || s.AlbumID != 18905 {
		t.Errorf("ids = %d/%d", s.MusicID, s.AlbumID)
	}
	if s.Year != 2003 || s.Label != "杰威尔" {
		t.Errorf("year/label = %d/%q", s.Year, s.Label)
	}
	if s.Track != 3 || s.Disc != 1 {
		t.Errorf("track/disc = %d/%d, want 3/1 (disc arrives as a string)", s.Track, s.Disc)
	}
}

// TestSongIsCachedInMemory: a batch asks about each track once, and the answer
// is also written into the file, so a second lookup must not cost a request.
func TestSongIsCachedInMemory(t *testing.T) {
	var calls int32
	c := songStub(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, songBody)
	})
	ctx := context.Background()
	for range 2 {
		if _, err := c.Song(ctx, 186016); err != nil {
			t.Fatalf("Song: %v", err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("two lookups made %d requests, want 1", got)
	}
}

// TestSongInvalidIDMakesNoRequest: a zero id names no track.
func TestSongInvalidIDMakesNoRequest(t *testing.T) {
	var calls int32
	c := songStub(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, songBody)
	})
	for _, id := range []int64{0, -1} {
		if s, err := c.Song(context.Background(), id); s != nil || err != nil {
			t.Errorf("Song(%d) = %+v, %v; want nil, nil", id, s, err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Errorf("an invalid id made %d requests, want 0", got)
	}
}

// TestSongFailuresAreNotCached: a refusal or a transport failure says nothing
// about the track, and caching one would leave a whole folder without the
// release fields for the life of the process.
func TestSongFailuresAreNotCached(t *testing.T) {
	var calls int32
	c := songStub(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{"code":-462,"data":{"blockText":"绑定手机后，可进行下一步操作哦~"}}`)
	})
	ctx := context.Background()
	for range 2 {
		if _, err := c.Song(ctx, 186016); err == nil {
			t.Fatal("a refused lookup was reported as a success")
		}
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("two attempts made %d request(s), want 2: a failure must not be cached", got)
	}
}

// TestSongSharesThePacingBudget: the per-song call is one more request on the
// same client, and the floor exists because the server sees one client.
func TestSongSharesThePacingBudget(t *testing.T) {
	c := songStub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, songBody)
	})
	c.MinInterval = 120 * time.Millisecond
	start := time.Now()
	for _, id := range []int64{1, 2} {
		if _, err := c.Song(context.Background(), id); err != nil {
			t.Fatalf("Song(%d): %v", id, err)
		}
	}
	if elapsed := time.Since(start); elapsed < c.MinInterval {
		t.Errorf("two song requests took %v, less than the %v floor", elapsed, c.MinInterval)
	}
}

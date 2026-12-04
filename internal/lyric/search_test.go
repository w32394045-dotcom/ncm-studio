package lyric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// searchStub answers search requests without a network and counts them, which
// is what the pacing and caching assertions need.
type searchStub struct {
	body   string
	status int

	mu      sync.Mutex
	asked   []string
	cookies []string
	n       int
}

func (s *searchStub) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.asked = append(s.asked, req.URL.String())
	s.cookies = append(s.cookies, req.Header.Get("Cookie"))
	s.n++
	s.mu.Unlock()

	status := s.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Request:    req,
	}, nil
}

func (s *searchStub) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func (s *searchStub) lastQuery() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.asked) == 0 {
		return ""
	}
	return s.asked[len(s.asked)-1]
}

// searchBody is the shape the endpoint actually returns, trimmed to the fields
// that are read. Note the ordering: the base recording comes back ahead of the
// versioned one, which is the detail the matcher has to survive.
const searchBody = `{
  "code": 200,
  "result": {
    "songCount": 3,
    "songs": [
      {"id": 2008993850, "name": "ひめごと*クライシスターズ",
       "artists": [{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
       "album": {"name":"ひめごと*クライシスターズ"}, "duration": 214253},
      {"id": 2008994719, "name": "ひめごと*クライシスターズ(もみじver.)",
       "artists": [{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
       "album": {"name":"ひめごと*クライシスターズ"}, "duration": 214253},
      {"id": 0, "name": "no id, must be dropped", "artists": [], "album": {}, "duration": 0}
    ]
  }
}`

func searchClient(t *testing.T, stub *searchStub) *Client {
	t.Helper()
	c := NewClient(t.TempDir())
	c.HTTP = &http.Client{Transport: stub}
	// Both floors off by default so a test only pays for the pacing it is
	// actually about.
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// TestSearchSendsTheLoginCookie: a saved NetEase session travels with the
// search request, which is the whole point of saving it — a signed-in client is
// allowed more searches than an anonymous one.
func TestSearchSendsTheLoginCookie(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)
	c.SetCookie("MUSIC_U=abc123")

	if _, err := c.Search(context.Background(), "anything", 10); err != nil {
		t.Fatal(err)
	}
	stub.mu.Lock()
	first := ""
	if len(stub.cookies) > 0 {
		first = stub.cookies[0]
	}
	stub.mu.Unlock()
	if first != "MUSIC_U=abc123" {
		t.Fatalf("cookie header = %q, want the saved one", first)
	}

	// Clearing it stops sending, which is what the settings page's clear button
	// means.
	c.SetCookie("")
	if _, err := c.Search(context.Background(), "another", 10); err != nil {
		t.Fatal(err)
	}
	stub.mu.Lock()
	last := stub.cookies[len(stub.cookies)-1]
	stub.mu.Unlock()
	if last != "" {
		t.Errorf("cookie header = %q after clearing, want none", last)
	}
}

func TestSearchParsesCandidates(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)

	cands, err := c.Search(context.Background(), "ひめごと クライシスターズ", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d candidates, want 2 (the id-less entry must be dropped)", len(cands))
	}
	if cands[0].MusicID != 2008993850 {
		t.Errorf("first id = %d", cands[0].MusicID)
	}
	if len(cands[1].Artists) != 4 {
		t.Errorf("artists = %v, want four", cands[1].Artists)
	}
	if got := cands[1].Duration(); got != 214253*time.Millisecond {
		t.Errorf("duration = %v", got)
	}
	if cands[1].Album != "ひめごと*クライシスターズ" {
		t.Errorf("album = %q", cands[1].Album)
	}

	// The keyword has to reach the endpoint as the caller wrote it.
	if q := stub.lastQuery(); !strings.Contains(q, "type=1") || !strings.Contains(q, "s=") {
		t.Errorf("query = %q", q)
	}
}

// TestSearchParsesAlbumIDAndYear pins the second source of a release year: the
// search answer already names the album and its publish time, so a caller that
// only wants a year does not have to spend an album request. The bogus date is
// there because the catalogue reports those too, and a year no release could
// have must not escape.
func TestSearchParsesAlbumIDAndYear(t *testing.T) {
	const body = `{"code":200,"result":{"songs":[
	  {"id":1,"name":"dated","album":{"id":18905,"name":"叶惠美","publishTime":1059580800000}},
	  {"id":2,"name":"undated","album":{"id":10,"name":"no date"}},
	  {"id":3,"name":"bogus","album":{"id":11,"name":"future","publishTime":4102444800000}}]}}`
	stub := &searchStub{body: body}
	c := searchClient(t, stub)

	cands, err := c.Search(context.Background(), "keyword", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("got %d candidates, want 3", len(cands))
	}
	if cands[0].AlbumID != 18905 || cands[0].Year != 2003 {
		t.Errorf("dated candidate album = %d/%d, want 18905/2003", cands[0].AlbumID, cands[0].Year)
	}
	if cands[1].AlbumID != 10 || cands[1].Year != 0 {
		t.Errorf("undated candidate album = %d/%d, want 10/0", cands[1].AlbumID, cands[1].Year)
	}
	if cands[2].AlbumID != 11 || cands[2].Year != 0 {
		t.Errorf("bogus-date candidate album = %d/%d, want 11/0", cands[2].AlbumID, cands[2].Year)
	}
}

// TestSearchCacheWrittenBeforeTheAlbumFieldsIsNotTrusted: a keyword cached by an
// older build records no album id or year, so serving it would switch the new
// fields off for exactly the keywords already searched — for as long as the
// entry lives. Such an entry is re-asked once, and the fresh answer is trusted
// from then on.
func TestSearchCacheWrittenBeforeTheAlbumFieldsIsNotTrusted(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)
	ctx := context.Background()

	path := c.searchCachePath("older keyword")
	if path == "" {
		t.Fatal("no cache path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Written without a version, which is exactly what an entry from before
	// the album fields looked like.
	old, err := json.Marshal(searchCacheEntry{
		Keyword: "older keyword",
		At:      time.Now(),
		Songs:   []Candidate{{MusicID: 5, Name: "stale"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}

	cands, err := c.Search(ctx, "older keyword", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got := stub.calls(); got != 1 {
		t.Fatalf("an entry without album fields made %d requests, want 1 (it must be re-asked)", got)
	}
	if len(cands) != 2 || cands[0].MusicID != 2008993850 {
		t.Errorf("candidates = %+v, want the fresh list", cands)
	}

	// The fresh answer carries the version, so the next pass is free again.
	if _, err := c.Search(ctx, "older keyword", 10); err != nil {
		t.Fatalf("cached Search: %v", err)
	}
	if got := stub.calls(); got != 1 {
		t.Errorf("the refreshed entry was not stored: %d requests", got)
	}
}

// TestSearchIsCached pins that a second identical search costs nothing: a
// backfill re-run over a directory that partly matched must not re-ask for
// every keyword.
func TestSearchIsCached(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)
	ctx := context.Background()

	if _, err := c.Search(ctx, "same keyword", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Search(ctx, "same keyword", 10); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls(); got != 1 {
		t.Errorf("made %d requests for one repeated keyword, want 1", got)
	}

	// NoCache must bypass the cache entirely.
	c.NoCache = true
	if _, err := c.Search(ctx, "same keyword", 10); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls(); got != 2 {
		t.Errorf("NoCache made %d requests in total, want 2", got)
	}
}

// TestSearchCachesNegativeResults covers the case that makes a re-run cheap for
// a library full of tracks the catalogue does not have.
func TestSearchCachesNegativeResults(t *testing.T) {
	stub := &searchStub{body: `{"code":200,"result":{"songCount":0,"songs":[]}}`}
	c := searchClient(t, stub)
	ctx := context.Background()

	cands, err := c.Search(ctx, "nothing matches this", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(cands) != 0 {
		t.Errorf("got %d candidates, want none", len(cands))
	}
	if _, err := c.Search(ctx, "nothing matches this", 10); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls(); got != 1 {
		t.Errorf("an empty result was not cached: %d requests", got)
	}
}

// TestSearchUnavailableIsDistinct checks that a login wall or an API change is
// reported as such rather than as "no results" — the UI has to be able to tell
// the user to type an id instead of silently matching nothing.
func TestSearchUnavailableIsDistinct(t *testing.T) {
	cases := map[string]*searchStub{
		"html login wall": {body: "<html><body>please log in</body></html>"},
		"api error code":  {body: `{"code":-460,"message":"cheating"}`},
		"http failure":    {body: "", status: http.StatusForbidden},
	}
	for name, stub := range cases {
		t.Run(name, func(t *testing.T) {
			c := searchClient(t, stub)
			_, err := c.Search(context.Background(), "anything", 10)
			if !errors.Is(err, ErrSearchUnavailable) {
				t.Fatalf("error = %v, want ErrSearchUnavailable", err)
			}
		})
	}

	// A failure must not be cached as an answer. The cooldown is cleared
	// between the two attempts so this measures the cache and not the pause.
	stub := &searchStub{body: "<html>log in</html>"}
	c := searchClient(t, stub)
	ctx := context.Background()
	for range 2 {
		if _, err := c.Search(ctx, "retry me", 10); !errors.Is(err, ErrSearchUnavailable) {
			t.Fatalf("error = %v, want ErrSearchUnavailable", err)
		}
		c.searchBlockedUntil = time.Time{}
	}
	if got := stub.calls(); got != 2 {
		t.Errorf("a failed search was cached: %d requests for two attempts, want 2", got)
	}
}

// TestSearchSharesThePacingBudget is the reason pace() exists: a backfill
// searches and then fetches for each file, and pacing the two separately would
// double the rate the server sees.
func TestSearchSharesThePacingBudget(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)
	c.MinInterval = 120 * time.Millisecond

	start := time.Now()
	if _, err := c.Search(context.Background(), "first", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Search(context.Background(), "second", 10); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < c.MinInterval {
		t.Errorf("two requests took %v, less than the %v floor", elapsed, c.MinInterval)
	}
}

// TestSearchCanBePacedHarderThanFetches covers the reason SearchMinInterval
// exists: the search endpoint refuses a rate the lyric endpoint accepts.
func TestSearchCanBePacedHarderThanFetches(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)
	c.MinInterval = time.Millisecond
	c.SearchMinInterval = 150 * time.Millisecond

	start := time.Now()
	if _, err := c.Search(context.Background(), "first", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Search(context.Background(), "second", 10); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < c.SearchMinInterval {
		t.Errorf("two searches took %v, less than the %v search floor", elapsed, c.SearchMinInterval)
	}

	// A fresh client must ship with the search floor already in place; a zero
	// here would mean the live 405 returns the moment a library has no ids.
	if d := NewClient(t.TempDir()).SearchMinInterval; d < defaultMinInterval {
		t.Errorf("NewClient search floor = %v, want at least %v", d, defaultMinInterval)
	}
}

func TestSearchEmptyKeywordMakesNoRequest(t *testing.T) {
	stub := &searchStub{body: searchBody}
	c := searchClient(t, stub)
	cands, err := c.Search(context.Background(), "   ", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(cands) != 0 {
		t.Errorf("got %d candidates for a blank keyword", len(cands))
	}
	if got := stub.calls(); got != 0 {
		t.Errorf("a blank keyword made %d requests, want 0", got)
	}
}

// TestSearchBacksOffInsteadOfRetryingThrottling is the behaviour the live
// endpoint forced. Four searches in a burst earn a 405 that refuses even a
// repeat of a request that just succeeded, and asking again through it was
// measured to hold the block open — so a refusal has to stop the client rather
// than be retried.
func TestSearchBacksOffInsteadOfRetryingThrottling(t *testing.T) {
	stub := &searchStub{body: `{"msg":"操作频繁，请稍候再试","code":405}`}
	c := searchClient(t, stub)
	c.SearchCooldown = time.Minute

	_, err := c.Search(context.Background(), "first", 10)
	if !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("error = %v, want ErrSearchUnavailable", err)
	}
	if got := stub.calls(); got != 1 {
		t.Fatalf("a refusal was retried %d times, want exactly 1 attempt", got)
	}
	if !strings.Contains(err.Error(), "rate-limited") {
		t.Errorf("error = %v, want it to read as a rate limit", err)
	}

	// A different keyword must not go near the endpoint while the cooldown
	// lasts — that is the whole point of backing off.
	if _, err := c.Search(context.Background(), "second", 10); !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("error = %v, want ErrSearchUnavailable", err)
	}
	if got := stub.calls(); got != 1 {
		t.Errorf("the client searched again during its cooldown: %d requests", got)
	}

	// A keyword already answered from cache still works: a resolved song must
	// never cost a request again, cooldown or not.
	c.saveSearchCache("known", []Candidate{{MusicID: 7, Name: "cached"}})
	got, err := c.Search(context.Background(), "known", 10)
	if err != nil {
		t.Fatalf("a cached keyword failed during a cooldown: %v", err)
	}
	if len(got) != 1 || got[0].MusicID != 7 {
		t.Errorf("cached result = %v", got)
	}
	if n := stub.calls(); n != 1 {
		t.Errorf("serving from cache made a request: %d", n)
	}
}

// TestSearchCooldownEscalatesAndResets covers the size of the pause: the window
// the endpoint enforces is undocumented and grows when it is tested, so the
// wait doubles on each refusal and a success forgives it.
func TestSearchCooldownEscalatesAndResets(t *testing.T) {
	stub := &searchStub{body: `{"code":406}`}
	c := searchClient(t, stub)
	c.SearchCooldown = 100 * time.Millisecond
	c.MaxSearchCooldown = 400 * time.Millisecond

	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 400 * time.Millisecond}
	for i, w := range want {
		if _, err := c.Search(context.Background(), fmt.Sprintf("k%d", i), 10); !errors.Is(err, ErrSearchUnavailable) {
			t.Fatalf("attempt %d: error = %v", i, err)
		}
		if c.searchPenalty != w {
			t.Fatalf("after %d refusals the pause is %v, want %v", i+1, c.searchPenalty, w)
		}
		// Let the pause elapse before the next attempt. A refusal only doubles
		// the wait when it follows a request; a call the cooldown turned away
		// never reached the endpoint and has nothing to escalate for.
		c.searchBlockedUntil = time.Time{}
	}

	// Once the endpoint answers again, the next refusal starts from the bottom.
	stub.body = searchBody
	c.searchBlockedUntil = time.Time{}
	if _, err := c.Search(context.Background(), "works", 10); err != nil {
		t.Fatalf("a healthy search failed: %v", err)
	}
	if c.searchPenalty != 0 {
		t.Errorf("a success left a %v penalty behind", c.searchPenalty)
	}
}

// TestSearchResumesWhenTheCooldownExpires pins that the pause ends by itself.
func TestSearchResumesWhenTheCooldownExpires(t *testing.T) {
	stub := &searchStub{body: `{"code":405}`}
	c := searchClient(t, stub)
	c.SearchCooldown = 20 * time.Millisecond

	if _, err := c.Search(context.Background(), "blocked", 10); !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("error = %v", err)
	}
	stub.body = searchBody
	time.Sleep(30 * time.Millisecond)

	cands, err := c.Search(context.Background(), "blocked", 10)
	if err != nil {
		t.Fatalf("Search after the cooldown: %v", err)
	}
	if len(cands) != 2 {
		t.Errorf("got %d candidates, want 2", len(cands))
	}
}

// TestSearchUnavailableIsDistinct covers the other refusal: a login page or a
// changed API is not something waiting will fix, so it must not read as one.
func TestSearchWallIsNotRetriedOrCalledRateLimited(t *testing.T) {
	stub := &searchStub{body: "<html><body>captcha</body></html>"}
	c := searchClient(t, stub)
	if _, err := c.Search(context.Background(), "walled", 10); !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("error = %v, want ErrSearchUnavailable", err)
	}
	if got := stub.calls(); got != 1 {
		t.Errorf("a login wall was tried %d times, want 1", got)
	}
}

// poolStub answers each keyword with its own song list, which is what the pool
// tests need: the two forms of one query have to be told apart, and a test that
// returned the same body for both could not see which one was asked.
type poolStub struct {
	replies map[string]string // keyword -> search response

	mu    sync.Mutex
	asked []string
}

func (s *poolStub) RoundTrip(req *http.Request) (*http.Response, error) {
	keyword := req.URL.Query().Get("s")
	s.mu.Lock()
	s.asked = append(s.asked, keyword)
	s.mu.Unlock()

	body, ok := s.replies[keyword]
	if !ok {
		body = `{"code":200,"result":{"songCount":0,"songs":[]}}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (s *poolStub) queries() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

func poolClient(t *testing.T, stub *poolStub) *Client {
	t.Helper()
	c := NewClient(t.TempDir())
	c.HTTP = &http.Client{Transport: stub}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// TestSearchPoolDropsDuplicatesAndAsksOnlyTheFirstForm: the pool is what a file
// is scored against, so a song listed twice must reach the scorer once — a
// duplicate would make Decide's tie-breaking count a coin flip — and the
// title-only form must not be asked when the artist+title form already answered.
func TestSearchPoolDropsDuplicatesAndAsksOnlyTheFirstForm(t *testing.T) {
	const twoEditions = `{"code":200,"result":{"songs":[
	 {"id":10,"name":"ひめごと","artists":[{"name":"高野麻里佳"}],"duration":1000},
	 {"id":10,"name":"ひめごと","artists":[{"name":"高野麻里佳"}],"duration":1000},
	 {"id":11,"name":"ひめごと(off vocal)","artists":[{"name":"高野麻里佳"}],"duration":1000}]}}`
	stub := &poolStub{replies: map[string]string{"高野麻里佳 ひめごと": twoEditions}}
	c := poolClient(t, stub)

	cands, err := SearchPool(context.Background(), c, Query{Artists: []string{"高野麻里佳"}, Title: "ひめごと"})
	if err != nil {
		t.Fatalf("SearchPool: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d candidates, want 2 (the duplicate id must be dropped)", len(cands))
	}
	if cands[0].MusicID != 10 || cands[1].MusicID != 11 {
		t.Errorf("ids = %d,%d, want 10,11 in the order the catalogue returned them",
			cands[0].MusicID, cands[1].MusicID)
	}
	if got := stub.queries(); len(got) != 1 || got[0] != "高野麻里佳 ひめごと" {
		t.Errorf("asked %q, want only the artist+title form", got)
	}
}

// TestSearchPoolFallsBackToTheTitleOnlyForm covers the file whose artist tag is
// wrong or absent: the title alone is the second and last form, and it is only
// asked when the first found nothing at all.
func TestSearchPoolFallsBackToTheTitleOnlyForm(t *testing.T) {
	const byTitle = `{"code":200,"result":{"songs":[
	 {"id":10,"name":"ひめごと","artists":[{"name":"高野麻里佳"}],"duration":1000}]}}`
	stub := &poolStub{replies: map[string]string{"ひめごと": byTitle}}
	c := poolClient(t, stub)

	cands, err := SearchPool(context.Background(), c, Query{Artists: []string{"高野麻里佳"}, Title: "ひめごと"})
	if err != nil {
		t.Fatalf("SearchPool: %v", err)
	}
	if len(cands) != 1 || cands[0].MusicID != 10 {
		t.Fatalf("candidates = %+v, want the title-only match", cands)
	}
	if got := stub.queries(); len(got) != 2 {
		t.Errorf("asked %q, want both forms", got)
	}
}

// TestSearchPoolStopsOnASearchRefusal: a refusal is not "nothing matched". The
// second form would be a second request into the same refusal, which is what
// the client's cooldown exists to avoid, so the error goes straight up.
func TestSearchPoolStopsOnASearchRefusal(t *testing.T) {
	stub := &poolStub{replies: map[string]string{
		"高野麻里佳 ひめごと": "<html><body>please log in</body></html>",
		"ひめごと":       `{"code":200,"result":{"songs":[{"id":10,"name":"ひめごと"}]}}`,
	}}
	c := poolClient(t, stub)

	if _, err := SearchPool(context.Background(), c, Query{Artists: []string{"高野麻里佳"}, Title: "ひめごと"}); !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("error = %v, want ErrSearchUnavailable", err)
	}
	if got := stub.queries(); len(got) != 1 {
		t.Errorf("asked %q, want the refusal to stop the second form", got)
	}
}

// routedStub answers per endpoint host, which is what the fallback needs: the
// two search calls are different URLs and the point of the test is which one
// was asked and which one answered.
type routedStub struct {
	bodies map[string]string

	mu   sync.Mutex
	hits map[string]int
}

func (r *routedStub) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	if r.hits == nil {
		r.hits = map[string]int{}
	}
	r.hits[req.URL.Host]++
	body := r.bodies[req.URL.Host]
	r.mu.Unlock()

	if body == "" {
		body = `{"code":200,"result":{"songs":[]}}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (r *routedStub) asked(host string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hits[host]
}

func routedSearchClient(t *testing.T, stub *routedStub) *Client {
	t.Helper()
	c := NewClient(t.TempDir())
	c.HTTP = &http.Client{Transport: stub}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	c.SearchEndpoint = "http://web.test/api/search/get/web"
	c.SearchFallbackEndpoint = "http://older.test/api/search/get"
	return c
}

// TestSearchFallsBackWhenTheWebEndpointSendsTheEncryptedForm is the case a
// proxied connection hits: the web search endpoint answers
// {"result":"<hex>","abroad":true} instead of a song list, which the program
// cannot decode. The older endpoint answers plainly for the same keyword, so the
// search still succeeds rather than being reported as unavailable.
func TestSearchFallsBackWhenTheWebEndpointSendsTheEncryptedForm(t *testing.T) {
	stub := &routedStub{bodies: map[string]string{
		"web.test":   `{"result":"0af3c1d2e5f60718","abroad":true,"code":200}`,
		"older.test": searchBody,
	}}
	c := routedSearchClient(t, stub)

	cands, err := c.Search(context.Background(), "ひめごと", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d candidates, want the two with an id", len(cands))
	}
	if cands[0].MusicID != 2008993850 {
		t.Errorf("first candidate = %d, want the older endpoint's list", cands[0].MusicID)
	}
	if got := stub.asked("web.test"); got != 1 {
		t.Errorf("web endpoint asked %d times, want 1", got)
	}
	if got := stub.asked("older.test"); got != 1 {
		t.Errorf("fallback endpoint asked %d times, want 1", got)
	}
}

// TestSearchDoesNotFallBackOnARefusal pins the other half: a rate limit is a
// decision about this client, and asking a different path on the same server
// would only spend another request into it.
func TestSearchDoesNotFallBackOnARefusal(t *testing.T) {
	stub := &routedStub{bodies: map[string]string{
		"web.test":   `{"code":405,"msg":"操作频繁，请稍候再试"}`,
		"older.test": searchBody,
	}}
	c := routedSearchClient(t, stub)

	if _, err := c.Search(context.Background(), "ひめごと", 10); !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("err = %v, want ErrSearchUnavailable", err)
	}
	if got := stub.asked("older.test"); got != 0 {
		t.Errorf("fallback endpoint asked %d times, want the refusal to stop it", got)
	}
}

// TestSearchPoolKeepsLookingWhenNothingSharesATitle is the measured failure this
// was changed for: the endpoint matches a long title loosely and answers with a
// page of unrelated tracks, so "a result came back" is not "the song was found".
// The pool now keeps trying the remaining forms until one shares a title — and
// an ordinary song still stops after the first.
func TestSearchPoolKeepsLookingWhenNothingSharesATitle(t *testing.T) {
	const long = "The Four Seasons, Violin Concerto in E Major, Op. 8 No. 1, RV 269 SpringII. Largo e pianissimo sempre"
	const unrelated = `{"code":200,"result":{"songs":[
	 {"id":90,"name":"Something Else Entirely","artists":[{"name":"Anne-Sophie Mutter"}],"duration":900000}]}}`
	const movement = `{"code":200,"result":{"songs":[
	 {"id":2123731,"name":"The Four Seasons, Violin Concerto in E Major, Op. 8 No. 1, RV 269 \"Spring\":II. Largo e pianissimo sempre",
	  "artists":[{"name":"Anne-Sophie Mutter"},{"name":"Herbert von Karajan"}],"duration":185946}]}}`
	stub := &poolStub{replies: map[string]string{
		"Anne-Sophie Mutter " + long: unrelated,
		long:                         unrelated,
		"Anne-Sophie Mutter Largo e pianissimo sempre": movement,
	}}
	c := poolClient(t, stub)

	cands, err := SearchPool(context.Background(), c, Query{
		Artists: []string{"Anne-Sophie Mutter", "Herbert von Karajan"},
		Title:   long,
	})
	if err != nil {
		t.Fatalf("SearchPool: %v", err)
	}
	found := false
	for _, cand := range cands {
		if cand.MusicID == 2123731 {
			found = true
		}
	}
	if !found {
		t.Fatalf("candidates = %+v, want the movement the tail form found", cands)
	}
	if got := stub.queries(); len(got) != 3 || got[2] != "Anne-Sophie Mutter Largo e pianissimo sempre" {
		t.Errorf("asked %q, want the two long forms and then the movement name", got)
	}
}

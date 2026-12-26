package lyric

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The album detail call exists in two spellings on the same site, and this
// program asks the newer one first.
//
// Measured on this device: /api/v1/album/<id> answers the whole album — the
// release year, the label, the edition, and every track's number and disc — and
// it kept answering at a moment when the older /api/album/<id> was refusing with
// "绑定手机后，可进行下一步操作哦~" (code -462, a verification wall). The older
// form is still the fallback, and the other way round it is the newer one that
// can be the one refused: two paths are what turns "the album page is walled
// today" into "no album data, carry on" instead of a hard stop.
const (
	defaultAlbumEndpoint         = "https://music.163.com/api/v1/album"
	defaultAlbumFallbackEndpoint = "https://music.163.com/api/album"
)

// AlbumEndpoint and AlbumFallbackEndpoint are the two album calls, addressable
// so a test can point them at a local server.
var (
	AlbumEndpoint         = defaultAlbumEndpoint
	AlbumFallbackEndpoint = defaultAlbumFallbackEndpoint
)

// minReleaseYear and maxTrackNumber are the sanity bounds every value taken
// from the album call has to pass before it may reach a tag. The catalogue is a
// user-generated database: it holds dates from mis-scanned records and track
// numbers in the thousands, and a writer that trusted them would put nonsense on
// a file.
const (
	minReleaseYear = 1900
	maxTrackNumber = 999
)

// AlbumTrack is where one song sits on an album. Both numbers are zero when the
// catalogue did not report a plausible one, which is the same "unknown" the tag
// writers already understand. Title is the catalogue's spelling of the song;
// it lets a caller recognise the same recording on a duplicate album entry
// whose track list uses another song id.
type AlbumTrack struct {
	No    int
	Disc  int
	Title string
	// Artists and ArtistIDs are the track's own performers (album.songs[].ar),
	// parallel lists in catalogue order. They are what the optional "align the
	// track identity too" merge rewrite uses; the release-level credit stays
	// in Album.Artists.
	Artists   []string
	ArtistIDs []int64
}

// Album is one album's catalogue entry.
type Album struct {
	ID   int64
	Name string
	// Artists is the credit the catalogue puts on the release itself — the
	// names on the album's cover, not the performers listed on each track.
	// They are read from album.artists (falling back to the single album.artist)
	// and are what ALBUMARTIST / TPE2 must say: players group an album by it,
	// and a track's own ARTIST list differs from track to track on soundtracks
	// and collections. Without this one album shows up as several cards.
	Artists []string
	// Year is the release year taken from the catalogue's publish time, or 0
	// when that time is absent or names no plausible year.
	Year int
	// Label is the record company (album.company), which is what the tag's
	// label field means; a distributor is a different thing.
	Label string
	// SubType is the edition — 录音室版 for a studio album, 现场版 for a live
	// one — which tells two albums of the same title apart.
	SubType string
	// Tracks maps a song id to its position on the album. The album call
	// answers for every track at once, so one request covers a whole folder.
	Tracks map[int64]AlbumTrack
}

// ArtistText renders the album-level credit as the single string the tag's
// album-artist field holds, in the catalogue's own order.
func (a *Album) ArtistText() string {
	if a == nil {
		return ""
	}
	return strings.Join(a.Artists, ", ")
}

// releaseYear turns a catalogue publish time into a release year, or 0.
//
// publishTime is milliseconds since the epoch and is not trustworthy: measured
// on this device, a 1965 release came back as a negative number (correctly so)
// and another album claimed a date in the far future. A year no release could
// plausibly have is "unknown" rather than something to write onto a file.
func releaseYear(publishTimeMS int64) int {
	if publishTimeMS == 0 {
		return 0
	}
	year := time.UnixMilli(publishTimeMS).UTC().Year()
	if year < minReleaseYear || year > time.Now().Year()+1 {
		return 0
	}
	return year
}

// trackNumber keeps only a number a track or disc can actually have.
func trackNumber(n int) int {
	if n < 1 || n > maxTrackNumber {
		return 0
	}
	return n
}

// albumSong is one entry of a track list; only the position is read, because
// the song's own metadata belongs to the lyric catalogue.
//
// The two endpoint spellings disagree about the disc: the older one sends it as
// a number in "disc", the newer one as a zero-padded string in "cd" ("01"). Both
// are read, and the numeric field wins when it is there.
type albumSong struct {
	ID      int64         `json:"id"`
	No      int           `json:"no"`
	Disc    int           `json:"disc"`
	CD      string        `json:"cd"`
	Name    string        `json:"name"`
	Artists []albumArtist `json:"ar"`
}

// disc is the disc number this entry states, in whichever spelling it used.
func (s albumSong) disc() int {
	if n := trackNumber(s.Disc); n != 0 {
		return n
	}
	n, err := strconv.Atoi(strings.TrimSpace(s.CD))
	if err != nil {
		return 0
	}
	return trackNumber(n)
}

// albumInfo is the album object itself. Both spellings send the same fields
// under the same names, which is why one struct reads either answer.
type albumInfo struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	Company     string      `json:"company"`
	PublishTime int64       `json:"publishTime"`
	SubType     string      `json:"subType"`
	Songs       []albumSong `json:"songs"`
	// Artists is the release-level credit (an array on both endpoint
	// spellings); Artist is the single-artist summary some answers carry
	// instead. Both are read, the array first.
	Artists []albumArtist `json:"artists"`
	Artist  *albumArtist  `json:"artist"`
}

// albumArtist is one artist object, in as much of it as an album-level credit
// needs: the name.
type albumArtist struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// albumArtistNames reads the release-level artist names in the order the
// catalogue gives them, skipping empty entries and exact repeats. The array is
// authoritative; the single summary object is the fallback for answers that
// carry no array at all.
func albumArtistNames(info *albumInfo) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, a := range info.Artists {
		add(a.Name)
	}
	if len(out) == 0 && info.Artist != nil {
		add(info.Artist.Name)
	}
	return out
}

// albumResponse is the album call's wire shape. The album is a pointer because
// an id the catalogue has no entry for is answered with code 200 and no album
// object at all; that is an answer, not a failure. ResourceState is the newer
// spelling's flag for the same thing.
type albumResponse struct {
	Code          int        `json:"code"`
	ResourceState *bool      `json:"resourceState"`
	Album         *albumInfo `json:"album"`
	// Songs is the track list in the form that was measured, beside the album
	// object rather than inside it. Some answers put it inside; both are read.
	Songs []albumSong `json:"songs"`
}

// albumCache is the per-client album store. It has a mutex of its own because
// the client's lock is the pacing one: pace() takes it before every request, so
// a lookup that held it across the request would deadlock against its own
// pace() call. The request itself runs outside both locks.
//
// A stored nil value is the catalogue's "no usable entry for this id", which is
// cached as an answer; errors never are.
type albumCache struct {
	mu      sync.Mutex
	entries map[int64]*Album
}

// Album fetches one album's catalogue entry.
//
// The answer is cached in memory for the client's life: a batch walks many
// files of one album, and the release year, label and edition are properties of
// the album rather than of a file, so the second file must not cost a second
// request.
//
// A nil Album with a nil error means the catalogue answered but holds no usable
// entry for that id — a deleted album, say. That is cached too, so a bad id
// costs one request per process rather than one per file. A transport or
// protocol failure is returned as an error and is not cached: a failure is not
// an answer, and no field filled from this call is worth failing a file over, so
// callers are expected to carry on without it.
func (c *Client) Album(ctx context.Context, albumID int64) (*Album, error) {
	if albumID <= 0 {
		return nil, nil
	}
	if a, ok := c.cachedAlbum(albumID); ok {
		return a, nil
	}
	a, err := c.fetchAlbum(ctx, albumID)
	if err != nil {
		return nil, err
	}
	c.saveAlbum(albumID, a)
	return a, nil
}

// fetchAlbum asks the catalogue once, trying the newer spelling first and the
// older one when that one refuses.
//
// There is no retry of a transport failure, unlike the lyric call. The fields
// this fills are optional, a whole batch may look up a folder's worth of albums,
// and repeating a transport failure would multiply the request count for data
// the file can do without; the next run, with the album still uncached, is the
// retry.
func (c *Client) fetchAlbum(ctx context.Context, albumID int64) (*Album, error) {
	endpoints := []string{AlbumEndpoint, AlbumFallbackEndpoint}
	var firstErr error
	for _, endpoint := range endpoints {
		if strings.TrimSpace(endpoint) == "" {
			continue
		}
		a, err := c.albumFrom(ctx, endpoint, albumID)
		if err == nil {
			return a, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("no album endpoint configured")
	}
	return nil, firstErr
}

// albumFrom asks one endpoint. A refusal — a verification wall, an error code,
// a shape this program cannot read — is an error, which is what sends the caller
// to the other spelling.
func (c *Client) albumFrom(ctx context.Context, endpoint string, albumID int64) (*Album, error) {
	if err := c.pace(ctx, 0); err != nil {
		return nil, err
	}

	// The id is a path segment: measured on this device, /api/album?id=<id>
	// answers "接口未找到" while /api/album/<id> answers the album.
	u := strings.TrimRight(endpoint, "/") + "/" + strconv.FormatInt(albumID, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Referer", "https://music.163.com/")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if v := c.loginCookie(); v != "" {
		req.Header.Set("Cookie", v)
	}

	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("lyric: album %d: %w", albumID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("lyric: album %d: http %d", albumID, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("lyric: album %d: %w", albumID, err)
	}

	var r albumResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("lyric: album %d: decode response: %w", albumID, err)
	}
	if r.Code != 200 {
		return nil, fmt.Errorf("lyric: album %d: api code %d", albumID, r.Code)
	}
	// A null or empty album object is the endpoint saying it has no entry for
	// this id. Checking the id as well keeps a truncated answer from becoming
	// an album with an empty name and no year.
	if r.Album == nil || r.Album.ID == 0 {
		return nil, nil
	}

	info := r.Album
	out := &Album{
		ID:      info.ID,
		Name:    strings.TrimSpace(info.Name),
		Artists: albumArtistNames(info),
		Year:    releaseYear(info.PublishTime),
		Label:   strings.TrimSpace(info.Company),
		SubType: strings.TrimSpace(info.SubType),
		Tracks:  make(map[int64]AlbumTrack, len(r.Songs)),
	}
	songs := r.Songs
	if len(songs) == 0 {
		// The track list is not always beside the album object; when the
		// top-level one is absent the album's own list is the same data.
		songs = info.Songs
	}
	for _, s := range songs {
		if s.ID <= 0 {
			continue
		}
		tr := AlbumTrack{No: trackNumber(s.No), Disc: s.disc(), Title: strings.TrimSpace(s.Name)}
		for _, ar := range s.Artists {
			name := strings.TrimSpace(ar.Name)
			if name == "" {
				continue
			}
			tr.Artists = append(tr.Artists, name)
			tr.ArtistIDs = append(tr.ArtistIDs, ar.ID)
		}
		out.Tracks[s.ID] = tr
	}
	return out, nil
}

func (c *Client) cachedAlbum(albumID int64) (*Album, bool) {
	c.albums.mu.Lock()
	defer c.albums.mu.Unlock()
	a, ok := c.albums.entries[albumID]
	return a, ok
}

func (c *Client) saveAlbum(albumID int64, a *Album) {
	c.albums.mu.Lock()
	defer c.albums.mu.Unlock()
	if c.albums.entries == nil {
		c.albums.entries = make(map[int64]*Album)
	}
	c.albums.entries[albumID] = a
}

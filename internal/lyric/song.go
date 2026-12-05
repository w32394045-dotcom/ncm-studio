package lyric

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// SongDetailEndpoint is the per-song call, which answers the release a track
// sits on even when the file does not carry its album id.
//
// It exists because of the library this program was built for: every file had a
// song id, and none of them had an album id — the id was never written before
// this version — so "look the album up by the album id in the file" would have
// found nothing to look up for every single file. One song call turns the id the
// file does have into the release id, the release date, the label and the
// track's position, and the album id it returns is written into the file, so the
// next pass can use the cheaper album call instead.
//
// It is a different API from the album one, which is why it is addressable
// separately: either can start refusing while the other keeps serving.
const defaultSongDetailEndpoint = "https://music.163.com/api/song/detail"

// SongDetailEndpoint is the per-song call; see defaultSongDetailEndpoint.
var SongDetailEndpoint = defaultSongDetailEndpoint

// Song is what one song call says about the release a track was taken from.
type Song struct {
	MusicID int64
	// AlbumID is the release the catalogue places this recording on. It is
	// what the album call needs, and what is written into the file as
	// NETEASE_ALBUM_ID so the next pass can skip this call.
	AlbumID int64
	// AlbumName is that release's name. It is here for the same reason AlbumID
	// is: a file that carries a song id and no album can be given the release
	// straight from this answer, without spending a name search to be told the
	// album the id already names.
	AlbumName string
	Year      int
	Track     int
	Disc      int
	Label     string
}

// flexInt reads a number that the catalogue sometimes sends as a JSON number
// and sometimes as a string ("disc": "1"). Getting that wrong reads a disc
// number as missing, which is exactly the field this call exists to find.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexInt(n)
	return nil
}

// songDetailResponse is the wire shape of one song call. Songs is a list because
// the endpoint takes a list of ids; this program asks about one at a time, which
// keeps the answer small and the code straightforward.
type songDetailResponse struct {
	Code  int `json:"code"`
	Songs []struct {
		ID    int64   `json:"id"`
		No    flexInt `json:"no"`
		Disc  flexInt `json:"disc"`
		Album struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Company     string `json:"company"`
			PublishTime int64  `json:"publishTime"`
			SubType     string `json:"subType"`
		} `json:"album"`
	} `json:"songs"`
}

// songCache is the per-client song store, with its own mutex for the same reason
// albumCache has one: the client's lock is the pacing lock.
type songCache struct {
	mu      sync.Mutex
	entries map[int64]*Song
}

// Song fetches one track's release information.
//
// A nil Song with a nil error means the catalogue answered but named no release
// for that id; that is cached as an answer. A refusal or transport failure is
// returned as an error and not cached — a failure is not an answer, and nothing
// filled from here is worth failing a file over.
func (c *Client) Song(ctx context.Context, musicID int64) (*Song, error) {
	if musicID <= 0 {
		return nil, nil
	}
	if s, ok := c.cachedSong(musicID); ok {
		return s, nil
	}
	s, err := c.fetchSong(ctx, musicID)
	if err != nil {
		return nil, err
	}
	c.saveSong(musicID, s)
	return s, nil
}

func (c *Client) fetchSong(ctx context.Context, musicID int64) (*Song, error) {
	if err := c.pace(ctx, 0); err != nil {
		return nil, err
	}

	endpoint := SongDetailEndpoint
	if strings.TrimSpace(endpoint) == "" {
		endpoint = defaultSongDetailEndpoint
	}
	q := url.Values{}
	q.Set("ids", "["+strconv.FormatInt(musicID, 10)+"]")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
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
		return nil, fmt.Errorf("lyric: song %d: %w", musicID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("lyric: song %d: http %d", musicID, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("lyric: song %d: %w", musicID, err)
	}

	var r songDetailResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("lyric: song %d: decode response: %w", musicID, err)
	}
	if r.Code != 200 {
		return nil, fmt.Errorf("lyric: song %d: api code %d", musicID, r.Code)
	}
	if len(r.Songs) == 0 {
		return nil, nil
	}

	s := r.Songs[0]
	out := &Song{
		MusicID:   musicID,
		AlbumID:   s.Album.ID,
		AlbumName: strings.TrimSpace(s.Album.Name),
		Year:      releaseYear(s.Album.PublishTime),
		Track:     trackNumber(int(s.No)),
		Disc:      trackNumber(int(s.Disc)),
		Label:     strings.TrimSpace(s.Album.Company),
	}
	return out, nil
}

func (c *Client) cachedSong(musicID int64) (*Song, bool) {
	c.songs.mu.Lock()
	defer c.songs.mu.Unlock()
	s, ok := c.songs.entries[musicID]
	return s, ok
}

func (c *Client) saveSong(musicID int64, s *Song) {
	c.songs.mu.Lock()
	defer c.songs.mu.Unlock()
	if c.songs.entries == nil {
		c.songs.entries = make(map[int64]*Song)
	}
	c.songs.entries[musicID] = s
}

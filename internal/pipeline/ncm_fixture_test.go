package pipeline

// This file builds .ncm containers for the tests in this package.
//
// The program only ever reads a container — nothing in it writes one — so the
// small amount of format knowledge needed to produce a sample lives here rather
// than behind an exported constructor that production code would have to carry
// and keep correct. The fixture is not a stub the reader is mocked through: it
// is a real container, decrypted by the real ncm.Open, which is the only way a
// test can prove what ends up in the output file.

import (
	"bytes"
	"crypto/aes"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ncm-studio/internal/lyric"
	"ncm-studio/internal/ncm"
	"ncm-studio/internal/tag"
)

// The format's hard-coded keys. They are constants of every NCM decoder rather
// than secrets, and the fixture has to use the same ones to be readable.
const (
	fixtureCoreKey  = "hzHRAmso5kInbaxW"
	fixtureMetaKey  = "#14ljk_!\\]&0U<'("
	fixtureAudioKey = "fixture-rc4-key!"
)

// writeNCM writes one container around a decrypted audio payload.
//
// metaJSON empty writes a zero-length metadata section, which is the shape of
// the files this fix is about: ncm.Open then reports Meta == nil, exactly as it
// does for a container whose metadata will not decrypt.
func writeNCM(t *testing.T, dir, name string, cover, audio []byte, metaJSON string) string {
	t.Helper()

	var buf bytes.Buffer
	buf.WriteString(ncm.Magic)
	buf.Write([]byte{0, 0}) // two bytes the client never populates

	keyPlain := []byte("neteasecloudmusic" + fixtureAudioKey)
	writeSection(&buf, xorBytes(encryptECB([]byte(fixtureCoreKey), keyPlain), 0x64))
	writeSection(&buf, metaSection(metaJSON))
	buf.Write(make([]byte, 9)) // CRC32 plus the five bytes before the cover
	writeSection(&buf, cover)
	buf.Write(xorAudio(audio, []byte(fixtureAudioKey)))

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// metaSection encrypts the metadata JSON the way the client stores it: XORed,
// prefixed, base64 encoded and AES-ECB encrypted. An empty string means no
// section at all, which the reader treats as "this file says nothing".
func metaSection(metaJSON string) []byte {
	if metaJSON == "" {
		return nil
	}
	plain := append([]byte("music:"), metaJSON...)
	encoded := base64.StdEncoding.EncodeToString(encryptECB([]byte(fixtureMetaKey), plain))
	return xorBytes([]byte("163 key(Don't modify):"+encoded), 0x63)
}

// encryptECB encrypts one AES-128-ECB block chain with PKCS#7 padding, which is
// the direction the format uses for its two blobs.
func encryptECB(key, plain []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic("ncm fixture: " + err.Error())
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)

	out := make([]byte, len(padded))
	for i := 0; i < len(padded); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], padded[i:i+aes.BlockSize])
	}
	return out
}

// xorAudio encrypts the audio payload with the format's weakened RC4.
func xorAudio(audio, key []byte) []byte {
	ks := keystream(key)
	out := make([]byte, len(audio))
	for i := range audio {
		out[i] = audio[i] ^ ks[i&0xFF]
	}
	return out
}

// keystream precomputes the 256-byte cycle the format XORs the audio with. Its
// PRGA derives j from the position instead of carrying it, which is what makes
// the cycle fixed and the format fast.
func keystream(key []byte) [256]byte {
	var s [256]byte
	for i := range s {
		s[i] = byte(i)
	}
	var j byte
	for i := range s {
		j += s[i] + key[i%len(key)]
		s[i], s[j] = s[j], s[i]
	}

	var ks [256]byte
	for off := range ks {
		i := (off + 1) & 0xFF
		a := s[i]
		b := s[(int(a)+i)&0xFF]
		ks[off] = s[(int(a)+int(b))&0xFF]
	}
	return ks
}

func xorBytes(b []byte, key byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		out[i] = c ^ key
	}
	return out
}

func writeSection(buf *bytes.Buffer, data []byte) {
	var n [4]byte
	binary.LittleEndian.PutUint32(n[:], uint32(len(data)))
	buf.Write(n[:])
	buf.Write(data)
}

// flacPayload is a decrypted stream shaped like the ones that lose their tags:
// a STREAMINFO block, then a VORBIS_COMMENT block carrying no fields at all,
// then the audio frames. The empty comment is what a container with no metadata
// produces, so the fixture reproduces the symptom rather than approximating it.
func flacPayload() []byte {
	si := make([]byte, 34)
	const rate, samples = 44100, uint64(9448557) // 214.253 s, the length the fake catalogue reports
	si[10] = byte(rate >> 12)
	si[11] = byte(rate >> 4 & 0xFF)
	si[12] = byte(rate&0x0F) << 4
	si[13] = 15<<4 | byte(samples>>32&0x0F)
	si[14] = byte(samples >> 24 & 0xFF)
	si[15] = byte(samples >> 16 & 0xFF)
	si[16] = byte(samples >> 8 & 0xFF)
	si[17] = byte(samples & 0xFF)
	streamInfo := append([]byte{0, 0, 0, 34}, si...)

	prefix := tag.BuildFLACMetadata(&tag.FLACSource{StreamInfo: streamInfo}, &tag.Tags{})
	frames := make([]byte, 8192)
	for i := range frames {
		frames[i] = byte(i)
	}
	return append(prefix, frames...)
}

// coverArt is a JPEG signature followed by bytes that are not a real image: the
// container only sniffs the signature, and the tag writer copies the payload
// through, so the test needs a cover that is present and identifiable, not one
// a viewer could open.
func coverArt() []byte {
	b := make([]byte, 4096)
	copy(b, []byte{0xFF, 0xD8, 0xFF, 0xE0})
	for i := 4; i < len(b); i++ {
		b[i] = byte(i * 7)
	}
	return b
}

// catalogue stands in for the three NetEase endpoints and records which were
// asked, because several tests assert that a search or an album lookup was *not*
// made.
type catalogue struct {
	search string
	lyric  string
	album  string
	// song is the per-song answer, which is what a container without an album
	// id falls back to; see lyric.(*Client).Song.
	song string
	// albumStatus fails only the album call, so a test can prove a conversion
	// survives a release detail the catalogue will not serve.
	albumStatus int

	mu       sync.Mutex
	searched []string
	fetched  []string
	albums   []string
	songs    []string
}

func (c *catalogue) RoundTrip(req *http.Request) (*http.Response, error) {
	body := ""
	status := http.StatusOK
	c.mu.Lock()
	switch {
	case strings.Contains(req.URL.Path, "songdetail"):
		c.songs = append(c.songs, req.URL.Query().Get("ids"))
		body = c.song
	case strings.Contains(req.URL.Path, "album"):
		c.albums = append(c.albums, pathBase(req.URL.Path))
		body = c.album
		if c.albumStatus != 0 {
			status = c.albumStatus
		}
	case strings.Contains(req.URL.Path, "search"):
		c.searched = append(c.searched, req.URL.Query().Get("s"))
		body = c.search
	case strings.Contains(req.URL.Path, "lyric"):
		c.fetched = append(c.fetched, req.URL.Query().Get("id"))
		body = c.lyric
	}
	c.mu.Unlock()

	if body == "" {
		body = "{}"
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (c *catalogue) searches() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.searched...)
}

func (c *catalogue) fetches() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.fetched...)
}

func (c *catalogue) albumFetches() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.albums...)
}

// songFetches is what the per-song fallback was asked, because the point of that
// fallback is that it is asked once and then never again.
func (c *catalogue) songFetches() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.songs...)
}

// fakeLyricClient is a lyric client wired to a catalogue with the pacing off, so
// a test pays only for the calls it is actually about.
func fakeLyricClient(t *testing.T, cat *catalogue) *lyric.Client {
	t.Helper()
	// The album endpoint is addressed separately from the lyric and search ones,
	// so the fake has to be pointed at as well. The variable is process-wide, so
	// it is restored when the test ends and the next client starts clean.
	oldAlbumEndpoint := lyric.AlbumEndpoint
	lyric.AlbumEndpoint = "http://album.test/api/album"
	t.Cleanup(func() { lyric.AlbumEndpoint = oldAlbumEndpoint })
	// The second spelling is disabled rather than pointed at the fake: a test
	// must never reach the real API through the fallback, and a failure here is
	// about one endpoint's answer. The fallback itself is covered in the lyric
	// package's own tests.
	oldAlbumFallback := lyric.AlbumFallbackEndpoint
	lyric.AlbumFallbackEndpoint = ""
	t.Cleanup(func() { lyric.AlbumFallbackEndpoint = oldAlbumFallback })
	// The per-song call is a third address of its own: a container without an
	// album id is answered through it, and a test must never reach the real API.
	oldSongDetail := lyric.SongDetailEndpoint
	lyric.SongDetailEndpoint = "http://songdetail.test/api/songdetail"
	t.Cleanup(func() { lyric.SongDetailEndpoint = oldSongDetail })

	c := lyric.NewClient(t.TempDir())
	c.Endpoint = "http://lyric.test/api/song/lyric"
	c.SearchEndpoint = "http://search.test/api/search/get/web"
	c.HTTP = &http.Client{Transport: cat}
	c.MinInterval = 0
	c.SearchMinInterval = 0
	return c
}

// pathBase is the last segment of a URL path. The album call puts the id there
// rather than in a query, so that is what a fake catalogue has to read back.
func pathBase(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

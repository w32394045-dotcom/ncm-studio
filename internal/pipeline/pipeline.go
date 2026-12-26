// Package pipeline turns an .ncm file into a tagged, playable audio file.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ncm-studio/internal/lyric"
	"ncm-studio/internal/ncm"
	"ncm-studio/internal/tag"
)

// LyricsMode controls what happens to fetched lyrics.
type LyricsMode int

const (
	// LyricsOff skips lyrics entirely.
	LyricsOff LyricsMode = iota
	// LyricsEmbed writes lyrics into the audio file's own tags.
	LyricsEmbed
	// LyricsEmbedAndFile also drops a matching .lrc next to the audio, which
	// is the form most mobile players look for first.
	LyricsEmbedAndFile
	// LyricsFileOnly writes the .lrc and leaves the audio file untouched. The
	// lyrics still have to be fetched; only the expensive half of the work —
	// rewriting a file that can be a hundred megabytes — is skipped.
	LyricsFileOnly
)

// The three questions are separate because the mode answers them
// independently: fetching is needed by every mode but Off, writing the sidecar
// by the two that mention a file, and rewriting the audio by the two that
// mention embedding.
func (m LyricsMode) WantsLyrics() bool { return m != LyricsOff }
func (m LyricsMode) WantsEmbed() bool  { return m == LyricsEmbed || m == LyricsEmbedAndFile }
func (m LyricsMode) WantsFile() bool   { return m == LyricsEmbedAndFile || m == LyricsFileOnly }

// ExistingMode is what a conversion does when the file it would write is
// already in the output folder.
//
// The decision is about the destination, not about a record: the record can name
// a path on a drive that is gone, or in a folder the user has since changed,
// while the folder this run writes into is always the truth about what is
// already here. See Process.
type ExistingMode int

const (
	// ExistingSkip leaves a file that is already there alone.
	ExistingSkip ExistingMode = iota
	// ExistingOverwrite replaces it.
	ExistingOverwrite
	// ExistingKeep writes beside it as "name (1)", "name (2)" and so on.
	ExistingKeep
)

// Options configures a single conversion.
type Options struct {
	OutputDir string
	Lyrics    LyricsMode
	// Client fetches lyrics. When nil, lyrics are skipped regardless of mode.
	Client *lyric.Client
	// Existing is what to do when the output file is already there.
	Existing ExistingMode
}

// Progress reports how far a conversion has got.
type Progress struct {
	Stage string // "decrypt", "lyrics", "tag", "done"
	Done  int64
	Total int64
}

// Result describes a completed conversion.
type Result struct {
	OutputPath string
	LRCPath    string
	Format     string
	Bytes      int64
	Meta       *ncm.Meta
	Lyrics     *lyric.Lyrics

	// MusicID is the NetEase song id the lyrics were fetched with. It is not
	// always the container's own: a file whose metadata block is empty has no
	// id, and a match settled by a name search is the id that gets recorded and
	// written into the file. Zero means no song was identified.
	MusicID int64
	// LyricsNone is true when the catalogue answered that this track has no
	// lyrics at all (an instrumental, an uncollected track, a pure-music
	// placeholder). It is an answer, not a failure: the audio, tags and id are
	// all complete, and the file may be remembered as "no lyrics".
	LyricsNone bool
	// LyricsFailed is true when the lyric lookup itself failed — a transport
	// error, an HTTP refusal, a rate limit or an unreadable response. Unlike
	// LyricsNone this is something a later retry may fix.
	LyricsFailed bool
	// DisplayName is the track's name for the record and the info page: the
	// container's own metadata when it has any, otherwise what the source file
	// name says. The raw file name is the last resort, and is only used when
	// even that says nothing.
	DisplayName string

	// Warnings collects non-fatal problems: a track that decrypted fine but
	// whose lyrics could not be fetched, say.
	Warnings []string

	// Cached says nothing was written: the file this run would have produced is
	// already in the output folder and the mode said to leave it alone.
	Cached bool

	// SearchLimited says the catalogue refused to search for this file because it
	// had been asked too often. The conversion succeeded; only the identity and
	// the lyrics are missing, and they are worth another try once the cooldown
	// lifts — see the conversion page's retry.
	SearchLimited bool
}

// Process decrypts one .ncm file into opts.OutputDir.
func Process(ctx context.Context, srcPath string, opts Options, report func(Progress)) (*Result, error) {
	if opts.OutputDir == "" {
		return nil, errors.New("no output directory configured")
	}
	c, err := ncm.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer c.Close()

	res := &Result{Meta: c.Meta}
	// The name the file was saved under is the only thing a container with an
	// empty metadata block still says about itself, so it is parsed once and
	// used both as a tag fallback and as the search query below.
	pkg := lyric.ParseName(filepath.Base(srcPath))
	res.DisplayName = displayName(c.Meta, pkg, srcPath)

	head, err := c.Head(headWindowFor(c))
	if err != nil {
		return nil, fmt.Errorf("read audio header: %w", err)
	}
	res.Format = ncm.DetectFormat(head)
	if res.Format == ncm.FormatUnknown {
		return nil, fmt.Errorf("unrecognised audio payload (% x)", head[:min(16, len(head))])
	}

	// What this run would write is known before anything else happens, so the
	// "already there?" question is answered before a lyric is fetched. It is
	// answered from the output folder, never from a record: a record describes a
	// path, and paths move, drives are unplugged and output folders change.
	outPath, exists, err := resolveOutput(c, srcPath, res.Format, opts)
	if err != nil {
		return nil, err
	}
	res.OutputPath = outPath
	if exists && opts.Existing == ExistingSkip {
		res.Cached = true
		return res, nil
	}

	// Lyrics are fetched before anything is written, so a slow or failing
	// request cannot leave a half-written file behind.
	tags := buildTags(c, pkg)
	musicID := tags.MusicID
	// releaseAmbiguous says the recording was agreed on but not the album: the
	// same performance is on several releases and the container named none. The
	// id and the lyrics are still worth writing; the release is not a guess this
	// program makes. See the fillReleaseTags call below.
	releaseAmbiguous := false
	if opts.Lyrics.WantsLyrics() && opts.Client != nil {
		notify(report, Progress{Stage: "lyrics"})
		if musicID == 0 {
			// Without an id there is nothing to fetch, and that is the state a
			// container with an empty metadata block leaves every file in. The
			// song is found by searching for its name instead, using the same
			// matcher the backfill trusts; only a match it is sure of is used,
			// because a guessed id would write the wrong artist and the wrong
			// lyrics into a file whose owner cannot see that they are wrong.
			id, warnings, limited, ambiguous := searchAndFill(ctx, opts.Client, tags, pkg, c, srcPath)
			if limited {
				res.SearchLimited = true
			}
			releaseAmbiguous = ambiguous
			musicID = id
			res.Warnings = append(res.Warnings, warnings...)
		}
		if musicID > 0 {
			lyr, err := opts.Client.Fetch(ctx, musicID)
			switch {
			case err == nil:
				res.Lyrics = lyr
			case errors.Is(err, lyric.ErrNotFound):
				// "No lyrics" is an answer about the track, not a failure of
				// the conversion. The caller records it as the lyric state
				// "none" and marks the file so later batches do not ask again.
				res.LyricsNone = true
			default:
				res.LyricsFailed = true
				res.Warnings = append(res.Warnings, fmt.Sprintf("lyrics: %v", err))
			}
		}
	}
	// The id that was actually used is the one worth recording, whether it came
	// from the container or from the search: the info page and the cover editor
	// look the track up by it, and "0" is what made them come up empty.
	res.MusicID = musicID
	// The tags carry lyrics only when they are meant to be embedded; the
	// sidecar-only mode fetches the same lyrics and writes them beside the file
	// instead, so leaving them on the tag struct would embed them anyway.
	if res.Lyrics != nil && opts.Lyrics.WantsEmbed() {
		tags.Lyrics = res.Lyrics.Bilingual()
		tags.LyricsOriginal = res.Lyrics.Original
		tags.LyricsTranslation = res.Lyrics.Translation
		tags.LyricsRomanization = res.Lyrics.Romanization
	}

	// The release's own description — year, track, disc and label — is fetched
	// before the write because the tag section is written in one pass. It is not
	// a lyric, so the lyric mode does not govern it: the user asked for these
	// fields as conversion output, and the only thing that can rule them out is
	// there being no client at all.
	//
	// A release the matcher could not choose between is left alone on purpose:
	// the same recording is on several albums, the container named none, and a
	// guess here is what writes an edition the user does not own. Those files
	// come back on the info page with their candidates, where the choice belongs.
	if !releaseAmbiguous {
		fillReleaseTags(ctx, opts.Client, tags)
	}

	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return nil, fmt.Errorf("create output directory: %w", err)
	}

	if err := write(ctx, c, head, res, tags, report); err != nil {
		return nil, err
	}

	// A sidecar .lrc is written last so it never exists without its audio.
	if opts.Lyrics.WantsFile() && res.Lyrics != nil && res.Lyrics.Bilingual() != "" {
		lrcPath := strings.TrimSuffix(outPath, filepath.Ext(outPath)) + ".lrc"
		body := res.Lyrics.Bilingual()
		// Players expect the original text in the sidecar and pick translations
		// from their own settings, so only the merged timeline goes here.
		if err := os.WriteFile(lrcPath, []byte(body), 0o644); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("write .lrc: %v", err))
		} else {
			res.LRCPath = lrcPath
		}
	}

	notify(report, Progress{Stage: "done"})
	return res, nil
}

// headWindow is how much decrypted audio is inspected up front. It has to be
// large enough to hold a FLAC file's whole metadata chain, covers included.
const headWindow = 1 << 20

// headWindowFor sizes the first read to fit what the file actually carries.
//
// A FLAC metadata chain is dominated by its cover, and the container header
// already said how big that cover is, so guessing a megabyte and then growing
// the window is wasted work on exactly the files that are already the slowest.
// The slack covers the fixed blocks — STREAMINFO, tags and any padding.
func headWindowFor(c *ncm.Container) int {
	if need := len(c.Cover) + 256<<10; need > headWindow {
		return need
	}
	return headWindow
}

// buildTags assembles the tags for the output file.
//
// The container's metadata is the better source when it is there, but an empty
// or undecryptable metadata block is treated by ncm.Open as no metadata at all,
// and those files are exactly the ones this exists for: their output used to
// carry nothing but the cover. The file name is the fallback for the two fields
// it can supply — a player needs a title and an artist before it will show a
// track — and the album, which no name states, is left empty.
func buildTags(c *ncm.Container, pkg lyric.Query) *tag.Tags {
	t := &tag.Tags{
		Cover:     c.Cover,
		CoverMIME: c.CoverMIME,
	}
	if c.Meta != nil {
		t.Title = c.Meta.Title()
		t.Artists = c.Meta.ArtistNames()
		t.Album = c.Meta.Album
		// The identifiers are written into the file so the track can still be
		// matched to its NetEase entry after it is renamed or moved, and so the
		// info page can say where it came from without going online.
		t.MusicID = c.Meta.MusicID
		t.AlbumID = c.Meta.AlbumID
		t.Bitrate = c.Meta.Bitrate
		ids := make([]int64, len(c.Meta.Artists))
		for i, a := range c.Meta.Artists {
			ids[i] = a.ID
		}
		t.ArtistIDs = ids
	}
	// A field the metadata did supply is never overwritten: the container is
	// the track's own statement of what it is, and the name is a convention.
	if t.Title == "" {
		t.Title = pkg.Title
	}
	if len(t.Artists) == 0 {
		t.Artists = pkg.Artists
	}
	return t
}

// displayName is the name a record keeps for the track.
//
// The container's own "Artist - Title" is preferred, then the file name parsed
// into the same shape, then the bare file name. It is deliberately not the
// search result: what the catalogue calls a track is not what the file is, and
// the name has to stay the same from one run to the next.
func displayName(meta *ncm.Meta, pkg lyric.Query, srcPath string) string {
	if name := meta.DisplayName(); name != "" {
		return name
	}
	title := strings.TrimSpace(pkg.Title)
	// The separator is the one ParseName reads back, so a record written from a
	// parsed name parses to itself on the next scan.
	artists := strings.Join(pkg.Artists, "; ")
	switch {
	case artists != "" && title != "":
		return artists + " - " + title
	case title != "":
		return title
	case artists != "":
		return artists
	}
	return strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
}

// searchAndFill finds a song id for a container that carries none, and adds
// what the match is sure about to the tags.
//
// Everything it cannot confirm is left alone and a reason is returned instead:
// the audio has already been decrypted by the time this runs, and a failed
// lookup must not fail a conversion whose file is worth having. The tags it
// does fill are only the empty ones — the same rule the file name fallback
// follows — because the container's own metadata always wins.
func searchAndFill(ctx context.Context, client *lyric.Client, tags *tag.Tags, pkg lyric.Query, c *ncm.Container, srcPath string) (int64, []string, bool, bool) {
	// The tags are the query when they say something, because they already
	// combine the metadata with the file name; the name alone is the fallback
	// for a file whose name parsed into nothing. A copy marker is dropped: it
	// names the copy on disk, not the song, and searching with it finds nothing.
	q := lyric.Query{Title: lyric.StripCopyMark(tags.Title), Artists: tags.Artists, Album: tags.Album}
	if strings.TrimSpace(q.Title) == "" {
		q = pkg
	}
	if strings.TrimSpace(q.Title) == "" {
		return 0, []string{"no song id, and nothing in the file name to search for"}, false, false
	}

	// A container without metadata has no duration either, so the length check
	// simply has no evidence to work with — which the scorer treats as neutral
	// rather than as a mismatch.
	var duration time.Duration
	if c.Meta != nil && c.Meta.DurationMS > 0 {
		duration = time.Duration(c.Meta.DurationMS) * time.Millisecond
	}

	cands, err := lyric.SearchPool(ctx, client, q)
	if err != nil {
		// A refusal is passed up as a warning like every other lookup failure,
		// and flagged so the page can retry this file once the cooldown lifts
		// rather than treating it as a file that simply has no match.
		limited := errors.Is(err, lyric.ErrSearchRateLimited)
		return 0, []string{fmt.Sprintf("no song id; looking it up by name failed: %v", err)}, limited, false
	}
	d := lyric.Decide(q, cands, duration, lyric.LooksInstrumental(filepath.Base(srcPath), tags.Title))
	if !d.Auto || !d.Found || d.Best.MusicID <= 0 {
		return 0, []string{fmt.Sprintf("no song id; looked up by name and was not sure: %s", d.Reason)}, false, false
	}

	tags.MusicID = d.Best.MusicID
	if tags.Title == "" {
		tags.Title = d.Best.Name
	}
	if len(tags.Artists) == 0 {
		tags.Artists = d.Best.Artists
	}
	if d.Tie {
		// The recording was agreed on and only the release was not: two
		// editions scored the same. The id is the recording and is worth
		// writing; the album is one of two and choosing it here is a guess the
		// user cannot see is wrong. It is left empty, and the info page offers
		// the candidates instead — see releaseAmbiguous at the call site.
		return d.Best.MusicID, []string{
			"no song id; the recording is on two releases and the album was left for you to choose on the info page",
		}, false, true
	}
	// The album id is not one of the tags this fills — it is the key the album
	// lookup below needs, and the search result is where the key is when the
	// container did not name a release. The container's own id always wins.
	if tags.AlbumID == 0 {
		tags.AlbumID = d.Best.AlbumID
	}
	if tags.Album == "" {
		tags.Album = d.Best.Album
	}
	return d.Best.MusicID, nil, false, false
}

// fillReleaseTags fills the release's own description — the year it came out,
// this track's position, the disc it is on and the label that put it out — from
// the album the track sits on.
//
// The album id is known either from the container's metadata or from the name
// search that stood in for it. A container that names neither is answered by the
// per-song call instead: it turns the track's own id into the release id, which
// is then written into the file, so the next pass can use the album call. One
// album request covers a whole folder, because the client caches the answer for
// its life and a folder is usually one album. Each value is filled only where
// the tag is still empty: the container's own metadata always wins.
//
// A lookup that fails must not fail the conversion and must not even add a
// warning. These fields are optional, the decoded audio is what the user asked
// for, and a conversion has to work with no network at all.
func fillReleaseTags(ctx context.Context, client *lyric.Client, tags *tag.Tags) {
	if client == nil {
		return
	}
	if tags.AlbumID == 0 && tags.MusicID > 0 {
		if s, err := client.Song(ctx, tags.MusicID); err == nil && s != nil {
			tags.AlbumID = s.AlbumID
			if tags.Year == 0 {
				tags.Year = s.Year
			}
			if strings.TrimSpace(tags.Label) == "" {
				tags.Label = s.Label
			}
			if tags.Track == 0 {
				tags.Track = s.Track
			}
			if tags.Disc == 0 {
				tags.Disc = s.Disc
			}
		}
	}
	if tags.AlbumID == 0 {
		return
	}
	album, err := client.Album(ctx, tags.AlbumID)
	if err != nil || album == nil {
		return
	}
	if tags.Year == 0 {
		tags.Year = album.Year
	}
	if strings.TrimSpace(tags.Label) == "" {
		tags.Label = album.Label
	}
	// ALBUMARTIST is the release's credit, not this track's. Players group an
	// album by it, so it has to be one string for every track of the release:
	// the catalogue's album.artists. The per-track artist list (which changes
	// between the soloist, the composer and the orchestra on a soundtrack) is
	// left in ARTIST, where it belongs. The writer's old fallback — the first
	// track artist — only agrees by accident and splits an album whose first
	// credited name differs from track to track.
	if strings.TrimSpace(tags.AlbumArtist) == "" && len(album.Artists) > 0 {
		tags.AlbumArtist = album.ArtistText()
	}
	// The track list answers for every song on the album at once, so the
	// position is looked up by this file's own song id. A file whose id is not
	// on the album — a compilation entry, say — keeps whatever it had.
	if t, ok := album.Tracks[tags.MusicID]; ok {
		if tags.Track == 0 {
			tags.Track = t.No
		}
		if tags.Disc == 0 {
			tags.Disc = t.Disc
		}
	}
}

// resolveOutput picks the destination file name, preferring the track's own
// metadata over the source file name, and reports whether that file is already
// there. The three ExistingModes are applied to that answer: skip reports it and
// stops, overwrite takes the name anyway, keep numbers past it.
func resolveOutput(c *ncm.Container, srcPath, format string, opts Options) (path string, exists bool, err error) {
	base := strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
	if name := ncm.SanitizeName(c.Meta.DisplayName()); name != "" {
		base = name
	}
	if base == "" {
		base = "track"
	}
	base = ncm.SanitizeName(base)

	ext := ncm.Extension(format)
	candidate := filepath.Join(opts.OutputDir, base+ext)
	_, statErr := os.Stat(candidate)
	switch {
	case statErr == nil:
		exists = true
	case os.IsNotExist(statErr):
		exists = false
	default:
		return "", false, fmt.Errorf("inspect output path: %w", statErr)
	}
	if !exists || opts.Existing != ExistingKeep {
		return candidate, exists, nil
	}

	for i := 1; ; i++ {
		candidate = filepath.Join(opts.OutputDir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate, false, nil
		} else if err != nil {
			return "", false, fmt.Errorf("inspect output path: %w", err)
		}
	}
}

// createOutput opens the staging file, replacing a leftover one.
//
// A run that was stopped mid-copy — the batch cancelled, the program closed, the
// machine off — leaves "<name>.part" behind, and on an exFAT volume that
// half-written file can come back *unreadable* rather than merely stale: every
// later attempt fails with "the file or directory is corrupted and unreadable"
// and the track can never be written again. The temp is this program's own and
// never wanted across runs, so the repair is to remove it and try once more,
// dropping a read-only attribute first if one came back with it.
func createOutput(final string) (string, *os.File, error) {
	// The usual staging name first. A leftover one is removed and retried,
	// because a half-written temp from a stopped run is never wanted.
	name := final + ".part"
	f, err := os.Create(name)
	if err == nil {
		return name, f, nil
	}
	if rmErr := os.Remove(name); rmErr != nil && !os.IsNotExist(rmErr) {
		if chmodErr := os.Chmod(name, 0o666); chmodErr == nil {
			_ = os.Remove(name)
		}
	}
	if f, err = os.Create(name); err == nil {
		return name, f, nil
	}
	// Still unopenable: the old temp is in delete-pending, or a scanner holds
	// it, and no amount of retrying frees the name. The track is still
	// decodable — it only needs somewhere else to be written. A name of its own
	// costs nothing and is renamed into place like any other temp.
	name = fmt.Sprintf("%s.%d.part", final, time.Now().UnixNano())
	f, err = os.Create(name)
	return name, f, err
}

// write streams the decrypted audio into a temporary file and renames it into
// place, so an interrupted run never leaves a partial file looking complete.
func write(ctx context.Context, c *ncm.Container, head []byte, res *Result, tags *tag.Tags, report func(Progress)) error {
	tmp, out, err := createOutput(res.OutputPath)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	defer func() {
		out.Close()
		os.Remove(tmp) // no-op once the rename has happened
	}()

	switch res.Format {
	case ncm.FormatFLAC:
		if err := writeFLAC(ctx, c, head, out, tags); err != nil {
			return err
		}
	case ncm.FormatMP3:
		if err := writeMP3(ctx, c, head, out, tags); err != nil {
			return err
		}
	default:
		// Nothing is known about how these carry tags, so the audio is copied
		// through untouched rather than risk corrupting it.
		if err := c.Rewind(); err != nil {
			return err
		}
		if tags.Lyrics != "" {
			res.Warnings = append(res.Warnings, "lyrics cannot be embedded in "+res.Format)
		}
	}

	if _, err := copyAudio(ctx, c, out, res, report); err != nil {
		return err
	}

	if err := out.Sync(); err != nil {
		return fmt.Errorf("flush output: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close output: %w", err)
	}
	if err := os.Rename(tmp, res.OutputPath); err != nil {
		return fmt.Errorf("finalise output: %w", err)
	}
	// Report the size of the file on disk, tag section included, rather than
	// just the audio bytes that were streamed.
	if fi, err := os.Stat(res.OutputPath); err == nil {
		res.Bytes = fi.Size()
	}
	return nil
}

// writeFLAC rebuilds the metadata section and leaves the container positioned
// at the first audio frame.
func writeFLAC(ctx context.Context, c *ncm.Container, head []byte, out io.Writer, tags *tag.Tags) error {
	src, more, err := tag.ParseFLACMetadata(head)
	if err != nil {
		return fmt.Errorf("parse FLAC metadata: %w", err)
	}
	// The chain runs past the window. Each retry keeps what has already been
	// read and fetches only the new part, so growing the window costs the extra
	// bytes once rather than decrypting the whole prefix again.
	for size := len(head) * 2; more && size <= 16<<20; size *= 2 {
		if err := ctx.Err(); err != nil {
			return err
		}
		head, err = c.Grow(head, size)
		if err != nil {
			return fmt.Errorf("read FLAC metadata: %w", err)
		}
		src, more, err = tag.ParseFLACMetadata(head)
		if err != nil {
			return fmt.Errorf("parse FLAC metadata: %w", err)
		}
	}
	if more {
		return errors.New("FLAC metadata chain exceeds 16 MiB")
	}

	if err := tag.WriteFLACMetadata(out, src, tags); err != nil {
		return err
	}
	// Skip the source's own metadata blocks; the frames after them follow. This
	// is a seek rather than a read: the bytes are known and unwanted, and on a
	// file with a large cover they are megabytes of needless decryption.
	if err := c.Rewind(); err != nil {
		return err
	}
	if err := c.Skip(int64(src.FrameOffset)); err != nil {
		return fmt.Errorf("skip FLAC metadata: %w", err)
	}
	return nil
}

// writeMP3 emits our tag and skips any tag the source already carried.
func writeMP3(ctx context.Context, c *ncm.Container, head []byte, out io.Writer, tags *tag.Tags) error {
	if err := tag.WriteID3v2(out, tags); err != nil {
		return err
	}
	if err := c.Rewind(); err != nil {
		return err
	}
	// The source's tag would otherwise sit behind ours as a second, stale tag.
	if n := int64(tag.ExistingID3v2Size(head)); n > 0 {
		if err := c.Skip(n); err != nil {
			return fmt.Errorf("skip source ID3 tag: %w", err)
		}
	}
	return nil
}

// copyBufferSize is the buffer used to move decrypted audio to disk.
//
// io.Copy's default is 32 KiB, which is a good size for a socket and a poor one
// here: the copy runs in user space because every byte has to be decrypted on
// the way through, and each read and write is a separate syscall — 4800 pairs
// for a 150 MB track at the default, 300 at this size. The kernel cannot
// coalesce them for us, because its own copy paths only apply to data that is
// not being transformed, so the buffer is the only lever there is.
//
// Measured on a 150 MB track, best of three, copy only: 0.47s to internal
// storage and 0.54s to /sdcard at 32 KiB, against 0.28s and 0.30s here. The
// gain is larger on slower storage than this, where the syscalls dominate.
//
// The cost is memory, and it is why the buffers are pooled: at most one per
// worker in flight, so the ceiling is this times the concurrency, and the
// default of three workers holds three quarters of a megabyte.
const copyBufferSize = 512 << 10

// copyBuffers hands out the large buffers, so concurrent workers share a small
// pool of them instead of each holding one for its lifetime.
var copyBuffers = sync.Pool{
	New: func() any {
		b := make([]byte, copyBufferSize)
		return &b
	},
}

// copyAudio streams the rest of the decrypted payload, reporting progress.
func copyAudio(ctx context.Context, c *ncm.Container, out io.Writer, res *Result, report func(Progress)) (int64, error) {
	buf := copyBuffers.Get().(*[]byte)
	defer copyBuffers.Put(buf)

	pw := &progressWriter{w: out, total: c.AudioSize, report: report}
	if _, err := io.CopyBuffer(pw, &contextReader{ctx: ctx, r: c}, *buf); err != nil {
		return pw.written, fmt.Errorf("decrypt audio: %w", err)
	}
	return pw.written, nil
}

// progressWriter counts bytes and throttles progress callbacks.
type progressWriter struct {
	w       io.Writer
	written int64
	total   int64
	report  func(Progress)
	last    time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.written += int64(n)
	if p.report != nil {
		// Throttled: a callback per 32 KiB chunk would swamp the UI for no
		// visible benefit.
		if now := time.Now(); now.Sub(p.last) >= 100*time.Millisecond {
			p.last = now
			p.report(Progress{Stage: "decrypt", Done: p.written, Total: p.total})
		}
	}
	return n, err
}

// contextReader stops a long copy promptly when the caller cancels.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func notify(report func(Progress), p Progress) {
	if report != nil {
		report(p)
	}
}

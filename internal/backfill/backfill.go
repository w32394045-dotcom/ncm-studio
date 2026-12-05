// Package backfill fetches lyrics for audio files that are already on disk.
//
// The decryptor writes lyrics as a side effect of decoding a .ncm file. This is
// the other half: files that were decoded before lyrics were fetched — by an
// older build, or by a different tool entirely — have nothing in their tags to
// say which NetEase track they are, so the track has to be found by searching
// and then confirmed.
package backfill

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ncm-studio/internal/job"
	"ncm-studio/internal/lyric"
	"ncm-studio/internal/pipeline"
	"ncm-studio/internal/store"
	"ncm-studio/internal/tag"
)

// ClientFor returns the client whose cache lives in a workspace. It is a
// function rather than a client because the workspace can be changed from the
// settings page while a batch is running, and a batch must not keep writing
// into a cache directory the user has moved away from.
type ClientFor func(workspace string) *lyric.Client

// Options wires the processor to the rest of the program.
type Options struct {
	Store   *store.Store
	Clients ClientFor
	// Searcher holds the per-song candidate pools. A nil one is created here,
	// which is what a test wants; the program passes the same one to the web
	// layer so that a manual search for a file whose song the batch already
	// resolved costs no request.
	Searcher *Searcher
	// Log receives problems worth recording but not worth failing a file over.
	// A nil Log discards them.
	Log func(format string, args ...any)
	// CreditOnly makes the processor stop at the identity: it matches a file to
	// a catalogue track and writes the parts of that identity the file is
	// missing, and never fetches lyrics. It is the "fill in the tags" page,
	// which exists for a library whose ids and albums are what is missing.
	CreditOnly bool
}

// Processor returns the job processor for a lyrics backfill batch.
func Processor(opts Options) job.Processor {
	// One pool per song, shared by every file in every batch this processor
	// runs — and with the web layer, which passes its own.
	searches := opts.Searcher
	if searches == nil {
		searches = NewSearcher()
	}

	// One search can answer a whole album. The endpoint matches album names as
	// well as song names, so a soundtrack of twenty tracks is one request
	// instead of twenty — which matters because the search endpoint refuses a
	// client after a handful of requests, and twenty tracks is more than that
	// in one window. Held for the life of the processor: the cache belongs to
	// the batch, not to a file.
	var albumMu sync.Mutex
	albums := make(map[string][]lyric.Candidate)
	albumSearch := func(ctx context.Context, client *lyric.Client, q lyric.Query) []lyric.Candidate {
		album := strings.TrimSpace(q.Album)
		if album == "" || len(q.Artists) == 0 {
			return nil
		}
		key := lyric.GroupKey(lyric.Query{Title: album, Artists: q.Artists})
		albumMu.Lock()
		cands, ok := albums[key]
		albumMu.Unlock()
		if ok {
			return cands
		}
		keyword := albumKeyword(album, q.Artists)
		list, err := client.Search(ctx, keyword, albumSearchLimit)
		if err != nil {
			return nil
		}
		albumMu.Lock()
		albums[key] = list
		albumMu.Unlock()
		return list
	}

	return func(ctx context.Context, it *job.Item, report job.Reporter) (job.Result, error) {
		cfg := opts.Store.Config()

		mode := store.LyricsMode(cfg.Lyrics)
		if it.LyricsMode != nil {
			// An out-of-range override is ignored rather than obeyed: the value
			// arrives from the web API, and a switch on it would silently mean
			// "off" for a number this build does not know.
			if m := store.LyricsMode(*it.LyricsMode); m.Valid() {
				mode = m
			}
		}
		if !opts.CreditOnly && !pipeline.LyricsMode(mode).WantsLyrics() {
			return job.Result{State: job.Skipped, Reason: "lyrics are off for this file"}, nil
		}

		client := opts.Clients(cfg.Workspace)
		if client == nil {
			return job.Result{}, errors.New("no lyrics client")
		}
		// Read per file rather than once at startup, so a change made while a
		// batch is running applies to the files it has not reached yet.
		client.SetRefresh(cfg.LyricsSource == store.LyricsSourceFetch)

		report("read", 0, 0)
		info, err := tag.Inspect(it.Path)
		if err != nil {
			return job.Result{}, fmt.Errorf("read tags: %w", err)
		}

		// A file that already names its track is taken at its word: the id is
		// only ever written after a match has been confirmed, so searching
		// again could only replace a known answer with a guess. A credit batch
		// is the exception in one respect: it may already have the id and still
		// be missing the album, and the id is the cheapest way to ask for it.
		musicID := info.MusicID
		credit := tag.Credit{MusicID: musicID}
		var ranked []job.Match
		// fillOnly is the page's "只补缺的" mode. It means three things, and all
		// three are promises to the user: every gap is filled (the page does not
		// have to know which fields those are), nothing already in the file is
		// replaced, and a file that names its own track is completed from that
		// id instead of from a name search — an album the id already knows does
		// not have to be found by searching for it. See the needs below.
		fillOnly := opts.CreditOnly && it.FillOnly
		// A file the user asked to overwrite is identified again from its tags
		// and its name, id and album included. An id says which recording the
		// file was once matched to, and a match made by an older build — the
		// wrong edition of a work that has several — is exactly what this is
		// for. Nothing is written unless the new match is confident.
		//
		// Fill-only is the one setting that wins over it: its whole promise is
		// that a value already in the file is left alone, and a replace is the
		// one write that would not.
		force := opts.CreditOnly && it.Force && !fillOnly
		if force {
			musicID = 0
			credit = tag.Credit{}
		}
		// The name search below exists to give a file that cannot name itself
		// the catalogue's spelling of its title and artists. Everything else a
		// credit batch needs about the release — its name, date, label and this
		// track's position — comes from the id-based calls, which are a
		// different API from the search endpoint and are not refused the way
		// search is. So the search is spent only where it is the only way to
		// learn a name, and a file that already carries its id and its names
		// never touches the rate-limited endpoint at all.
		needNames := !named(info)
		if musicID > 0 && needNames {
			// The id says which track this is, but the file does not carry the
			// name itself — and a player that cannot name a track will not show
			// its lyrics. One search turns the id into the catalogue's own
			// spelling of the title and artists, which is the spelling any
			// online lookup will be done with.
			//
			// Nothing here can fail the file: a search that is refused, or that
			// does not offer this id, leaves the credit as the bare id and the
			// lyrics are still written.
			if q := queryFor(info, it.Name); q.Title != "" {
				if cands, err := searches.pool(ctx, client, q); err == nil {
					for _, c := range cands {
						if c.MusicID == musicID {
							credit.Title, credit.Artists, credit.Album = c.Name, c.Artists, c.Album
							// The match names the release too, and both values
							// are free: the search answer already carried them.
							// The album id is what the album lookup below asks
							// about, and the year is what a failed request for
							// it can still leave the file with.
							credit.AlbumID, credit.Year = c.AlbumID, c.Year
							break
						}
					}
				}
			}
		}
		if musicID <= 0 {
			q := queryFor(info, it.Name)
			if q.Title == "" {
				return job.Result{State: job.Review, Reason: "nothing in the name or tags to search for"}, nil
			}
			// A tag batch usually works through one album, and the search
			// endpoint matches album names too, so one request can answer every
			// file on it. Only the tag page asks for this: its batches are whole
			// folders and it is the page that ran into the rate limit.
			if opts.CreditOnly && !force && strings.TrimSpace(info.Album) != "" && len(info.Artists) > 0 {
				if pool := albumSearch(ctx, client, q); len(pool) > 0 {
					d := lyric.Decide(q, pool, info.Duration, instrumentalFor(it, info))
					ranked = rank(q, pool, info.Duration)
					if d.Found && d.Tie && !it.Fast {
						// The recording is agreed on and the release is not:
						// two editions scored the same, and the album in the
						// file does not settle which one this library holds.
						// Nothing is written; see the tie case below. The quick
						// mode skips this stop and takes the first candidate —
						// the one the row would have listed on top.
						return job.Result{
							State:      job.Review,
							Reason:     tieReason,
							MusicID:    d.Best.MusicID,
							Candidates: ranked,
						}, nil
					}
					if d.Found && d.Auto {
						musicID = d.Best.MusicID
						credit = creditOf(d)
					}
				}
			}
			if musicID <= 0 {
				cands, err := searches.pool(ctx, client, q)
				if err != nil {
					// The search endpoint refuses for minutes once it has had
					// enough requests. That is not this file's fault and not
					// something retrying can fix, so the row says so and the batch
					// goes on: every row after it fails in the client without a
					// request, and the searches that did succeed are cached for the
					// next run — which is how a big folder gets through in several
					// goes instead of failing all at once.
					if errors.Is(err, lyric.ErrSearchRateLimited) {
						// SearchLimited is the flag both pages retry on. A
						// refused row is not a broken one: the cooldown passes
						// and the same batch picks it up again.
						return job.Result{State: job.Skipped, Reason: rateLimitedReason, SearchLimited: true}, nil
					}
					return job.Result{}, err
				}
				d := lyric.Decide(q, cands, info.Duration, instrumentalFor(it, info))
				ranked = rank(q, cands, info.Duration)
				if !d.Found {
					return job.Result{
						State:      job.Review,
						Reason:     "no search result looked like this file",
						Candidates: ranked,
					}, nil
				}
				// A row the matcher will not settle on its own is parked for a
				// person — unless this batch is in the page's quick mode, where
				// the first candidate is the answer the user asked for. The row
				// would have offered that candidate on top; quick mode writes it
				// instead of asking. A row with nothing to offer still has
				// nothing to write, and stops either way.
				if !it.Fast || len(ranked) == 0 {
					if d.Tie {
						// Two releases of the same recording scored exactly
						// alike. The catalogue's ordering used to decide between
						// them, which is how one file of an album ended up on a
						// different edition from the rest. The recording is not
						// in doubt, so the row stops with the candidates rather
						// than writing either one: the choice, and with it the id
						// and the album, is the user's to make.
						return job.Result{
							State:      job.Review,
							Reason:     tieReason,
							MusicID:    d.Best.MusicID,
							Candidates: ranked,
						}, nil
					}
					if !d.Auto {
						// Everything needed to answer is carried back on the
						// item, so the user's decision costs no second search.
						return job.Result{
							State:      job.Review,
							Reason:     d.Reason,
							MusicID:    d.Best.MusicID,
							Candidates: ranked,
						}, nil
					}
				}
				musicID = d.Best.MusicID
				credit = creditOf(d)
			}
		}

		if opts.CreditOnly {
			// A credit batch stops here. The identity is what it came for, and
			// fetching lyrics would only rewrite the file a second time — and
			// would leave files whose track has no lyrics waiting on a request
			// that had nothing to add.
			//
			// Nothing missing among the fields the batch may write means there
			// is nothing to do, and no album request is worth spending on it.
			// That is what keeps a second pass over a finished folder free.
			if !force && !creditWantedMissing(info, it.Fields) {
				return job.Result{State: job.Skipped, Reason: "already tagged"}, nil
			}
			// The release's own description — the year, the label and this
			// track's position — is one request away: the album call when an
			// album id is known (from the file or from the match), else the
			// per-song call, which turns the id the file does have into the
			// release and its date. A batch that asked for none of those
			// fields spends no request on them.
			if wantsCatalogue(it.Fields) {
				credit = creditFromAlbum(ctx, client, info, credit)
			}
			// The id-based calls are the cheap and unthrottled way to learn the
			// release; the search endpoint is the expensive, rate-limited one.
			// So the search is spent here only when those calls came back with
			// no release at all — the case where the album detail call failed
			// and the search answer is the only thing that still knows a name
			// and a year. A refusal there is reported as the rate limit it is,
			// not as the catalogue having nothing to say.
			var fallbackErr error
			if !fillOnly && credit.MusicID > 0 && credit.AlbumID == 0 &&
				strings.TrimSpace(info.Album) == "" && strings.TrimSpace(credit.Album) == "" {
				if q := queryFor(info, it.Name); q.Title != "" {
					if cands, err := searches.pool(ctx, client, q); err != nil {
						fallbackErr = err
					} else {
						for _, c := range cands {
							if c.MusicID != credit.MusicID {
								continue
							}
							credit.Album, credit.AlbumID = c.Album, c.AlbumID
							if credit.Year == 0 {
								credit.Year = c.Year
							}
							break
						}
					}
				}
			}
			if fallbackErr != nil && errors.Is(fallbackErr, lyric.ErrSearchRateLimited) {
				return job.Result{State: job.Skipped, Reason: rateLimitedReason, SearchLimited: true}, nil
			}
			// Nothing to write can mean two different things, and the row's
			// answer is not the same one. If the file is still missing fields
			// the batch asked for and this credit fills none of them, the
			// catalogue simply had nothing to say about the track — a track
			// NetEase lists without an album is the measured case: the per-song
			// answer comes back with every release field empty. Calling that
			// "already tagged" is what made a row read 資訊完整 above a list of
			// gaps it was still missing. See catalogueSilentReason.
			//
			// The id is checked separately because an id the file lacks is a
			// write on its own, however empty the rest of the answer is.
			if !force && creditWantedMissing(info, it.Fields) && !creditFields(credit, it.Fields).Fills(info) &&
				(credit.MusicID <= 0 || credit.MusicID == info.MusicID) {
				return job.Result{State: job.Skipped, Reason: catalogueSilentReason}, nil
			}
			return writeCreditFields(info, credit, it.Fields, force)
		}

		report("lyrics", 0, 0)
		out, err := Apply(ctx, client, info, credit, mode, func(done, total int64) {
			report("write", done, total)
		})
		if err != nil {
			return job.Result{}, err
		}
		// Remember what the catalogue said, so the next scan can leave this file
		// alone instead of asking again. A file that gained lyrics loses the
		// mark; the two are one fact and must not drift apart.
		if out.Lyrics == "none" {
			if err := opts.Store.MarkNoLyrics(info.Path); err != nil && opts.Log != nil {
				opts.Log("mark no lyrics %s: %v", filepath.Base(info.Path), err)
			}
		} else {
			opts.Store.ClearNoLyrics(info.Path)
		}

		res := job.Result{
			State:      job.Done,
			MusicID:    musicID,
			Lyrics:     out.Lyrics,
			Tags:       out.Tags,
			LRC:        out.LRC,
			Candidates: ranked,
			Warnings:   out.Warnings,
		}
		if out.Lyrics == "none" {
			// Said in the row's own words: the track is known and the catalogue
			// has no lyrics for it, which is an answer rather than a failure.
			res.Reason = "this track has no lyrics"
		}
		return res, nil
	}
}

// tieReason is the item reason for a row whose recording the catalogue matched
// on more than one release. A tie is not a match to write: the recording is not
// in doubt and the edition is, so the choice belongs to the user and the row
// offers the candidates.
//
// The one exception is a batch started in the page's quick mode (Item.Fast): the
// user has said, once, that a question they would have answered with the first
// candidate is not worth stopping for. The row then writes that candidate and
// says which release it took, instead of parking.
const tieReason = "the recording is on more than one release"

// creditOf turns a decided match into the credit a batch writes.
//
// Best is the highest-scoring candidate and rank() lists the same order, so "the
// best match" and "the first candidate on the row" are one and the same — which
// is what makes the quick mode's answer well defined: it writes the entry the
// page would have put on top.
func creditOf(d lyric.Decision) tag.Credit {
	return tag.Credit{
		MusicID: d.Best.MusicID,
		AlbumID: d.Best.AlbumID,
		Title:   d.Best.Name,
		Artists: d.Best.Artists,
		Album:   d.Best.Album,
		Year:    d.Best.Year,
	}
}

// rateLimitedReason is the item reason for a row the catalogue would not answer
// for. The pages translate it; the string is what travels on the event.
const rateLimitedReason = "rate-limited"

// catalogueSilentReason is the item reason for a row that is still missing
// fields after the lookup, because the catalogue had nothing to fill them with.
//
// It is deliberately not "already tagged". That says the file needs nothing;
// this says the file needs something NetEase does not have — a track listed
// without a release, which the per-song answer reports as an empty album id, an
// empty name and a zero date. A row that reads 資訊完整 above a list of gaps is
// the complaint this exists to answer.
const catalogueSilentReason = "the catalogue had nothing to add"

// Outcome is what applying lyrics to one file did.
//
// It goes over the wire as the answer to a confirmed match, so the field names
// are the ones the page reads rather than the ones Go would choose.
type Outcome struct {
	MusicID int64 `json:"musicId"`
	// Embedded is true when the audio file itself was rewritten. It is the
	// expensive half — the whole file is copied — and the UI says so before it
	// starts rather than after.
	Embedded bool `json:"embedded"`
	// LRC is the sidecar that was written, or "" when none was wanted or the
	// one on disk already said the same thing.
	LRC string `json:"lrc,omitempty"`
	// Lyrics is "ok" or "none".
	Lyrics string `json:"lyrics"`
	// Tags reports that the file was rewritten to carry the id and the names a
	// confirmed match established, even though there were no lyrics to write
	// with them. The lyrics column still says "none"; this is the other half.
	Tags     bool     `json:"tags,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// Apply fetches one track's lyrics and writes them to one file.
//
// It is the single write path, shared by the batch and by a match the user
// confirmed by hand, so that both honour the same mode, the same skip-what-is-
// already-there rule, and the same idea of where a sidecar goes.
//
// A track the catalogue has no lyrics for still gets whatever the match
// established written into it; see writeCredit. "No lyrics" is a property of
// the track, not a reason to throw the match away.
func Apply(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, credit tag.Credit, mode store.LyricsMode, onProgress tag.ProgressFunc) (*Outcome, error) {
	musicID := credit.MusicID
	l, err := client.Fetch(ctx, musicID)
	if err != nil {
		if errors.Is(err, lyric.ErrNotFound) {
			return writeCredit(info, credit, mode, onProgress)
		}
		return nil, err
	}

	want := tag.Lyrics{
		Merged:       l.Bilingual(),
		Original:     l.Original,
		Translation:  l.Translation,
		Romanization: l.Romanization,
	}
	return ApplyTimelines(info, credit, want, mode, onProgress)
}

// writeCredit writes the identity of a matched track into a file whose track the
// catalogue carries no lyrics for.
//
// It exists because of what "no lyrics" used to cost. A file whose search
// matched, but whose track has no lyrics, was left exactly as it was — no id, no
// album, no title — so a classical or instrumental album ended up tagged in
// pieces: the tracks that happened to have lyrics got everything, the rest got
// nothing, and a library that was one album on disk looked like several in a
// player. The match is the expensive part and it succeeded; the id and the
// album are what every later feature here looks the file up by.
//
// The sidecar is deliberately not written: there are no words to put in it.
func writeCredit(info *tag.AudioInfo, credit tag.Credit, mode store.LyricsMode, onProgress tag.ProgressFunc) (*Outcome, error) {
	out := &Outcome{MusicID: credit.MusicID, Lyrics: "none"}
	if credit.MusicID <= 0 || !pipeline.LyricsMode(mode).WantsEmbed() {
		// The same rule the embedding path follows: a mode that leaves the
		// audio file alone leaves it alone here too.
		return out, nil
	}
	if info.MusicID == credit.MusicID && !credit.Fills(info) && !credit.Replace {
		// A Replace credit is the user's own decision about the file, so it is
		// written even where nothing is missing; see Credit.Replace.
		return out, nil
	}
	if err := tag.SetCredit(info.Path, credit, onProgress); err != nil {
		return nil, fmt.Errorf("write tags: %w", err)
	}
	out.Tags = true
	out.Warnings = append(out.Warnings, "the catalogue has no lyrics for this track; wrote its id and album")
	return out, nil
}

// writeCreditFields writes the identity of a matched track, limited to the parts
// the batch was asked for.
//
// It is writeCredit with two differences that only make sense for a batch that
// exists for this alone: it never fetches lyrics, and it can write one part of
// the identity without the others (a file that only lacks its album must not
// have its id rewritten to say so). A field the file already carries is never
// touched — the same rule every other write here follows.
//
// overwrite is the one exception, and it is the user's: a library tagged by an
// older tool can be wrong in ways that look complete, so the page can ask for
// the identity to be written again. Even then nothing is rewritten unless the
// new identity actually differs from the file's — a correct file costs no copy.
func writeCreditFields(info *tag.AudioInfo, credit tag.Credit, fields []string, overwrite bool) (job.Result, error) {
	if !overwrite && !creditWantedMissing(info, fields) {
		return job.Result{State: job.Skipped, Reason: "already tagged"}, nil
	}
	want := creditFields(credit, fields)
	if overwrite {
		want.Replace = true
	}
	// A credit that carries nothing the writers would accept is not worth the
	// rewrite. Asking Fills about an empty file is the tag package's own answer
	// to "would this write anything?": it applies the same range and emptiness
	// rules the writers do, so a nonsense year counts as nothing here too. The
	// song id is checked separately because Fills deliberately ignores it —
	// the id alone is a legitimate write.
	if want.MusicID <= 0 && !want.Fills(&tag.AudioInfo{}) {
		return job.Result{State: job.Skipped, Reason: "nothing to write for this file"}, nil
	}
	if overwrite {
		if !identityDiffers(want, info) {
			return job.Result{State: job.Skipped, Reason: "already tagged"}, nil
		}
	} else if !want.Fills(info) && !(want.MusicID > 0 && info.MusicID == 0) {
		return job.Result{State: job.Skipped, Reason: "already tagged"}, nil
	}
	if err := tag.SetCredit(info.Path, want, nil); err != nil {
		return job.Result{}, fmt.Errorf("write tags: %w", err)
	}
	return job.Result{
		State:         job.Done,
		MusicID:       want.MusicID,
		Tags:          true,
		Lyrics:        "none",
		Reason:        "wrote the missing tags",
		CreditTitle:   want.Title,
		CreditArtists: want.Artists,
		CreditAlbum:   want.Album,
		CreditYear:    want.Year,
		CreditTrack:   want.Track,
		CreditDisc:    want.Disc,
		CreditLabel:   want.Label,
	}, nil
}

// identityDiffers reports whether writing this credit would change the file.
//
// It is only asked of an overwrite, and it is what keeps "write it again" from
// meaning "copy every file again": a file whose identity is already the one the
// match produced is left untouched, and only the ones that were wrong pay for a
// rewrite.
func identityDiffers(c tag.Credit, info *tag.AudioInfo) bool {
	if c.MusicID != info.MusicID || c.AlbumID != info.AlbumID {
		return true
	}
	if c.Album != "" && foldName(c.Album) != foldName(info.Album) {
		return true
	}
	if c.Year != 0 && c.Year != info.Year {
		return true
	}
	if c.Track != 0 && c.Track != info.Track {
		return true
	}
	if c.Disc != 0 && c.Disc != info.Disc {
		return true
	}
	if c.Label != "" && foldName(c.Label) != foldName(info.Label) {
		return true
	}
	return false
}

// creditFromAlbum fills in the release's own description from the album the
// matched track sits on: the year, the label, and this track's position and
// disc.
//
// The album id comes from the file first. A file that carries one was tagged by
// this program's own confirmed match, so asking the catalogue about that release
// is one request and no search; only when the file has none does the id come
// from the match that was just settled.
//
// A file with neither — the shape every file in the library this was built for
// has, because the album id was never written before this version — is answered
// by the per-song call instead: one request turns the song id the file does have
// into the release id, and that id is then written, so the next pass gets the
// whole album with one request. The song call also reports the date, the label
// and this track's position, so it fills what it can on its own.
//
// Nothing here can fail a file. The four fields are optional, a catalogue that
// will not answer leaves them as the match left them, and a nil album — an id
// the catalogue has no entry for — is the same outcome. Neither call retries:
// the next run, with the answer still uncached, is the retry.
func creditFromAlbum(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, credit tag.Credit) tag.Credit {
	albumID := info.AlbumID
	if albumID == 0 {
		albumID = credit.AlbumID
	}
	if albumID == 0 && credit.MusicID > 0 {
		if s, err := client.Song(ctx, credit.MusicID); err == nil && s != nil {
			credit = fillFromSong(info, credit, *s)
			albumID = s.AlbumID
		}
	}
	if albumID == 0 {
		return credit
	}
	album, err := client.Album(ctx, albumID)
	if err != nil || album == nil {
		return credit
	}
	// The album is authoritative for all four: it describes the release this
	// track was taken from, while a year the search reported only described the
	// release its result named.
	if album.Year != 0 {
		credit.Year = album.Year
	}
	if album.Label != "" {
		credit.Label = album.Label
	}
	credit.AlbumID = album.ID
	// The name is filled only where the file has none: it is the release's own
	// spelling, which a file that already names its album does not need to be
	// told, and overwriting a user's spelling is not what a lookup is for.
	if strings.TrimSpace(credit.Album) == "" && strings.TrimSpace(info.Album) == "" && album.Name != "" {
		credit.Album = album.Name
	}
	if t, ok := album.Tracks[credit.MusicID]; ok {
		credit.Track, credit.Disc = t.No, t.Disc
	}
	return credit
}

// fillFromSong fills the release fields a per-song answer carries, each only
// where the credit does not already have one. It is the fallback for a file
// whose tags name no album: the answer describes that one track, so its
// position is the file's own, and the album id it reports is stored so the
// album call can cover the rest of the folder next time.
//
// The album name travels the same way — only into a file that has none. That is
// what lets a file carrying its song id be completed without a name search: the
// id already names the release, and this answer spells it.
func fillFromSong(info *tag.AudioInfo, credit tag.Credit, s lyric.Song) tag.Credit {
	if credit.AlbumID == 0 {
		credit.AlbumID = s.AlbumID
	}
	if strings.TrimSpace(credit.Album) == "" && strings.TrimSpace(info.Album) == "" && s.AlbumName != "" {
		credit.Album = s.AlbumName
	}
	if credit.Year == 0 {
		credit.Year = s.Year
	}
	if credit.Track == 0 {
		credit.Track = s.Track
	}
	if credit.Disc == 0 {
		credit.Disc = s.Disc
	}
	if strings.TrimSpace(credit.Label) == "" {
		credit.Label = s.Label
	}
	return credit
}

// wantsCatalogue reports whether the batch was asked for any of the release's
// own fields: the year, the track or disc number, or the label. An empty list
// means every field, which includes those four.
//
// It is what decides whether the album lookup is worth making at all: the rest
// of the credit comes from the match, and a request spent on a batch that asked
// for none of the four is a request the search endpoint charges for later.
func wantsCatalogue(fields []string) bool {
	if len(fields) == 0 {
		return true
	}
	for _, f := range fields {
		switch strings.ToLower(strings.TrimSpace(f)) {
		case "year", "track", "disc", "label":
			return true
		}
	}
	return false
}

// fieldWanted reports whether a batch asked for one of the page's field names.
// An empty list is "all of them", which is what the page sends when every box is
// ticked.
func fieldWanted(fields []string, name string) bool {
	if len(fields) == 0 {
		return true
	}
	for _, f := range fields {
		if strings.EqualFold(strings.TrimSpace(f), name) {
			return true
		}
	}
	return false
}

// creditWantedMissing reports whether the file is missing any of the fields the
// batch was allowed to write. A batch asked for the album on a file that has one
// is done before it starts, and saying "already tagged" is a better answer than
// searching the catalogue for something the file does not need.
func creditWantedMissing(info *tag.AudioInfo, fields []string) bool {
	return (fieldWanted(fields, "id") && info.MusicID == 0) ||
		(fieldWanted(fields, "title") && strings.TrimSpace(info.Title) == "") ||
		(fieldWanted(fields, "artist") && len(info.Artists) == 0) ||
		(fieldWanted(fields, "album") && strings.TrimSpace(info.Album) == "") ||
		(fieldWanted(fields, "year") && info.Year == 0) ||
		(fieldWanted(fields, "track") && info.Track == 0) ||
		(fieldWanted(fields, "disc") && info.Disc == 0) ||
		(fieldWanted(fields, "label") && strings.TrimSpace(info.Label) == "")
}

// creditFields keeps the parts of a credit the batch was asked to write, named
// the way the page names them: "id", "title", "artist", "album", "year",
// "track", "disc" and "label". An empty list means all of them.
//
// AlbumID is deliberately not filtered. It is not one of the page's fields —
// nothing shows it and no box ticks it — it is the release's machine-readable
// id, and the album lookup this batch just made is where it becomes known. A
// file that keeps it needs no search when the next batch asks about a catalogue
// field, so dropping it because "album" happened not to be ticked would throw
// away the request that was just spent learning it. tag.applyCredit writes it
// only when the file has no id of its own.
func creditFields(c tag.Credit, fields []string) tag.Credit {
	if len(fields) == 0 {
		return c
	}
	keep := make(map[string]bool, len(fields))
	for _, f := range fields {
		keep[strings.ToLower(strings.TrimSpace(f))] = true
	}
	if !keep["id"] && !keep["musicid"] {
		c.MusicID = 0
	}
	if !keep["title"] && !keep["name"] {
		c.Title = ""
	}
	if !keep["artist"] && !keep["artists"] {
		c.Artists = nil
	}
	if !keep["album"] {
		c.Album = ""
	}
	if !keep["year"] {
		c.Year = 0
	}
	if !keep["track"] {
		c.Track = 0
	}
	if !keep["disc"] {
		c.Disc = 0
	}
	if !keep["label"] {
		c.Label = ""
	}
	return c
}

// The reasons a caller wants its own timelines are all the same shape: the
// words are already in hand, and what matters is that they land in the file the
// way every other write does, with the same skip-a-file-that-already-says-this
// check and the same sidecar rule.
func ApplyTimelines(info *tag.AudioInfo, credit tag.Credit, want tag.Lyrics, mode store.LyricsMode, onProgress tag.ProgressFunc) (*Outcome, error) {
	musicID := credit.MusicID
	if want.Empty() {
		return &Outcome{MusicID: musicID, Lyrics: "none"}, nil
	}

	out := &Outcome{MusicID: musicID, Lyrics: "ok"}
	m := pipeline.LyricsMode(mode)

	// Embedding is the expensive half — it rewrites the whole file — so it is
	// skipped when the file already says exactly this. Without the check a
	// second pass over a finished library would copy every byte of it again to
	// change nothing. The id is part of the comparison because a file can carry
	// the right lyrics and still be missing the tag that says which track it
	// is, and writing that tag is what makes the next pass free — as is a name
	// the file does not have, which is the one thing a player needs before it
	// will show the lyrics at all.
	//
	// A Replace credit is the user's decision about the release, so it is
	// written as given even when the file already says the same words; see
	// Credit.Replace.
	if m.WantsEmbed() && !(info.Lyrics.Equal(want) && info.MusicID == musicID && !credit.Fills(info) && !credit.Replace) {
		if err := tag.SetLyrics(info.Path, want, credit, onProgress); err != nil {
			return nil, fmt.Errorf("write lyrics: %w", err)
		}
		out.Embedded = true
	}

	if m.WantsFile() {
		path := SidecarPath(info.Path)
		if err := writeSidecar(path, want.Merged); err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("write .lrc: %v", err))
		} else {
			out.LRC = path
		}
	}
	return out, nil
}

// named reports whether a file already says what it is. The album is not
// consulted: plenty of tracks have no album, and one that does is not thereby
// nameless. A player looks a track up by its title and artist.
func named(info *tag.AudioInfo) bool {
	return strings.TrimSpace(info.Title) != "" || len(info.Artists) > 0
}

// queryFor builds the search from the tags where they say something and from
// the file name where they do not. The tags win because the name is a
// convention this device follows, not a guarantee.
func queryFor(info *tag.AudioInfo, name string) lyric.Query {
	// A copy marker in the title ("Song (1)") names the file on disk, not the
	// song: searching with it matches nothing and leaves the file with no id and
	// no album. See lyric.StripCopyMark.
	q := lyric.Query{Title: lyric.StripCopyMark(info.Title), Album: info.Album, Artists: info.Artists}
	if strings.TrimSpace(q.Title) != "" {
		return q
	}
	fromName := lyric.ParseName(name)
	q.Title = fromName.Title
	if len(q.Artists) == 0 {
		q.Artists = fromName.Artists
	}
	return q
}

// instrumentalFor reports whether this file looks like a backing track. The
// album is deliberately not consulted: a search response seen on this device
// carried an album called "…(Instrumental)" for a song that was not one, and
// treating that as evidence would refuse to write correct lyrics.
func instrumentalFor(it *job.Item, info *tag.AudioInfo) bool {
	return lyric.LooksInstrumental(it.Name, info.Title)
}

// Searcher holds one candidate pool per song, so that a batch holding eight
// recordings of one single asks the catalogue about that single once.
//
// It lives for the life of the program rather than for a run because the answer
// for a song does not change between runs: the next batch over the same library
// costs no searches at all for the songs this one resolved. The mutex is held
// across the request, which serialises lookups — they are network-bound and the
// client paces its requests to one at a time anyway, so nothing is lost, and
// two workers asking about the same song cannot both go to the endpoint.
type Searcher struct {
	mu sync.Mutex
	m  map[string][]lyric.Candidate
}

// NewSearcher returns an empty Searcher.
func NewSearcher() *Searcher { return &Searcher{} }

func (s *Searcher) pool(ctx context.Context, client *lyric.Client, q lyric.Query) ([]lyric.Candidate, error) {
	key := lyric.GroupKey(q)

	s.mu.Lock()
	defer s.mu.Unlock()
	if cands, ok := s.m[key]; ok {
		return cands, nil
	}
	cands, err := lyric.SearchPool(ctx, client, q)
	if err != nil {
		// Not remembered: a refusal is a property of the moment, and the next
		// file in the batch may arrive after the cooldown has passed.
		return nil, err
	}
	if s.m == nil {
		s.m = make(map[string][]lyric.Candidate)
	}
	s.m[key] = cands
	return cands, nil
}

// Suggestion is what a search for one file turned up: the ranked list to show,
// and the decision the batch would have made from it.
type Suggestion struct {
	Candidates []job.Match `json:"candidates,omitempty"`
	Best       int64       `json:"musicId,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Found      bool        `json:"found"`
	Auto       bool        `json:"auto"`
}

// Match searches for one file and ranks what came back.
//
// This is the manual half of the decision the batch makes: a file parked for
// review can be asked about again, and a user who would rather choose for
// themselves gets the same list the matcher saw. A song the batch already
// resolved is answered from the pool it left behind, at no request.
func (s *Searcher) Match(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, name string) (Suggestion, error) {
	return s.Suggest(ctx, client, info, name, "")
}

// Suggest searches for one file with the query given, rather than the one the
// file's tags would build.
//
// It is what the "fill in the tags" page's "search other keywords" box calls:
// the user types the string, and the same pool, the same disk cache and the same
// ranking answer it, so a search made by hand costs no request the next time the
// batch asks about the same song. An empty query means "build it from the tags",
// which is exactly Match.
//
// A custom query is the title; the file's artist credit stays beside it, because
// the catalogue's index expects a credit with a title and a bare title returns
// every cover of the song. A user who wants the artists out of the way types a
// query the matcher still finds, and the next attempt is where that is answered:
// nothing here drops evidence on its own.
func (s *Searcher) Suggest(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, name, query string) (Suggestion, error) {
	q := queryFor(info, name)
	if custom := strings.TrimSpace(query); custom != "" {
		q = lyric.Query{Title: custom, Artists: info.Artists}
	}
	if strings.TrimSpace(q.Title) == "" {
		return Suggestion{Reason: "nothing in the name or tags to search for"}, nil
	}
	instrumental := lyric.LooksInstrumental(name, info.Title)
	cands, err := s.pool(ctx, client, q)
	if err != nil {
		return Suggestion{}, err
	}
	d := lyric.Decide(q, cands, info.Duration, instrumental)
	return Suggestion{
		Candidates: rank(q, cands, info.Duration),
		Best:       d.Best.MusicID,
		Reason:     d.Reason,
		Found:      d.Found,
		Auto:       d.Auto,
	}, nil
}

func rank(q lyric.Query, cands []lyric.Candidate, dur time.Duration) []job.Match {
	scored := make([]lyric.Scored, 0, len(cands))
	for _, c := range cands {
		s := lyric.Score(q, c, dur)
		if s.TitleScore == 0 {
			continue // a different song; offering it would be noise
		}
		scored = append(scored, s)
	}
	for i := 1; i < len(scored); i++ {
		for j := i; j > 0 && scored[j].Score > scored[j-1].Score; j-- {
			scored[j], scored[j-1] = scored[j-1], scored[j]
		}
	}
	out := make([]job.Match, 0, len(scored))
	for _, s := range scored {
		out = append(out, job.Match{
			MusicID:    s.MusicID,
			AlbumID:    s.AlbumID,
			Name:       s.Name,
			Artists:    s.Artists,
			Album:      s.Album,
			DurationMS: s.DurationMS,
			Score:      s.Score,
		})
	}
	return out
}

// SidecarPath is where a file's .lrc goes: beside it, same stem. The decryptor
// uses the same rule, so a backfilled track and a freshly decrypted one are
// indistinguishable to a player.
func SidecarPath(audio string) string {
	return strings.TrimSuffix(audio, filepath.Ext(audio)) + ".lrc"
}

// writeSidecar writes the .lrc, leaving an identical one alone.
//
// Only the merged timeline goes in: players expect the original text here and
// pick a translation from their own settings.
func writeSidecar(path, body string) error {
	if body == "" {
		return nil
	}
	if existing, err := os.ReadFile(path); err == nil && string(existing) == body {
		return nil
	}
	return os.WriteFile(path, []byte(body), 0o644)
}

package backfill

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ncm-studio/internal/job"
	"ncm-studio/internal/store"
	"ncm-studio/internal/tag"
)

// flacWith writes a small FLAC whose tags are the ones given, so that a test can
// start from a file that is missing something.
func flacWith(t *testing.T, path string, tags *tag.Tags) {
	t.Helper()
	si := make([]byte, 34)
	si[10], si[11], si[12] = 0x0A, 0xC4, 0x40
	prefix := tag.BuildFLACMetadata(&tag.FLACSource{StreamInfo: append([]byte{0, 0, 0, 34}, si...)}, tags)
	audio := make([]byte, 8192)
	for i := range audio {
		audio[i] = byte(i)
	}
	if err := os.WriteFile(path, append(prefix, audio...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCreditOnlyWritesOnlyTheMissingFields is the page's contract: the fields it
// was asked for are filled, the ones the file already has are left alone, and a
// field that was not asked for is not written at all.
func TestCreditOnlyWritesOnlyTheMissingFields(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "full.flac")
	flacWith(t, full, &tag.Tags{Title: "Song", Artists: []string{"Artist"}})

	info, err := tag.Inspect(full)
	if err != nil {
		t.Fatal(err)
	}
	res, err := writeCreditFields(info, tag.Credit{
		MusicID: 4242,
		Title:   "Catalogue Song",
		Artists: []string{"Catalogue Artist"},
		Album:   "The Album",
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != job.Done {
		t.Fatalf("state = %v, want done (reason: %s)", res.State, res.Reason)
	}

	after, err := tag.Inspect(full)
	if err != nil {
		t.Fatal(err)
	}
	if after.Album != "The Album" {
		t.Errorf("album = %q, want the catalogue's", after.Album)
	}
	if after.MusicID != 4242 {
		t.Errorf("music id = %d, want 4242", after.MusicID)
	}
	// The file's own name wins: a match may only fill what is missing.
	if after.Title != "Song" {
		t.Errorf("title = %q, want the file's own", after.Title)
	}
	if len(after.Artists) != 1 || after.Artists[0] != "Artist" {
		t.Errorf("artists = %v, want the file's own", after.Artists)
	}

	// Asked for the album only: the id must not be written.
	albumOnly := filepath.Join(dir, "album-only.flac")
	flacWith(t, albumOnly, &tag.Tags{Title: "Song", Artists: []string{"Artist"}})
	info, err = tag.Inspect(albumOnly)
	if err != nil {
		t.Fatal(err)
	}
	res, err = writeCreditFields(info, tag.Credit{
		MusicID: 99,
		Title:   "Catalogue Song",
		Artists: []string{"Catalogue Artist"},
		Album:   "Only This",
	}, []string{"album"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != job.Done {
		t.Fatalf("state = %v, want done (reason: %s)", res.State, res.Reason)
	}
	after, err = tag.Inspect(albumOnly)
	if err != nil {
		t.Fatal(err)
	}
	if after.Album != "Only This" {
		t.Errorf("album = %q, want Only This", after.Album)
	}
	if after.MusicID != 0 {
		t.Errorf("music id = %d, want it untouched", after.MusicID)
	}

	// Nothing missing among the requested fields: skipped, not rewritten.
	res, err = writeCreditFields(after, tag.Credit{MusicID: 99, Album: "Only This"}, []string{"album"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.State == job.Done {
		t.Error("a file that already carries the requested fields was rewritten")
	}
	if res.Reason != "already tagged" {
		t.Errorf("reason = %q, want already tagged", res.Reason)
	}

	// The id is still missing and was not asked for: the batch leaves the file
	// alone even though the catalogue could name it.
	if creditWantedMissing(after, []string{"album"}) {
		t.Error("album reported as missing on a file that now has one")
	}
	if !creditWantedMissing(after, []string{"id"}) {
		t.Error("id not reported as missing on a file without one")
	}
}

// TestCreditOnlyReadsTheReleaseFromTheAlbum is the four new boxes on the "fill
// in the tags" page with an album id already in the file: one album request
// answers all four, no search is made for them, and the event carries what was
// written so the row stops calling the file missing them.
func TestCreditOnlyReadsTheReleaseFromTheAlbum(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "dated.flac", &tag.Tags{
		Title:   "Song",
		Artists: []string{"Artist"},
		Album:   "ひめごと*クライシスターズ",
		MusicID: himegotoID,
		AlbumID: 18905,
	})
	fields := []string{"year", "track", "disc", "label"}
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Fields: fields})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	// The file already named its release, so nothing had to be searched for:
	// the album id was the whole lookup.
	if got := h.cat.searches(); len(got) != 0 {
		t.Errorf("searched although the file carried its album id: %v", got)
	}
	if got := h.cat.albumFetches(); len(got) != 1 || got[0] != "18905" {
		t.Errorf("album fetches = %v, want the file's own album id once", got)
	}
	if res.CreditYear != 2003 || res.CreditTrack != 2 || res.CreditDisc != 1 || res.CreditLabel != "Lantis" {
		t.Errorf("result credit = %d/%d/%d/%q, want the album's values",
			res.CreditYear, res.CreditTrack, res.CreditDisc, res.CreditLabel)
	}

	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Year != 2003 || after.Track != 2 || after.Disc != 1 || after.Label != "Lantis" {
		t.Errorf("file = year %d track %d disc %d label %q, want the album's values",
			after.Year, after.Track, after.Disc, after.Label)
	}
	// A field the batch was not asked for is not written, and the identity the
	// file already carried is left exactly as it was.
	if after.Title != "Song" || len(after.Artists) != 1 || after.Album != "ひめごと*クライシスターズ" {
		t.Errorf("a field outside the request changed: %+v", after)
	}
	if after.MusicID != himegotoID || after.AlbumID != 18905 {
		t.Errorf("ids = %d/%d, want the file's own untouched", after.MusicID, after.AlbumID)
	}

	// The second pass has nothing left to write, says so, and costs no request.
	settled := fileBytes(t, path)
	res = runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Fields: fields})
	if res.State != job.Skipped || res.Reason != "already tagged" {
		t.Errorf("second run = %v (%q), want skipped/already tagged", res.State, res.Reason)
	}
	if !equalBytes(settled, fileBytes(t, path)) {
		t.Error("a second run rewrote a file that already carried the four fields")
	}
	if got := h.cat.albumFetches(); len(got) != 1 {
		t.Errorf("second run made an album request: %d fetch(es) total", len(got))
	}
}

// TestCreditOnlyLearnsTheReleaseFromTheSearchMatch is the other way an album id
// becomes known: the file carries only its song id, so the match names the
// release, and the album request then describes it.
func TestCreditOnlyLearnsTheReleaseFromTheSearchMatch(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = searchReplyWithAlbum
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, himegotoName, &tag.Tags{MusicID: himegotoID})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: himegotoName})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	if got := h.cat.searches(); len(got) != 1 {
		t.Errorf("searches = %v, want the one that named the release", got)
	}
	if got := h.cat.albumFetches(); len(got) != 1 || got[0] != "18905" {
		t.Errorf("album fetches = %v, want the album the match named", got)
	}

	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.MusicID != himegotoID || after.AlbumID != 18905 {
		t.Errorf("ids = %d/%d, want both learned from the match", after.MusicID, after.AlbumID)
	}
	if after.Title != himegotoTitle || len(after.Artists) != 4 || after.Album != "ひめごと*クライシスターズ" {
		t.Errorf("identity = %q/%v/%q, want the match's", after.Title, after.Artists, after.Album)
	}
	if after.Year != 2003 || after.Track != 2 || after.Disc != 1 || after.Label != "Lantis" {
		t.Errorf("release = year %d track %d disc %d label %q, want the album's values",
			after.Year, after.Track, after.Disc, after.Label)
	}
}

// TestCreditOnlyStillWritesWithoutTheAlbum: the album detail call is optional
// data, so a catalogue that will not answer it must not stop the rest of the
// write. The year survives because the search answer already carried it; the
// label and the position, which only the album call has, are simply left
// unknown rather than turned into a failure.
func TestCreditOnlyStillWritesWithoutTheAlbum(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = searchReplyWithAlbum
	h.cat.albumStatus = http.StatusInternalServerError
	proc := h.creditProcessor()

	path := h.flac(t, "named.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: []string{"高野麻里佳"},
		MusicID: himegotoID,
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path)})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Album != "ひめごと*クライシスターズ" {
		t.Errorf("album = %q — the field the match supplied was not written", after.Album)
	}
	if after.MusicID != himegotoID {
		t.Errorf("music id = %d — the id the file already carried was changed", after.MusicID)
	}
	if after.Year != 2003 {
		t.Errorf("year = %d, want the year the search answer carried", after.Year)
	}
	if after.Label != "" || after.Track != 0 || after.Disc != 0 {
		t.Errorf("release = %d/%d/%q, want the values only the album call could know left unknown",
			after.Track, after.Disc, after.Label)
	}
}

// TestCreditOnlyWritesOneMissingReleaseField: a file that lacks only its track
// number must be written, not answered "nothing to write". The credit in this
// batch deliberately carries no name and no song id — the page only asked for
// the release's own fields — and the writer has to count them as a reason to
// rewrite the file.
func TestCreditOnlyWritesOneMissingReleaseField(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "almost.flac", &tag.Tags{
		Title:   "Song",
		Artists: []string{"Artist"},
		Album:   "ひめごと*クライシスターズ",
		MusicID: himegotoID,
		AlbumID: 18905,
		Year:    2003,
		Disc:    1,
		Label:   "Lantis",
	})
	fields := []string{"year", "track", "disc", "label"}
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Fields: fields})

	if res.State != job.Done {
		t.Fatalf("state = %v (%q), want done", res.State, res.Reason)
	}
	if got := h.cat.searches(); len(got) != 0 {
		t.Errorf("searched although the file carried its album id: %v", got)
	}
	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Track != 2 {
		t.Errorf("track = %d, want the album's position for this song", after.Track)
	}
	// The values the file already carried are not rewritten.
	if after.Year != 2003 || after.Disc != 1 || after.Label != "Lantis" {
		t.Errorf("release = year %d disc %d label %q, want the file's own untouched",
			after.Year, after.Disc, after.Label)
	}
	if after.Title != "Song" || after.MusicID != himegotoID {
		t.Errorf("identity changed: title %q id %d", after.Title, after.MusicID)
	}
}

// TestCreditOnlySetsTheRetryFlagWhenSearchRefuses: the 補歌詞 page retries the
// rows flagged SearchLimited, and the credit batch has the same retry, so a
// refused search has to be marked on this path too.
func TestCreditOnlySetsTheRetryFlagWhenSearchRefuses(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = `{"msg":"操作频繁，请稍候再试","code":405}`
	proc := h.creditProcessor()

	path := h.flac(t, "song.flac", &tag.Tags{Title: "Unknown Song", Artists: []string{"Someone"}})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path)})

	if res.State != job.Skipped || res.Reason != rateLimitedReason {
		t.Fatalf("state = %v (%q), want skipped/%q", res.State, res.Reason, rateLimitedReason)
	}
	if !res.SearchLimited {
		t.Error("a refused search was not flagged for retry; the page would count it as a broken file")
	}
}

// TestCreditFieldsKeepsWhatWasAskedFor is the request side of the same rule.
func TestCreditFieldsKeepsWhatWasAskedFor(t *testing.T) {
	c := tag.Credit{
		MusicID: 1, AlbumID: 77, Title: "T", Artists: []string{"A"}, Album: "Al",
		Year: 2003, Track: 3, Disc: 1, Label: "Domino",
	}

	got := creditFields(c, nil)
	if got.MusicID != c.MusicID || got.Title != c.Title || got.Album != c.Album || len(got.Artists) != 1 {
		t.Errorf("no fields = %+v, want the whole credit", got)
	}
	if got.Year != 2003 || got.Track != 3 || got.Disc != 1 || got.Label != "Domino" {
		t.Errorf("no fields = %+v, want the release's values too", got)
	}
	got = creditFields(c, []string{"ID", "album"})
	if got.MusicID != 1 || got.Album != "Al" || got.Title != "" || len(got.Artists) != 0 {
		t.Errorf("id+album = %+v, want only those two", got)
	}
	if got.Year != 0 || got.Track != 0 || got.Disc != 0 || got.Label != "" {
		t.Errorf("id+album = %+v, want the unrequested release fields dropped", got)
	}
	got = creditFields(c, []string{"artist"})
	if got.MusicID != 0 || got.Title != "" || got.Album != "" || len(got.Artists) != 1 {
		t.Errorf("artist = %+v, want only the artists", got)
	}
	got = creditFields(c, []string{"year", "label"})
	if got.Year != 2003 || got.Label != "Domino" || got.Track != 0 || got.Disc != 0 {
		t.Errorf("year+label = %+v, want only those two", got)
	}
	if got.Title != "" || got.MusicID != 0 {
		t.Errorf("year+label = %+v, want the identity dropped", got)
	}
	// AlbumID is not one of the page's fields — nothing shows it and no box
	// ticks it — so it survives every selection. It is what the next lookup
	// asks about instead of searching again.
	if got.AlbumID != 77 {
		t.Errorf("album id = %d, want it kept so the next lookup needs no search", got.AlbumID)
	}
}

// songReply is the per-song answer for a file that carries a song id and no
// album id. That is the shape every file in the library this was built for has:
// the album id was never written before this version, so following the file's
// album id would find nothing to look up for every single file.
const songReply = `{"code":200,"songs":[{"id":2008994719,"no":2,"disc":"1",
 "album":{"id":18905,"name":"ひめごと*クライシスターズ","company":"Lantis",
 "publishTime":1059580800000,"subType":"录音室版"}}]}`

// TestCreditOnlyLearnsTheReleaseFromTheSongCall: one per-song request turns the
// id the file does have into the release, its date, its label and this track's
// position. The album id is written into the file as part of the same write, so
// the next pass over that release needs no song call at all.
func TestCreditOnlyLearnsTheReleaseFromTheSongCall(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.song = songReply
	proc := h.creditProcessor()

	path := h.flac(t, "songidonly.flac", &tag.Tags{
		Title:   "Song",
		Artists: []string{"Artist"},
		Album:   "ひめごと*クライシスターズ",
		MusicID: himegotoID,
	})
	fields := []string{"year", "track", "disc", "label"}
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Fields: fields})
	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	if got := h.cat.songFetches(); len(got) != 1 || got[0] != "[2008994719]" {
		t.Errorf("song fetches = %v, want the file's own song id once", got)
	}
	if got := h.cat.searches(); len(got) != 0 {
		t.Errorf("searched although the file carried its song id: %v", got)
	}
	if res.CreditYear != 2003 || res.CreditTrack != 2 || res.CreditDisc != 1 || res.CreditLabel != "Lantis" {
		t.Errorf("result credit = %d/%d/%d/%q, want the song call's values",
			res.CreditYear, res.CreditTrack, res.CreditDisc, res.CreditLabel)
	}

	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Year != 2003 || after.Track != 2 || after.Disc != 1 || after.Label != "Lantis" {
		t.Errorf("file = year %d track %d disc %d label %q, want the song call's values",
			after.Year, after.Track, after.Disc, after.Label)
	}
	if after.AlbumID != 18905 {
		t.Errorf("album id = %d, want the id the song call named and the write recorded", after.AlbumID)
	}

	// The second pass has everything it was asked for and says so, without a
	// request: the album id the first pass wrote is what makes that true.
	res = runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Fields: fields})
	if res.State != job.Skipped {
		t.Errorf("second run = %v (%q), want skipped", res.State, res.Reason)
	}
	if got := h.cat.songFetches(); len(got) != 1 {
		t.Errorf("second run made a song request: %d total", len(got))
	}
}

// The "只补缺的" mode is three promises at once, and each of these tests is one
// of them: the id is enough to find the release (no name search), a value the
// file already carries is never replaced, and a file with nothing missing costs
// no request at all.

// TestFillOnlyUsesTheIdInsteadOfSearchingForTheAlbum is the reason the mode is
// cheaper than the ordinary batch: a file that names its own track can be given
// its album from that id, so the name search the batch would otherwise spend
// looking the album up is not spent at all.
func TestFillOnlyUsesTheIdInsteadOfSearchingForTheAlbum(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.song = songReply
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "id-only.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
		MusicID: himegotoID,
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), FillOnly: true})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	if got := h.cat.searches(); len(got) != 0 {
		t.Errorf("searched by name although the file carried its id: %q", got)
	}
	if got := h.cat.songFetches(); len(got) != 1 || got[0] != "[2008994719]" {
		t.Errorf("song fetches = %q, want the file's own id once", got)
	}

	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.AlbumID != 18905 || info.Album != "ひめごと*クライシスターズ" {
		t.Errorf("album = %d %q, want the release the song id named", info.AlbumID, info.Album)
	}
	if info.Year != 2003 || info.Track != 2 || info.Disc != 1 || info.Label != "Lantis" {
		t.Errorf("file = year %d track %d disc %d label %q, want the release's values",
			info.Year, info.Track, info.Disc, info.Label)
	}
	if info.Title != himegotoTitle {
		t.Errorf("title = %q, want the file's own", info.Title)
	}
}

// TestFillOnlyNeverReplacesWhatTheFileAlreadySays is the promise that makes the
// mode safe to run over a library that is only partly right: the page's
// overwrite box may still be ticked from an earlier batch, and fill-only wins
// over it. The file keeps its own spelling of everything it already had.
func TestFillOnlyNeverReplacesWhatTheFileAlreadySays(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.song = songReply
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "mine.flac", &tag.Tags{
		Title:   "My Own Title",
		Artists: []string{"My Artist"},
		Album:   "My Own Spelling",
		MusicID: himegotoID,
	})
	// Force is what the overwrite box sends; FillOnly has to win over it.
	res := runWith(t, proc, &job.Item{
		ID: "a", Path: path, Name: filepath.Base(path), FillOnly: true, Force: true,
	})
	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}

	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Title != "My Own Title" || info.Album != "My Own Spelling" {
		t.Errorf("title/album = %q/%q, want the file's own: fill-only must not replace",
			info.Title, info.Album)
	}
	if len(info.Artists) != 1 || info.Artists[0] != "My Artist" {
		t.Errorf("artists = %v, want the file's own", info.Artists)
	}
	// What was missing is still filled, or the mode would do nothing at all.
	if info.Year != 2003 || info.Track != 2 || info.Disc != 1 || info.Label != "Lantis" {
		t.Errorf("file = year %d track %d disc %d label %q, want the missing ones filled",
			info.Year, info.Track, info.Disc, info.Label)
	}
}

// TestFillOnlyStillSearchesByNameWithoutAnID is the other half of "有 ID 就用 ID":
// a file with no id is searched exactly as the ordinary batch does, because
// there is nothing else to search with.
func TestFillOnlyStillSearchesByNameWithoutAnID(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = searchReplyWithAlbum
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "no-id.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), FillOnly: true})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	if got := h.cat.searches(); len(got) == 0 {
		t.Error("a file with no id was not searched by name")
	}
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.MusicID != himegotoID {
		t.Errorf("music id = %d, want the match's %d", info.MusicID, himegotoID)
	}
	if info.Album != "ひめごと*クライシスターズ" {
		t.Errorf("album = %q, want the match's release", info.Album)
	}
}

// TestCatalogueSilentReasonIsNotAlreadyTagged is the user's screenshot, made
// repeatable: a track NetEase lists without a release behind it answers the
// per-song call with an empty album id, no name and a zero date, so nothing can
// be filled. The row is still missing fields, and saying "already tagged" there
// put 資訊完整 above a list of gaps. The reason has to say the catalogue had
// nothing to add instead.
func TestCatalogueSilentReasonIsNotAlreadyTagged(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	// The exact answer the live endpoint gave for this shape: the song is there,
	// the release is not. The search offers nothing either — that is the state
	// the real file was in when its row was looked at, because the search
	// endpoint was refusing.
	h.cat.song = `{"code":200,"songs":[{"id":2008994719,"no":0,"disc":"1",
	 "album":{"id":0,"name":"","company":"","publishTime":0}}]}`
	h.cat.search = `{"code":200,"result":{"songCount":0,"songs":[]}}`
	proc := h.creditProcessor()

	path := h.flac(t, "no-release.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
		MusicID: himegotoID,
		Disc:    1,
	})
	before := fileBytes(t, path)
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path)})

	if res.State != job.Skipped {
		t.Fatalf("state = %v (%s), want skipped", res.State, res.Reason)
	}
	if res.Reason != catalogueSilentReason {
		t.Errorf("reason = %q, want %q: the file still has gaps, so it is not complete",
			res.Reason, catalogueSilentReason)
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("a file the catalogue could not answer for was rewritten")
	}
}

// TestAlreadyTaggedIsKeptWhenNothingIsMissing is the other side of that
// distinction: a file that really satisfies the batch is still "already tagged",
// so the two reasons do not collapse into one.
func TestAlreadyTaggedIsKeptWhenNothingIsMissing(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	proc := h.creditProcessor()

	path := h.flac(t, "complete.flac", wrongEditionTags(himegotoTitle))
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path)})

	if res.State != job.Skipped || res.Reason != "already tagged" {
		t.Fatalf("state = %v (%q), want skipped/already tagged", res.State, res.Reason)
	}
}

// TestFillOnlyLeavesACompleteFileAlone: nothing missing means nothing to ask,
// so a second pass over a finished folder costs no request at all.
func TestFillOnlyLeavesACompleteFileAlone(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	proc := h.creditProcessor()

	path := h.flac(t, "complete.flac", wrongEditionTags(himegotoTitle))
	before := fileBytes(t, path)
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), FillOnly: true})

	if res.State != job.Skipped {
		t.Fatalf("state = %v (%s), want skipped", res.State, res.Reason)
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("a complete file was rewritten")
	}
	if got := h.cat.searches(); len(got) != 0 {
		t.Errorf("searches = %q, want none for a complete file", got)
	}
	if got := h.cat.songFetches(); len(got) != 0 {
		t.Errorf("song fetches = %q, want none for a complete file", got)
	}
	if got := h.cat.albumFetches(); len(got) != 0 {
		t.Errorf("album fetches = %q, want none for a complete file", got)
	}
}

// TestCreditOverwriteReidentifiesAFileThatLooksComplete is the correction path
// for a library tagged by an older tool: the file carries an id and an album,
// they are wrong, and a batch that only fills gaps would never look at it again.
// With overwrite the file is identified again from its tags and written over —
// and a second pass over the corrected file costs no rewrite.
func TestCreditOverwriteReidentifiesAFileThatLooksComplete(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = searchReplyWithAlbum
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "wrong-edition.flac", &tag.Tags{
		Title:   "ひめごと*クライシスターズ(もみじver.)",
		Artists: []string{"高野麻里佳", "石原夏織"},
		Album:   "Some Other Edition",
		MusicID: 42,
		AlbumID: 43,
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Force: true})
	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.MusicID != himegotoID {
		t.Errorf("id = %d, want the catalogue's %d", after.MusicID, himegotoID)
	}
	if after.Album != "ひめごと*クライシスターズ" {
		t.Errorf("album = %q, want the album the match names", after.Album)
	}
	if after.AlbumID != 18905 {
		t.Errorf("album id = %d, want 18905", after.AlbumID)
	}
	// The file's own spelling of its name is not the batch's to correct.
	if after.Title != "ひめごと*クライシスターズ(もみじver.)" {
		t.Errorf("title = %q, want the file's own", after.Title)
	}

	// A second overwrite pass finds the same identity and writes nothing.
	settled := fileBytes(t, path)
	res = runWith(t, proc, &job.Item{ID: "a", Path: path, Name: filepath.Base(path), Force: true})
	if res.State != job.Skipped {
		t.Errorf("second pass = %v (%q), want skipped", res.State, res.Reason)
	}
	if !equalBytes(settled, fileBytes(t, path)) {
		t.Error("a correct file was rewritten by an overwrite pass")
	}
}

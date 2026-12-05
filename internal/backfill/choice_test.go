package backfill

import (
	"context"
	"strings"
	"testing"

	"ncm-studio/internal/job"
	"ncm-studio/internal/store"
	"ncm-studio/internal/tag"
)

// twoEditionsReply is the case this whole release exists for: one recording
// released twice, with the edition the library does not hold listed first. A
// matcher that stops at the first equally-good candidate lands on 213858 —
// which is exactly how one file of an album ended up on a different edition
// from the other eleven.
const twoEditionsReply = `{"code":200,"result":{"songCount":4,"songs":[
 {"id":900001,"name":"ひめごと*クライシスターズ(もみじver.)",
  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
  "album":{"id":213858,"name":"ひめごと*クライシスターズ (Another Edition)"},"duration":214253},
 {"id":900002,"name":"ひめごと*クライシスターズ(かえでver.)",
  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
  "album":{"id":213858,"name":"ひめごと*クライシスターズ (Another Edition)"},"duration":214253},
 {"id":2008994719,"name":"ひめごと*クライシスターズ(もみじver.)",
  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253},
 {"id":2008994720,"name":"ひめごと*クライシスターズ(かえでver.)",
  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253}]}}`

// tieReply is the same recording on two editions, identical in every field the
// scorer looks at: the recording is agreed on and the release is not.
const tieReply = `{"code":200,"result":{"songCount":2,"songs":[
 {"id":111,"name":"ひめごと*クライシスターズ(もみじver.)",
  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253},
 {"id":222,"name":"ひめごと*クライシスターズ(もみじver.)",
  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
  "album":{"id":213858,"name":"ひめごと*クライシスターズ (Another Edition)"},"duration":214253}]}}`

// wrongEditionTags is a file that is fully tagged, but as the edition the
// library does not hold: every value a choice may replace is there to replace.
func wrongEditionTags(title string) *tag.Tags {
	return &tag.Tags{
		Title:   title,
		Artists: strings.Split(himegotoCast, "; "),
		Album:   "ひめごと*クライシスターズ (Another Edition)",
		Year:    2012,
		Track:   1,
		Disc:    1,
		Label:   "Wrong Label",
		MusicID: 1111,
		AlbumID: 213858,
	}
}

// TestApplyChoiceReplacesTheWrongEdition is the "用这首" button: the user looked
// at the candidates, so the recording and the release they picked replace what
// the file carried. The file's own spelling of the title and the artists is not
// corrected — choosing a release is not renaming the track.
func TestApplyChoiceReplacesTheWrongEdition(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.song = songReply
	h.cat.album = albumReply

	path := h.flac(t, "wrong-edition.flac", wrongEditionTags("My Own Spelling"))
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}

	credit, err := ApplyChoice(context.Background(), h.client, info, himegotoID)
	if err != nil {
		t.Fatalf("ApplyChoice: %v", err)
	}

	if credit.MusicID != himegotoID || credit.AlbumID != 18905 {
		t.Errorf("credit ids = %d/%d, want the chosen recording and release",
			credit.MusicID, credit.AlbumID)
	}
	if credit.Album != "ひめごと*クライシスターズ" {
		t.Errorf("credit album = %q", credit.Album)
	}
	if credit.Year != 2003 || credit.Track != 2 || credit.Disc != 1 || credit.Label != "Lantis" {
		t.Errorf("credit release = %d/%d/%d/%q, want the release's own values",
			credit.Year, credit.Track, credit.Disc, credit.Label)
	}
	if got := h.cat.songFetches(); len(got) != 1 || got[0] != "[2008994719]" {
		t.Errorf("song fetches = %v, want the chosen track looked up once", got)
	}
	if got := h.cat.albumFetches(); len(got) != 1 || got[0] != "18905" {
		t.Errorf("album fetches = %v, want the release the song call named", got)
	}

	after, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.MusicID != himegotoID || after.AlbumID != 18905 {
		t.Errorf("file ids = %d/%d, want the chosen identity", after.MusicID, after.AlbumID)
	}
	if after.Album != "ひめごと*クライシスターズ" {
		t.Errorf("album = %q, want the chosen release", after.Album)
	}
	if after.Year != 2003 || after.Track != 2 || after.Disc != 1 || after.Label != "Lantis" {
		t.Errorf("release = %d/%d/%d/%q, want the chosen release's values",
			after.Year, after.Track, after.Disc, after.Label)
	}
	// The file's own names survive: only the edition was chosen.
	if after.Title != "My Own Spelling" {
		t.Errorf("title = %q — the file's own was overwritten", after.Title)
	}
	if strings.Join(after.Artists, "; ") != himegotoCast {
		t.Errorf("artists = %v — the file's own were overwritten", after.Artists)
	}

	// Picking the same track again is the same answer, not a second edition.
	again, err := ApplyChoice(context.Background(), h.client, after, himegotoID)
	if err != nil {
		t.Fatalf("second ApplyChoice: %v", err)
	}
	if again.AlbumID != 18905 || again.Track != 2 {
		t.Errorf("second credit = %+v, want the same release and position", again)
	}
}

// TestApplyChoiceRefusesWhenTheCatalogueWillNotAnswer: a file half moved onto a
// new recording — the id rewritten, the old album left behind — is worse than
// one nobody touched, so the error reaches the page and the file stays as it was.
func TestApplyChoiceRefusesWhenTheCatalogueWillNotAnswer(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.song = `{"code":400,"msg":"nope"}`

	path := h.flac(t, "wrong-edition.flac", wrongEditionTags("My Own Spelling"))
	before := fileBytes(t, path)
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ApplyChoice(context.Background(), h.client, info, himegotoID); err == nil {
		t.Fatal("a catalogue that would not answer the song call was treated as a match")
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("the file was written despite the choice not being resolved")
	}
}

// TestApplyAlbumGivesEachFileItsOwnTrackOnTheChosenAlbum is the multi-select
// action: same release for the whole selection, and each file keeps the number
// its own track has there. The other edition is in the search answer and is
// listed first, so a candidate that is not filtered by release first would win
// the score and put the file back on the wrong edition.
func TestApplyAlbumGivesEachFileItsOwnTrackOnTheChosenAlbum(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = twoEditionsReply
	h.cat.album = albumReply

	momiji := h.flac(t, "momiji.flac", wrongEditionTags(himegotoTitle))
	kaede := h.flac(t, "kaede.flac", wrongEditionTags(kaedeTitle))

	choice := AlbumChoice{ID: 18905, Name: "ひめごと*クライシスターズ"}
	want := []struct {
		path  string
		id    int64
		track int
	}{
		{momiji, himegotoID, 2},
		{kaede, kaedeID, 3},
	}
	for _, w := range want {
		info, err := tag.Inspect(w.path)
		if err != nil {
			t.Fatal(err)
		}
		credit, err := ApplyAlbum(context.Background(), h.client, info, choice)
		if err != nil {
			t.Fatalf("%s: ApplyAlbum: %v", w.path, err)
		}
		if credit.MusicID != w.id {
			t.Errorf("%s: matched id %d, want its own track %d", w.path, credit.MusicID, w.id)
		}
		if credit.Track != w.track {
			t.Errorf("%s: track = %d, want %d — its own place on the album",
				w.path, credit.Track, w.track)
		}

		after, err := tag.Inspect(w.path)
		if err != nil {
			t.Fatal(err)
		}
		if after.MusicID != w.id || after.AlbumID != 18905 {
			t.Errorf("%s: file ids = %d/%d, want the chosen release's track",
				w.path, after.MusicID, after.AlbumID)
		}
		if after.Album != "ひめごと*クライシスターズ" {
			t.Errorf("%s: album = %q, want the chosen release", w.path, after.Album)
		}
		if after.Year != 2003 || after.Track != w.track || after.Disc != 1 || after.Label != "Lantis" {
			t.Errorf("%s: release = %d/%d/%d/%q, want the album's values",
				w.path, after.Year, after.Track, after.Disc, after.Label)
		}
	}

	if got := h.cat.searches(); len(got) == 0 {
		t.Error("no search was made for the chosen album")
	}
	if got := h.cat.albumFetches(); len(got) != 1 || got[0] != "18905" {
		t.Errorf("album fetches = %v, want the chosen album resolved once", got)
	}
}

// TestApplyAlbumResolvesTheAlbumByIdWhenThePageHasNoName: the page sends what
// it showed, but a caller with only the id must still work — the album call
// names the release and the search is made for that name.
func TestApplyAlbumResolvesTheAlbumByIdWhenThePageHasNoName(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = twoEditionsReply
	h.cat.album = albumReply

	path := h.flac(t, "momiji.flac", wrongEditionTags(himegotoTitle))
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}

	credit, err := ApplyAlbum(context.Background(), h.client, info, AlbumChoice{ID: 18905})
	if err != nil {
		t.Fatalf("ApplyAlbum: %v", err)
	}
	if credit.MusicID != himegotoID || credit.AlbumID != 18905 || credit.Track != 2 {
		t.Errorf("credit = %+v, want the file's own track on the chosen album", credit)
	}
	if got := h.cat.albumFetches(); len(got) == 0 || got[0] != "18905" {
		t.Errorf("album fetches = %v, want the chosen album looked up by id", got)
	}
}

// TestApplyAlbumFallsBackToTheAlbumName: a catalogue answer that names no album
// id is compared by the album's name, normalised the way a tagger's spelling
// differs from the page's.
func TestApplyAlbumFallsBackToTheAlbumName(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	// No album ids in the search answer, so the name is the only evidence of
	// which release a candidate is on. The per-song answer then turns the chosen
	// track into its release id, which is what the position is read from.
	h.cat.search = searchReply
	h.cat.song = songReply
	h.cat.album = albumReply

	path := h.flac(t, "momiji.flac", wrongEditionTags(himegotoTitle))
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}

	credit, err := ApplyAlbum(context.Background(), h.client, info, AlbumChoice{Name: "ひめごと*クライシスターズ"})
	if err != nil {
		t.Fatalf("ApplyAlbum: %v", err)
	}
	if credit.MusicID != himegotoID || credit.Album != "ひめごと*クライシスターズ" {
		t.Errorf("credit = %+v, want the file matched through the album's name", credit)
	}
}

// TestApplyAlbumRefusesWithoutEvidence: the release is chosen but the file's own
// track on it is not, so the file is left exactly as it was and the row says why.
func TestApplyAlbumRefusesWithoutEvidence(t *testing.T) {
	cases := []struct {
		name   string
		search string
		title  string
	}{
		{
			// Nothing on the chosen album shares a title with the file.
			name: "no candidate on the album",
			search: `{"code":200,"result":{"songs":[
			 {"id":900001,"name":"Something Else Entirely",
			  "artists":[{"name":"高野麻里佳"}],
			  "album":{"id":213858,"name":"ひめごと*クライシスターズ"},"duration":214253}]}}`,
			title: himegotoTitle,
		},
		{
			// A different recording of the same song: the title matches but the
			// version marker does not, so writing it would move the file to the
			// wrong recording.
			name:   "a different version only",
			search: twoEditionsReply,
			title:  "ひめごと*クライシスターズ(Live ver.)",
		},
		{
			// Two entries on the chosen release that the catalogue's metadata
			// cannot tell apart: the release is settled and the track is not.
			name: "two alike entries on the album",
			search: `{"code":200,"result":{"songs":[
			 {"id":4719,"name":"ひめごと*クライシスターズ(もみじver.)",
			  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
			  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253},
			 {"id":4720,"name":"ひめごと*クライシスターズ(もみじver.)",
			  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
			  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253}]}}`,
			title: himegotoTitle,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, store.LyricsEmbed)
			h.cat.search = c.search
			h.cat.album = albumReply

			path := h.flac(t, "track.flac", wrongEditionTags(c.title))
			before := fileBytes(t, path)
			info, err := tag.Inspect(path)
			if err != nil {
				t.Fatal(err)
			}

			_, err = ApplyAlbum(context.Background(), h.client, info,
				AlbumChoice{ID: 18905, Name: "ひめごと*クライシスターズ"})
			if err == nil {
				t.Fatal("a file with no confident track on the album was written")
			}
			if !strings.Contains(err.Error(), "no confident match on ひめごと*クライシスターズ") {
				t.Errorf("error = %v, want it to say which album had no match", err)
			}
			if !equalBytes(before, fileBytes(t, path)) {
				t.Error("the file was written despite there being no confident match")
			}
		})
	}
}

// TestCreditReviewRowCarriesAlbumIDs: the review row is the page's work queue,
// and the multi-select action is built from the album ids of its candidates.
// A row parked without them could not be written onto an album at all.
func TestCreditReviewRowCarriesAlbumIDs(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	// Only the other recording of the song, on one known release: the match is
	// found but not confident, so the row stops with the candidate.
	h.cat.search = `{"code":200,"result":{"songs":[
	 {"id":2008994720,"name":"ひめごと*クライシスターズ(かえでver.)",
	  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
	  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253}]}}`
	proc := h.creditProcessor()

	path := h.flac(t, "review.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path})

	if res.State != job.Review {
		t.Fatalf("state = %v (%s), want review", res.State, res.Reason)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("candidates = %d, want the one the search offered", len(res.Candidates))
	}
	if got := res.Candidates[0].AlbumID; got != 18905 {
		t.Errorf("candidate album id = %d, want the release it sits on", got)
	}
}

// TestTieOnTheCreditPathParksTheRow is the user's actual failure, made
// repeatable: two releases score the same, and the programme may not pick one.
// The row stops with both candidates, whose album ids are what the page's album
// action is made from, and the file is untouched.
func TestTieOnTheCreditPathParksTheRow(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = tieReply
	proc := h.creditProcessor()

	path := h.flac(t, "tie.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	before := fileBytes(t, path)
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path})

	if res.State != job.Review {
		t.Fatalf("state = %v (%s), want review", res.State, res.Reason)
	}
	if res.Reason != tieReason {
		t.Errorf("reason = %q, want %q", res.Reason, tieReason)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("candidates = %d, want both releases", len(res.Candidates))
	}
	albums := map[int64]bool{}
	for _, c := range res.Candidates {
		albums[c.AlbumID] = true
	}
	if !albums[18905] || !albums[213858] {
		t.Errorf("candidate album ids = %v, want both releases so the page can offer them", albums)
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("a tie was written onto the file")
	}
	if got := h.cat.albumFetches(); len(got) != 0 {
		t.Errorf("album fetched for a tie: %v", got)
	}
}

// TestCreditTieFromTheAlbumSearchParksTheRow is the same rule on the other
// search the credit batch makes: the file names its album, so the batch asks
// about the album, and two editions answer alike. It must stop there too — that
// search is the one the bad file took, because its own album tag sent it looking
// for the release it already was on.
func TestCreditTieFromTheAlbumSearchParksTheRow(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = tieReply
	proc := h.creditProcessor()

	path := h.flac(t, "tie.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
		Album:   "ひめごと*クライシスターズ",
	})
	before := fileBytes(t, path)
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path})

	if res.State != job.Review || res.Reason != tieReason {
		t.Fatalf("state = %v (%q), want review/%q", res.State, res.Reason, tieReason)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("candidates = %d, want both releases", len(res.Candidates))
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("a tie was written onto the file")
	}
}

// TestTieOnTheLyricsPathWritesNothing is the same rule on the other processor:
// the lyrics path must not fetch lyrics for a file it cannot settle, because
// the id and the album being written are the very thing the user is about to
// choose — and the lyrics will be fetched for the choice they make.
func TestTieOnTheLyricsPathWritesNothing(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = tieReply

	path := h.flac(t, "tie.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	before := fileBytes(t, path)
	res := run(t, h, &job.Item{ID: "a", Path: path, Name: path})

	if res.State != job.Review {
		t.Fatalf("state = %v (%s), want review", res.State, res.Reason)
	}
	if res.Reason != tieReason {
		t.Errorf("reason = %q, want %q", res.Reason, tieReason)
	}
	if len(res.Candidates) != 2 {
		t.Errorf("candidates = %d, want both releases", len(res.Candidates))
	}
	if res.Lyrics != "" {
		t.Errorf("lyrics = %q, want no write", res.Lyrics)
	}
	if got := h.cat.fetches(); len(got) != 0 {
		t.Errorf("lyrics were fetched for an unsettled release: %v", got)
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("a tie was written onto the file")
	}
}

// customQueryReply answers a hand-typed search: a song whose title is the query.
const customQueryReply = `{"code":200,"result":{"songs":[
 {"id":777,"name":"Custom Words","artists":[{"name":"Someone Else"}],
  "album":{"id":99,"name":"An Album"},"duration":200000}]}}`

// TestSuggestSearchesTheQueryTheUserTyped covers the "search other keywords"
// box: the typed string is the title of the search, the file's artist credit
// stays on it, and the answer is pooled — so asking the same thing again is free
// and the next batch over that song may use it.
func TestSuggestSearchesTheQueryTheUserTyped(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = customQueryReply
	s := NewSearcher()

	path := h.flac(t, himegotoName, &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}

	sug, err := s.Suggest(context.Background(), h.client, info, himegotoName, "Custom Words")
	if err != nil {
		t.Fatalf("Suggest: %v", err)
	}
	if len(sug.Candidates) != 1 || sug.Candidates[0].MusicID != 777 {
		t.Fatalf("candidates = %+v, want the song the typed query found", sug.Candidates)
	}
	got := h.cat.searches()
	if len(got) != 1 {
		t.Fatalf("searches = %q, want one for the typed query", got)
	}
	// The typed string is the title and the file's lead artist stays on it: the
	// catalogue's index expects a credit beside a title.
	if got[0] != "高野麻里佳 Custom Words" {
		t.Errorf("keyword = %q, want the query as the title with the file's artist", got[0])
	}

	// The same query again costs no request: it is the same pool.
	if _, err := s.Suggest(context.Background(), h.client, info, himegotoName, "Custom Words"); err != nil {
		t.Fatal(err)
	}
	if got := h.cat.searches(); len(got) != 1 {
		t.Errorf("a repeated query searched again: %q", got)
	}

	// An empty query is the file's own, which is what Match asks for.
	h.cat.search = searchReply
	sug, err = s.Suggest(context.Background(), h.client, info, himegotoName, "")
	if err != nil {
		t.Fatalf("Suggest with no query: %v", err)
	}
	if sug.Best != himegotoID {
		t.Errorf("best = %d, want the file's own song (%d)", sug.Best, himegotoID)
	}
	got = h.cat.searches()
	if len(got) != 2 || !strings.HasPrefix(got[1], "高野麻里佳 ") {
		t.Errorf("searches = %q, want the second one built from the file's tags", got)
	}

	// Match is the same search with the tags' query, and it is answered from the
	// pool the previous call left behind.
	if _, err := s.Match(context.Background(), h.client, info, himegotoName); err != nil {
		t.Fatalf("Match: %v", err)
	}
	if got := h.cat.searches(); len(got) != 2 {
		t.Errorf("Match searched again: %q", got)
	}
}

// The quick mode is the page's answer to a row the batch would otherwise park:
// the first candidate is written instead of a question being asked. These tests
// pin both halves of that trade — what it writes, and what it deliberately still
// refuses to write.

// TestQuickModeWritesTheFirstCandidateOfATie: two editions of one recording score
// the same. With the switch off the row stops (see
// TestTieOnTheCreditPathParksTheRow); with it on the entry the page would have
// listed on top is written, and the row says which release it took.
func TestQuickModeWritesTheFirstCandidateOfATie(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = tieReply
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "tie.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path, Fast: true})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done: the quick mode writes instead of asking", res.State, res.Reason)
	}
	if res.MusicID != 111 {
		t.Errorf("music id = %d, want the first candidate (111)", res.MusicID)
	}

	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.MusicID != 111 {
		t.Errorf("written id = %d, want the first candidate", info.MusicID)
	}
	if info.AlbumID != 18905 || info.Album != "ひめごと*クライシスターズ" {
		t.Errorf("written album = %d %q, want the first candidate's release", info.AlbumID, info.Album)
	}
	// The release's own facts come from the album call, which is what every
	// other write here does; the quick mode only skips the question.
	if info.Year != 2003 || info.Label != "Lantis" {
		t.Errorf("written year/label = %d %q, want the album's", info.Year, info.Label)
	}
}

// TestQuickModeWritesTheFirstCandidateOfAnAlbumSearchTie is the same rule on the
// other search the batch makes: the file names its album, so the batch asks the
// album first, and two editions answer alike. This is the search the wrongly
// tagged file took, because its own album tag sent it looking for the release it
// already was on.
func TestQuickModeWritesTheFirstCandidateOfAnAlbumSearchTie(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = tieReply
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "tie.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
		Album:   "ひめごと*クライシスターズ",
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path, Fast: true})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	if res.MusicID != 111 {
		t.Errorf("music id = %d, want the first candidate (111)", res.MusicID)
	}
	info, err := tag.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.AlbumID != 18905 {
		t.Errorf("written album id = %d, want the first candidate's release", info.AlbumID)
	}
}

// TestQuickModeTakesTheFirstCandidateWhenTheMatchIsNotConfident: the row that
// was not sure at all — the title only partially matches — is the other half of
// what the page used to stop on. The quick mode writes the first candidate here
// too, which is the trade the switch is: an answer now, corrected later with
// overwrite if it is the wrong one.
func TestQuickModeTakesTheFirstCandidateWhenTheMatchIsNotConfident(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	// The base recording, not the version the file is: the suffix does not
	// match, so the batch refuses on its own (see the "version suffix" case in
	// lyric.Decide) and offers the candidate.
	h.cat.search = `{"code":200,"result":{"songCount":1,"songs":[
	 {"id":2008993850,"name":"ひめごと*クライシスターズ",
	  "artists":[{"name":"高野麻里佳"},{"name":"石原夏織"},{"name":"金元寿子"},{"name":"津田美波"}],
	  "album":{"id":18905,"name":"ひめごと*クライシスターズ"},"duration":214253}]}}`
	h.cat.album = albumReply
	proc := h.creditProcessor()

	path := h.flac(t, "unsure.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path, Fast: true})

	if res.State != job.Done {
		t.Fatalf("state = %v (%s), want done", res.State, res.Reason)
	}
	if res.MusicID != 2008993850 {
		t.Errorf("music id = %d, want the first candidate", res.MusicID)
	}
	if got := h.cat.albumFetches(); len(got) == 0 {
		t.Error("the release was never looked up, so the row would have no album")
	}
}

// TestQuickModeStillParksARowWithNothingToOffer: the switch is not "write
// anything". A search that offered no candidate sharing the title has nothing to
// take, and the row still stops — writing the top hit of an unrelated search
// would be a wrong song, not a wrong edition.
func TestQuickModeStillParksARowWithNothingToOffer(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = `{"code":200,"result":{"songCount":0,"songs":[]}}`
	proc := h.creditProcessor()

	path := h.flac(t, "nothing.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	before := fileBytes(t, path)
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path, Fast: true})

	if res.State != job.Review {
		t.Fatalf("state = %v (%s), want review: there was nothing to write", res.State, res.Reason)
	}
	if len(res.Candidates) != 0 {
		t.Errorf("candidates = %d, want none", len(res.Candidates))
	}
	if !equalBytes(before, fileBytes(t, path)) {
		t.Error("a row with no candidate was written anyway")
	}
}

// TestQuickModeOffRestoresTheQuestion: turning the switch back off is the
// documented way to get the choice box back, so the same tie must park again —
// it is the page, not a stored decision, that decides this.
func TestQuickModeOffRestoresTheQuestion(t *testing.T) {
	h := newHarness(t, store.LyricsEmbed)
	h.cat.search = tieReply
	proc := h.creditProcessor()

	path := h.flac(t, "tie.flac", &tag.Tags{
		Title:   himegotoTitle,
		Artists: strings.Split(himegotoCast, "; "),
	})
	res := runWith(t, proc, &job.Item{ID: "a", Path: path, Name: path, Fast: false})

	if res.State != job.Review || res.Reason != tieReason {
		t.Fatalf("state = %v (%q), want review/%q", res.State, res.Reason, tieReason)
	}
	if len(res.Candidates) != 2 {
		t.Errorf("candidates = %d, want both releases offered again", len(res.Candidates))
	}
}

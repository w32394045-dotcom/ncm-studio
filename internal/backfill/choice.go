package backfill

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"ncm-studio/internal/lyric"
	"ncm-studio/internal/tag"
)

// The two writes behind the "fill in the tags" page's choice flow: one file
// moved onto the track a person picked, and a whole selection placed on one
// album, each file on its own track there.
//
// They are the only writes in this program that may replace what a file already
// carries; see tag.Credit.Replace. Every other write fills a gap, because a
// search result is a guess. These are not guesses: a person looked at the
// releases and answered.

// AlbumChoice is the release a selection is being written onto: the catalogue's
// id when the page has one, and the name it showed.
type AlbumChoice struct {
	ID   int64
	Name string
}

// albumSearchLimit is how many results one album search asks for.
//
// One request answers for the whole selection, so the pool has to be as wide as
// the release is long: a boxed set or a symphony in twelve movements would
// otherwise have its later tracks cut off, and a file whose own track is not in
// the pool has no number to be written.
const albumSearchLimit = 50

// ApplyChoice writes one catalogue track's identity onto one file, replacing
// whatever edition the file already carried.
//
// It is what the page does with the candidate a person tapped: the recording,
// the release and this track's place on it are written as given, not filled
// around what the file says. The choice names the recording; the release comes
// from the catalogue's own answer, because a page that only sends the song id
// still means the album that song is on, and the album call is where the name,
// the date, the label and the position are known.
//
// A file left half moved onto an edition — the new song id, the old album —
// would be worse than one nobody touched, so a catalogue that will not answer
// is an error the page shows on the row. Title and artists keep the fill-only
// rule: choosing a release does not correct the user's spelling of a name.
func ApplyChoice(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, musicID int64) (*tag.Credit, error) {
	if musicID <= 0 {
		return nil, errors.New("no track was chosen")
	}
	credit, err := releaseCredit(ctx, client, musicID)
	if err != nil {
		return nil, err
	}
	// The point of the choice: the edition goes in as given.
	credit.Replace = true
	if err := tag.SetCredit(info.Path, credit, nil); err != nil {
		return nil, fmt.Errorf("write tags: %w", err)
	}
	return &credit, nil
}

// ApplyAlbum writes one file's own track on a chosen album.
//
// It is what the page does with a selection and one album, once per file. A
// folder of twelve movements is twelve different tracks on one release: the
// album is the user's answer, and this finds the file's place on it by the same
// evidence every match is made with — title, artist credit and length — so each
// file gets its own number rather than the first one's, and a recording that
// also exists on another edition cannot be matched there.
//
// Every file is written with Replace, because the user picked this release for
// the whole selection. A file whose own track is not on it with confidence is
// left exactly as it was, and the caller is told why.
func ApplyAlbum(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, choice AlbumChoice) (*tag.Credit, error) {
	if choice.ID == 0 && strings.TrimSpace(choice.Name) == "" {
		return nil, errors.New("no album was chosen")
	}
	pool, err := albumPool(ctx, client, info, choice)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(info.Path)
	q := queryFor(info, name)
	d := lyric.Decide(q, pool, info.Duration, lyric.LooksInstrumental(name, info.Title))
	if !d.Found || !d.Auto || d.Tie {
		// A tie here is two entries on the chosen album that the catalogue's
		// metadata cannot tell apart: the release is settled and the track is
		// not, so nothing is written. See the tie rule in Processor.
		return nil, fmt.Errorf("no confident match on %s", albumLabel(choice))
	}

	credit := tag.Credit{
		MusicID: d.Best.MusicID,
		AlbumID: choice.ID,
		Album:   strings.TrimSpace(choice.Name),
		Year:    d.Best.Year,
		Replace: true,
	}
	if credit.AlbumID == 0 {
		credit.AlbumID = d.Best.AlbumID
	}
	if credit.AlbumID == 0 {
		// Neither the page nor the search answer names the release id. One
		// per-song call turns the chosen recording into its release, and the
		// position and the date come with it.
		full, err := releaseCredit(ctx, client, credit.MusicID)
		if err != nil {
			return nil, err
		}
		credit = full
		if chosen := strings.TrimSpace(choice.Name); chosen != "" {
			credit.Album = chosen
		}
		credit.Replace = true
	} else {
		album, err := client.Album(ctx, credit.AlbumID)
		if err != nil {
			return nil, fmt.Errorf("look up album %d: %w", credit.AlbumID, err)
		}
		if album == nil {
			return nil, fmt.Errorf("the catalogue has no album %d", credit.AlbumID)
		}
		credit.AlbumID = album.ID
		if album.Name != "" {
			credit.Album = album.Name
		}
		if album.Year != 0 {
			credit.Year = album.Year
		}
		credit.Label = album.Label
		// The position is the whole point of choosing the album: without it
		// the file would keep the other edition's number, so an album that
		// does not place this track is a reason to leave the file alone.
		t, ok := album.Tracks[credit.MusicID]
		if !ok || t.No == 0 {
			return nil, fmt.Errorf("%s does not list this track", albumLabel(choice))
		}
		credit.Track, credit.Disc = t.No, t.Disc
	}
	if err := tag.SetCredit(info.Path, credit, nil); err != nil {
		return nil, fmt.Errorf("write tags: %w", err)
	}
	return &credit, nil
}

// releaseCredit builds a credit for one catalogue track from the catalogue's own
// answer: the release the track sits on, and that release's name, date, label
// and the track's position on it.
//
// Every field is written as given by the caller, so a catalogue that will not
// say which release a track belongs to is an error rather than a half-filled
// write: moving a file's id onto a new recording while leaving the old edition's
// album and number behind is worse than leaving the file alone.
func releaseCredit(ctx context.Context, client *lyric.Client, musicID int64) (tag.Credit, error) {
	s, err := client.Song(ctx, musicID)
	if err != nil {
		return tag.Credit{}, fmt.Errorf("look up track %d: %w", musicID, err)
	}
	if s == nil || s.AlbumID == 0 {
		return tag.Credit{}, fmt.Errorf("the catalogue named no release for track %d", musicID)
	}
	album, err := client.Album(ctx, s.AlbumID)
	if err != nil {
		return tag.Credit{}, fmt.Errorf("look up album %d: %w", s.AlbumID, err)
	}
	if album == nil {
		return tag.Credit{}, fmt.Errorf("the catalogue has no album %d", s.AlbumID)
	}
	credit := tag.Credit{
		MusicID: musicID,
		AlbumID: album.ID,
		Album:   album.Name,
		Year:    album.Year,
		Label:   album.Label,
	}
	if credit.AlbumID == 0 {
		credit.AlbumID = s.AlbumID
	}
	if t, ok := album.Tracks[musicID]; ok {
		credit.Track, credit.Disc = t.No, t.Disc
	} else {
		// The track list is not always there — the older album endpoint can
		// answer without one — and the per-song answer still knows where this
		// track sits.
		credit.Track, credit.Disc = s.Track, s.Disc
	}
	if credit.Year == 0 {
		credit.Year = s.Year
	}
	if strings.TrimSpace(credit.Label) == "" {
		credit.Label = s.Label
	}
	return credit, nil
}

// albumPool returns the candidates the catalogue offers for the chosen release.
//
// The search is the one the tag batch makes for a folder: the album's name with
// the file's artists, because the search endpoint matches both, and using the
// same keyword means the batch's own cached answer is what a chosen album is
// resolved from. When that search does not name the album — the page had no
// name, or the catalogue spells it differently — the album is looked up by its
// id and searched for under the catalogue's own name.
//
// The answer is narrowed to the chosen release: ids are compared when both sides
// state one, and the normalised names only when a side has no id, so a recording
// that also sits on another edition cannot score its way in.
func albumPool(ctx context.Context, client *lyric.Client, info *tag.AudioInfo, choice AlbumChoice) ([]lyric.Candidate, error) {
	if name := strings.TrimSpace(choice.Name); name != "" {
		cands, err := client.Search(ctx, albumKeyword(name, info.Artists), albumSearchLimit)
		if err != nil {
			if choice.ID == 0 {
				return nil, fmt.Errorf("search album %q: %w", name, err)
			}
			// The id can name the album on its own; see below.
		} else if keep := onAlbum(cands, choice); len(keep) > 0 {
			return keep, nil
		}
	}
	if choice.ID == 0 {
		return nil, nil
	}
	album, err := client.Album(ctx, choice.ID)
	if err != nil {
		return nil, fmt.Errorf("look up album %d: %w", choice.ID, err)
	}
	if album == nil || strings.TrimSpace(album.Name) == "" {
		return nil, nil
	}
	cands, err := client.Search(ctx, albumKeyword(album.Name, info.Artists), albumSearchLimit)
	if err != nil {
		return nil, fmt.Errorf("search album %q: %w", album.Name, err)
	}
	return onAlbum(cands, AlbumChoice{ID: choice.ID, Name: album.Name}), nil
}

// albumKeyword is the search string for one release: its name with the artists
// that made it. It is shared with the tag batch's album search so that both ask
// the same question and one cached answer serves them both.
func albumKeyword(name string, artists []string) string {
	parts := make([]string, 0, len(artists)+1)
	parts = append(parts, strings.TrimSpace(name))
	for _, a := range artists {
		if a = strings.TrimSpace(a); a != "" {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}

// onAlbum keeps the candidates the catalogue places on the chosen release.
func onAlbum(cands []lyric.Candidate, choice AlbumChoice) []lyric.Candidate {
	out := make([]lyric.Candidate, 0, len(cands))
	for _, c := range cands {
		var on bool
		switch {
		case choice.ID != 0 && c.AlbumID != 0:
			on = c.AlbumID == choice.ID
		case choice.Name != "":
			// One side has no id to compare, so the name is the only evidence
			// that this is the chosen release; see sameAlbumName.
			on = sameAlbumName(c.Album, choice.Name)
		}
		if on {
			out = append(out, c)
		}
	}
	return out
}

// sameAlbumName reports whether two names are the same album, allowing for the
// spelling differences a name collects in the wild. It is the fallback for a
// search answer that carries no album id.
func sameAlbumName(a, b string) bool {
	fa, fb := foldName(a), foldName(b)
	return fa != "" && fa == fb
}

// foldName reduces a name to its letters and digits, folding case and the
// full-width forms a Japanese tagger may have used — the same reading of "the
// same name" the rest of this package applies to titles.
func foldName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0 // full-width ASCII
		case r == 0x3000:
			r = ' ' // ideographic space
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// albumLabel names a choice in a message a user reads, preferring the name it
// was shown over the id nobody sees.
func albumLabel(choice AlbumChoice) string {
	if name := strings.TrimSpace(choice.Name); name != "" {
		return name
	}
	return fmt.Sprintf("album %d", choice.ID)
}

package tag

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// otherEditionTags is a file that is fully tagged as an edition the user does
// not own: every field a Replace write may change already holds a value, so a
// fill has nothing to do and a replace has everything to do.
func otherEditionTags() *Tags {
	return &Tags{
		Title:   "My Own Spelling",
		Artists: []string{"My Own Artist"},
		Album:   "The Other Edition",
		Year:    1999,
		Track:   11,
		Disc:    2,
		Label:   "Some Other Label",
		MusicID: 1111,
		AlbumID: 2222,
	}
}

// chosenEdition is what a person picked: the same recording on the release this
// library actually holds.
func chosenEdition() Credit {
	return Credit{
		MusicID: 3333,
		AlbumID: 4444,
		Album:   "The Right Edition",
		Year:    2003,
		Track:   7,
		Disc:    1,
		Label:   "Right Label",
		Replace: true,
	}
}

// TestSetCreditReplaceOverwritesTheEdition is the one write a search result is
// allowed to make: a person chose this release, so the recording, the album and
// the rest of the release's description replace the wrong edition's values. The
// title and the artist credit stay the file's own — choosing a release is not a
// correction of the user's spelling.
func TestSetCreditReplaceOverwritesTheEdition(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, otherEditionTags(), audioPayload()[:4096])

			if err := SetCredit(path, chosenEdition(), nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}

			after, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if after.MusicID != 3333 || after.AlbumID != 4444 {
				t.Errorf("ids = %d/%d, want the chosen recording and release",
					after.MusicID, after.AlbumID)
			}
			if after.Album != "The Right Edition" {
				t.Errorf("album = %q, want the chosen release", after.Album)
			}
			if after.Year != 2003 || after.Track != 7 || after.Disc != 1 || after.Label != "Right Label" {
				t.Errorf("release = %d/%d/%d/%q, want the chosen release's values",
					after.Year, after.Track, after.Disc, after.Label)
			}
			if after.Title != "My Own Spelling" {
				t.Errorf("title = %q — the file's own was overwritten", after.Title)
			}
			if strings.Join(after.Artists, ", ") != "My Own Artist" {
				t.Errorf("artists = %v — the file's own were overwritten", after.Artists)
			}
		})
	}
}

// TestSetCreditWithoutReplaceOnlyFills is the other half: the same credit with
// the flag clear is the old fill-only write, and it must leave every value the
// file already carries alone. The song id is the exception the field always had,
// because it names the recording and a confirmed match rewrites it either way.
func TestSetCreditWithoutReplaceOnlyFills(t *testing.T) {
	credit := chosenEdition()
	credit.Replace = false

	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, otherEditionTags(), audioPayload()[:4096])

			if err := SetCredit(path, credit, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}

			after, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if after.MusicID != 3333 {
				t.Errorf("music id = %d, want the match's (the id names the recording)", after.MusicID)
			}
			if after.AlbumID != 2222 {
				t.Errorf("album id = %d — a fill overwrote the file's own", after.AlbumID)
			}
			if after.Album != "The Other Edition" {
				t.Errorf("album = %q — a fill overwrote the file's own", after.Album)
			}
			if after.Year != 1999 || after.Track != 11 || after.Disc != 2 || after.Label != "Some Other Label" {
				t.Errorf("release = %d/%d/%d/%q — a fill overwrote the file's own values",
					after.Year, after.Track, after.Disc, after.Label)
			}
			if after.Title != "My Own Spelling" || strings.Join(after.Artists, ", ") != "My Own Artist" {
				t.Errorf("identity = %q/%v — a fill overwrote the file's own",
					after.Title, after.Artists)
			}
		})
	}
}

// TestSetCreditWithoutReplaceLeavesAFullyTaggedFileByteIdentical pins what the
// fill-only writer did before Replace existed: offered a credit that names only
// what the file already says, it must not copy the track at all.
func TestSetCreditWithoutReplaceLeavesAFullyTaggedFileByteIdentical(t *testing.T) {
	tags := &Tags{
		Title:   "Danza Kuduro",
		Artists: []string{"Lucenzo"},
		Album:   "Ritmo Do Brasil",
		Year:    2010,
		Track:   1,
		Disc:    1,
		Label:   "Some Label",
		AlbumID: 2222,
	}
	// No song id: the credit is the batch's answer for a file that is missing
	// nothing else, and there is nothing for a fill to write.
	credit := Credit{
		AlbumID: 2222,
		Album:   "Ritmo Do Brasil",
		Year:    2010,
		Track:   1,
		Disc:    1,
		Label:   "Some Label",
	}

	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, tags, audioPayload()[:4096])
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			if err := SetCredit(path, credit, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Error("a fill with nothing to fill rewrote the file")
			}
		})
	}
}

// TestReplaceCreditIsAlwaysADeliberateWrite pins the boundary of the emptiness
// guard. A credit that says nothing at all is refused, because the rewrite would
// copy the whole track to change nothing. A Replace credit is the user's own
// instruction to write the file, so it is not refused there; what actually lands
// is still decided field by field by the writers.
func TestReplaceCreditIsAlwaysADeliberateWrite(t *testing.T) {
	path := flacFixture(t, sampleTags(), audioPayload()[:512])

	if err := SetCredit(path, Credit{}, nil); err == nil {
		t.Fatal("an empty credit was accepted")
	}
	if err := SetCredit(path, Credit{Replace: true}, nil); err != nil {
		t.Fatalf("a deliberate replace write was refused: %v", err)
	}
}

package backfill

import (
	"os"
	"path/filepath"
	"testing"

	"ncm-studio/internal/job"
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
	}, nil)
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
	}, []string{"album"})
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
	res, err = writeCreditFields(after, tag.Credit{MusicID: 99, Album: "Only This"}, []string{"album"})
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

// TestCreditFieldsKeepsWhatWasAskedFor is the request side of the same rule.
func TestCreditFieldsKeepsWhatWasAskedFor(t *testing.T) {
	c := tag.Credit{MusicID: 1, Title: "T", Artists: []string{"A"}, Album: "Al"}

	got := creditFields(c, nil)
	if got.MusicID != c.MusicID || got.Title != c.Title || got.Album != c.Album || len(got.Artists) != 1 {
		t.Errorf("no fields = %+v, want the whole credit", got)
	}
	got = creditFields(c, []string{"ID", "album"})
	if got.MusicID != 1 || got.Album != "Al" || got.Title != "" || len(got.Artists) != 0 {
		t.Errorf("id+album = %+v, want only those two", got)
	}
	got = creditFields(c, []string{"artist"})
	if got.MusicID != 0 || got.Title != "" || got.Album != "" || len(got.Artists) != 1 {
		t.Errorf("artist = %+v, want only the artists", got)
	}
}

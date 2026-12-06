package tag

import (
	"bytes"
	"os"
	"testing"
)

// TestEntriesRoundTrip is the manual editor's contract: read what the file says,
// write what a person typed, and nothing else changes.
func TestEntriesRoundTrip(t *testing.T) {
	audio := audioPayload()

	t.Run("flac", func(t *testing.T) {
		path := flacFixture(t, &Tags{
			Title:     "Old Title",
			Artists:   []string{"First", "Second"},
			Album:     "Old Album",
			Year:      2003,
			Cover:     bytes.Repeat([]byte("COVER"), 100),
			CoverMIME: "image/jpeg",
		}, audio)

		format, entries, err := Entries(path)
		if err != nil {
			t.Fatal(err)
		}
		if format != FormatFLAC {
			t.Errorf("format = %q, want flac", format)
		}
		if !hasEntry(entries, "TITLE", "Old Title") {
			t.Fatalf("entries = %+v, want the title the fixture wrote", entries)
		}
		// A repeated key is one entry per value, which is how a multi-artist
		// credit is stored; the editor has to see both rows.
		if countKey(entries, "ARTIST") != 2 {
			t.Errorf("artist entries = %d, want 2", countKey(entries, "ARTIST"))
		}

		fpBefore, err := AudioFingerprint(path)
		if err != nil {
			t.Fatal(err)
		}
		want := []Entry{
			{Key: "TITLE", Value: "New Title"},
			{Key: "ARTIST", Value: "Someone"},
			{Key: "COMPOSER", Value: "A Composer"},
		}
		if err := SetEntries(path, want); err != nil {
			t.Fatalf("SetEntries: %v", err)
		}

		_, after, err := Entries(path)
		if err != nil {
			t.Fatal(err)
		}
		if !hasEntry(after, "TITLE", "New Title") {
			t.Errorf("title was not replaced: %+v", after)
		}
		if !hasEntry(after, "COMPOSER", "A Composer") {
			t.Errorf("a key the form added was not written: %+v", after)
		}
		if hasEntry(after, "ALBUM", "Old Album") {
			t.Errorf("an entry the form no longer lists survived: %+v", after)
		}
		fpAfter, err := AudioFingerprint(path)
		if err != nil {
			t.Fatal(err)
		}
		if fpAfter != fpBefore {
			t.Error("the audio payload changed")
		}
		if art, err := ReadCover(path); err != nil || art == nil {
			t.Errorf("the cover was not carried through: %v", err)
		}
	})

	t.Run("mp3", func(t *testing.T) {
		path := mp3Fixture(t, &Tags{
			Title:     "Old Title",
			Artists:   []string{"An Artist"},
			Album:     "Old Album",
			Lyrics:    "[00:01.00]line",
			Cover:     bytes.Repeat([]byte("COVER"), 100),
			CoverMIME: "image/jpeg",
		}, audio)

		format, entries, err := Entries(path)
		if err != nil {
			t.Fatal(err)
		}
		if format != FormatMP3 {
			t.Errorf("format = %q, want mp3", format)
		}
		if !hasEntry(entries, frameTitle, "Old Title") {
			t.Fatalf("entries = %+v, want the title frame", entries)
		}

		fpBefore, err := AudioFingerprint(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := SetEntries(path, []Entry{
			{Key: frameTitle, Value: "New Title"},
			{Key: "TCOM", Value: "A Composer"},
			{Key: "MY_FIELD", Value: "custom value"},
		}); err != nil {
			t.Fatalf("SetEntries: %v", err)
		}

		_, after, err := Entries(path)
		if err != nil {
			t.Fatal(err)
		}
		if !hasEntry(after, frameTitle, "New Title") {
			t.Errorf("title frame was not replaced: %+v", after)
		}
		if !hasEntry(after, "TCOM", "A Composer") {
			t.Errorf("a text frame the form added was not written: %+v", after)
		}
		if !hasEntry(after, "MY_FIELD", "custom value") {
			t.Errorf("an unknown key was not written as user text: %+v", after)
		}
		if hasEntry(after, frameAlbum, "Old Album") {
			t.Errorf("a frame the form no longer lists survived: %+v", after)
		}
		if art, err := ReadCover(path); err != nil || art == nil {
			t.Errorf("the cover frame was not carried through: %v", err)
		}
		if fpAfter, err := AudioFingerprint(path); err != nil || fpAfter != fpBefore {
			t.Error("the audio payload changed")
		}
	})
}

// TestSetEntriesRemovesAnEmptiedField: the form's way of deleting a tag is to
// empty it, and the writer must honour that rather than keep the old value.
func TestSetEntriesRemovesAnEmptiedField(t *testing.T) {
	audio := audioPayload()
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{Title: "Keep", Album: "Drop"}, audio)

			entries := []Entry{{Key: "TITLE", Value: "Keep"}, {Key: "ALBUM", Value: ""}}
			// The FLAC key and the MP3 frame have to name the same field, so
			// the fixture's own spelling of the key is used here.
			if name == "mp3" {
				entries[0].Key, entries[1].Key = frameTitle, frameAlbum
			}
			if err := SetEntries(path, entries); err != nil {
				t.Fatalf("SetEntries: %v", err)
			}
			_, after, err := Entries(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range after {
				if e.Value == "Drop" {
					t.Errorf("an emptied field was kept: %+v", after)
				}
			}
		})
	}
}

// TestSetEntriesRejectsWhatItCannotAddress: an empty key or one carrying the
// separator would write a block that cannot be read back.
func TestSetEntriesRejectsWhatItCannotAddress(t *testing.T) {
	path := flacFixture(t, &Tags{Title: "Old"}, audioPayload())
	if err := SetEntries(path, []Entry{
		{Key: "A=B", Value: "bad"},
		{Key: "", Value: "also bad"},
		{Key: "TITLE", Value: "Good"},
	}); err != nil {
		t.Fatalf("SetEntries: %v", err)
	}
	_, entries, err := Entries(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Value != "Good" {
		t.Errorf("entries = %+v, want only the addressable one", entries)
	}
}

func hasEntry(entries []Entry, key, value string) bool {
	for _, e := range entries {
		if e.Key == key && e.Value == value {
			return true
		}
	}
	return false
}

func countKey(entries []Entry, key string) int {
	n := 0
	for _, e := range entries {
		if e.Key == key {
			n++
		}
	}
	return n
}

var _ = os.FileMode(0)

package tag

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The release's own description — year, track number, disc number and label —
// is the part of a track's metadata that comes from the album rather than from
// the recording. Every one of the four is optional, so the failures worth
// testing for are a value that is silently dropped on the way in or out, and a
// value the file already carried being replaced by a catalogue guess.

// catalogueCredit is what a successful album lookup contributes to a match:
// every one of the four fields, plus the album id the release is known by.
func catalogueCredit() Credit {
	return Credit{
		MusicID: 1461530,
		AlbumID: 987654,
		Title:   "The Four Seasons",
		Artists: []string{"Anne-Sophie Mutter"},
		Album:   "Vivaldi: Die vier Jahreszeiten",
		Year:    1984,
		Track:   3,
		Disc:    1,
		Label:   "EMI Classics",
	}
}

// assertCatalogue checks the four fields a file reports, which is the only
// place a caller sees them.
func assertCatalogue(t *testing.T, path string, year, track, disc int, label string) {
	t.Helper()
	info, err := Inspect(path)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Year != year {
		t.Errorf("Year = %d, want %d", info.Year, year)
	}
	if info.Track != track {
		t.Errorf("Track = %d, want %d", info.Track, track)
	}
	if info.Disc != disc {
		t.Errorf("Disc = %d, want %d", info.Disc, disc)
	}
	if info.Label != label {
		t.Errorf("Label = %q, want %q", info.Label, label)
	}
}

// TestSetCreditWritesTheCatalogueFields is the FLAC and MP3 round trip: the
// writer has to store all four under the container's own spelling, Inspect has
// to read them back, and the title the file already carried must survive
// untouched, because this is the same write that fills a missing name.
func TestSetCreditWritesTheCatalogueFields(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{Title: "My Own Title"}, audioPayload()[:2048])
			credit := catalogueCredit()

			if err := SetCredit(path, credit, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}

			assertCatalogue(t, path, credit.Year, credit.Track, credit.Disc, credit.Label)
			info, err := Inspect(path)
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if info.Title != "My Own Title" {
				t.Errorf("Title = %q — the file's own was replaced", info.Title)
			}
			if info.MusicID != credit.MusicID {
				t.Errorf("MusicID = %d, want %d", info.MusicID, credit.MusicID)
			}
			if info.AlbumID != credit.AlbumID {
				t.Errorf("AlbumID = %d, want %d", info.AlbumID, credit.AlbumID)
			}
			// Nothing left to fill means the next pass may skip the rewrite.
			if credit.Fills(info) {
				t.Error("the credit still claims to fill something after the write")
			}
		})
	}
}

// TestCatalogueFieldsUseTheContractKeys pins the storage spellings themselves,
// which the round trip above cannot: the reader is deliberately tolerant of
// several spellings, so reading a value back does not prove which one was
// written.
func TestCatalogueFieldsUseTheContractKeys(t *testing.T) {
	tags := &Tags{Title: "Track", Year: 2003, Track: 7, Disc: 2, Label: "Domino"}

	flacData := BuildFLACMetadata(&FLACSource{StreamInfo: testStreamInfo()}, tags)
	for key, want := range map[string]string{
		"DATE":        "2003",
		"TRACKNUMBER": "7",
		"DISCNUMBER":  "2",
		"LABEL":       "Domino",
	} {
		got, ok := vorbisValueForTest(t, flacData, key)
		if !ok {
			t.Errorf("FLAC %s was not written", key)
			continue
		}
		if got != want {
			t.Errorf("FLAC %s = %q, want %q", key, got, want)
		}
	}

	frames := parseID3Frames(t, BuildID3v2(tags))
	for id, want := range map[string]string{
		"TYER": "2003",
		"TRCK": "7",
		"TPOS": "2",
		"TPUB": "Domino",
	} {
		bodies := frames[id]
		if len(bodies) != 1 {
			t.Errorf("ID3 %s frames = %d, want 1", id, len(bodies))
			continue
		}
		if got := decodeUTF16(t, bodies[0][1:]); got != want {
			t.Errorf("ID3 %s = %q, want %q", id, got, want)
		}
	}
}

// TestCatalogueValuesOutOfRangeAreSkipped covers the sanity rule on the write
// side: a value the reader would refuse is not written in the first place, so
// a file never carries a key whose value it would report as unknown.
func TestCatalogueValuesOutOfRangeAreSkipped(t *testing.T) {
	for _, tc := range []struct {
		name string
		tags *Tags
	}{
		{"before 1900", &Tags{Title: "T", Year: 1899}},
		{"far future", &Tags{Title: "T", Year: maxReleaseYear() + 1}},
		{"negative", &Tags{Title: "T", Year: -1}},
		{"track too large", &Tags{Title: "T", Track: 1000}},
		{"disc zero", &Tags{Title: "T", Disc: 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flacData := BuildFLACMetadata(&FLACSource{StreamInfo: testStreamInfo()}, tc.tags)
			for _, key := range []string{"DATE", "TRACKNUMBER", "DISCNUMBER", "LABEL"} {
				if v, ok := vorbisValueForTest(t, flacData, key); ok {
					t.Errorf("FLAC %s = %q, want no key at all", key, v)
				}
			}
			frames := parseID3Frames(t, BuildID3v2(tc.tags))
			for _, id := range []string{"TYER", "TRCK", "TPOS", "TPUB"} {
				if len(frames[id]) != 0 {
					t.Errorf("ID3 %s = %q, want no frame", id, decodeTextFrame(frames[id][0]))
				}
			}
		})
	}
}

// TestSetCreditLeavesTheFilesOwnCatalogueFieldsAlone is the one-way rule: a
// value the file already carries belongs to its owner, however confident the
// catalogue is. The whole file has to stay byte-identical, or a backfill over
// a finished library would copy every track again to say nothing.
func TestSetCreditLeavesTheFilesOwnCatalogueFieldsAlone(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{
				Title:   "Track of My Own",
				AlbumID: 555,
				Year:    1991,
				Track:   2,
				Disc:    1,
				Label:   "Original Label",
			}, audioPayload()[:2048])

			// The fixture proves the decrypt writers stored the four; the
			// credit below then has to leave them exactly as they are.
			assertCatalogue(t, path, 1991, 2, 1, "Original Label")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			// A credit that disagrees about every one of them and agrees only
			// on the title, which is what the write guard needs to see.
			if err := SetCredit(path, Credit{
				Title:   "Track of My Own",
				AlbumID: 999,
				Year:    2003,
				Track:   9,
				Disc:    3,
				Label:   "Another Label",
			}, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}

			assertCatalogue(t, path, 1991, 2, 1, "Original Label")
			info, err := Inspect(path)
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if info.AlbumID != 555 {
				t.Errorf("AlbumID = %d — the file's own was replaced", info.AlbumID)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Error("a credit that had nothing to fill rewrote the file")
			}
		})
	}
}

// flacWithCommentEntries writes a minimal FLAC whose comment block holds the
// given entries verbatim, so a test can reproduce what another tagger wrote
// rather than what this package would write.
func flacWithCommentEntries(t *testing.T, entries ...string) string {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("fLaC")
	if err := writeBlock(&buf, blockStreamInfo, make([]byte, 34), false); err != nil {
		t.Fatal(err)
	}
	c := &vorbisComments{vendor: "reference libFLAC 1.4.3"}
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("fixture entry %q has no separator", entry)
		}
		c.entries = append(c.entries, vorbisEntry{key: key, value: value})
	}
	if err := writeBlock(&buf, blockVorbisComment, c.marshal(), true); err != nil {
		t.Fatal(err)
	}
	buf.Write(audioPayload()[:512])

	path := filepath.Join(t.TempDir(), "track.flac")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// mp3WithRawFrames writes an MP3 whose v2.3 tag holds exactly the given
// frames, for the same reason.
func mp3WithRawFrames(t *testing.T, frames ...id3Frame) string {
	t.Helper()
	var body []byte
	for _, fr := range frames {
		body = appendFrame(body, fr, id3v2Version)
	}
	body = append(body, make([]byte, id3v2Padding)...)
	tag := []byte{'I', 'D', '3', id3v2Version, 0, 0}
	tag = appendSynchsafe(tag, uint32(len(body)))
	tag = append(tag, body...)

	path := filepath.Join(t.TempDir(), "track.mp3")
	if err := os.WriteFile(path, append(tag, audioPayload()[:512]...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestInspectReadsCatalogueFieldsTolerantly covers the spellings other taggers
// leave behind: a date is usually a whole day, a position often carries the
// disc's total, and older writers used shorter key names.
func TestInspectReadsCatalogueFieldsTolerantly(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []string
		year    int
		track   int
		disc    int
		label   string
	}{
		{
			name:    "contract keys",
			entries: []string{"DATE=2003", "TRACKNUMBER=7", "DISCNUMBER=2", "LABEL=Domino"},
			year:    2003, track: 7, disc: 2, label: "Domino",
		},
		{
			name:    "full ISO date",
			entries: []string{"DATE=2003-07-31"},
			year:    2003,
		},
		{
			name:    "date with a time",
			entries: []string{"DATE=2003-07-31 08:00:00"},
			year:    2003,
		},
		{
			name:    "number over a total",
			entries: []string{"TRACKNUMBER=3/11", "DISCNUMBER=2/2"},
			track:   3, disc: 2,
		},
		{
			name:    "older spellings",
			entries: []string{"YEAR=1999", "TRACK=5", "ORGANIZATION=EMI"},
			year:    1999, track: 5, label: "EMI",
		},
		{
			name:    "unreadable values",
			entries: []string{"DATE=not a date", "TRACKNUMBER=side A", "DISCNUMBER=?"},
		},
		{
			name:    "out of range",
			entries: []string{"DATE=9999", "TRACKNUMBER=0", "DISCNUMBER=-2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := flacWithCommentEntries(t, tc.entries...)
			assertCatalogue(t, path, tc.year, tc.track, tc.disc, tc.label)
		})
	}
}

// TestSetCreditTreatsTheOlderSpellingsAsTheFilesOwn is the fill side of the
// same tolerance: a file carrying YEAR, TRACK or ORGANIZATION is not missing
// the year, the position or the label, and must not be given the modern key
// beside the old one.
func TestSetCreditTreatsTheOlderSpellingsAsTheFilesOwn(t *testing.T) {
	path := flacWithCommentEntries(t, "YEAR=1991", "TRACK=2", "ORGANIZATION=EMI")
	if err := SetCredit(path, Credit{
		Title: "T",
		Year:  2003,
		Track: 9,
		Label: "Another Label",
	}, nil); err != nil {
		t.Fatalf("SetCredit: %v", err)
	}

	assertCatalogue(t, path, 1991, 2, 0, "EMI")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DATE", "TRACKNUMBER", "LABEL"} {
		if v, ok := vorbisValueForTest(t, data, key); ok {
			t.Errorf("%s = %q was written beside the spelling the file already had", key, v)
		}
	}
}

// TestInspectReadsV24RecordingTime covers the date spelling a 2.4 tagger
// writes: TDRC instead of TYER. This package never writes it, but it has to be
// read, or a file touched by a 2.4 tool would show no year until something
// rewrote it.
func TestInspectReadsV24RecordingTime(t *testing.T) {
	utf8Frame := func(id, value string) []byte {
		body := append([]byte{3}, value...) // 3 = UTF-8
		return v24Frame(id, [2]byte{}, body)
	}

	body := utf8Frame("TDRC", "2003-07-31")
	body = append(body, utf8Frame("TRCK", "3/11")...)
	body = append(body, utf8Frame("TPOS", "2/2")...)
	body = append(body, utf8Frame("TPUB", "Domino")...)
	path := filepath.Join(t.TempDir(), "track.mp3")
	if err := os.WriteFile(path, append(v24Tag(0, body), audioPayload()[:512]...), 0o644); err != nil {
		t.Fatal(err)
	}
	assertCatalogue(t, path, 2003, 3, 2, "Domino")

	// TYER wins when a tag carries both: it is the frame this package writes,
	// and a tagger that left TDRC beside it did not mean to replace it.
	body = utf8Frame("TDRC", "2003-07-31")
	body = append(body, utf8Frame("TYER", "1999")...)
	both := filepath.Join(t.TempDir(), "both.mp3")
	if err := os.WriteFile(both, append(v24Tag(0, body), audioPayload()[:512]...), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(both)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Year != 1999 {
		t.Errorf("Year = %d, want TYER's 1999", info.Year)
	}

	// A year the file already carries under the 2.4 name is its own too: a
	// fill must not add TYER beside it and leave two spellings disagreeing.
	if err := SetCredit(path, Credit{Title: "T", Year: 1984}, nil); err != nil {
		t.Fatalf("SetCredit: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(framesIn(t, data)["TYER"]); got != 0 {
		t.Errorf("TYER frames = %d — a year was written beside the file's own TDRC", got)
	}
	assertCatalogue(t, path, 2003, 3, 2, "Domino")
}

// TestCatalogueFieldsSurviveTheOtherWriters guards the rewrites that rebuild
// the metadata around something else — a new cover, a set of lyrics. The
// release's description lives in the same block or frame list and must not be
// a casualty of either.
func TestCatalogueFieldsSurviveTheOtherWriters(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{
				Title:     "Track",
				Year:      2003,
				Track:     4,
				Disc:      1,
				Label:     "Domino",
				Cover:     []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3, 4},
				CoverMIME: "image/jpeg",
			}, audioPayload()[:4096])

			if err := SetCover(path, []byte{0xFF, 0xD8, 0xFF, 0xE0, 9, 9, 9, 9}, "image/jpeg", nil); err != nil {
				t.Fatalf("SetCover: %v", err)
			}
			assertCatalogue(t, path, 2003, 4, 1, "Domino")

			if err := SetLyrics(path, Lyrics{Merged: "[00:01.000]words\n"}, Credit{}, nil); err != nil {
				t.Fatalf("SetLyrics: %v", err)
			}
			assertCatalogue(t, path, 2003, 4, 1, "Domino")
		})
	}
}

// TestUnreadableCatalogueValuesAreRepaired pins the other half of the fill
// rule. A stored value Inspect reports as unknown is not a value the file
// carries: Credit.Fills asks for it, so a writer that refused to replace it
// would make every pass rewrite the file to change nothing.
func TestUnreadableCatalogueValuesAreRepaired(t *testing.T) {
	paths := map[string]string{
		"flac": flacWithCommentEntries(t, "DATE=9999", "TRACKNUMBER=0",
			"DISCNUMBER=x", "LABEL="),
		"mp3": mp3WithRawFrames(t,
			id3Frame{ID: frameYear, Body: textFrame("9999")},
			id3Frame{ID: frameTrack, Body: textFrame("0")},
			id3Frame{ID: frameDisc, Body: textFrame("x")},
			id3Frame{ID: framePublisher, Body: textFrame("")},
		),
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			credit := Credit{MusicID: 1, Year: 2003, Track: 5, Disc: 2, Label: "Domino"}

			before, err := Inspect(path)
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if before.Year != 0 || before.Track != 0 || before.Disc != 0 || before.Label != "" {
				t.Fatalf("the fixture does not read as unreadable: year=%d track=%d disc=%d label=%q",
					before.Year, before.Track, before.Disc, before.Label)
			}
			if !credit.Fills(before) {
				t.Fatal("the credit was not seen as fillable")
			}

			if err := SetCredit(path, credit, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}
			assertCatalogue(t, path, 2003, 5, 2, "Domino")

			after, err := Inspect(path)
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if credit.Fills(after) {
				t.Error("the credit still claims a gap after the write")
			}
		})
	}
}

// TestSetCreditWritesACatalogueOnlyCredit is the info page's batch: the user
// ticks only the year, the label or the album id, the credit is filtered to
// those fields, and the write still has to happen rather than being refused as
// "nothing to write".
func TestSetCreditWritesACatalogueOnlyCredit(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name+"/year", func(t *testing.T) {
			path := build(t, &Tags{Title: "Track"}, audioPayload()[:1024])
			if err := SetCredit(path, Credit{Year: 2003}, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}
			assertCatalogue(t, path, 2003, 0, 0, "")
		})
		t.Run(name+"/label", func(t *testing.T) {
			path := build(t, &Tags{Title: "Track"}, audioPayload()[:1024])
			if err := SetCredit(path, Credit{Label: "Domino"}, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}
			assertCatalogue(t, path, 0, 0, 0, "Domino")
		})
		t.Run(name+"/album-id", func(t *testing.T) {
			path := build(t, &Tags{Title: "Track"}, audioPayload()[:1024])
			if err := SetCredit(path, Credit{AlbumID: 77}, nil); err != nil {
				t.Fatalf("SetCredit: %v", err)
			}
			info, err := Inspect(path)
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if info.AlbumID != 77 {
				t.Errorf("AlbumID = %d, want 77", info.AlbumID)
			}
		})
	}
}

// TestSetCreditRefusesACreditWithNothingWritable is the other side of the same
// guard: a credit whose only values are ones the writers would skip still says
// nothing, and the refusal happens before the file is touched.
func TestSetCreditRefusesACreditWithNothingWritable(t *testing.T) {
	for name, credit := range map[string]Credit{
		"empty":              {},
		"year out of range":  {Year: 9999},
		"track out of range": {Track: 1000},
		"disc out of range":  {Disc: -1},
		"blank label":        {Label: "   "},
		"zero album id":      {AlbumID: 0},
	} {
		t.Run(name, func(t *testing.T) {
			path := flacFixture(t, &Tags{Title: "Track"}, audioPayload()[:512])
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			writeErr := SetCredit(path, credit, nil)
			if writeErr == nil {
				t.Fatal("SetCredit accepted a credit that says nothing")
			}
			if !strings.Contains(writeErr.Error(), "nothing to write") {
				t.Errorf("error = %q, want the nothing-to-write refusal", writeErr)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Error("a refused credit modified the file")
			}
		})
	}
}

// TestSetLyricsStillNeedsSomethingToSay guards the other guard: a catalogue-only
// credit must not make an empty timeline writable, because the lyrics writer
// still has no lyrics to write and that is a different refusal.
func TestSetLyricsStillNeedsSomethingToSay(t *testing.T) {
	path := flacFixture(t, &Tags{Title: "Track"}, audioPayload()[:512])
	err := SetLyrics(path, Lyrics{}, Credit{Year: 2003, Label: "Domino"}, nil)
	if err == nil || !strings.Contains(err.Error(), "no lyrics to write") {
		t.Errorf("error = %v, want the no-lyrics-to-write refusal", err)
	}
}

// TestCreditFillsTheCatalogueFields pins the predicate the backfill decides
// with: each value counts on its own, a zero in the credit means "not known",
// and a value no writer would accept is not a gap at all.
func TestCreditFillsTheCatalogueFields(t *testing.T) {
	credit := Credit{AlbumID: 77, Year: 2003, Track: 3, Disc: 1, Label: "Domino"}

	if !credit.Fills(&AudioInfo{}) {
		t.Error("a credit carrying all five was not seen as fillable against an empty file")
	}
	if credit.Fills(&AudioInfo{AlbumID: 77, Year: 2003, Track: 3, Disc: 1, Label: "Domino"}) {
		t.Error("a file that already carries them was seen as missing them")
	}
	// Only values the credit carries count; a zero never means "clear it".
	if (Credit{MusicID: 1}).Fills(&AudioInfo{}) {
		t.Error("a credit that carries nothing was seen as fillable")
	}
	// A value no writer would accept is not a gap either, or Fills would ask
	// forever for a fill that cannot happen.
	if (Credit{Year: 9999}).Fills(&AudioInfo{}) {
		t.Error("an out-of-range year was treated as something to fill")
	}
	if (Credit{Track: 1000, Disc: -1}).Fills(&AudioInfo{}) {
		t.Error("out-of-range positions were treated as something to fill")
	}
	if !(Credit{Label: "Domino"}).Fills(&AudioInfo{}) {
		t.Error("a label alone was not seen as something to fill")
	}
	if (Credit{Label: "Domino"}).Fills(&AudioInfo{Label: "Other"}) {
		t.Error("a file that already has a label was seen as missing one")
	}
	if (Credit{Label: "   "}).Fills(&AudioInfo{}) {
		t.Error("a blank label was treated as something to fill")
	}
}

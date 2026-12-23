package tag

import (
	"bytes"
	"strings"
	"testing"
)

// valueOf returns the single value stored under key, or "" when there is none
// or more than one.
func valueOf(entries []Entry, key string) string {
	var got []string
	for _, e := range entries {
		if strings.EqualFold(e.Key, key) {
			got = append(got, e.Value)
		}
	}
	if len(got) != 1 {
		return ""
	}
	return got[0]
}

// The contract of the album repair: the release-level credit (ALBUMARTIST /
// TPE2) becomes the catalogue's album artist on every file, while the track's
// own ARTIST list, the album's name, its date and its disc number — values the
// file already carries — are left exactly as they were. The audio and the
// cover must survive too.
func TestSetAlbumCreditReplacesOnlyTheAlbumArtist(t *testing.T) {
	audio := audioPayload()
	cover := bytes.Repeat([]byte("COVER"), 200)

	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{
				Title:       "Playing Love",
				Artists:     []string{"马友友", "Ennio Morricone", "Roma Sinfonietta"},
				AlbumArtist: "马友友,Ennio Morricone,Roma Sinfonietta",
				Album:       "Yo-Yo Ma Plays Ennio Morricone",
				Year:        2010,
				Track:       7,
				Disc:        1,
				Cover:       cover,
				CoverMIME:   "image/jpeg",
				MusicID:     1698069,
				AlbumID:     172240,
			}, audio)
			before, err := AudioFingerprint(path)
			if err != nil {
				t.Fatal(err)
			}
			was, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}

			// The catalogue's release-level credit differs from the per-track
			// list, and the other fields the credit carries differ from the
			// file's own: the repair must take the artist and keep the rest.
			changed, err := SetAlbumCredit(path, AlbumCredit{
				Artist: "马友友",
				Album:  "A Different Release Name",
				Year:   1999,
				Disc:   4,
			})
			if err != nil {
				t.Fatalf("SetAlbumCredit: %v", err)
			}
			if !changed {
				t.Fatal("changed = false, want true")
			}

			info, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.AlbumArtist != "马友友" {
				t.Errorf("AlbumArtist = %q, want 马友友", info.AlbumArtist)
			}
			if strings.Join(info.Artists, "|") != strings.Join(was.Artists, "|") {
				t.Errorf("track Artists = %q, want %q untouched", info.Artists, was.Artists)
			}
			if info.Title != "Playing Love" || info.Album != "Yo-Yo Ma Plays Ennio Morricone" {
				t.Errorf("title/album = %q/%q, want them untouched", info.Title, info.Album)
			}
			if info.Year != 2010 || info.Disc != 1 || info.Track != 7 {
				t.Errorf("year/disc/track = %d/%d/%d, want 2010/1/7", info.Year, info.Disc, info.Track)
			}
			if !info.HasCover {
				t.Error("cover was lost")
			}

			after, err := AudioFingerprint(path)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Error("audio fingerprint changed")
			}

			// Exactly one album-artist row: the old per-track list must not
			// survive beside the canonical one.
			_, entries, err := Entries(path)
			if err != nil {
				t.Fatal(err)
			}
			key := "ALBUMARTIST"
			if info.Format == FormatMP3 {
				key = frameAlbumArtist
			}
			if n := countKey(entries, key); n != 1 {
				t.Errorf("%s entries = %d, want 1", key, n)
			}
			if got := valueOf(entries, key); got != "马友友" {
				t.Errorf("%s = %q, want 马友友", key, got)
			}

			// A second pass changes nothing and reports it, so a library can be
			// normalised again without being rewritten.
			changed, err = SetAlbumCredit(path, AlbumCredit{Artist: "马友友", Album: "A Different Release Name", Year: 1999, Disc: 4})
			if err != nil || changed {
				t.Errorf("second call changed=%v err=%v, want false, nil", changed, err)
			}
		})
	}
}

// Missing release-level fields are filled from the album credit; a repeat of
// the same call is then a no-op.
func TestSetAlbumCreditFillsWhatIsMissing(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{Title: "Untitled Track", Artists: []string{"Some Artist"}}, audioPayload())
			changed, err := SetAlbumCredit(path, AlbumCredit{
				Artist: "阿知波大輔, 桶狭間ありさ",
				Album:  "TVアニメ『お兄ちゃんはおしまい！』オリジナルサウンドトラック",
				Year:   2023,
				Disc:   1,
			})
			if err != nil {
				t.Fatalf("SetAlbumCredit: %v", err)
			}
			if !changed {
				t.Fatal("changed = false, want true for a file with no album fields")
			}
			info, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.AlbumArtist != "阿知波大輔, 桶狭間ありさ" {
				t.Errorf("AlbumArtist = %q", info.AlbumArtist)
			}
			if info.Album != "TVアニメ『お兄ちゃんはおしまい！』オリジナルサウンドトラック" || info.Year != 2023 || info.Disc != 1 {
				t.Errorf("album/year/disc = %q/%d/%d, want filled", info.Album, info.Year, info.Disc)
			}
			if len(info.Artists) != 1 || info.Artists[0] != "Some Artist" {
				t.Errorf("Artists = %q, want the track's own credit", info.Artists)
			}
			changed, err = SetAlbumCredit(path, AlbumCredit{
				Artist: "阿知波大輔, 桶狭間ありさ",
				Album:  "TVアニメ『お兄ちゃんはおしまい！』オリジナルサウンドトラック",
				Year:   2023,
				Disc:   1,
			})
			if err != nil || changed {
				t.Errorf("second call changed=%v err=%v, want false, nil", changed, err)
			}
		})
	}
}

func TestSetAlbumCreditRefusesAnEmptyArtist(t *testing.T) {
	path := flacFixture(t, &Tags{Title: "T", AlbumArtist: "Wrong"}, audioPayload())
	before, _ := AudioFingerprint(path)
	if changed, err := SetAlbumCredit(path, AlbumCredit{Artist: "   "}); err != ErrNoAlbumArtist || changed {
		t.Fatalf("changed=%v err=%v, want false, ErrNoAlbumArtist", changed, err)
	}
	after, _ := AudioFingerprint(path)
	if before != after {
		t.Error("a refused call rewrote the file")
	}
}

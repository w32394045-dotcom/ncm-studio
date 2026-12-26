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

// Moving a track onto another release replaces the fields that follow from
// that move in a single rewrite, in both containers: the album id, the album
// artist, the album name, year, label, track and disc. The track's own
// identity, its lyrics, its artwork and every byte of audio stay; a second
// call changes nothing.
func TestSetAlbumMembershipMovesTheReleaseInOneRewrite(t *testing.T) {
	audio := audioPayload()
	cover := bytes.Repeat([]byte("COVER"), 200)

	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{
				Title:       "A Song",
				Artists:     []string{"Soloist", "Orchestra"},
				AlbumArtist: "Old Album Artist",
				Album:       "Old Album",
				Year:        2001,
				Track:       9,
				Disc:        2,
				Label:       "Old Label",
				Lyrics:      "[00:00.00] keep these words",
				Cover:       cover,
				CoverMIME:   "image/jpeg",
				MusicID:     555,
				AlbumID:     111,
			}, audio)
			before, err := AudioFingerprint(path)
			if err != nil {
				t.Fatal(err)
			}
			was, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}

			changed, err := SetAlbumMembership(path, AlbumMembership{
				AlbumID: 777,
				Artist:  "New Album Artist",
				Album:   "New Album",
				Year:    2024,
				Label:   "New Label",
				Track:   3,
				Disc:    1,
			})
			if err != nil {
				t.Fatalf("SetAlbumMembership: %v", err)
			}
			if !changed {
				t.Fatal("changed = false, want true")
			}

			info, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.AlbumID != 777 || info.AlbumArtist != "New Album Artist" || info.Album != "New Album" ||
				info.Year != 2024 || info.Label != "New Label" || info.Track != 3 || info.Disc != 1 {
				t.Errorf("release fields = id %d, artist %q, album %q, year %d, label %q, track %d, disc %d",
					info.AlbumID, info.AlbumArtist, info.Album, info.Year, info.Label, info.Track, info.Disc)
			}
			if info.Title != was.Title || info.MusicID != was.MusicID || info.Format != was.Format {
				t.Errorf("track identity changed: %+v, was %+v", info, was)
			}
			if strings.Join(info.Artists, "|") != strings.Join(was.Artists, "|") {
				t.Errorf("track Artists = %q, want %q untouched", info.Artists, was.Artists)
			}
			if info.Lyrics.Merged != was.Lyrics.Merged {
				t.Errorf("lyrics = %q, want %q untouched", info.Lyrics.Merged, was.Lyrics.Merged)
			}
			if !info.HasCover {
				t.Error("the cover was lost")
			}
			after, err := AudioFingerprint(path)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Error("audio fingerprint changed")
			}

			_, entries, err := Entries(path)
			if err != nil {
				t.Fatal(err)
			}
			keys := map[string]string{"ALBUMARTIST": "New Album Artist", "ALBUM": "New Album", "DATE": "2024",
				"LABEL": "New Label", "NETEASE_ALBUM_ID": "777"}
			if info.Format == FormatMP3 {
				keys = map[string]string{frameAlbumArtist: "New Album Artist", frameAlbum: "New Album", frameYear: "2024",
					framePublisher: "New Label", "NETEASE_ALBUM_ID": "777"}
			}
			for key, want := range keys {
				if n := countKey(entries, key); n != 1 {
					t.Errorf("%s entries = %d, want exactly 1", key, n)
				}
				if got := valueOf(entries, key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			// The alternative spellings of a replaced field must not survive
			// beside the canonical one.
			old := []string{"YEAR", "TRACK", "ORGANIZATION"}
			if info.Format == FormatMP3 {
				old = []string{frameRecordingTime}
			}
			for _, key := range old {
				if n := countKey(entries, key); n != 0 {
					t.Errorf("stale %s entries = %d, want 0", key, n)
				}
			}

			// The same values a second time are a no-op.
			changed, err = SetAlbumMembership(path, AlbumMembership{
				AlbumID: 777, Artist: "New Album Artist", Album: "New Album",
				Year: 2024, Label: "New Label", Track: 3, Disc: 1,
			})
			if err != nil || changed {
				t.Errorf("second call changed=%v err=%v, want false, nil", changed, err)
			}
		})
	}
}

// A value the caller does not know is left alone, never cleared; only the id
// and album artist are required for a move.
func TestSetAlbumMembershipLeavesUnknownFieldsAlone(t *testing.T) {
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{
				Title: "T", Artists: []string{"A"}, AlbumArtist: "Old", Album: "Keep Me",
				Year: 1999, Track: 4, Disc: 2, Label: "Keep Label", AlbumID: 111,
			}, audioPayload())
			changed, err := SetAlbumMembership(path, AlbumMembership{AlbumID: 222, Artist: "New"})
			if err != nil || !changed {
				t.Fatalf("changed=%v err=%v, want true, nil", changed, err)
			}
			info, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.AlbumID != 222 || info.AlbumArtist != "New" {
				t.Errorf("id/artist = %d/%q, want 222/New", info.AlbumID, info.AlbumArtist)
			}
			if info.Album != "Keep Me" || info.Year != 1999 || info.Track != 4 || info.Disc != 2 || info.Label != "Keep Label" {
				t.Errorf("fields the caller did not know were changed: %+v", info)
			}
		})
	}
}

func TestSetAlbumMembershipRefusesInvalidMoves(t *testing.T) {
	path := flacFixture(t, &Tags{Title: "T", AlbumArtist: "Old", AlbumID: 111}, audioPayload())
	before, _ := AudioFingerprint(path)
	if changed, err := SetAlbumMembership(path, AlbumMembership{AlbumID: 0, Artist: "X"}); err != ErrNoAlbumID || changed {
		t.Errorf("no album id: changed=%v err=%v, want false, ErrNoAlbumID", changed, err)
	}
	if changed, err := SetAlbumMembership(path, AlbumMembership{AlbumID: 222, Artist: "   "}); err != ErrNoAlbumArtist || changed {
		t.Errorf("empty artist: changed=%v err=%v, want false, ErrNoAlbumArtist", changed, err)
	}
	after, _ := AudioFingerprint(path)
	if before != after {
		t.Error("a refused call rewrote the file")
	}
}

// The opt-in half of a move: when the caller supplies the target track's
// identity, the same single rewrite also replaces the song id, title, ARTIST
// list and the parallel artist ids. Omitting them (the tests above) leaves all
// four alone.
func TestSetAlbumMembershipAlignsTrackIdentityWhenGiven(t *testing.T) {
	audio := audioPayload()
	cover := bytes.Repeat([]byte("COVER"), 200)
	for name, build := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := build(t, &Tags{
				Title:       "Old Title",
				Artists:     []string{"Old Single Artist"},
				ArtistIDs:   []int64{77},
				AlbumArtist: "Old Album Artist",
				Album:       "Old Album",
				Year:        2001,
				Track:       9,
				Disc:        2,
				Label:       "Old Label",
				Lyrics:      "[00:00.00] keep these words",
				Cover:       cover,
				CoverMIME:   "image/jpeg",
				MusicID:     555,
				AlbumID:     111,
			}, audio)
			before, err := AudioFingerprint(path)
			if err != nil {
				t.Fatal(err)
			}
			was, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}

			move := AlbumMembership{
				AlbumID:   777,
				Artist:    "New Album Artist",
				Album:     "New Album",
				Year:      2024,
				Label:     "New Label",
				Track:     6,
				Disc:      1,
				MusicID:   888,
				Title:     "New Title",
				Artists:   []string{"Orchestra", "Conductor", "Composer"},
				ArtistIDs: []int64{101, 102, 103},
			}
			changed, err := SetAlbumMembership(path, move)
			if err != nil {
				t.Fatalf("SetAlbumMembership: %v", err)
			}
			if !changed {
				t.Fatal("changed = false, want true")
			}

			info, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.MusicID != 888 || info.Title != "New Title" {
				t.Errorf("identity = id %d title %q, want 888 / New Title", info.MusicID, info.Title)
			}
			if len(info.ArtistIDs) != 3 || info.ArtistIDs[0] != 101 || info.ArtistIDs[1] != 102 || info.ArtistIDs[2] != 103 {
				t.Errorf("ArtistIDs = %v, want [101 102 103]", info.ArtistIDs)
			}
			if info.AlbumID != 777 || info.AlbumArtist != "New Album Artist" || info.Album != "New Album" ||
				info.Year != 2024 || info.Label != "New Label" || info.Track != 6 || info.Disc != 1 {
				t.Errorf("release fields not moved: %+v", info)
			}
			if info.Lyrics.Merged != was.Lyrics.Merged || !info.HasCover {
				t.Errorf("lyrics or cover changed: lyrics=%q cover=%v", info.Lyrics.Merged, info.HasCover)
			}
			after, err := AudioFingerprint(path)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Error("audio fingerprint changed")
			}

			_, entries, err := Entries(path)
			if err != nil {
				t.Fatal(err)
			}
			titleKey := "TITLE"
			if info.Format == FormatMP3 {
				titleKey = frameTitle
			}
			if got := countKey(entries, titleKey); got != 1 || valueOf(entries, titleKey) != "New Title" {
				t.Errorf("%s = %d / %q, want one New Title", titleKey, got, valueOf(entries, titleKey))
			}
			if got := valueOf(entries, "NETEASE_MUSIC_ID"); got != "888" {
				t.Errorf("NETEASE_MUSIC_ID = %q, want 888", got)
			}
			if got := valueOf(entries, "NETEASE_ARTIST_IDS"); got != "101,102,103" {
				t.Errorf("NETEASE_ARTIST_IDS = %q, want 101,102,103", got)
			}
			if info.Format == FormatMP3 {
				if got := countKey(entries, frameArtists); got != 1 {
					t.Errorf("TPE1 entries = %d, want one joined frame", got)
				}
				if got := valueOf(entries, frameArtists); got != "Orchestra, Conductor, Composer" {
					t.Errorf("TPE1 = %q", got)
				}
			} else {
				if got := countKey(entries, "ARTIST"); got != 3 {
					t.Errorf("ARTIST entries = %d, want three catalogued names", got)
				}
				var artists []string
				for _, e := range entries {
					if e.Key == "ARTIST" {
						artists = append(artists, e.Value)
					}
				}
				if strings.Join(artists, "|") != "Orchestra|Conductor|Composer" {
					t.Errorf("ARTIST = %v", artists)
				}
			}

			changed, err = SetAlbumMembership(path, move)
			if err != nil || changed {
				t.Errorf("second call changed=%v err=%v, want false, nil", changed, err)
			}
		})
	}
}

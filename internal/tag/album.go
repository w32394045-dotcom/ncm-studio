package tag

import (
	"errors"
	"strconv"
	"strings"
)

// AlbumCredit is what one release says about itself, as opposed to what a
// single recording says. Every file on the album shares these values:
//
//   - Artist is the release-level credit — the names printed on the album's
//     cover. It is what ALBUMARTIST (Vorbis) / TPE2 (ID3) exists for and what
//     players group an album by.
//   - Album, Year and Disc are the release's name, year and disc number.
//
// A track's own ARTIST list is deliberately not here. On a soundtrack or a
// collection it changes from track to track (a soloist, a conductor, an
// orchestra), and writing that list into ALBUMARTIST is exactly what splits one
// album into several cards in a player. The album-level artist above is the
// same string for every track of the release.
type AlbumCredit struct {
	Artist string
	Album  string
	Year   int
	Disc   int
}

// ErrNoAlbumArtist reports a credit that carries no album-level artist: there
// is nothing to unify the album's files on, so no field is written.
var ErrNoAlbumArtist = errors.New("tag: no album-level artist to write")

// SetAlbumCredit writes the release-level fields of one file and reports
// whether the file actually changed.
//
// ALBUMARTIST (TPE2 on MP3) is the field being repaired, so it is always set
// to credit.Artist — replacing whatever list a per-track writer left there,
// including an empty value, duplicates, or several spellings. That is
// deliberately not a fill-only rule: the field describes the release, and the
// whole point is to make it the same on every track of that release.
//
// Album, year and disc are filled only where the file has nothing readable.
// Those values already agree on a library that was tagged from the catalogue,
// and a user's own spelling of an album name is not this repair's business.
//
// Everything else in the tag — ARTIST, TITLE, the track number, lyrics, the
// cover, any field another tagger wrote — is carried through untouched, and so
// is every byte of audio: the entries are rewritten through SetEntries, which
// replaces only the comment block / text frames.
func SetAlbumCredit(path string, credit AlbumCredit) (changed bool, err error) {
	artist := strings.TrimSpace(credit.Artist)
	if artist == "" {
		return false, ErrNoAlbumArtist
	}

	format, entries, err := Entries(path)
	if err != nil {
		return false, err
	}

	artistKey, albumKey, dateKey, discKey := "ALBUMARTIST", "ALBUM", "DATE", "DISCNUMBER"
	dateKeys := []string{"DATE", "YEAR"}
	if format == FormatMP3 {
		artistKey, albumKey, dateKey, discKey = frameAlbumArtist, frameAlbum, frameYear, frameDisc
		dateKeys = []string{frameYear, frameRecordingTime}
	}

	var albumArtists []string
	hasAlbum, hasDate, hasDisc := false, false, false
	kept := make([]Entry, 0, len(entries)+4)
	for _, e := range entries {
		switch {
		case strings.EqualFold(e.Key, artistKey):
			albumArtists = append(albumArtists, strings.TrimSpace(e.Value))
		default:
			kept = append(kept, e)
		}
		if strings.EqualFold(e.Key, albumKey) && strings.TrimSpace(e.Value) != "" {
			hasAlbum = true
		}
		for _, k := range dateKeys {
			if strings.EqualFold(e.Key, k) && parseYear(e.Value) != 0 {
				hasDate = true
			}
		}
		if strings.EqualFold(e.Key, discKey) && parseNumber(e.Value) != 0 {
			hasDisc = true
		}
	}

	artistOK := len(albumArtists) == 1 && albumArtists[0] == artist
	fillAlbum := strings.TrimSpace(credit.Album) != ""
	fillYear := saneYear(credit.Year) != 0
	fillDisc := saneNumber(credit.Disc) != 0
	if artistOK &&
		(!fillAlbum || hasAlbum) &&
		(!fillYear || hasDate) &&
		(!fillDisc || hasDisc) {
		return false, nil
	}

	next := kept
	next = append(next, Entry{Key: artistKey, Value: artist})
	if fillAlbum && !hasAlbum {
		next = append(next, Entry{Key: albumKey, Value: strings.TrimSpace(credit.Album)})
	}
	if fillYear && !hasDate {
		next = append(next, Entry{Key: dateKey, Value: strconv.Itoa(credit.Year)})
	}
	if fillDisc && !hasDisc {
		next = append(next, Entry{Key: discKey, Value: strconv.Itoa(credit.Disc)})
	}
	if err := SetEntries(path, next); err != nil {
		return false, err
	}
	return true, nil
}

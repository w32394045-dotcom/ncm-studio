package tag

import (
	"strings"
	"time"
)

// The catalogue fields — release year, track and disc number, and the label
// that put the release out — describe the record a track came from rather
// than the recording itself. They are all optional, and a zero or an empty
// string means "not known": nothing here is ever cleared from a file.
//
// The sanity rules live in this file because both writers and both readers
// apply them. The data comes from a network catalogue, where a year is a
// millisecond timestamp that is negative for old releases and plainly wrong
// for some new ones, so a value outside the ranges below is far more likely to
// be a decode of junk than a date worth writing.

// minReleaseYear is the earliest year a release is accepted in. Anything
// older predates the formats this package writes.
const minReleaseYear = 1900

// maxReleaseYear is one year past the current one: a release can be announced
// in December and ship in January.
func maxReleaseYear() int { return time.Now().Year() + 1 }

// saneYear returns the year to keep, or zero when the value cannot be one.
func saneYear(y int) int {
	if y < minReleaseYear || y > maxReleaseYear() {
		return 0
	}
	return y
}

// maxTrackNumber bounds a track or disc number. A disc holding more than 999
// tracks does not exist, so a larger number was decoded from something else —
// a catalogue number, a timestamp — rather than read as a position.
const maxTrackNumber = 999

// saneNumber returns the position to keep, or zero when the value cannot be
// one.
func saneNumber(n int) int {
	if n < 1 || n > maxTrackNumber {
		return 0
	}
	return n
}

// parseYear reads the year out of a stored date. DATE holds a full date far
// more often than a bare year — "2003-07-31" is what most taggers write — so
// the leading digits are the year and whatever follows them belongs to the
// day.
func parseYear(s string) int { return saneYear(int(parseInt64(s))) }

// parseNumber reads the number out of a stored track or disc value. Such a
// value is commonly "3/11" — this track out of the eleven on the disc — and
// only the number before the slash is this file's.
func parseNumber(s string) int { return saneNumber(int(parseInt64(s))) }

// yearFromComments reads a year out of a FLAC comment block. DATE is the key
// the specification defines and the one this package writes; YEAR is what some
// older taggers left behind, and a file that carries only that spelling is
// still a dated one.
func yearFromComments(c *vorbisComments) int {
	if v, ok := c.get("DATE"); ok {
		if y := parseYear(v); y != 0 {
			return y
		}
	}
	v, _ := c.get("YEAR")
	return parseYear(v)
}

// trackFromComments reads a track number, accepting the shorter TRACK spelling
// as a fallback for the same reason.
func trackFromComments(c *vorbisComments) int {
	if v, ok := c.get("TRACKNUMBER"); ok {
		if n := parseNumber(v); n != 0 {
			return n
		}
	}
	v, _ := c.get("TRACK")
	return parseNumber(v)
}

// discFromComments reads a disc number.
func discFromComments(c *vorbisComments) int {
	v, _ := c.get("DISCNUMBER")
	return parseNumber(v)
}

// labelFromComments reads the label, falling back to ORGANIZATION — the Vorbis
// field for the body that produced the release, which some taggers use for
// what the catalogue calls the label.
func labelFromComments(c *vorbisComments) string {
	if v, ok := c.get("LABEL"); ok && strings.TrimSpace(v) != "" {
		return v
	}
	v, _ := c.get("ORGANIZATION")
	return v
}

// albumIDFromComments reads the NetEase album id, treating a value that does
// not parse as no id at all — the same reading Inspect applies.
func albumIDFromComments(c *vorbisComments) int64 {
	v, _ := c.get("NETEASE_ALBUM_ID")
	return parseInt64(v)
}

package tag

import (
	"io"
	"os"
	"strings"
)

// Entry is one tag field as a person sees it: a key and its value.
//
// The manual editor works in these because "all tags open to edit" is a promise
// the program's own field list cannot keep: a file's Vorbis comment block holds
// whatever other tools put there 鈥?composer, genre, replay gain, the encoder
// line 鈥?and an editor that only offered TITLE and ARTIST would be lying about
// what it can change. Keys are shown exactly as the file spells them.
type Entry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Entries reads every field a manual edit can change, in the order the file
// holds them.
//
// FLAC answers with the whole Vorbis comment block. MP3 answers with its text
// frames, named by their four-letter frame id (TIT2, TPE1, 鈥? and its user-text
// frames, named by their description; the frames that are not text 鈥?the cover,
// the lyrics timeline, anything a different tagger wrote 鈥?are not listed
// because they are not editable as strings, and SetEntries carries them through
// untouched.
func Entries(path string) (AudioFormat, []Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return AudioFormat(""), nil, err
	}
	defer f.Close()

	head := make([]byte, 10)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return AudioFormat(""), nil, err
	}
	head = head[:n]

	switch {
	case len(head) >= 4 && string(head[:4]) == "fLaC":
		blocks, _, _, err := readFLACBlocks(f, false)
		if err != nil {
			return FormatFLAC, nil, err
		}
		for _, b := range blocks {
			if b.Type != blockVorbisComment {
				continue
			}
			c, _, err := parseVorbisComments(b.Data)
			if err != nil {
				return FormatFLAC, nil, err
			}
			out := make([]Entry, 0, len(c.entries))
			for _, e := range c.entries {
				out = append(out, Entry{Key: e.key, Value: e.value})
			}
			return FormatFLAC, out, nil
		}
		return FormatFLAC, nil, nil

	case len(head) >= 3 && string(head[:3]) == "ID3", len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0:
		var out []Entry
		for _, fr := range readID3FramesLenient(f, head) {
			switch {
			case fr.ID == frameUserText:
				if desc, value, ok := parseTXXX(fr.Body); ok && strings.TrimSpace(desc) != "" {
					out = append(out, Entry{Key: desc, Value: value})
				}
			case strings.HasPrefix(fr.ID, "T"):
				out = append(out, Entry{Key: fr.ID, Value: decodeTextFrame(fr.Body)})
			}
		}
		return FormatMP3, out, nil
	}
	return AudioFormat(""), nil, ErrUnsupportedFormat
}

// SetEntries writes exactly the entries given, replacing what the tag block said
// about those fields and leaving everything else alone.
//
// It is the one writer here that takes the user at their word: an entry is
// written as typed, not merged with what the file already had, and an entry
// whose value is empty removes the field. That is what a manual editor means 鈥?// the automatic writers' fill-only rules exist because their values are guesses,
// and a person typing into a form is not one.
//
// The audio, the cover and (on MP3) every non-text frame are carried through
// untouched, because the entries say nothing about them.
func SetEntries(path string, entries []Entry) (err error) {
	clean := make([]Entry, 0, len(entries))
	for _, e := range entries {
		key := strings.TrimSpace(e.Key)
		value := e.Value
		// A key is a Vorbis field name or an ID3 frame id or description: it
		// cannot be empty, cannot carry the "=" that separates the pair, and
		// cannot carry a NUL, which is how both formats end a string.
		if key == "" || strings.ContainsAny(key, "=\x00") {
			continue
		}
		if strings.TrimSpace(value) == "" {
			continue // an emptied field is a removal
		}
		clean = append(clean, Entry{Key: key, Value: value})
	}

	release := lockRewrite(path)
	defer release()

	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	total := fi.Size()

	head := make([]byte, 10)
	if n, rerr := io.ReadFull(f, head); rerr != nil && rerr != io.ErrUnexpectedEOF && rerr != io.EOF {
		return rerr
	} else {
		head = head[:n]
	}

	tmp, out, err := createTemp(path+".part", fi.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			os.Remove(tmp)
		}
	}()

	switch {
	case len(head) >= 4 && string(head[:4]) == "fLaC":
		err = rewriteFLACEntries(f, out, clean, total)
	case len(head) >= 3 && string(head[:3]) == "ID3":
		err = rewriteMP3Entries(f, out, head, clean, total)
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0:
		err = rewriteMP3Entries(f, out, nil, clean, total)
	default:
		return ErrUnsupportedFormat
	}
	if err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return replaceFile(tmp, path)
}

// rewriteFLACEntries replaces the whole Vorbis comment block with the entries
// given, keeping the vendor string and every other metadata block.
func rewriteFLACEntries(src, dst *os.File, entries []Entry, total int64) error {
	blocks, frameOffset, _, err := readFLACBlocks(src, false)
	if err != nil {
		return err
	}

	comments := &vorbisComments{vendor: "ncm-studio"}
	replaced := false
	var out []flacBlock
	for _, b := range blocks {
		if b.Type == blockVorbisComment {
			if replaced {
				continue
			}
			if existing, _, perr := parseVorbisComments(b.Data); perr == nil {
				// The vendor is the encoder's declaration and not a field a
				// person edits; it is carried through so the block keeps
				// saying what produced the file.
				comments.vendor = existing.vendor
			}
			replaced = true
			out = append(out, flacBlock{Type: blockVorbisComment})
			continue
		}
		out = append(out, b)
	}
	for _, e := range entries {
		comments.entries = append(comments.entries, vorbisEntry{key: e.Key, value: e.Value})
	}
	block := flacBlock{Type: blockVorbisComment, Data: comments.marshal()}
	if !replaced {
		at := 0
		if len(out) > 0 && out[0].Type == blockStreamInfo {
			at = 1
		}
		out = append(out, flacBlock{})
		copy(out[at+1:], out[at:])
		out[at] = block
	} else {
		for i := range out {
			if out[i].Type == blockVorbisComment {
				out[i] = block
				break
			}
		}
	}

	if _, err := dst.WriteString("fLaC"); err != nil {
		return err
	}
	for i, b := range out {
		if err := writeBlockFrom(dst, src, b, i == len(out)-1); err != nil {
			return err
		}
	}
	if _, err := src.Seek(int64(frameOffset), io.SeekStart); err != nil {
		return err
	}
	return copyAudio(src, dst, total, nil)
}

// rewriteMP3Entries rebuilds the text frames from the entries given and keeps
// every frame that is not text 鈥?the cover, the lyrics timeline, whatever else
// another tagger wrote 鈥?because those are not strings a form can edit.
func rewriteMP3Entries(src, dst *os.File, head []byte, entries []Entry, total int64) error {
	var (
		frames     []id3Frame
		tagSize    int
		version    byte = id3v2Version
		readFrames []id3Frame
	)
	var err error
	if len(head) > 0 {
		readFrames, tagSize, version, err = readID3Frames(src, head)
		if err != nil {
			return err
		}
		version, err = rebuildableVersion(readFrames, tagSize, version)
		if err != nil {
			return err
		}
	}
	// Non-text frames keep their bytes exactly: frame ids that do not start
	// with "T" are not text, and TXXX is rebuilt from the entries below.
	for _, fr := range readFrames {
		if !strings.HasPrefix(fr.ID, "T") {
			frames = append(frames, fr)
		}
	}

	for _, e := range entries {
		switch {
		case e.Key == frameUserText:
			// The key "TXXX" is a frame, not a description; a row naming it is
			// not something this editor can express, so it is skipped rather
			// than written as a description called TXXX.
			continue
		case validFrameID(e.Key) && strings.HasPrefix(e.Key, "T"):
			frames = append(frames, id3Frame{ID: e.Key, Body: textFrame(e.Value)})
		default:
			frames = append(frames, id3Frame{ID: frameUserText, Body: txxxFrame(e.Key, e.Value)})
		}
	}

	var body []byte
	for _, fr := range frames {
		body = appendFrame(body, fr, version)
	}
	body = append(body, make([]byte, id3v2Padding)...)

	tag := make([]byte, 0, id3v2HeaderSize+len(body))
	tag = append(tag, 'I', 'D', '3', version, 0, 0)
	tag = appendSynchsafe(tag, uint32(len(body)))
	tag = append(tag, body...)
	if _, err := dst.Write(tag); err != nil {
		return err
	}

	if _, err := src.Seek(int64(tagSize), io.SeekStart); err != nil {
		return err
	}
	return copyAudio(src, dst, total, nil)
}

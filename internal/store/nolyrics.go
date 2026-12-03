package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// The record of audio files the catalogue has no lyrics for.
//
// It exists so that a scan can leave them alone. A folder of soundtracks is
// mostly tracks the catalogue has no words for, and offering every one of them
// on every run produces a batch that looks like it did nothing — or worse,
// spends the search allowance re-asking a question already answered.
//
// A file is remembered by path together with the size and modification time it
// had when the answer came back, so a file that was replaced or re-encoded is
// asked about again rather than inheriting the old answer. The mark is advisory:
// a user who ticks a row by hand still runs it, and if the catalogue still has
// no lyrics the mark is simply written again.

// noLyricsMark is what was seen when the answer arrived.
type noLyricsMark struct {
	Size  int64 `json:"size"`
	MTime int64 `json:"mtime"` // Unix nanoseconds
}

type noLyrics struct {
	mu      sync.Mutex
	path    string
	entries map[string]noLyricsMark
	loaded  bool
}

func (s *Store) noLyricsRecords() *noLyrics {
	s.nlOnce.Do(func() {
		nl := &noLyrics{path: filepath.Join(s.dir, "no-lyrics.json"), entries: map[string]noLyricsMark{}}
		if data, err := os.ReadFile(nl.path); err == nil {
			_ = json.Unmarshal(data, &nl.entries)
		}
		if nl.entries == nil {
			nl.entries = map[string]noLyricsMark{}
		}
		nl.loaded = true
		s.noLyrics = nl
	})
	return s.noLyrics
}

// NoLyricsMarked reports whether this exact file (path, size and mtime) has
// already been found to have no lyrics.
func (s *Store) NoLyricsMarked(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	nl := s.noLyricsRecords()
	nl.mu.Lock()
	defer nl.mu.Unlock()
	mark, ok := nl.entries[noLyricsKey(path)]
	if !ok {
		return false
	}
	return mark.Size == fi.Size() && mark.MTime == fi.ModTime().UnixNano()
}

// MarkNoLyrics records that the catalogue has no lyrics for this file as it is
// now. The file is stat-ed here rather than by the caller so the mark cannot be
// stored against a size the file does not have.
func (s *Store) MarkNoLyrics(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	nl := s.noLyricsRecords()
	key := noLyricsKey(path)
	nl.mu.Lock()
	nl.entries[key] = noLyricsMark{Size: fi.Size(), MTime: fi.ModTime().UnixNano()}
	data, err := json.Marshal(nl.entries)
	nl.mu.Unlock()
	if err != nil {
		return err
	}
	return writeFileAtomic(nl.path, data)
}

// ClearNoLyrics forgets a file's mark: it now has lyrics (or is gone).
func (s *Store) ClearNoLyrics(path string) {
	nl := s.noLyricsRecords()
	key := noLyricsKey(path)
	nl.mu.Lock()
	if _, ok := nl.entries[key]; !ok {
		nl.mu.Unlock()
		return
	}
	delete(nl.entries, key)
	data, err := json.Marshal(nl.entries)
	nl.mu.Unlock()
	if err == nil {
		_ = writeFileAtomic(nl.path, data)
	}
}

// noLyricsKey folds a path the same way records do, so a mark survives a case
// or separator difference.
func noLyricsKey(p string) string { return pathKey(p) }

// writeFileAtomic writes data beside path and renames it over the original, so
// an interrupted write leaves the previous file rather than half a one.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

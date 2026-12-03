package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestNoLyricsMarkFollowsTheFile: the mark answers for the file as it was when
// the catalogue answered, so a replaced or re-encoded file is asked about again
// instead of inheriting the old "no lyrics".
func TestNoLyricsMarkFollowsTheFile(t *testing.T) {
	st := newCookieStore(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "song.flac")
	if err := os.WriteFile(path, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}

	if st.NoLyricsMarked(path) {
		t.Fatal("a file was reported as marked before anything was recorded")
	}
	if err := st.MarkNoLyrics(path); err != nil {
		t.Fatal(err)
	}
	if !st.NoLyricsMarked(path) {
		t.Fatal("the mark did not stick")
	}

	// Same path, different content and mtime: a different file, an open question.
	if err := os.WriteFile(path, []byte("a different file entirely"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if st.NoLyricsMarked(path) {
		t.Error("a rewritten file kept the old no-lyrics mark")
	}

	// The mark survives a restart: it is the file on disk that carries it.
	st2, err := Open(filepath.Join(filepath.Dir(filepath.Dir(st.dir)), "cfg2"), DefaultConfig(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := st2.MarkNoLyrics(path); err != nil {
		t.Fatal(err)
	}
	st3, err := Open(st2.dir, DefaultConfig(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !st3.NoLyricsMarked(path) {
		t.Error("the mark did not survive reopening the store")
	}

	st3.ClearNoLyrics(path)
	if st3.NoLyricsMarked(path) {
		t.Error("clearing left the mark behind")
	}
}

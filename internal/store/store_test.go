package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	st, err := Open(filepath.Join(root, "cfg"), DefaultConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	return st, root
}

func TestFingerprintTracksContentNotName(t *testing.T) {
	_, root := openStore(t)

	a := filepath.Join(root, "a.ncm")
	if err := os.WriteFile(a, []byte("header-bytes-then-audio"), 0o644); err != nil {
		t.Fatal(err)
	}

	h1, size1, _, err := Fingerprint(a)
	if err != nil {
		t.Fatal(err)
	}

	// A rename must not change the digest: the record is keyed by content so
	// that moving a file does not force it to be decrypted a second time.
	b := filepath.Join(root, "renamed.ncm")
	if err := os.Rename(a, b); err != nil {
		t.Fatal(err)
	}
	h2, _, _, err := Fingerprint(b)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Error("rename changed the fingerprint")
	}

	// Different content of the same length must be distinguished.
	if err := os.WriteFile(a, []byte("HEADER-bytes-then-audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	h3, size3, _, err := Fingerprint(a)
	if err != nil {
		t.Fatal(err)
	}
	if h3 == h1 {
		t.Error("different content produced the same fingerprint")
	}
	if size3 != size1 {
		t.Errorf("sizes differ unexpectedly: %d vs %d", size3, size1)
	}
}

func TestAlreadyDoneForgetsDeletedOutput(t *testing.T) {
	st, root := openStore(t)

	out := filepath.Join(root, "song.flac")
	if err := os.WriteFile(out, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	const hash = "deadbeef"
	if err := st.Record(Record{SourceHash: hash, OutputPath: out, Title: "Song"}); err != nil {
		t.Fatal(err)
	}

	if !st.AlreadyDone(hash) {
		t.Fatal("a recorded file with its output present should count as done")
	}
	// Deleting the output must re-queue the track rather than skip it forever.
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if st.AlreadyDone(hash) {
		t.Error("a missing output should not count as done")
	}
}

// TestShouldDecryptFollowsTheExistingSetting is the rule a conversion uses.
//
// Skip leaves any decrypted source alone, wherever its output is — that is what
// it has always meant. The Relocate switch narrows it to "already in this output
// folder", which is what a new folder needs; the question is answered from the
// record's path, so an unmounted drive does not change it. Overwrite and keep
// always decrypt again, ask with no answer does nothing, and a click in the ask
// dialog is obeyed as given.
func TestShouldDecryptFollowsTheExistingSetting(t *testing.T) {
	st, root := openStore(t)

	const hash = "cafebabe"
	outDir := filepath.Join(root, "out")
	otherDir := filepath.Join(root, "other")
	for _, d := range []string{outDir, otherDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if !st.ShouldDecrypt(hash, outDir, ExistingSkip, false, false) {
		t.Fatal("a source with no record should be decrypted")
	}

	out := filepath.Join(outDir, "song.flac")
	if err := os.WriteFile(out, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.Record(Record{SourceHash: hash, OutputPath: out}); err != nil {
		t.Fatal(err)
	}
	// Skip, relocate off: a finished source is skipped wherever it went.
	if st.ShouldDecrypt(hash, outDir, ExistingSkip, false, false) {
		t.Error("skip decrypted a copy that is already here")
	}
	if st.ShouldDecrypt(hash, otherDir, ExistingSkip, false, false) {
		t.Error("skip decrypted a copy recorded in another folder with relocate off")
	}
	// Skip, relocate on: only what is already in this folder is skipped.
	if st.ShouldDecrypt(hash, outDir, ExistingSkip, false, true) {
		t.Error("skip + relocate decrypted a copy that is already here")
	}
	if !st.ShouldDecrypt(hash, otherDir, ExistingSkip, false, true) {
		t.Error("skip + relocate left a copy from another folder alone")
	}
	// The answer survives the output drive being gone: the record's path is the
	// evidence, not whether it can be reached now.
	if !st.ShouldDecrypt(hash, otherDir, ExistingSkip, false, true) {
		t.Error("an unreachable record changed the answer")
	}

	for _, mode := range []ExistingMode{ExistingOverwrite, ExistingKeep} {
		if !st.ShouldDecrypt(hash, outDir, mode, false, true) {
			t.Errorf("mode %d left a finished source alone", int(mode))
		}
	}
	// "Ask every time" is a question, not a mode: no answer, no work.
	if st.ShouldDecrypt(hash, outDir, ExistingAsk, false, true) {
		t.Error("ask decrypted without an answer")
	}
	// A click in the dialog is obeyed as given, including for that case.
	if st.ShouldDecrypt(hash, otherDir, ExistingSkip, true, true) {
		t.Error("an answered skip was ignored")
	}

	// A deleted output re-queues the track: there is no copy to leave alone.
	if err := st.Patch([]byte(`{"existing":0}`)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if !st.ShouldDecrypt(hash, outDir, ExistingSkip, false, true) {
		t.Error("a missing output should be decrypted again")
	}

	// The switch round-trips through the settings file.
	if err := st.Patch([]byte(`{"relocate":true}`)); err != nil {
		t.Fatal(err)
	}
	if !st.Config().Relocate {
		t.Error("relocate was not stored")
	}

	// A mode from another version of the page is dropped rather than stored.
	if err := st.Patch([]byte(`{"existing":9}`)); err != nil {
		t.Fatal(err)
	}
	if got := st.Config().Existing; got != ExistingSkip {
		t.Errorf("stored existing = %d, want the mode left alone", int(got))
	}
}

// TestSameDir covers what "the same output folder" means when the two paths come
// from different places: a record and a setting, say.
func TestSameDir(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if !SameDir(out, out+string(filepath.Separator)) {
		t.Error("a trailing separator made the same directory look different")
	}
	if !SameDir(out, filepath.Join(root, ".", "out")) {
		t.Error("a cleaning difference made the same directory look different")
	}
	if SameDir(out, filepath.Join(root, "other")) {
		t.Error("two different directories compared equal")
	}
	if SameDir(out, filepath.Join(root, "missing")) {
		t.Error("a directory that does not exist compared equal")
	}
}

func TestRecordSurvivesReopen(t *testing.T) {
	st, root := openStore(t)
	cfgDir := filepath.Join(root, "cfg")

	out := filepath.Join(root, "song.flac")
	if err := os.WriteFile(out, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.Record(Record{SourceHash: "abc", OutputPath: out, MusicID: 42, Lyrics: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(c *Config) { c.Workers = 7; c.Lang = "ja" }); err != nil {
		t.Fatal(err)
	}

	again, err := Open(cfgDir, DefaultConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := again.Lookup("abc")
	if !ok || rec.MusicID != 42 || !rec.Lyrics {
		t.Errorf("record did not survive reopen: %+v (ok=%v)", rec, ok)
	}
	if cfg := again.Config(); cfg.Workers != 7 || cfg.Lang != "ja" {
		t.Errorf("config did not survive reopen: %+v", cfg)
	}
}

// TestFlushWritesBufferedChanges pins the trade the store makes: a change made
// inside the write budget is visible at once but reaches the file only when
// something flushes it. Scanning a directory touches both files once per file
// found, so saving on every change would rewrite them hundreds of times.
func TestFlushWritesBufferedChanges(t *testing.T) {
	st, root := openStore(t)
	cfgDir := filepath.Join(root, "cfg")

	// The very first write always goes out, so the budget window has to be
	// opened by one that lands before the interesting ones.
	if err := st.Record(Record{SourceHash: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Record(Record{SourceHash: "second"}); err != nil {
		t.Fatal(err)
	}
	st.RememberHash("/music/a.ncm", "hash-a", 100, 200)

	// Both are readable immediately, whatever the file says.
	if _, ok := st.Lookup("second"); !ok {
		t.Fatal("a buffered record is not visible to Lookup")
	}
	if _, ok := st.KnownHash("/music/a.ncm", 100, 200); !ok {
		t.Fatal("a buffered hash is not visible to KnownHash")
	}

	if err := st.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	again, err := Open(cfgDir, DefaultConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Lookup("second"); !ok {
		t.Error("a record buffered inside the budget window did not survive Flush")
	}
	if _, ok := again.KnownHash("/music/a.ncm", 100, 200); !ok {
		t.Error("a hash buffered inside the budget window did not survive Flush")
	}
}

// TestBufferedChangesLandOnTheirOwn covers the safety net behind the budget: a
// change nobody flushes must still reach the file on its own, or a crash after
// the last write of a run would lose it.
func TestBufferedChangesLandOnTheirOwn(t *testing.T) {
	st, root := openStore(t)
	cfgDir := filepath.Join(root, "cfg")

	if err := st.Record(Record{SourceHash: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Record(Record{SourceHash: "second"}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(4 * writeBudget)
	for {
		again, err := Open(cfgDir, DefaultConfig(root))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := again.Lookup("second"); ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a buffered record never reached the file without an explicit Flush")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestCorruptConfigFallsBackToDefaults covers the promise Open makes: a
// half-written or hand-mangled settings file must not stop the tool starting.
func TestCorruptConfigFallsBackToDefaults(t *testing.T) {
	st, root := openStore(t)
	cfgDir := filepath.Join(root, "cfg")
	if err := st.Update(func(c *Config) { c.Workers = 9 }); err != nil {
		t.Fatal(err)
	}

	// A crash mid-write leaves truncated JSON; a hand-edit leaves valid JSON of
	// the wrong shape. Both must land on the defaults.
	for name, body := range map[string]string{
		"truncated":   `{"config":{"workers":`,
		"wrong shape": `{"config": "{not an object"}`,
	} {
		if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		again, err := Open(cfgDir, DefaultConfig(root))
		if err != nil {
			t.Fatalf("%s config: Open failed: %v", name, err)
		}
		if got := again.Config().Workers; got != 3 {
			t.Errorf("%s config: workers = %d, want the default 3", name, got)
		}
	}
}

func TestFingerprintCacheInvalidatesOnChange(t *testing.T) {
	st, root := openStore(t)
	path := filepath.Join(root, "a.ncm")
	if err := os.WriteFile(path, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}

	h1, err := st.FingerprintCached(path)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := st.FingerprintCached(path)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Error("cached fingerprint changed between calls")
	}

	// Rewrite with a different size; the cached digest must not be reused.
	if err := os.WriteFile(path, []byte("second-and-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Now(), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	h3, err := st.FingerprintCached(path)
	if err != nil {
		t.Fatal(err)
	}
	if h3 == h1 {
		t.Error("cache served a stale fingerprint after the file changed")
	}
}

// TestAudioRootFollowsTheOutputFolder pins the three rules the audio pages
// lean on: an unset AudioDir means the output folder, a set one means itself,
// and clearing it again means the output folder as it is then — not as it was
// when the setting was cleared.
func TestAudioRootFollowsTheOutputFolder(t *testing.T) {
	cfg := Config{Output: filepath.Join("home", "ncm-output")}
	if got := cfg.AudioRoot(); got != cfg.Output {
		t.Errorf("AudioRoot with no AudioDir = %q, want the output folder %q", got, cfg.Output)
	}

	cfg.AudioDir = filepath.Join("music", "decrypted")
	if got := cfg.AudioRoot(); got != cfg.AudioDir {
		t.Errorf("AudioRoot = %q, want the explicitly set %q", got, cfg.AudioDir)
	}

	// The point of the empty value: moving the output folder later carries the
	// audio pages along instead of stranding them on the old one.
	cfg.AudioDir = ""
	cfg.Output = filepath.Join("elsewhere", "ncm-output")
	if got := cfg.AudioRoot(); got != cfg.Output {
		t.Errorf("AudioRoot after moving the output folder = %q, want %q", got, cfg.Output)
	}
}

// TestAudioDirSurvivesTheSettingsFile covers both directions of the patch: the
// folder is stored and read back, and an explicit empty value clears it, which
// is how a user returns to following the output folder.
func TestAudioDirSurvivesTheSettingsFile(t *testing.T) {
	st, root := openStore(t)
	audio := filepath.Join(root, "decrypted")

	raw, err := json.Marshal(map[string]string{"audioDir": audio})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Patch(raw); err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}

	again, err := Open(filepath.Join(root, "cfg"), DefaultConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Config().AudioDir; got != audio {
		t.Errorf("audioDir after reopen = %q, want %q", got, audio)
	}
	if got := again.Config().AudioRoot(); got != audio {
		t.Errorf("AudioRoot after reopen = %q, want %q", got, audio)
	}

	// An empty value is a value: it has to be accepted, or the setting could
	// never be undone.
	if err := again.Patch([]byte(`{"audioDir":""}`)); err != nil {
		t.Fatalf("clearing patch: %v", err)
	}
	cfg := again.Config()
	if cfg.AudioDir != "" {
		t.Errorf("audioDir = %q, want it cleared", cfg.AudioDir)
	}
	if got := cfg.AudioRoot(); got != cfg.Output {
		t.Errorf("AudioRoot after clearing = %q, want the output folder %q", got, cfg.Output)
	}
}

// TestAIStyleSurvivesTheSettingsFile pins the translation style in both
// directions: the default is the meaning prompt, a chosen style is stored and
// read back, and a value this build does not know is dropped rather than
// written — a stored style no prompt implements would silently translate with
// whichever one the code happens to fall back to.
func TestAIStyleSurvivesTheSettingsFile(t *testing.T) {
	st, root := openStore(t)

	if got := st.Config().AIStyle; got != AIStyleMeaning {
		t.Errorf("default AIStyle = %v, want meaning", got)
	}

	if err := st.Patch([]byte(`{"aiStyle":1}`)); err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if got := st.Config().AIStyle; got != AIStyleLiteral {
		t.Errorf("AIStyle after patch = %v, want literal", got)
	}
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}

	again, err := Open(filepath.Join(root, "cfg"), DefaultConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Config().AIStyle; got != AIStyleLiteral {
		t.Errorf("AIStyle after reopen = %v, want literal", got)
	}

	// A value from another version of the page leaves the previous one alone.
	if err := again.Patch([]byte(`{"aiStyle":7}`)); err != nil {
		t.Fatalf("out-of-range patch: %v", err)
	}
	if got := again.Config().AIStyle; got != AIStyleLiteral {
		t.Errorf("AIStyle = %v after an unknown value, want the previous one", got)
	}

	// And back to the default, which is a real write rather than a value that
	// happens to match the zero one.
	if err := again.Patch([]byte(`{"aiStyle":0}`)); err != nil {
		t.Fatalf("meaning patch: %v", err)
	}
	if got := again.Config().AIStyle; got != AIStyleMeaning {
		t.Errorf("AIStyle = %v, want meaning", got)
	}
}

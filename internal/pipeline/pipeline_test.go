package pipeline

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ncm-studio/internal/lyric"
	"ncm-studio/internal/ncm"
	"ncm-studio/internal/tag"
)

const samplePath = "/storage/emulated/0/Download/netease/cloudmusic/Music/Lucenzo Don Omar - Danza Kuduro.ncm"

func requireSample(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(samplePath); err != nil {
		t.Skipf("sample not available: %v", err)
	}
	return samplePath
}

// TestProcessEmbedsLyrics runs the whole pipeline against a real container and
// checks the result with an independent decoder.
func TestProcessEmbedsLyrics(t *testing.T) {
	src := requireSample(t)
	out := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	client := lyric.NewClient(t.TempDir())
	res, err := Process(ctx, src, Options{
		OutputDir: out,
		Lyrics:    lyricModeForTest(),
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	for _, w := range res.Warnings {
		t.Logf("warning: %s", w)
	}
	if res.Format != ncm.FormatFLAC {
		t.Fatalf("format = %q, want flac", res.Format)
	}
	if filepath.Base(res.OutputPath) != "Lucenzo, Don Omar - Danza Kuduro.flac" {
		t.Errorf("output name = %q", filepath.Base(res.OutputPath))
	}
	if fi, err := os.Stat(res.OutputPath); err != nil || fi.Size() < 100<<20 {
		t.Errorf("output looks wrong: %v %d", err, res.Bytes)
	}

	// No stray temporary file may survive a successful run.
	if _, err := os.Stat(res.OutputPath + ".part"); !os.IsNotExist(err) {
		t.Error("temporary .part file was left behind")
	}

	if res.Lyrics == nil {
		t.Fatal("no lyrics attached to the result")
	}
	if !res.Lyrics.HasTranslation() {
		t.Error("expected a translation for this track")
	}
	assertSidecar(t, res)
	assertTagsWithFFprobe(t, res.OutputPath)
}

func lyricModeForTest() LyricsMode { return LyricsEmbedAndFile }

// assertSidecar checks the .lrc beside the audio carries bilingual lines.
func assertSidecar(t *testing.T, res *Result) {
	t.Helper()
	if res.LRCPath == "" {
		t.Fatal("no .lrc sidecar written")
	}
	if filepath.Ext(res.LRCPath) != ".lrc" {
		t.Errorf("sidecar extension = %q", filepath.Ext(res.LRCPath))
	}
	if strings.TrimSuffix(res.LRCPath, ".lrc") != strings.TrimSuffix(res.OutputPath, ".flac") {
		t.Error("sidecar name does not match the audio file")
	}
	data, err := os.ReadFile(res.LRCPath)
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	body := string(data)
	if !strings.Contains(body, "[00:") {
		t.Error("sidecar has no timestamps")
	}
	// A translated line must sit directly under its original.
	if !strings.Contains(body, "国王啊！") {
		t.Error("sidecar is missing translated lines")
	}
}

// assertTagsWithFFprobe decodes the file with an independent implementation,
// which is the only way to know the tag layout is actually correct rather than
// merely self-consistent.
func assertTagsWithFFprobe(t *testing.T, path string) {
	t.Helper()
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not available")
	}

	out, err := exec.Command(ffprobe,
		"-v", "error",
		"-show_entries", "format_tags",
		"-of", "default=noprint_wrappers=1",
		path,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v\n%s", err, out)
	}
	tags := string(out)

	for _, want := range []string{
		"TITLE=Danza Kuduro",
		"ALBUM=Ritmo Do Brasil",
		"LYRICS=",
	} {
		if !strings.Contains(strings.ToLower(tags), strings.ToLower(want)) {
			t.Errorf("ffprobe output is missing %q:\n%s", want, firstLines(tags, 40))
		}
	}
	// ffprobe renders repeated ARTIST entries as one semicolon-joined value,
	// so both names have to be looked for inside that single line.
	artistLine := ""
	for _, line := range strings.Split(tags, "\n") {
		if strings.HasPrefix(strings.ToUpper(line), "TAG:ARTIST=") {
			artistLine = line
			break
		}
	}
	for _, name := range []string{"Lucenzo", "Don Omar"} {
		if !strings.Contains(artistLine, name) {
			t.Errorf("artist %q is missing from %q", name, artistLine)
		}
	}
	if !strings.Contains(tags, "国王啊！") {
		t.Errorf("embedded lyrics have no translation:\n%s", firstLines(tags, 40))
	}

	// The audio itself must still decode end to end.
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return
	}
	if out, err := exec.Command(ffmpeg, "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg decode: %v\n%s", err, out)
	} else if len(out) > 0 {
		t.Errorf("decoder reported errors:\n%s", out)
	}
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

func TestProcessWithoutLyrics(t *testing.T) {
	src := requireSample(t)
	out := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	res, err := Process(ctx, src, Options{OutputDir: out, Lyrics: LyricsOff}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if res.Lyrics != nil || res.LRCPath != "" {
		t.Error("lyrics were fetched despite LyricsOff")
	}
	if fi, err := os.Stat(res.OutputPath); err != nil || fi.Size() < 100<<20 {
		t.Errorf("output looks wrong: %v", err)
	}
}

func TestProcessRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.ncm")
	if err := os.WriteFile(bad, []byte("this is not an ncm file at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Process(context.Background(), bad, Options{OutputDir: dir, Lyrics: LyricsOff}, nil)
	if err == nil {
		t.Fatal("expected an error for a non-NCM file")
	}
	if !strings.Contains(err.Error(), "magic") {
		t.Errorf("error should mention the magic check, got: %v", err)
	}
}

func TestProcessHonoursCancellation(t *testing.T) {
	src := requireSample(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled before the copy starts

	_, err := Process(ctx, src, Options{OutputDir: t.TempDir(), Lyrics: LyricsOff}, nil)
	if err == nil {
		t.Fatal("expected the cancelled context to abort the run")
	}
}

// TestLyricsModePredicates pins the three questions a mode answers. They are
// separate because a mode can need the fetch without needing either write, and
// conflating them is how lyrics end up embedded in a file the user asked to
// leave alone.
func TestLyricsModePredicates(t *testing.T) {
	cases := []struct {
		mode               LyricsMode
		fetch, embed, file bool
	}{
		{LyricsOff, false, false, false},
		{LyricsEmbed, true, true, false},
		{LyricsEmbedAndFile, true, true, true},
		{LyricsFileOnly, true, false, true},
	}
	for _, c := range cases {
		if got := c.mode.WantsLyrics(); got != c.fetch {
			t.Errorf("mode %d: WantsLyrics = %v, want %v", c.mode, got, c.fetch)
		}
		if got := c.mode.WantsEmbed(); got != c.embed {
			t.Errorf("mode %d: WantsEmbed = %v, want %v", c.mode, got, c.embed)
		}
		if got := c.mode.WantsFile(); got != c.file {
			t.Errorf("mode %d: WantsFile = %v, want %v", c.mode, got, c.file)
		}
	}
}

// TestProcessFileOnlyLeavesTagsAlone runs the mode that exists to avoid
// rewriting a large file: the lyrics must reach the sidecar and nowhere else,
// and the tags the file would otherwise carry must be untouched.
func TestProcessFileOnlyLeavesTagsAlone(t *testing.T) {
	src := requireSample(t)
	out := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	res, err := Process(ctx, src, Options{
		OutputDir: out,
		Lyrics:    LyricsFileOnly,
		Client:    lyric.NewClient(t.TempDir()),
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	assertSidecar(t, res)

	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not available")
	}
	raw, err := exec.Command(ffprobe,
		"-v", "error",
		"-show_entries", "format_tags",
		"-of", "default=noprint_wrappers=1",
		res.OutputPath,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v\n%s", err, raw)
	}
	tags := string(raw)

	if strings.Contains(strings.ToLower(tags), "lyrics=") {
		t.Errorf("sidecar-only mode embedded lyrics anyway:\n%s", firstLines(tags, 30))
	}
	// The ordinary tags still have to be there — not embedding lyrics must not
	// turn into not tagging the file at all.
	for _, want := range []string{"TITLE=Danza Kuduro", "ALBUM=Ritmo Do Brasil"} {
		if !strings.Contains(tags, want) {
			t.Errorf("ffprobe output is missing %q:\n%s", want, firstLines(tags, 30))
		}
	}
}

// The track the fake catalogue answers with, and the two replies it gives.
const (
	danzaName = "Lucenzo; Don Omar - Danza Kuduro.ncm"
	danzaID   = int64(2008994719)

	danzaSearchReply = `{"code":200,"result":{"songCount":1,"songs":[
	 {"id":2008994719,"name":"Danza Kuduro",
	  "artists":[{"name":"Lucenzo"},{"name":"Don Omar"}],
	  "album":{"name":"Ritmo Do Brasil"},"duration":214253}]}}`

	danzaLyricReply = `{"code":200,"lrc":{"lyric":"[00:01.000]Danza\n[00:05.000]Kuduro"},
	 "tlyric":{"lyric":"[00:01.000]舞\n[00:05.000]库杜罗"}}`
)

// TestProcessTagsAFileWithNoMetadataFromItsName is the user's case: the
// container's metadata block is empty, so the output used to carry the cover
// and nothing else. The name the file was saved under still says what it is,
// and that is what a player needs before it will list the track at all.
func TestProcessTagsAFileWithNoMetadataFromItsName(t *testing.T) {
	dir := t.TempDir()
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), "")

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsOff,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if res.Format != ncm.FormatFLAC {
		t.Fatalf("format = %q, want flac", res.Format)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.Title != "Danza Kuduro" {
		t.Errorf("title = %q, want it taken from the file name", info.Title)
	}
	if len(info.Artists) != 2 || info.Artists[0] != "Lucenzo" || info.Artists[1] != "Don Omar" {
		t.Errorf("artists = %v, want both names from the file name", info.Artists)
	}
	// The album has no source in a file name, so it must stay absent rather
	// than be invented.
	if info.Album != "" {
		t.Errorf("album = %q, want it left empty", info.Album)
	}
	if !info.HasCover {
		t.Error("the cover did not survive the rewrite")
	}
	if res.MusicID != 0 || info.MusicID != 0 {
		t.Errorf("res.MusicID = %d, file id = %d, want no id without a search", res.MusicID, info.MusicID)
	}
	if res.DisplayName != "Lucenzo; Don Omar - Danza Kuduro" {
		t.Errorf("display name = %q, want the name parsed from the file", res.DisplayName)
	}
}

// TestProcessSearchesByNameWhenTheContainerHasNoID is the root fix: with no id
// in the container there is nothing to fetch lyrics for, so the song is looked
// up by name once, and a match the matcher is sure of supplies the id, the
// artist and the album the file was missing.
func TestProcessSearchesByNameWhenTheContainerHasNoID(t *testing.T) {
	cat := &catalogue{search: danzaSearchReply, lyric: danzaLyricReply}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), "")

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsEmbedAndFile,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	if len(cat.searches()) == 0 {
		t.Fatal("no by-name search was made for a container with no id")
	}
	if got := cat.fetches(); len(got) != 1 || got[0] != "2008994719" {
		t.Errorf("fetched %v, want only the id the match settled on", got)
	}
	if res.MusicID != danzaID {
		t.Errorf("res.MusicID = %d, want %d", res.MusicID, danzaID)
	}
	if res.Lyrics == nil {
		t.Fatal("no lyrics attached to the result")
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.MusicID != danzaID {
		t.Errorf("NETEASE_MUSIC_ID = %d, want %d written into the file", info.MusicID, danzaID)
	}
	if !info.HasLyrics() {
		t.Error("the fetched lyrics were not embedded")
	}
	if info.Album != "Ritmo Do Brasil" {
		t.Errorf("album = %q, want it filled from the match", info.Album)
	}
	if info.Title != "Danza Kuduro" || len(info.Artists) != 2 {
		t.Errorf("name = %q %v, want the title and both artists", info.Title, info.Artists)
	}
	if res.LRCPath == "" {
		t.Error("no .lrc sidecar written in the mode that asks for both")
	}
}

// TestProcessDoesNotGuessWhenTheNameSearchIsUnsure covers the other half of the
// rule: a same-titled track by somebody else agrees on the title and nothing
// else, so nothing is written and the reason reaches the user.
func TestProcessDoesNotGuessWhenTheNameSearchIsUnsure(t *testing.T) {
	// A different artist, same title: the scorer refuses to call this a match.
	cat := &catalogue{
		search: `{"code":200,"result":{"songs":[
		 {"id":7,"name":"Danza Kuduro","artists":[{"name":"Some Cover Band"}],
		  "album":{"name":"Covers"},"duration":214253}]}}`,
		lyric: danzaLyricReply,
	}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), "")

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsEmbedAndFile,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	if len(cat.searches()) == 0 {
		t.Error("the search was not even attempted")
	}
	if got := cat.fetches(); len(got) != 0 {
		t.Errorf("lyrics were fetched for an unconfirmed match: %v", got)
	}
	if res.MusicID != 0 || res.Lyrics != nil || res.LRCPath != "" {
		t.Errorf("an unsure match was written anyway: %+v", res)
	}

	reason := ""
	for _, w := range res.Warnings {
		if strings.Contains(w, "no song id") && strings.Contains(w, "artists do not match") {
			reason = w
		}
	}
	if reason == "" {
		t.Errorf("warnings = %v, want the reason the match was refused", res.Warnings)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.MusicID != 0 {
		t.Errorf("a guessed id was written: %d", info.MusicID)
	}
	if info.HasLyrics() {
		t.Error("lyrics for an unconfirmed match were embedded")
	}
	// The name fallback still applies: refusing the match must not leave the
	// file nameless.
	if info.Title != "Danza Kuduro" || len(info.Artists) != 2 {
		t.Errorf("name = %q %v, want it still taken from the file name", info.Title, info.Artists)
	}
	if _, err := os.Stat(strings.TrimSuffix(res.OutputPath, ".flac") + ".lrc"); !os.IsNotExist(err) {
		t.Error("a .lrc was written for an unconfirmed match")
	}
}

// TestProcessKeepsTheRecordingAndLeavesTheReleaseOnATie covers the case that
// used to arrive wrong: the same recording is on the original album and on a
// reissue, both scored alike, and the catalogue's first result named one of them
// — which wrote an edition the library might not hold. The recording is not in
// doubt and its id and lyrics are kept; the album is one of two, and choosing it
// here is a guess the user cannot see is wrong. It is left empty so the info
// page can offer the candidates.
func TestProcessKeepsTheRecordingAndLeavesTheReleaseOnATie(t *testing.T) {
	const tieReply = `{"code":200,"result":{"songCount":2,"songs":[
	 {"id":1461530,"name":"The Four Seasons, Violin Concerto in E Major, Op. 8 No. 1, RV 269 SpringI. Allegro",
	  "artists":[{"name":"Anne-Sophie Mutter"},{"name":"Herbert von Karajan"}],
	  "album":{"name":"Vivaldi: Die vier Jahreszeiten"},"duration":198560},
	 {"id":1926152035,"name":"The Four Seasons, Violin Concerto in E Major, Op. 8 No. 1, RV 269 SpringI. Allegro",
	  "artists":[{"name":"Anne-Sophie Mutter"},{"name":"Herbert von Karajan"}],
	  "album":{"name":"Sublime Mutter ! Concertos pour "},"duration":198560}]}}`
	cat := &catalogue{search: tieReply, lyric: danzaLyricReply}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir,
		"Anne-Sophie Mutter,Herbert von Karajan - The Four Seasons, Violin Concerto in E Major, Op. 8 No. 1, RV 269 SpringI. Allegro.ncm",
		coverArt(), flacPayload(), "")

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsEmbed,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	if len(cat.searches()) == 0 {
		t.Fatal("no by-name search was made")
	}
	if res.MusicID != 1461530 {
		t.Errorf("res.MusicID = %d, want the first-ranked release 1461530", res.MusicID)
	}
	told := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "left for you to choose") {
			told = true
		}
	}
	if !told {
		t.Errorf("warnings = %v, want the release said to be the user's choice", res.Warnings)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.MusicID != 1461530 {
		t.Errorf("id in file = %d, want the settled one", info.MusicID)
	}
	if info.Album != "" {
		t.Errorf("album = %q, want it left for the user to choose", info.Album)
	}
	if info.AlbumID != 0 {
		t.Errorf("album id = %d, want it left unset too", info.AlbumID)
	}
	// The recording itself was agreed on: its id and its lyrics are in the file.
	if !info.HasLyrics() {
		t.Error("the agreed recording's lyrics were not embedded")
	}
}

// TestOutputPathKeepsOrReplacesAnExistingFile covers the two answers to "that
// name is taken": skip it (the default), keep it and number the copy, or replace
// it. The three are decided by the destination file — the folder this run writes
// into — not by any record of an earlier run. Numbering keeps counting past (1).
func TestOutputPathKeepsOrReplacesAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), "")
	base := strings.TrimSuffix(danzaName, filepath.Ext(danzaName))

	existing := filepath.Join(out, base+".flac")
	if err := os.WriteFile(existing, []byte("an older decryption"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Skip: nothing is written and the old file is untouched.
	skipped, err := Process(context.Background(), src, Options{OutputDir: out, Lyrics: LyricsOff}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if !skipped.Cached || skipped.OutputPath != existing {
		t.Fatalf("skip = cached %v at %q, want cached at %q", skipped.Cached, skipped.OutputPath, existing)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "an older decryption" {
		t.Errorf("skip wrote over the file: %q, %v", got, err)
	}

	// Keep: numbered copies beside it, (1) then (2).
	for i := 1; i <= 2; i++ {
		res, err := Process(context.Background(), src, Options{
			OutputDir: out, Lyrics: LyricsOff, Existing: ExistingKeep,
		}, nil)
		if err != nil {
			t.Fatalf("Process: %v", err)
		}
		if got, want := filepath.Base(res.OutputPath), fmt.Sprintf("%s (%d).flac", base, i); got != want {
			t.Errorf("output name = %q, want %q", got, want)
		}
	}

	replaced, err := Process(context.Background(), src, Options{
		OutputDir: out, Lyrics: LyricsOff, Existing: ExistingOverwrite,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if replaced.OutputPath != existing {
		t.Errorf("overwrite wrote %q, want the existing %q", replaced.OutputPath, existing)
	}
	if fi, err := os.Stat(existing); err != nil || fi.Size() <= int64(len("an older decryption")) {
		t.Errorf("the old file was not replaced: %v, %v", fi, err)
	}
}

// TestProcessUsesTheContainersIDWithoutSearching pins the old path unchanged: a
// container that names its own track is taken at its word, so the lyrics are
// fetched by id and the catalogue is never searched.
func TestProcessUsesTheContainersIDWithoutSearching(t *testing.T) {
	const metaJSON = `{"format":"flac","musicId":123456,"musicName":"Known Title",
	 "artist":[["Known Artist",9]],"album":"Known Album","duration":214253}`
	cat := &catalogue{search: danzaSearchReply, lyric: danzaLyricReply}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, "Some File Name.ncm", coverArt(), flacPayload(), metaJSON)

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsEmbed,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	if got := cat.searches(); len(got) != 0 {
		t.Errorf("searched although the container names its track: %v", got)
	}
	if got := cat.fetches(); len(got) != 1 || got[0] != "123456" {
		t.Errorf("fetched %v, want the container's own id", got)
	}
	if res.MusicID != 123456 || res.Lyrics == nil {
		t.Errorf("result = %+v, want the id from the container and its lyrics", res)
	}
	if res.DisplayName != "Known Artist - Known Title" {
		t.Errorf("display name = %q, want the container's own", res.DisplayName)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	// The container's metadata wins over the file name, field by field.
	if info.Title != "Known Title" {
		t.Errorf("title = %q, want the container's", info.Title)
	}
	if len(info.Artists) != 1 || info.Artists[0] != "Known Artist" {
		t.Errorf("artists = %v, want the container's", info.Artists)
	}
	if info.Album != "Known Album" {
		t.Errorf("album = %q, want the container's", info.Album)
	}
	if info.MusicID != 123456 {
		t.Errorf("id in file = %d, want the container's", info.MusicID)
	}
	if filepath.Base(res.OutputPath) != "Known Artist - Known Title.flac" {
		t.Errorf("output name = %q, want it from the container's metadata", filepath.Base(res.OutputPath))
	}
}

// A track the catalogue has no words for is an answer, not a failed
// conversion. The instrumental placeholder must not reach the warnings (which
// the conversion page used to render as 歌词获取失败), must not write a .lrc,
// and must not set SearchLimited: nothing about this file is worth retrying.
func TestProcessReportsNoLyricsAsAnAnswerNotAFailure(t *testing.T) {
	const metaJSON = `{"format":"flac","musicId":123456,"musicName":"Pure Music Track",
	 "artist":[["Known Artist",9]],"album":"Known Album","duration":214253}`
	cat := &catalogue{lyric: `{"code":200,"lrc":{"lyric":"[00:05.00]纯音乐，请欣赏\n"}}`}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, "Some File Name.ncm", coverArt(), flacPayload(), metaJSON)
	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsEmbedAndFile,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if got := cat.fetches(); len(got) != 1 || got[0] != "123456" {
		t.Errorf("fetched %v, want the container's own id once", got)
	}
	if res.Lyrics != nil || res.LRCPath != "" {
		t.Errorf("a no-lyrics answer produced lyrics or a sidecar: %+v", res)
	}
	if !res.LyricsNone || res.LyricsFailed || res.SearchLimited {
		t.Errorf("flags = none:%v failed:%v limited:%v, want none:true failed:false limited:false",
			res.LyricsNone, res.LyricsFailed, res.SearchLimited)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("no lyrics became warnings: %v", res.Warnings)
	}
	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.MusicID != 123456 || info.Title != "Pure Music Track" || info.Album != "Known Album" || info.HasLyrics() {
		t.Errorf("written file = %+v, want the container identity and no lyrics", info)
	}
}

// A lookup that actually failed stays a failure: the distinction must not
// turn rate limits or broken responses into a permanent "no lyrics" answer.
func TestProcessKeepsARealLyricFailureAsFailed(t *testing.T) {
	const metaJSON = `{"format":"flac","musicId":123456,"musicName":"Known Title",
	 "artist":[["Known Artist",9]],"album":"Known Album","duration":214253}`
	cat := &catalogue{lyric: `{"code":405,"msg":"busy"}`}
	client := fakeLyricClient(t, cat)
	dir := t.TempDir()
	src := writeNCM(t, dir, "Some File Name.ncm", coverArt(), flacPayload(), metaJSON)
	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsEmbed,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if res.Lyrics != nil || res.LyricsNone || !res.LyricsFailed {
		t.Errorf("flags = lyrics:%v none:%v failed:%v, want a real failure", res.Lyrics, res.LyricsNone, res.LyricsFailed)
	}
	if len(res.Warnings) == 0 {
		t.Error("a real lyric failure lost its warning")
	}
}

// danzaMeta is the container metadata of the file the tags feature is about: it
// names its own track and release, so the conversion needs no search and the
// album id is the container's own.
const danzaMeta = `{"format":"flac","musicId":2008994719,"musicName":"Danza Kuduro",
 "artist":[["Lucenzo",0],["Don Omar",0]],"album":"Ritmo Do Brasil","albumId":18905,"duration":214253}`

// danzaAlbumReply is the release the fake catalogue places that track on. The
// label and the position exist nowhere else, which is why the conversion has to
// ask for them.
const danzaAlbumReply = `{"code":200,"album":{"id":18905,"name":"Ritmo Do Brasil",
 "company":"Lantis","publishTime":1059580800000,"subType":"录音室版"},
 "songs":[{"id":2008994719,"no":5,"disc":1},{"id":7,"no":6,"disc":1}]}`

// TestProcessWritesTheReleaseFromTheAlbum: a conversion learns the year, the
// track number, the disc and the label from the album the container named — one
// request, no search — and writes them into the output file.
func TestProcessWritesTheReleaseFromTheAlbum(t *testing.T) {
	cat := &catalogue{album: danzaAlbumReply}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), danzaMeta)

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsOff,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	if got := cat.searches(); len(got) != 0 {
		t.Errorf("searched although the container named its album: %v", got)
	}
	if got := cat.albumFetches(); len(got) != 1 || got[0] != "18905" {
		t.Errorf("album fetches = %v, want the container's own album id once", got)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.Year != 2003 || info.Track != 5 || info.Disc != 1 || info.Label != "Lantis" {
		t.Errorf("release = year %d track %d disc %d label %q, want the album's values",
			info.Year, info.Track, info.Disc, info.Label)
	}
	// The identity the container carried is unchanged, id and album id included.
	if info.MusicID != 2008994719 || info.AlbumID != 18905 {
		t.Errorf("ids = %d/%d, want the container's own", info.MusicID, info.AlbumID)
	}
	if info.Title != "Danza Kuduro" || info.Album != "Ritmo Do Brasil" {
		t.Errorf("name = %q/%q, want the container's", info.Title, info.Album)
	}

	// A second file from the same album costs no second request: the client
	// remembers the answer for the life of the process.
	const repriseMeta = `{"format":"flac","musicId":2008994719,"musicName":"Danza Kuduro (Reprise)",
	 "artist":[["Lucenzo",0],["Don Omar",0]],"album":"Ritmo Do Brasil","albumId":18905,"duration":214253}`
	src2 := writeNCM(t, dir, "Lucenzo; Don Omar - Danza Kuduro (Reprise).ncm", coverArt(), flacPayload(), repriseMeta)
	if _, err := Process(context.Background(), src2, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsOff,
		Client:    client,
	}, nil); err != nil {
		t.Fatalf("second Process: %v", err)
	}
	if got := cat.albumFetches(); len(got) != 1 {
		t.Errorf("two files of one album made %d album request(s), want 1", len(got))
	}
}

// TestProcessSurvivesAnAlbumTheCatalogueWillNotServe keeps the optional data
// optional: a release detail the catalogue will not answer adds no warning and
// fails nothing, and the conversion still produces a complete file.
func TestProcessSurvivesAnAlbumTheCatalogueWillNotServe(t *testing.T) {
	cat := &catalogue{albumStatus: http.StatusInternalServerError}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), danzaMeta)

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsOff,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("a failed album lookup failed the conversion: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("a failed optional lookup added warnings: %v", res.Warnings)
	}
	if _, err := os.Stat(res.OutputPath); err != nil {
		t.Fatalf("no output file: %v", err)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.Year != 0 || info.Track != 0 || info.Disc != 0 || info.Label != "" {
		t.Errorf("release = year %d track %d disc %d label %q, want nothing written from a failed lookup",
			info.Year, info.Track, info.Disc, info.Label)
	}
	// The rest of the conversion is untouched: the file is still the track the
	// container named.
	if info.MusicID != 2008994719 || info.Title != "Danza Kuduro" || info.Album != "Ritmo Do Brasil" {
		t.Errorf("the conversion lost the container's own tags: %+v", info)
	}
}

// danzaSongReply is what the per-song fallback answers for a container that names
// no album: the release id, its date and company, and the track's own position.
const danzaSongReply = `{"code":200,"songs":[{"id":2008994719,"no":5,"disc":"1",
 "album":{"id":18905,"name":"Ritmo Do Brasil","company":"Lantis","publishTime":1059580800000,"subType":"录音室版"}}]}`

// TestProcessFallsBackToTheSongCall: the library this program was built for has
// song ids and no album ids — the album id was never written before this version
// — so a conversion that could only follow an album id would fill none of the
// four fields. One per-song call turns the id the container does have into the
// release, its date, its label and the track's position; the album id it learns
// is written into the file, so the next file of the same release can use the
// cheaper album call instead.
func TestProcessFallsBackToTheSongCall(t *testing.T) {
	const noAlbumID = `{"format":"flac","musicId":2008994719,"musicName":"Danza Kuduro",
 "artist":[["Lucenzo",0],["Don Omar",0]],"album":"Ritmo Do Brasil","duration":214253}`
	cat := &catalogue{song: danzaSongReply}
	client := fakeLyricClient(t, cat)

	dir := t.TempDir()
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), noAlbumID)

	res, err := Process(context.Background(), src, Options{
		OutputDir: filepath.Join(dir, "out"),
		Lyrics:    LyricsOff,
		Client:    client,
	}, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if got := cat.songFetches(); len(got) != 1 || got[0] != "[2008994719]" {
		t.Errorf("song fetches = %v, want the container's own song id once", got)
	}

	info, err := tag.Inspect(res.OutputPath)
	if err != nil {
		t.Fatalf("Inspect output: %v", err)
	}
	if info.Year != 2003 || info.Track != 5 || info.Disc != 1 || info.Label != "Lantis" {
		t.Errorf("release = year %d track %d disc %d label %q, want the song call's values",
			info.Year, info.Track, info.Disc, info.Label)
	}
	if info.AlbumID != 18905 {
		t.Errorf("album id = %d, want the id the song call named (so the next pass is cheap)", info.AlbumID)
	}
	if info.MusicID != 2008994719 {
		t.Errorf("music id = %d, want the container's", info.MusicID)
	}
}

// TestProcessReplacesAnUnwritableLeftoverTemp: a batch stopped mid-copy leaves a
// ".part" behind, and on an exFAT volume that leftover can come back unreadable
// or read-only — from then on every run on that track failed with "create
// output: the file or directory is corrupted and unreadable", which no retry and
// no setting could clear. The temp is the program's own, so the next run removes
// it and writes again.
func TestProcessReplacesAnUnwritableLeftoverTemp(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	src := writeNCM(t, dir, danzaName, coverArt(), flacPayload(), danzaMeta)
	client := fakeLyricClient(t, &catalogue{})
	opts := Options{OutputDir: out, Lyrics: LyricsOff, Client: client}

	// The first run names the output; the file is then removed so the second run
	// is a fresh decryption again.
	first, err := Process(context.Background(), src, opts, nil)
	if err != nil {
		t.Fatalf("first Process: %v", err)
	}
	if err := os.Remove(first.OutputPath); err != nil {
		t.Fatal(err)
	}
	stale := first.OutputPath + ".part"
	if err := os.WriteFile(stale, []byte("half a track from a cancelled run"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stale, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stale, 0o644) })

	res, err := Process(context.Background(), src, opts, nil)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if _, err := os.Stat(res.OutputPath); err != nil {
		t.Fatalf("no output was written: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("the leftover .part is still there")
	}
}

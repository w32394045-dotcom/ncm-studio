package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"ncm-studio/internal/tag"
)

// TestTagEntriesReadAndWrite covers the manual editor's API: every field the
// file carries comes back, and the write replaces the block with what was sent.
func TestTagEntriesReadAndWrite(t *testing.T) {
	c := newCoverServer(t)
	path, _ := c.track(t, "tags.flac", jpegFixture(9), 0)

	var view tagsView
	getJSON(t, c.URL+"/api/tags?path="+path, &view)
	if !view.Editable || view.Format != "flac" {
		t.Fatalf("view = %+v, want an editable flac file", view)
	}
	if !hasTagEntry(view.Entries, "TITLE", "Danza Kuduro") {
		t.Fatalf("entries = %+v, want the file's own title", view.Entries)
	}

	before, err := tag.AudioFingerprint(path)
	if err != nil {
		t.Fatal(err)
	}

	payload, err := json.Marshal(map[string]any{
		"path": path,
		"entries": []tag.Entry{
			{Key: "TITLE", Value: "Edited Title"},
			{Key: "COMPOSER", Value: "A Composer"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(c.URL+"/api/tags", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/tags: status %d (%s)", resp.StatusCode, body)
	}

	var after tagsView
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatal(err)
	}
	if !hasTagEntry(after.Entries, "TITLE", "Edited Title") {
		t.Errorf("entries = %+v, want the edited title", after.Entries)
	}
	if !hasTagEntry(after.Entries, "COMPOSER", "A Composer") {
		t.Errorf("entries = %+v, want the added field", after.Entries)
	}
	if hasTagEntry(after.Entries, "ARTIST", "Lucenzo") {
		t.Errorf("entries = %+v, want the unlisted field gone", after.Entries)
	}
	if got, err := tag.AudioFingerprint(path); err != nil || got != before {
		t.Error("the audio payload changed")
	}
}

// TestCoverBatchWritesOneImageToEveryFile is the batch upload: one picked image,
// many files, every one of them written.
func TestCoverBatchWritesOneImageToEveryFile(t *testing.T) {
	c := newCoverServer(t)
	first, _ := c.track(t, "first.flac", jpegFixture(1), 0)
	second, _ := c.track(t, "second.flac", jpegFixture(2), 0)

	wanted := jpegFixture(77)
	items := c.postBatch(t, "upload", []string{first, second}, "shared.jpg", wanted)
	if len(items) != 2 {
		t.Fatalf("results = %+v, want two", items)
	}
	for _, it := range items {
		if !it.OK {
			t.Fatalf("%s: %s", it.Path, it.Reason)
		}
	}
	for _, p := range []string{first, second} {
		art, err := tag.ReadCover(p)
		if err != nil || art == nil {
			t.Fatalf("%s: no cover written: %v", filepath.Base(p), err)
		}
		if !bytes.Equal(art.Data, wanted) {
			t.Errorf("%s: the cover written is not the one uploaded", filepath.Base(p))
		}
	}
}

// TestCoverBatchRestoreKeepsEachFilesOwnOriginal is the failure the user named:
// after one shared image was written over a selection, restoring the originals
// must give every file its own artwork back 鈥?not one of them copied everywhere.
//
// Neither manifest is opened first, so the originals have to be filed by the
// batch itself before it writes; a batch that skipped that would have nothing to
// restore and would fall back to the catalogue for all of them.
func TestCoverBatchRestoreKeepsEachFilesOwnOriginal(t *testing.T) {
	c := newCoverServer(t)
	firstArt := jpegFixture(11)
	secondArt := jpegFixture(22)
	// Different audio on purpose: the cover library is keyed by the audio
	// fingerprint, and two fixtures with identical audio are (correctly) one
	// track with one original.
	first := c.trackWithAudio(t, "first.flac", firstArt, 1)
	second := c.trackWithAudio(t, "second.flac", secondArt, 2)

	shared := jpegFixture(33)
	for _, it := range c.postBatch(t, "upload", []string{first, second}, "shared.jpg", shared) {
		if !it.OK {
			t.Fatalf("%s: %s", it.Path, it.Reason)
		}
	}
	for _, p := range []string{first, second} {
		art, err := tag.ReadCover(p)
		if err != nil || art == nil || !bytes.Equal(art.Data, shared) {
			t.Fatalf("%s: the batch image was not written", filepath.Base(p))
		}
	}

	items := c.postBatch(t, "original", []string{first, second}, "", nil)
	for _, it := range items {
		if !it.OK {
			t.Fatalf("%s: %s", it.Path, it.Reason)
		}
		if it.FellBack {
			t.Errorf("%s: fell back to the catalogue although it had its own original", filepath.Base(it.Path))
		}
	}

	for p, want := range map[string][]byte{first: firstArt, second: secondArt} {
		art, err := tag.ReadCover(p)
		if err != nil || art == nil {
			t.Fatalf("%s: no cover after restore: %v", filepath.Base(p), err)
		}
		if !bytes.Equal(art.Data, want) {
			t.Errorf("%s: restored artwork is not its own original", filepath.Base(p))
		}
	}
}

// TestCoverBatchRefusesAnUnknownAction: the action is a closed set, and a typo
// is a bad request rather than a batch that silently does nothing.
func TestCoverBatchRefusesAnUnknownAction(t *testing.T) {
	c := newCoverServer(t)
	path, _ := c.track(t, "song.flac", jpegFixture(1), 0)

	body, contentType := c.batchBody(t, "sideways", []string{path}, "", nil)
	resp, err := http.Post(c.URL+"/api/cover/batch", contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

// postBatch sends one form upload and decodes the per-file results.
func (c coverServer) postBatch(t *testing.T, action string, paths []string, name string, image []byte) []coverBatchResult {
	t.Helper()
	body, contentType := c.batchBody(t, action, paths, name, image)
	resp, err := http.Post(c.URL+"/api/cover/batch", contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/cover/batch (%s): status %d (%s)", action, resp.StatusCode, out)
	}
	var res struct {
		Items []coverBatchResult `json:"items"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	return res.Items
}

// batchBody builds the multipart form the batch endpoint reads.
func (c coverServer) batchBody(t *testing.T, action string, paths []string, name string, image []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("action", action); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if err := w.WriteField("paths", p); err != nil {
			t.Fatal(err)
		}
	}
	if image != nil {
		part, err := w.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(image); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}

func hasTagEntry(entries []tag.Entry, key, value string) bool {
	for _, e := range entries {
		if e.Key == key && e.Value == value {
			return true
		}
	}
	return false
}

// trackWithAudio writes a FLAC fixture whose audio payload is unique to seed, so
// two fixtures are two different tracks to the cover library.
func (c coverServer) trackWithAudio(t *testing.T, name string, art []byte, seed byte) string {
	t.Helper()
	audio := make([]byte, 150_000)
	for i := range audio {
		audio[i] = byte(i*13) + seed
	}
	streamInfo := append([]byte{0, 0, 0, 34}, make([]byte, 34)...)
	prefix := tag.BuildFLACMetadata(&tag.FLACSource{StreamInfo: streamInfo}, &tag.Tags{
		Title:     "Track " + string(rune('A'+seed)),
		Artists:   []string{"Someone"},
		Cover:     art,
		CoverMIME: "image/jpeg",
	})
	path := filepath.Join(c.dir, name)
	if err := os.WriteFile(path, append(prefix, audio...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

// TestCreditStartCarriesTheQuickMode covers the page's half of the quick mode:
// the flag is per item, so it has to survive the request and be waiting on the
// item the processor is handed. A request that does not mention it must leave it
// off — the question a batch would otherwise ask is the owner's choice to give
// up, and it must never be given up by default.
func TestCreditStartCarriesTheQuickMode(t *testing.T) {
	srv, _, _, credit := newTestServerPools(t, nil)

	start := func(t *testing.T, name string, body map[string]any) {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Post(srv.URL+"/api/credit/start", "application/json", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: start status %d", name, resp.StatusCode)
		}
	}

	// The quick mode asked for: the first candidate may be written, so the item
	// says so.
	withFast := filepath.Join(t.TempDir(), "fast.flac")
	start(t, "fast", map[string]any{"paths": []string{withFast}, "fast": true})
	waitIdle(t, credit)
	items := credit.Snapshot()
	if len(items) != 1 {
		t.Fatalf("queued %d item(s), want 1", len(items))
	}
	if !items[0].Fast {
		t.Error("Fast did not reach the processor; the batch would still stop to ask")
	}

	// A page that does not mention it (an older cached build, or one written
	// before this switch existed) must get the ordinary behaviour.
	plain := filepath.Join(t.TempDir(), "plain.flac")
	start(t, "plain", map[string]any{"paths": []string{plain}})
	waitIdle(t, credit)
	items = credit.Snapshot()
	if len(items) != 1 {
		t.Fatalf("queued %d item(s), want 1", len(items))
	}
	if items[0].Fast {
		t.Error("Fast was set for a batch that did not ask for it")
	}
}

// TestCreditStartStillCarriesTheOlderSwitches keeps the quick mode from being
// bolted on at the cost of what the request already carried: the fields a batch
// may write and the overwrite flag are what make a correction run different from
// a first pass, and they travel together.
func TestCreditStartStillCarriesTheOlderSwitches(t *testing.T) {
	srv, _, _, credit := newTestServerPools(t, nil)

	path := filepath.Join(t.TempDir(), "tie.flac")
	payload, err := json.Marshal(map[string]any{
		"paths":     []string{path},
		"fields":    []string{"album", "track"},
		"overwrite": true,
		"fast":      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srv.URL+"/api/credit/start", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start status %d", resp.StatusCode)
	}

	waitIdle(t, credit)
	items := credit.Snapshot()
	if len(items) != 1 {
		t.Fatalf("queued %d item(s), want 1", len(items))
	}
	it := items[0]
	if !it.Fast || !it.Force {
		t.Errorf("fast=%v force=%v, want both set", it.Fast, it.Force)
	}
	if len(it.Fields) != 2 || it.Fields[0] != "album" {
		t.Errorf("fields = %v, want the two the request named", it.Fields)
	}
}

// TestCreditStartCarriesFillOnly: the mode decides the two switches beside it
// rather than sharing the decision with them. Every field is in scope — the page
// need not know which ones are gaps — and a replace is refused, so an overwrite
// box left ticked from an earlier batch cannot turn a fill into an overwrite.
func TestCreditStartCarriesFillOnly(t *testing.T) {
	srv, _, _, credit := newTestServerPools(t, nil)

	path := filepath.Join(t.TempDir(), "fill.flac")
	payload, err := json.Marshal(map[string]any{
		"paths":     []string{path},
		"fillOnly":  true,
		"overwrite": true,
		"fields":    []string{"year"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srv.URL+"/api/credit/start", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start status %d", resp.StatusCode)
	}

	waitIdle(t, credit)
	items := credit.Snapshot()
	if len(items) != 1 {
		t.Fatalf("queued %d item(s), want 1", len(items))
	}
	it := items[0]
	if !it.FillOnly {
		t.Error("FillOnly did not reach the processor")
	}
	if it.Force {
		t.Error("overwrite was kept although fill-only refuses to replace anything")
	}
	if len(it.Fields) != 0 {
		t.Errorf("fields = %v, want all of them: the mode picks the gaps itself", it.Fields)
	}
}

// TestCreditStartRefusesAnEmptySelection is the guard the flag must not weaken:
// a batch with no files is still a mistake, not an empty success.
func TestCreditStartRefusesAnEmptySelection(t *testing.T) {
	srv, _, _, _ := newTestServerPools(t, nil)

	payload, err := json.Marshal(map[string]any{"paths": []string{}, "fast": true})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srv.URL+"/api/credit/start", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an empty selection", resp.StatusCode)
	}
}

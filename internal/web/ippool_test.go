package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"ncm-studio/internal/ippool"
)

// The IP pool page's API is wired to the process-wide pool: its state answers
// before a subscription exists, and its settings round-trip. No real network
// is involved.
func TestIPPoolStateAndSettingsRoutes(t *testing.T) {
	c := newCoverServer(t)
	m := ippool.New(filepath.Join(c.workspace, "ippool.json"))
	t.Cleanup(m.Close)
	c.app.SetIPPool(m)

	resp, err := http.Get(c.URL + "/api/ip/state")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/ip/state: %d %s", resp.StatusCode, body)
	}
	var snap ippool.Snapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.HasSubscription || len(snap.Nodes) != 0 || snap.Enabled {
		t.Errorf("fresh pool = %+v, want an empty, disabled pool", snap)
	}
	// Credentials never leave the pool: a snapshot has no field for outbound
	// options at all.
	if strings.Contains(string(body), "outbound") {
		t.Errorf("snapshot leaks outbound details: %s", body)
	}

	// Turning on auto-refetch with a cap round-trips.
	payload, _ := json.Marshal(map[string]any{"autoRefetch": true, "maxRefetch": 7})
	resp2, err := http.Post(c.URL+"/api/ip/settings", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/ip/settings: %d %s", resp2.StatusCode, body2)
	}
	var after ippool.Snapshot
	if err := json.Unmarshal(body2, &after); err != nil {
		t.Fatal(err)
	}
	if !after.AutoRefetch || after.MaxRefetch != 7 {
		t.Errorf("settings after POST = %+v, want autoRefetch true, max 7", after)
	}

	// A bad import body is a 400, not a crash.
	resp3, err := http.Post(c.URL+"/api/ip/import", "application/json", strings.NewReader("{"))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Errorf("bad import status = %d, want 400", resp3.StatusCode)
	}
}

// Without a pool wired (as in every other test and any build that has none),
// the IP pool routes say so instead of panicking.
func TestIPPoolRoutesWithoutAPoolAnswer503(t *testing.T) {
	c := newCoverServer(t)
	resp, err := http.Get(c.URL + "/api/ip/state")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 without a pool", resp.StatusCode)
	}
}

//go:build with_utls

package ippool

import (
	"path/filepath"
	"testing"
)

// A user's subscription turned out to be 50 vless + ws + tls + uTLS(chrome)
// nodes.  The v1.7.9 release was built with only `with_quic`; the nodes were
// saved, but sing-box refused to start with "uTLS is not included in this
// build, rebuild with -tags with_utls".  This test builds a box from such a
// link (no connection is made) and only runs when the test binary is compiled
// with with_utls — the same tag the release build must carry.
func TestVlessWebsocketTLSWithUTLSStartsTheBox(t *testing.T) {
	line := "vless://11111111-1111-1111-1111-111111111111@example.com:443?encryption=none&security=tls&sni=example.com&fp=chrome&type=ws&path=%2Fws&host=example.com#utls-node"
	nodes, _, err := ParseSubscription([]byte(line))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(nodes))
	}
	m := New(filepath.Join(t.TempDir(), "ippool.json"))
	m.mu.Lock()
	m.state = State{
		Version: stateVersion, Enabled: true, MaxRefetch: 3,
		Nodes: nodes, History: map[string]*IPRecord{},
	}
	err = m.rebuildLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatalf("sing-box would not start with a vless/ws/tls/uTLS node (built without with_utls?): %v", err)
	}
	t.Cleanup(m.Close)
	if len(m.rts) != 1 {
		t.Errorf("outbound transports = %d, want 1", len(m.rts))
	}
}

package ippool

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// ── subscription parsing ───────────────────────────────────────────────────

func TestParseSubscriptionReadsTheCommonLinkTypes(t *testing.T) {
	vmessPayload := `{"v":"2","ps":"VM 节点","add":"vm.example.com","port":"443","id":"11111111-1111-1111-1111-111111111111","aid":"2","scy":"aes-128-gcm","net":"ws","type":"none","host":"cdn.example.com","path":"/ws","tls":"tls","sni":"sni.example.com","fp":"chrome"}`
	lines := []string{
		"vmess://" + b64(vmessPayload),
		"vless://uuid-1@vl.example.com:443?encryption=none&security=reality&sni=www.example.com&fp=chrome&pbk=pubkey&sid=ab12&type=grpc&serviceName=svc&flow=xtls-rprx-vision#VL%20Node",
		"trojan://pass123@tr.example.com:443?sni=tr.example.com&type=ws&path=%2Fws&host=cdn.example.com&allowInsecure=1#TR",
		"ss://" + b64("aes-256-gcm:secret") + "@ss.example.com:8388#SS",
		"hysteria2://pw@hy.example.com:8443?sni=hy.example.com&obfs=salamander&obfs-password=op&insecure=1#HY",
		"tuic://uuid-2:pw2@tuic.example.com:443?congestion_control=bbr&alpn=h3&sni=tuic.example.com&allow_insecure=1#TUIC",
		"ssr://ignored",
	}
	body := []byte(b64(strings.Join(lines, "\n")))
	nodes, rep, err := ParseSubscription(body)
	if err != nil {
		t.Fatalf("ParseSubscription: %v", err)
	}
	if len(nodes) != 6 {
		t.Fatalf("nodes = %d, want 6", len(nodes))
	}
	if rep.Skipped != 1 || len(rep.Unsupported) != 1 || rep.Unsupported[0] != "ssr" {
		t.Errorf("report = %+v, want one skipped ssr line", rep)
	}
	byName := map[string]*Node{}
	ob := map[string]map[string]any{}
	for _, n := range nodes {
		byName[n.Name] = n
		var m map[string]any
		if err := json.Unmarshal(n.Outbound, &m); err != nil {
			t.Fatal(err)
		}
		ob[n.Name] = m
	}
	check := func(name, key, want string) {
		t.Helper()
		n := byName[name]
		if n == nil {
			t.Errorf("node %q missing", name)
			return
		}
		got := fmt.Sprint(ob[name][key])
		if got != want {
			t.Errorf("%s: %s = %v, want %s", name, key, ob[name][key], want)
		}
	}
	check("VM 节点", "type", "vmess")
	check("VM 节点", "server", "vm.example.com")
	check("VM 节点", "uuid", "11111111-1111-1111-1111-111111111111")
	check("VM 节点", "alter_id", "2")
	check("VM 节点", "security", "aes-128-gcm")
	if tr, _ := ob["VM 节点"]["transport"].(map[string]any); tr == nil || tr["type"] != "ws" || tr["path"] != "/ws" {
		t.Errorf("vmess transport = %v", ob["VM 节点"]["transport"])
	}
	if tls, _ := ob["VM 节点"]["tls"].(map[string]any); tls == nil || tls["enabled"] != true || tls["server_name"] != "sni.example.com" {
		t.Errorf("vmess tls = %v", ob["VM 节点"]["tls"])
	}
	check("VL Node", "type", "vless")
	check("VL Node", "flow", "xtls-rprx-vision")
	if tls, _ := ob["VL Node"]["tls"].(map[string]any); tls == nil {
		t.Errorf("vless tls missing")
	} else if r, _ := tls["reality"].(map[string]any); r == nil || r["public_key"] != "pubkey" || r["short_id"] != "ab12" {
		t.Errorf("vless reality = %v", tls["reality"])
	}
	if tr, _ := ob["VL Node"]["transport"].(map[string]any); tr == nil || tr["type"] != "grpc" || tr["service_name"] != "svc" {
		t.Errorf("vless transport = %v", ob["VL Node"]["transport"])
	}
	check("TR", "type", "trojan")
	check("TR", "password", "pass123")
	if tls, _ := ob["TR"]["tls"].(map[string]any); tls == nil || tls["enabled"] != true || tls["insecure"] != true {
		t.Errorf("trojan tls = %v", ob["TR"]["tls"])
	}
	if tr, _ := ob["TR"]["transport"].(map[string]any); tr == nil || tr["type"] != "ws" || tr["path"] != "/ws" {
		t.Errorf("trojan transport = %v", ob["TR"]["transport"])
	}
	check("SS", "type", "shadowsocks")
	check("SS", "method", "aes-256-gcm")
	check("SS", "password", "secret")
	check("HY", "type", "hysteria2")
	check("HY", "password", "pw")
	if o, _ := ob["HY"]["obfs"].(map[string]any); o == nil || o["type"] != "salamander" || o["password"] != "op" {
		t.Errorf("hysteria2 obfs = %v", ob["HY"]["obfs"])
	}
	check("TUIC", "type", "tuic")
	check("TUIC", "uuid", "uuid-2")
	check("TUIC", "password", "pw2")
	check("TUIC", "congestion_control", "bbr")
	if tls, _ := ob["TUIC"]["tls"].(map[string]any); tls == nil || tls["server_name"] != "tuic.example.com" || fmt.Sprint(tls["alpn"]) != "[h3]" {
		t.Errorf("tuic tls = %v", ob["TUIC"]["tls"])
	}
}

func TestParseSubscriptionAcceptsPlainTextAndDedupes(t *testing.T) {
	line := "trojan://pw@example.com:443?sni=example.com#A"
	nodes, _, err := ParseSubscription([]byte(line + "\n" + line + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 {
		t.Errorf("nodes = %d, want 1 after dedupe", len(nodes))
	}
}

func TestParseSubscriptionRefusesClashYAMLWithAUsefulError(t *testing.T) {
	_, _, err := ParseSubscription([]byte("proxies:\n  - name: a\n    type: ss\n"))
	if err == nil || !strings.Contains(err.Error(), "Clash") {
		t.Errorf("err = %v, want one naming Clash", err)
	}
}

func TestParseSubscriptionReadsSingboxJSON(t *testing.T) {
	body := `{"outbounds":[
	 {"type":"trojan","tag":"节点A","server":"a.example.com","server_port":443,"password":"pw"},
	 {"type":"selector","tag":"group","outbounds":["节点A"]}]}`
	nodes, rep, err := ParseSubscription([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].Name != "节点A" || rep.Skipped != 1 {
		t.Fatalf("nodes = %+v report = %+v", nodes, rep)
	}
}

// ── an end-to-end fake: local HTTP proxy nodes + a fake NetEase ────────────

type fakeProxy struct {
	srv     *httptest.Server
	ip      string
	port    int
	mu      sync.Mutex
	cookies []string
}

// startFakeProxy runs a tiny HTTP forward proxy that stamps every forwarded
// request with the egress IP this "node" pretends to have, and answers the
// IP-echo URL itself (http://ip.test/ip).
func startFakeProxy(t *testing.T, ip string) *fakeProxy {
	t.Helper()
	fp := &fakeProxy{ip: ip}
	fp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		fp.cookies = append(fp.cookies, r.Header.Get("Cookie"))
		fp.mu.Unlock()
		// sing-box's HTTP outbound tunnels every destination, plain HTTP
		// included, with CONNECT. The fake proxy therefore speaks CONNECT and
		// relays bytes; the target tells nodes apart by the local source
		// address this dial binds (127.0.0.2, 127.0.0.3, ...).
		if r.Method != http.MethodConnect {
			http.Error(w, "want CONNECT", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Host == "ip.test:80" || r.URL.Host == "ip.test" {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				return
			}
			body := fmt.Sprintf(`{"ip":%q}`, ip)
			// Answer CONNECT first, read the inner GET, then reply — writing
			// the response before the request makes Go's client complain
			// about an unsolicited response on an idle channel.
			fmt.Fprintf(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
			if inner, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
				_ = inner
			}
			fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
			conn.Close()
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		src := net.ParseIP(ip)
		d := &net.Dialer{LocalAddr: &net.TCPAddr{IP: src}, Timeout: 5 * time.Second}
		target, err := d.Dial("tcp", r.URL.Host)
		if err != nil {
			fmt.Fprintf(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			conn.Close()
			return
		}
		fmt.Fprintf(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		done := make(chan struct{}, 2)
		go func() {
			io.Copy(target, rw)
			if tc, ok := target.(*net.TCPConn); ok {
				tc.CloseWrite()
			}
			done <- struct{}{}
		}()
		go func() {
			io.Copy(conn, target)
			done <- struct{}{}
		}()
		go func() {
			<-done
			<-done
			conn.Close()
			target.Close()
		}()
	}))
	t.Cleanup(fp.srv.Close)
	u, _ := url.Parse(fp.srv.URL)
	fmt.Sscanf(u.Port(), "%d", &fp.port)
	return fp
}

type fakeNetease struct {
	srv      *httptest.Server
	mu       sync.Mutex
	limited  map[string]bool
	hits     []string
	reqPerIP map[string]int
}

func newFakeNetease(t *testing.T, limited ...string) *fakeNetease {
	t.Helper()
	fn := &fakeNetease{limited: map[string]bool{}, reqPerIP: map[string]int{}}
	for _, ip := range limited {
		fn.limited[ip] = true
	}
	fn.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		fn.mu.Lock()
		fn.hits = append(fn.hits, ip+"|"+r.Header.Get("Cookie"))
		fn.reqPerIP[ip]++
		lim := fn.limited[ip]
		fn.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if lim && strings.HasPrefix(r.URL.Path, "/search") {
			io.WriteString(w, `{"code":405,"msg":"操作频繁，请稍候再试"}`)
			return
		}
		io.WriteString(w, `{"code":200,"result":{"songs":[]}}`)
	}))
	t.Cleanup(fn.srv.Close)
	return fn
}

func (fn *fakeNetease) setLimited(ip string, v bool) {
	fn.mu.Lock()
	fn.limited[ip] = v
	fn.mu.Unlock()
}

func (fn *fakeNetease) hitList() []string {
	fn.mu.Lock()
	defer fn.mu.Unlock()
	return append([]string(nil), fn.hits...)
}

func fakeNode(t *testing.T, id, name string, fp *fakeProxy, latency int64, status string) *Node {
	t.Helper()
	raw := fmt.Sprintf(`{"type":"http","server":"127.0.0.1","server_port":%d}`, fp.port)
	n := &Node{ID: id, Name: name, Type: "http", Server: "127.0.0.1", Port: fp.port,
		Outbound: json.RawMessage(raw), Status: status, LatencyMS: latency}
	if status == "alive" {
		n.EgressIP = fp.ip
	}
	return n
}

func newFakeManager(t *testing.T, nodes []*Node, limitURL string) *Manager {
	t.Helper()
	m := New(filepath.Join(t.TempDir(), "ippool.json"))
	m.probeURL = limitURL
	m.lookupURL = []string{"http://ip.test/ip"}
	m.mu.Lock()
	m.state = State{Version: stateVersion, Enabled: true, MaxRefetch: 3, Nodes: nodes, History: map[string]*IPRecord{}}
	err := m.rebuildLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	t.Cleanup(m.Close)
	return m
}

// A request through a refused IP is retried on the next IP in the same call;
// the refused IP is marked cooling and the new IP is recorded as used. The
// login cookie was stripped before it reached the proxy.
func TestRotationMovesToTheNextIPWithinOneRequest(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	p2 := startFakeProxy(t, "127.0.0.3")
	ne := newFakeNetease(t, "127.0.0.2")
	m := newFakeManager(t, []*Node{
		fakeNode(t, "a", "node-a", p1, 10, "alive"),
		fakeNode(t, "b", "node-b", p2, 20, "alive"),
	}, ne.srv.URL+"/api/album/test")

	req, _ := http.NewRequest("GET", ne.srv.URL+"/search?q=x", nil)
	req.Header.Set("Cookie", "MUSIC_U=secret-cookie")
	resp, err := (&http.Client{Transport: m.Transport(), Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"code":200`) {
		t.Fatalf("final response = %d %s, want the second IP's 200", resp.StatusCode, body)
	}
	hits := ne.hitList()
	if len(hits) != 2 || !strings.HasPrefix(hits[0], "127.0.0.2|") || !strings.HasPrefix(hits[1], "127.0.0.3|") {
		t.Fatalf("hits = %v, want node-a once then node-b once", hits)
	}
	for _, h := range hits {
		if !strings.HasSuffix(h, "|") {
			t.Errorf("a cookie reached the target through the proxy: %q", h)
		}
	}
	s := m.Snapshot()
	if len(s.History) != 2 {
		t.Fatalf("history = %+v, want two IPs", s.History)
	}
	byIP := map[string]IPView{}
	for _, h := range s.History {
		byIP[h.IP] = h
	}
	if !byIP["127.0.0.2"].Cooling || byIP["127.0.0.2"].LimitCount != 1 {
		t.Errorf("127.0.0.2 history = %+v, want cooling with one refusal", byIP["127.0.0.2"])
	}
	if byIP["127.0.0.3"].Uses != 1 || byIP["127.0.0.3"].Cooling {
		t.Errorf("127.0.0.3 history = %+v, want one use, not cooling", byIP["127.0.0.3"])
	}
	if s.Current != "b" {
		t.Errorf("current = %q, want b", s.Current)
	}
	// The same IP stays current while it works: one more request must not
	// spend the first IP again.
	req2, _ := http.NewRequest("GET", ne.srv.URL+"/search?q=y", nil)
	resp2, err := (&http.Client{Transport: m.Transport(), Timeout: 20 * time.Second}).Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp2.Body)
	resp2.Body.Close()
	if hits2 := ne.hitList(); len(hits2) != 3 || !strings.HasPrefix(hits2[2], "127.0.0.3|") {
		t.Errorf("second request hits = %v, want it to reuse b", hits2)
	}
}

// When every IP refuses, the caller gets the refusal back (the existing lyric
// client still sees the code 405 and applies its own cooldown) and all IPs are
// marked cooling. A further request with no usable IP reports the pool empty.
func TestRotationExhaustedReturnsRefusalAndMarksEveryIPS(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	p2 := startFakeProxy(t, "127.0.0.3")
	ne := newFakeNetease(t, "127.0.0.2", "127.0.0.3")
	m := newFakeManager(t, []*Node{
		fakeNode(t, "a", "node-a", p1, 10, "alive"),
		fakeNode(t, "b", "node-b", p2, 20, "alive"),
	}, ne.srv.URL+"/api/album/test")

	client := &http.Client{Transport: m.Transport(), Timeout: 20 * time.Second}
	resp, err := client.Get(ne.srv.URL + "/search?q=x")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"code":405`) {
		t.Fatalf("response = %d %s, want the 405 the last IP sent", resp.StatusCode, body)
	}
	if hits := ne.hitList(); len(hits) != 2 {
		t.Errorf("hits = %d, want both IPs tried once", len(hits))
	}
	s := m.Snapshot()
	if len(s.History) != 2 {
		t.Fatalf("history = %+v, want two cooling IPs", s.History)
	}
	for _, h := range s.History {
		if !h.Cooling || h.LimitCount != 1 {
			t.Errorf("history %s = %+v, want cooling once", h.IP, h)
		}
	}
	if !s.Exhausted {
		t.Error("exhausted = false, want true")
	}
	if _, err := client.Get(ne.srv.URL + "/search?q=y"); !errors.Is(err, ErrNoAvailableNode) {
		t.Errorf("err = %v, want ErrNoAvailableNode while every IP is cooling", err)
	}
}

// TestProbesNodesInParallelAndRecordsEgressIPs checks the "measure latency"
// path: each node is probed through its own outbound, latency is measured on a
// real request, and the egress IP comes back through the same node.
func TestProbesNodesRecordLatencyAndEgressIP(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	p2 := startFakeProxy(t, "127.0.0.3")
	ne := newFakeNetease(t)
	m := newFakeManager(t, []*Node{
		fakeNode(t, "a", "node-a", p1, 0, "untested"),
		fakeNode(t, "b", "node-b", p2, 0, "untested"),
	}, ne.srv.URL+"/api/album/test")
	res := m.Test(context.Background())
	if res.Tested != 2 || res.Alive != 2 || res.Dead != 0 {
		t.Fatalf("test result = %+v, want 2 alive", res)
	}
	s := m.Snapshot()
	got := map[string]string{}
	for _, n := range s.Nodes {
		got[n.Name] = n.Status + "|" + n.EgressIP
		// On Linux loopback the whole probe can finish inside the clock's
		// millisecond resolution, so 0 ms is a perfectly alive node.
		if n.Status == "alive" && n.LatencyMS < 0 {
			t.Errorf("%s latency = %d, want a non-negative number of milliseconds", n.Name, n.LatencyMS)
		}
	}
	if got["node-a"] != "alive|127.0.0.2" || got["node-b"] != "alive|127.0.0.3" {
		t.Errorf("probed nodes = %v", got)
	}
	if len(s.History) != 2 {
		t.Errorf("history = %+v, want the two egress IPs recorded", s.History)
	}
	if s.Current == "" {
		t.Error("current = empty, want the lowest-latency alive node selected")
	}
}

// Subscription for the refetch tests: serve sing-box JSON outbounds pointing at
// the local fake proxies, changing what it returns on later pulls.
type fakeSubscription struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls int
	pages [][]*fakeProxy
}

func newFakeSubscription(t *testing.T, pages ...[]*fakeProxy) *fakeSubscription {
	t.Helper()
	fs := &fakeSubscription{pages: pages}
	fs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		i := fs.calls
		fs.calls++
		if i >= len(fs.pages) {
			i = len(fs.pages) - 1
		}
		page := fs.pages[i]
		fs.mu.Unlock()
		var obs []any
		for i, p := range page {
			obs = append(obs, map[string]any{"type": "http", "tag": fmt.Sprintf("node-%d", i+1),
				"server": "127.0.0.1", "server_port": p.port})
		}
		json.NewEncoder(w).Encode(map[string]any{"outbounds": obs})
	}))
	t.Cleanup(fs.srv.Close)
	return fs
}

func (fs *fakeSubscription) callCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.calls
}

// With the opt-in ticked, exhausting the first page pulls the subscription
// again, probes the new nodes and continues the same request through a new IP.
func TestAutoRefetchFindsNewIPAndContinuesTheRequest(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	p2 := startFakeProxy(t, "127.0.0.3")
	ne := newFakeNetease(t, "127.0.0.2")
	sub := newFakeSubscription(t, []*fakeProxy{p1}, []*fakeProxy{p2})
	m := New(filepath.Join(t.TempDir(), "ippool.json"))
	m.probeURL = ne.srv.URL + "/api/album/test"
	m.lookupURL = []string{"http://ip.test/ip"}
	t.Cleanup(m.Close)

	if _, err := m.Import(context.Background(), sub.srv.URL); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res := m.Test(context.Background()); res.Alive != 1 {
		t.Fatalf("first test = %+v, want one alive", res)
	}
	m.SetSettings(Settings{Enabled: true, AutoRefetch: true, MaxRefetch: 3})

	client := &http.Client{Transport: m.Transport(), Timeout: 30 * time.Second}
	resp, err := client.Get(ne.srv.URL + "/search?q=x")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"code":200`) {
		t.Fatalf("final response = %d %s, want 200 after the refetch", resp.StatusCode, body)
	}
	if n := sub.callCount(); n != 2 {
		t.Errorf("subscription fetched %d times, want 2 (import + one refetch)", n)
	}
	s := m.Snapshot()
	// A pull replaces the node list with what the provider just returned;
	// nodes the provider no longer lists are gone from the pool (the history
	// of the IPs they used stays).
	if len(s.Nodes) != 1 || s.Nodes[0].EgressIP != "127.0.0.3" {
		t.Fatalf("nodes after refetch = %+v (calls=%d msg=%s), want just the new node .3", s.Nodes, sub.callCount(), s.LastRefetchMessage)
	}
	byIP := map[string]IPView{}
	for _, h := range s.History {
		byIP[h.IP] = h
	}
	if !byIP["127.0.0.2"].Cooling {
		t.Errorf("127.0.0.2 = %+v, want cooling", byIP["127.0.0.2"])
	}
	if byIP["127.0.0.3"].Uses != 1 {
		t.Errorf("127.0.0.3 = %+v, want it recorded as used by the retried request", byIP["127.0.0.3"])
	}
	hits := ne.hitList()
	// [probe .2, search .2 (405), probe .3, search .3 (200)]
	if len(hits) < 4 || !strings.HasPrefix(hits[len(hits)-1], "127.0.0.3|") || !strings.HasPrefix(hits[len(hits)-2], "127.0.0.3|") {
		t.Errorf("hits = %v, want the retry through the new IP after the probe", hits)
	}
}

// A fixed subscription cannot produce new IPs. With AutoRefetch on and a limit
// of three, the pool pulls exactly three more times, then stops and returns
// the refusal instead of looping forever.
func TestAutoRefetchIsBoundedWhenTheSubscriptionIsFixed(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	ne := newFakeNetease(t, "127.0.0.2")
	sub := newFakeSubscription(t, []*fakeProxy{p1}) // always the same node
	m := New(filepath.Join(t.TempDir(), "ippool.json"))
	m.probeURL = ne.srv.URL + "/api/album/test"
	m.lookupURL = []string{"http://ip.test/ip"}
	t.Cleanup(m.Close)

	if _, err := m.Import(context.Background(), sub.srv.URL); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res := m.Test(context.Background()); res.Alive != 1 {
		t.Fatalf("first test = %+v", res)
	}
	m.SetSettings(Settings{Enabled: true, AutoRefetch: true, MaxRefetch: 3})

	client := &http.Client{Transport: m.Transport(), Timeout: 30 * time.Second}
	start := time.Now()
	resp, err := client.Get(ne.srv.URL + "/search?q=x")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("bounded refetch took %v, want the default 1s pauses only", elapsed)
	}
	if !strings.Contains(string(body), `"code":405`) {
		t.Fatalf("body = %s, want the 405 after the pulls ran out", body)
	}
	if n := sub.callCount(); n != 4 {
		t.Errorf("subscription fetched %d times, want 1 + 3", n)
	}
	s := m.Snapshot()
	if s.Refetched != 3 {
		t.Errorf("Refetched = %d, want 3", s.Refetched)
	}
	if len(s.Nodes) != 1 {
		t.Errorf("nodes = %d, want the one fixed node kept", len(s.Nodes))
	}
}

// persisted settings and history survive a restart (a new Manager over the same
// file), including a cooling IP.
func TestPoolStatePersistsAcrossRestart(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	p2 := startFakeProxy(t, "127.0.0.3")
	ne := newFakeNetease(t, "127.0.0.2")
	path := filepath.Join(t.TempDir(), "ippool.json")
	m := New(path)
	m.probeURL = ne.srv.URL + "/api/album/test"
	m.lookupURL = []string{"http://ip.test/ip"}
	m.mu.Lock()
	m.state = State{Version: stateVersion, Enabled: true, AutoRefetch: true, MaxRefetch: 7, History: map[string]*IPRecord{},
		Nodes: []*Node{fakeNode(t, "a", "node-a", p1, 10, "alive"), fakeNode(t, "b", "node-b", p2, 20, "alive")}}
	if err := m.rebuildLocked(); err != nil {
		t.Fatal(err)
	}
	m.mu.Unlock()
	resp, err := (&http.Client{Transport: m.Transport(), Timeout: 20 * time.Second}).Get(ne.srv.URL + "/search?q=x")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	m.Close()

	m2 := New(path)
	t.Cleanup(m2.Close)
	s := m2.Snapshot()
	if !s.Enabled || !s.AutoRefetch || s.MaxRefetch != 7 {
		t.Errorf("settings after restart = %+v", s)
	}
	if len(s.History) != 2 {
		t.Fatalf("history after restart = %+v, want 2", s.History)
	}
	for _, h := range s.History {
		if h.IP == "127.0.0.2" && !h.Cooling {
			t.Errorf("127.0.0.2 lost its cooling state across restart: %+v", h)
		}
	}
	info, _ := os.Stat(path)
	if runtime.GOOS != "windows" && info != nil && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("state file mode = %v, want private (0600)", info.Mode().Perm())
	}
	// The snapshot must never leak credentials.
	raw, _ := json.Marshal(s)
	if strings.Contains(string(raw), "server_port") || strings.Contains(string(raw), "password") {
		t.Error("snapshot contains outbound internals")
	}
}

// Importing a subscription replaces the nodes of a different subscription URL,
// keeping the same-URL measurements; a refetch of the same URL adds nodes.
func TestImportSwitchesProviderAndKeepsStateOnSameURL(t *testing.T) {
	p1 := startFakeProxy(t, "127.0.0.2")
	p2 := startFakeProxy(t, "127.0.0.3")
	ne := newFakeNetease(t)
	subA := newFakeSubscription(t, []*fakeProxy{p1})
	subB := newFakeSubscription(t, []*fakeProxy{p2})
	m := New(filepath.Join(t.TempDir(), "ippool.json"))
	m.probeURL = ne.srv.URL + "/api/album/test"
	m.lookupURL = []string{"http://ip.test/ip"}
	t.Cleanup(m.Close)

	res, err := m.Import(context.Background(), subA.srv.URL)
	if err != nil || res.Added != 1 {
		t.Fatalf("import A: %+v %v", res, err)
	}
	m.Test(context.Background())
	before := m.Snapshot()
	if len(before.Nodes) != 1 || before.Nodes[0].Status != "alive" {
		t.Fatalf("after A test: %+v", before.Nodes)
	}
	// Same URL again: the node is kept with its measurements.
	if _, err := m.Import(context.Background(), subA.srv.URL); err != nil {
		t.Fatal(err)
	}
	if s := m.Snapshot(); len(s.Nodes) != 1 || s.Nodes[0].Status != "alive" || s.Nodes[0].EgressIP != "127.0.0.2" {
		t.Errorf("same-URL import lost node state: %+v", s.Nodes)
	}
	// Different URL: old node and history go away.
	if _, err := m.Import(context.Background(), subB.srv.URL); err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	if len(s.Nodes) != 1 || s.Nodes[0].Status == "alive" || len(s.History) != 0 {
		t.Errorf("switching provider kept stale state: nodes=%+v history=%+v", s.Nodes, s.History)
	}
}

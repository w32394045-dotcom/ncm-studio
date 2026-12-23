package ippool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TestResult is what one "measure latency" run found.
type TestResult struct {
	Tested int `json:"tested"`
	Alive  int `json:"alive"`
	Dead   int `json:"dead"`
}

type probeResult struct {
	alive     bool
	latencyMS int64
	ip        string
	err       string
}

// probeNode measures one node through its own outbound — not through the
// selector — so a whole list can be probed concurrently without changing what
// the app's real requests use.
//
// The latency is a real HTTPS request to NetEase through the node (ping alone
// only proves the server answers TCP), and the egress IP comes from an
// IP-echo service asked through the same node. An IP that cannot be learned
// leaves the node alive with an empty egress IP: it can still carry requests,
// it just cannot be recognised as sharing an IP with another node.
func (m *Manager) probeNode(parent context.Context, rt *nodeRT) probeResult {
	ctx, cancel := context.WithTimeout(parent, singleProbeLimit)
	defer cancel()
	client := &http.Client{Transport: rt.tr, Timeout: singleProbeLimit}

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.probeURL, nil)
	if err != nil {
		return probeResult{err: err.Error()}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return probeResult{err: "网易云不可达: " + err.Error()}
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	latency := time.Since(start).Milliseconds()
	if resp.StatusCode != http.StatusOK {
		return probeResult{err: fmt.Sprintf("网易云返回 HTTP %d", resp.StatusCode)}
	}

	ip := ""
	for _, u := range m.lookupURL {
		if ip = m.lookupIP(ctx, client, u); ip != "" {
			break
		}
	}
	return probeResult{alive: true, latencyMS: latency, ip: ip}
}

func (m *Manager) lookupIP(ctx context.Context, client *http.Client, u string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "curl/8.0")
	req.Header.Set("Accept", "*/*")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512))
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(body))
	if strings.HasPrefix(text, "{") {
		var v struct {
			IP string `json:"ip"`
		}
		if json.Unmarshal(body, &v) == nil {
			text = strings.TrimSpace(v.IP)
		}
	}
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	if net.ParseIP(text) != nil {
		return text
	}
	return ""
}

// Test probes every node and returns the counts. Nodes that answer NetEase but
// already refuse search are not distinguished here: the first real search
// through a refused IP will hit the same 405 and the pool rotates then.
func (m *Manager) Test(ctx context.Context) TestResult {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.testLocked(ctx, nil)
}

func (m *Manager) testIDs(ctx context.Context, ids []string) TestResult {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.testLocked(ctx, ids)
}

// testLocked probes all nodes, or only the given ids. The caller holds opMu.
func (m *Manager) testLocked(ctx context.Context, only []string) TestResult {
	m.mu.Lock()
	if m.inst == nil {
		if err := m.rebuildLocked(); err != nil {
			m.lastError = err.Error()
		}
	}
	want := map[string]bool{}
	for _, id := range only {
		want[id] = true
	}
	type job struct {
		id string
		rt *nodeRT
	}
	var jobs []job
	for _, n := range m.state.Nodes {
		if len(only) > 0 && !want[n.ID] {
			continue
		}
		if rt := m.rts[n.ID]; rt != nil {
			jobs = append(jobs, job{id: n.ID, rt: rt})
		}
	}
	m.busy = "test"
	m.mu.Unlock()

	results := make(map[string]probeResult, len(jobs))
	sem := make(chan struct{}, probeWorkers)
	var wg sync.WaitGroup
	var rmu sync.Mutex
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			r := m.probeNode(ctx, j.rt)
			rmu.Lock()
			results[j.id] = r
			rmu.Unlock()
		}(j)
	}
	wg.Wait()

	total := 0
	for _, j := range jobs {
		if _, ok := results[j.id]; ok {
			total++
		}
	}
	m.applyProbeResults(results)
	m.mu.Lock()
	m.busy = ""
	m.mu.Unlock()
	alive, dead := 0, 0
	for _, r := range results {
		if r.alive {
			alive++
		} else {
			dead++
		}
	}
	return TestResult{Tested: total, Alive: alive, Dead: dead}
}

func (m *Manager) applyProbeResults(results map[string]probeResult) {
	m.mu.Lock()
	now := time.Now()
	for _, n := range m.state.Nodes {
		r, ok := results[n.ID]
		if !ok {
			continue
		}
		n.LastTest = now
		if !r.alive {
			n.Status = "dead"
			n.LatencyMS = 0
			n.LastError = r.err
			if m.state.Current == n.ID {
				m.state.Current = ""
			}
			continue
		}
		n.Status = "alive"
		n.LatencyMS = r.latencyMS
		if r.ip != "" {
			n.EgressIP = r.ip
			rec := m.ipRecordLocked(r.ip)
			rec.LastUsed = now
			addNodeName(rec, n.Name)
		}
		if r.ip == "" {
			n.LastError = "出口 IP 查不到（节点可用）"
		} else {
			n.LastError = ""
		}
	}
	m.saveLocked()
	m.mu.Unlock()
	// Choose the current node again if the old one died; when the pool is off
	// this is a no-op and Current simply stays empty.
	m.acquire(nil)
}

// ── exhaustion: pull the subscription again (when the user ticked it) ──────

// recover runs after acquire found nothing usable. It returns true when the
// pool has become usable again (after waiting for a cooldown expiry or pulling
// the subscription as the settings allow). One exhaustion episode allows
// MaxRefetch pulls; 0 means keep pulling until a usable IP appears, unless
// several consecutive pulls bring no new egress IP at all, in which case the
// pool pauses for a minute and says the subscription looks fixed.
func (m *Manager) recover(ctx context.Context, tried map[string]bool) bool {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if _, ok := m.acquire(tried); ok {
		return true
	}
	m.mu.Lock()
	auto := m.state.AutoRefetch
	url := m.state.SubscriptionURL
	stalled := m.stalled
	stallUntil := m.stallUntil
	if stalled >= 3 && !time.Now().Before(stallUntil) {
		// The pause is over: give an unlimited subscription another chance.
		m.stalled = 0
		stallUntil = time.Time{}
		m.stallUntil = time.Time{}
	}
	m.mu.Unlock()
	if !auto || url == "" || time.Now().Before(stallUntil) {
		return false
	}

	for {
		if ctx.Err() != nil {
			return false
		}
		m.mu.Lock()
		auto = m.state.AutoRefetch
		max := m.state.MaxRefetch
		used := m.refetchCount
		unlimited := max == 0
		m.mu.Unlock()
		if !auto {
			return false
		}
		if !unlimited && used >= max {
			m.mu.Lock()
			m.lastRefetchMessage = "这一轮自动重拉已达上限"
			m.mu.Unlock()
			return false
		}
		beforeIPs := m.knownIPSet()
		beforeIDs := m.snapshotIDs()
		m.mu.Lock()
		m.refetchCount++
		m.lastRefetchMessage = "正在重新拉取订阅…"
		m.mu.Unlock()

		_, err := m.importLocked(ctx, "")
		if err != nil {
			m.mu.Lock()
			m.lastRefetchMessage = "重拉订阅失败: " + err.Error()
			m.mu.Unlock()
			// A failed fetch is not a new IP; count it as a stalled attempt so
			// an unlimited loop cannot hammer a dead subscription endpoint.
			m.bumpStalled()
			if unlimited && m.stalledCount() >= 3 {
				m.startStallPause()
				return false
			}
			if !unlimited && m.refetchUsed() >= m.refetchMax() {
				return false
			}
			if !sleepCtx(ctx, time.Second) {
				return false
			}
			continue
		}
		if newIDs := m.newIDs(beforeIDs); len(newIDs) > 0 {
			m.testLocked(ctx, newIDs)
		}
		if _, ok := m.acquire(tried); ok {
			m.mu.Lock()
			m.lastRefetchMessage = "重拉后找到新的可用 IP"
			m.mu.Unlock()
			return true
		}
		if m.hasNewIP(beforeIPs) {
			m.mu.Lock()
			m.stalled = 0
			m.mu.Unlock()
		} else {
			m.bumpStalled()
		}
		if unlimited && m.stalledCount() >= 3 {
			m.startStallPause()
			return false
		}
		if !unlimited && m.refetchUsed() >= m.refetchMax() {
			m.mu.Lock()
			m.lastRefetchMessage = "这一轮自动重拉已达上限"
			m.mu.Unlock()
			return false
		}
		if !sleepCtx(ctx, time.Second) {
			return false
		}
	}
}

func (m *Manager) knownIPSet() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.state.History))
	for ip := range m.state.History {
		out[ip] = true
	}
	return out
}

func (m *Manager) hasNewIP(before map[string]bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.state.Nodes {
		if n.Status == "alive" && n.EgressIP != "" && !before[n.EgressIP] {
			return true
		}
	}
	return false
}

func (m *Manager) bumpStalled() {
	m.mu.Lock()
	m.stalled++
	m.mu.Unlock()
}

func (m *Manager) stalledCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stalled
}

func (m *Manager) startStallPause() {
	m.mu.Lock()
	m.stallUntil = time.Now().Add(time.Minute)
	m.lastRefetchMessage = "连续几次拉到的都没有新 IP：这个订阅看起来是固定的，先暂停一分钟"
	m.mu.Unlock()
}

func (m *Manager) refetchUsed() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refetchCount
}

func (m *Manager) refetchMax() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.MaxRefetch
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

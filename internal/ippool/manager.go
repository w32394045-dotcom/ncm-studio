package ippool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/group"
	M "github.com/sagernet/sing/common/metadata"
)

// IPRecord is the history of one egress IP: when it first appeared, how many
// requests it has served, and whether (and until when) NetEase has refused it.
type IPRecord struct {
	IP           string    `json:"ip"`
	FirstSeen    time.Time `json:"firstSeen,omitempty"`
	LastUsed     time.Time `json:"lastUsed,omitempty"`
	LimitedUntil time.Time `json:"limitedUntil,omitempty"`
	LimitCount   int       `json:"limitCount,omitempty"`
	Uses         int       `json:"uses,omitempty"`
	Nodes        []string  `json:"nodes,omitempty"`
}

// IPView is the history row the page shows. It carries no node credentials.
type IPView struct {
	IP           string    `json:"ip"`
	FirstSeen    time.Time `json:"firstSeen,omitempty"`
	LastUsed     time.Time `json:"lastUsed,omitempty"`
	LimitedUntil time.Time `json:"limitedUntil,omitempty"`
	LimitCount   int       `json:"limitCount"`
	Uses         int       `json:"uses"`
	Nodes        []string  `json:"nodes,omitempty"`
	Cooling      bool      `json:"cooling"`
	RemainingMS  int64     `json:"remainingMs,omitempty"`
}

// Snapshot is the whole pool state as the page may see it.
type Snapshot struct {
	Enabled            bool       `json:"enabled"`
	AutoRefetch        bool       `json:"autoRefetch"`
	MaxRefetch         int        `json:"maxRefetch"` // 0 means unlimited
	HasSubscription    bool       `json:"hasSubscription"`
	SubscriptionHost   string     `json:"subscriptionHost,omitempty"`
	UpdatedAt          time.Time  `json:"updatedAt,omitempty"`
	Current            string     `json:"current,omitempty"`
	Nodes              []NodeView `json:"nodes"`
	History            []IPView   `json:"history"`
	Refetched          int        `json:"refetched"`
	Exhausted          bool       `json:"exhausted"`
	Stalled            bool       `json:"stalled"`
	StallUntil         time.Time  `json:"stallUntil,omitempty"`
	CooldownSeconds    int        `json:"cooldownSeconds"`
	LastError          string     `json:"lastError,omitempty"`
	LastRefetchAt      time.Time  `json:"lastRefetchAt,omitempty"`
	LastRefetchMessage string     `json:"lastRefetchMessage,omitempty"`
	Busy               string     `json:"busy,omitempty"`
	Singbox            string     `json:"singbox"`
}

// State is persisted as <workspace>/ippool.json. It contains the subscription
// URL (a credential) and every node's outbound (more credentials), so the file
// is written 0600 and never logged.
type State struct {
	Version         int                  `json:"version"`
	SubscriptionURL string               `json:"subscriptionUrl,omitempty"`
	UpdatedAt       time.Time            `json:"updatedAt,omitempty"`
	Enabled         bool                 `json:"enabled"`
	AutoRefetch     bool                 `json:"autoRefetch"`
	MaxRefetch      int                  `json:"maxRefetch"`
	Nodes           []*Node              `json:"nodes"`
	History         map[string]*IPRecord `json:"history"`
	Current         string               `json:"current,omitempty"`
}

const stateVersion = 1

// Defaults chosen from what the existing NetEase client already measured: the
// search endpoint refuses for minutes after a handful of requests. The IP is
// left cooling for five minutes; if it is still refused after that, one more
// refusal only costs one request and the pool moves on again.
const defaultCooldown = 5 * time.Minute

const (
	defaultProbeURL  = "https://music.163.com/api/v1/album/172240"
	defaultSubAgent  = "v2rayN/7.10"
	probeWorkers     = 6
	singleProbeLimit = 12 * time.Second
)

var defaultIPLookupURLs = []string{
	"https://api.ipify.org?format=json",
	"https://ifconfig.me/ip",
	"https://icanhazip.com",
}

// nodeRT is one started sing-box outbound plus the HTTP transport that dials
// through it. It is rebuilt whenever the box is rebuilt.
type nodeRT struct {
	id  string
	out adapter.Outbound
	tr  *http.Transport
}

// Manager owns the pool, its persisted state and the embedded sing-box box.
type Manager struct {
	opMu sync.Mutex // serialises import / test / refetch / workspace switches
	mu   sync.Mutex // guards everything below

	path  string
	state State

	inst *box.Box
	sel  *group.Selector
	rts  map[string]*nodeRT

	// runtime-only bookkeeping for the "when the pool is exhausted, pull the
	// subscription again" policy
	refetchCount int
	exhausted    bool
	stalled      int
	stallUntil   time.Time
	busy         string
	lastError    string

	lastRefetchAt      time.Time
	lastRefetchMessage string

	cooldown  time.Duration
	probeURL  string
	lookupURL []string
	subClient *http.Client
	direct    *http.Transport
	rot       *Rotator
}

// Rotator is the http.RoundTripper handed to the NetEase clients. It is stable
// for the life of the Manager: it looks up the current node on every request,
// so rebuilding the box or toggling the pool needs no client re-wiring.
type Rotator struct{ m *Manager }

func (r *Rotator) RoundTrip(req *http.Request) (*http.Response, error) { return r.m.roundTrip(req) }

// ErrNoAvailableNode is returned when the pool is on but no node is alive (or
// every node is cooling and no re-pull produced a usable one), and no earlier
// rate-limit response is available to pass back to the caller.
var ErrNoAvailableNode = errors.New("ippool: no available node — import a subscription and test the nodes")

// New loads the state file at path (a missing file is a fresh pool).
func New(path string) *Manager {
	m := &Manager{
		path:      path,
		rts:       make(map[string]*nodeRT),
		cooldown:  defaultCooldown,
		probeURL:  defaultProbeURL,
		lookupURL: append([]string(nil), defaultIPLookupURLs...),
		subClient: &http.Client{Timeout: 30 * time.Second},
		direct:    http.DefaultTransport.(*http.Transport).Clone(),
	}
	m.rot = &Rotator{m: m}
	m.mu.Lock()
	m.loadLocked()
	m.mu.Unlock()
	return m
}

// Transport returns the RoundTripper that routes through the pool while the
// pool is enabled and has nodes, and falls back to a plain direct transport
// otherwise. Callers keep this one value forever.
func (m *Manager) Transport() http.RoundTripper { return m.rot }

// Start brings sing-box up from persisted state if there are nodes. It is safe
// to call once after New; a bad saved config is reported through LastError.
func (m *Manager) Start() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.state.Nodes) == 0 {
		return nil
	}
	return m.rebuildLocked()
}

// Close shuts sing-box down. The pool cannot be used afterwards.
func (m *Manager) Close() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeBoxLocked()
}

func (m *Manager) closeBoxLocked() {
	for _, rt := range m.rts {
		rt.tr.CloseIdleConnections()
	}
	m.rts = make(map[string]*nodeRT)
	m.sel = nil
	if m.inst != nil {
		_ = m.inst.Close()
		m.inst = nil
	}
}

func (m *Manager) loadLocked() {
	m.state = State{Version: stateVersion, History: make(map[string]*IPRecord), MaxRefetch: 3}
	data, err := os.ReadFile(m.path)
	if err != nil {
		return
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		m.lastError = "state file unreadable: " + err.Error()
		return
	}
	if st.History == nil {
		st.History = make(map[string]*IPRecord)
	}
	st.Version = stateVersion
	m.state = st
	now := time.Now()
	for _, n := range m.state.Nodes {
		if n.Status == "" {
			n.Status = "untested"
		}
		if !n.CooldownUntil.IsZero() && !n.CooldownUntil.After(now) {
			n.CooldownUntil = time.Time{}
		}
	}
}

// saveLocked writes the state file atomically. Failures are reported through
// LastError rather than failing the request that triggered them.
func (m *Manager) saveLocked() {
	data, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		m.lastError = "save pool state: " + err.Error()
		return
	}
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.lastError = "save pool state: " + err.Error()
		return
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		m.lastError = "save pool state: " + err.Error()
		return
	}
	if err := os.Rename(tmp, m.path); err != nil {
		m.lastError = "save pool state: " + err.Error()
	}
}

// SwitchWorkspace moves the pool to the state file of another workspace. The
// running box is replaced and the new workspace's file is loaded.
func (m *Manager) SwitchWorkspace(path string) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if path == m.path {
		m.mu.Unlock()
		return
	}
	m.closeBoxLocked()
	m.path = path
	m.state = State{}
	m.exhausted, m.stalled, m.refetchCount = false, 0, 0
	m.stallUntil = time.Time{}
	m.lastRefetchAt, m.lastRefetchMessage = time.Time{}, ""
	m.lastError = ""
	m.loadLocked()
	var nodes int
	m.mu.Unlock()

	m.mu.Lock()
	nodes = len(m.state.Nodes)
	if nodes > 0 {
		if err := m.rebuildLocked(); err != nil {
			m.lastError = err.Error()
		}
	}
	m.mu.Unlock()
}

func (m *Manager) poolOn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Enabled && len(m.state.Nodes) > 0
}

// EnsureCurrent selects the best alive node when the pool is on and the
// remembered current node cannot be used. It lets the page show "in use" as
// soon as the pool is switched on, without waiting for the first request.
func (m *Manager) EnsureCurrent() {
	if !m.poolOn() {
		return
	}
	m.acquire(nil)
}

// rebuildLocked builds and starts a fresh sing-box with one outbound per node
// plus a selector. The caller holds m.mu.
func (m *Manager) rebuildLocked() error {
	m.closeBoxLocked()
	if len(m.state.Nodes) == 0 {
		return nil
	}
	outbounds := make([]any, 0, len(m.state.Nodes)+1)
	tags := make([]string, 0, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		var ob map[string]any
		if err := json.Unmarshal(n.Outbound, &ob); err != nil {
			return fmt.Errorf("node %q: bad outbound: %v", n.Name, err)
		}
		tag := nodeTag(n.ID)
		ob["tag"] = tag
		outbounds = append(outbounds, ob)
		tags = append(tags, tag)
	}
	def := tags[0]
	for i, n := range m.state.Nodes {
		if n.ID == m.state.Current {
			def = tags[i]
		}
	}
	outbounds = append(outbounds, map[string]any{
		"type": "selector", "tag": "pool", "outbounds": tags, "default": def,
	})
	cfg := map[string]any{
		"log":       map[string]any{"disabled": true},
		"outbounds": outbounds,
		"route":     map[string]any{"final": "pool"},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	ctx := include.Context(context.Background())
	var opts option.Options
	if err := opts.UnmarshalJSONContext(ctx, raw); err != nil {
		return fmt.Errorf("sing-box config: %v", err)
	}
	inst, err := box.New(box.Options{Context: ctx, Options: opts})
	if err != nil {
		return fmt.Errorf("sing-box: %v", err)
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		return fmt.Errorf("start sing-box: %v", err)
	}
	poolOb, ok := inst.Outbound().Outbound("pool")
	if !ok {
		_ = inst.Close()
		return errors.New("sing-box: selector outbound missing")
	}
	sel, ok := poolOb.(*group.Selector)
	if !ok {
		_ = inst.Close()
		return errors.New("sing-box: selector has an unexpected type")
	}
	rts := make(map[string]*nodeRT, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		ob, ok := inst.Outbound().Outbound(nodeTag(n.ID))
		if !ok {
			continue
		}
		rts[n.ID] = newNodeRT(n.ID, ob)
	}
	m.inst = inst
	m.sel = sel
	m.rts = rts
	return nil
}

func nodeTag(id string) string { return "p-" + id }

func newNodeRT(id string, ob adapter.Outbound) *nodeRT {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return ob.DialContext(ctx, "tcp", M.ParseSocksaddr(addr))
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &nodeRT{id: id, out: ob, tr: tr}
}

// ── node selection ────────────────────────────────────────────────────────

func (n *Node) cooling(now time.Time) bool {
	return !n.CooldownUntil.IsZero() && n.CooldownUntil.After(now)
}

// acquire picks the node for the next request and returns its transport.
// The current node is kept while it is alive and not cooling; otherwise the
// lowest-latency alive node whose IP is not cooling is selected, skipping nodes
// this request already tried. Returns nil,false when nothing is available;
// the caller then decides whether to pull the subscription again.
func (m *Manager) acquire(tried map[string]bool) (*nodeRT, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.Enabled || len(m.state.Nodes) == 0 || m.sel == nil {
		return nil, false
	}
	now := time.Now()
	usable := func(n *Node) bool {
		return n.Status == "alive" && !n.cooling(now) && !tried[n.ID] && m.rts[n.ID] != nil
	}
	if n := m.nodeByIDLocked(m.state.Current); n != nil && usable(n) {
		return m.rts[n.ID], true
	}
	var cands []*Node
	for _, n := range m.state.Nodes {
		if usable(n) {
			cands = append(cands, n)
		}
	}
	if len(cands) == 0 {
		if !m.exhausted {
			m.exhausted = true
			m.refetchCount = 0
			m.stalled = 0
		}
		return nil, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].LatencyMS != cands[j].LatencyMS {
			return cands[i].LatencyMS < cands[j].LatencyMS
		}
		if cands[i].Used != cands[j].Used {
			return cands[i].Used < cands[j].Used
		}
		return cands[i].ID < cands[j].ID
	})
	pick := cands[0]
	m.state.Current = pick.ID
	m.sel.SelectOutbound(nodeTag(pick.ID))
	if m.inst != nil {
		m.inst.CloseIdleConnections()
	}
	m.exhausted = false
	m.refetchCount = 0
	m.stalled = 0
	m.stallUntil = time.Time{}
	return m.rts[pick.ID], true
}

func (m *Manager) nodeByIDLocked(id string) *Node {
	if id == "" {
		return nil
	}
	for _, n := range m.state.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// noteSuccess records that a request went through this node's current IP.
func (m *Manager) noteSuccess(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.nodeByIDLocked(id)
	if n == nil {
		return
	}
	now := time.Now()
	n.Used++
	if ip := n.EgressIP; ip != "" {
		rec := m.ipRecordLocked(ip)
		rec.Uses++
		rec.LastUsed = now
		addNodeName(rec, n.Name)
		m.saveLocked()
	}
}

// markLimited marks the node's egress IP as refused by NetEase for the cooldown
// window, together with every other node that exits through the same IP.
func (m *Manager) markLimited(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.nodeByIDLocked(id)
	if n == nil {
		return
	}
	now := time.Now()
	until := now.Add(m.cooldown)
	n.Limited++
	n.CooldownUntil = until
	if ip := n.EgressIP; ip != "" {
		for _, other := range m.state.Nodes {
			if other.ID != n.ID && other.EgressIP == ip {
				other.CooldownUntil = until
			}
		}
		rec := m.ipRecordLocked(ip)
		rec.LimitCount++
		rec.LimitedUntil = until
		rec.LastUsed = now
		addNodeName(rec, n.Name)
	}
	if m.state.Current == id {
		m.state.Current = ""
	}
	m.saveLocked()
}

func (m *Manager) ipRecordLocked(ip string) *IPRecord {
	if m.state.History == nil {
		m.state.History = make(map[string]*IPRecord)
	}
	rec, ok := m.state.History[ip]
	if !ok {
		rec = &IPRecord{IP: ip, FirstSeen: time.Now()}
		m.state.History[ip] = rec
	}
	return rec
}

func addNodeName(rec *IPRecord, name string) {
	for _, n := range rec.Nodes {
		if n == name {
			return
		}
	}
	if name != "" {
		rec.Nodes = append(rec.Nodes, name)
	}
}

// ── rate-limit detection and the rotating RoundTripper ─────────────────────

// isRateLimited reads NetEase's refusal from a response. It must not consume a
// body the caller will need unless the answer is a refusal.
func isRateLimited(resp *http.Response) bool {
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "audio/") || strings.HasPrefix(ct, "video/") {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if resp.StatusCode != http.StatusOK {
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var env struct {
		Code json.Number `json:"code"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil {
		return false
	}
	return env.Code.String() == "405" || env.Code.String() == "406"
}

// stripCookies removes the login cookie before a request goes through a proxy
// node. Pool mode is deliberately anonymous: the official advice is to log out,
// and without a session the 405 is a statement about the egress IP alone.
func stripCookies(req *http.Request) {
	req.Header.Del("Cookie")
	req.Header.Del("X-Csrf-Token")
}

type savedResponse struct {
	status int
	header http.Header
	body   []byte
}

// roundTrip is the Rotator's whole behaviour: use the current node; when
// NetEase answers with the rate-limit code, mark the node's IP cooling and
// retry the same request through the next IP. Nothing is sent directly while
// the pool is on.
func (m *Manager) roundTrip(req *http.Request) (*http.Response, error) {
	if !m.poolOn() {
		return m.direct.RoundTrip(req)
	}
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	build := func() *http.Request {
		out := req.Clone(req.Context())
		if req.Body != nil {
			out.Body = io.NopCloser(bytes.NewReader(body))
			out.ContentLength = int64(len(body))
			out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		}
		stripCookies(out)
		return out
	}
	tried := make(map[string]bool)
	var saved *savedResponse
	for attempts := 0; attempts < 10000; attempts++ {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		nt, ok := m.acquire(tried)
		if !ok {
			if m.recover(req.Context(), tried) {
				continue
			}
			if saved != nil {
				return saved.toResponse(req), nil
			}
			return nil, ErrNoAvailableNode
		}
		resp, err := nt.tr.RoundTrip(build())
		if err != nil {
			return nil, err
		}
		if !isRateLimited(resp) {
			m.noteSuccess(nt.id)
			return resp, nil
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		saved = &savedResponse{status: resp.StatusCode, header: resp.Header.Clone(), body: b}
		tried[nt.id] = true
		m.markLimited(nt.id)
	}
	if saved != nil {
		return saved.toResponse(req), nil
	}
	return nil, ErrNoAvailableNode
}

func (s *savedResponse) toResponse(req *http.Request) *http.Response {
	body := make([]byte, len(s.body))
	copy(body, s.body)
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", s.status, http.StatusText(s.status)),
		StatusCode:    s.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        s.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

// ── snapshot ───────────────────────────────────────────────────────────────

// Snapshot builds the credential-free view the page shows.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	s := Snapshot{
		Enabled:            m.state.Enabled,
		AutoRefetch:        m.state.AutoRefetch,
		MaxRefetch:         m.state.MaxRefetch,
		HasSubscription:    m.state.SubscriptionURL != "",
		UpdatedAt:          m.state.UpdatedAt,
		Current:            m.state.Current,
		Refetched:          m.refetchCount,
		Exhausted:          m.exhausted,
		Stalled:            m.stalled >= 3 || now.Before(m.stallUntil),
		StallUntil:         m.stallUntil,
		CooldownSeconds:    int(m.cooldown / time.Second),
		LastError:          m.lastError,
		LastRefetchAt:      m.lastRefetchAt,
		LastRefetchMessage: m.lastRefetchMessage,
		Busy:               m.busy,
		Singbox:            "sing-box 1.14.11",
		Nodes:              make([]NodeView, 0, len(m.state.Nodes)),
		History:            make([]IPView, 0, len(m.state.History)),
	}
	if u, err := url.Parse(m.state.SubscriptionURL); err == nil && m.state.SubscriptionURL != "" {
		s.SubscriptionHost = u.Host
	}
	for _, n := range m.state.Nodes {
		s.Nodes = append(s.Nodes, NodeView{
			ID: n.ID, Name: n.Name, Type: n.Type, Server: n.Server, Port: n.Port,
			LatencyMS: n.LatencyMS, Status: n.Status, EgressIP: n.EgressIP,
			LastTest: n.LastTest, LastError: n.LastError,
			Used: n.Used, Limited: n.Limited, CooldownUntil: n.CooldownUntil,
		})
	}
	for _, r := range m.state.History {
		v := IPView{
			IP: r.IP, FirstSeen: r.FirstSeen, LastUsed: r.LastUsed, LimitedUntil: r.LimitedUntil,
			LimitCount: r.LimitCount, Uses: r.Uses, Nodes: append([]string(nil), r.Nodes...),
		}
		if r.LimitedUntil.After(now) {
			v.Cooling = true
			v.RemainingMS = int64(r.LimitedUntil.Sub(now) / time.Millisecond)
		}
		s.History = append(s.History, v)
	}
	sort.SliceStable(s.Nodes, func(i, j int) bool {
		a, b := s.Nodes[i], s.Nodes[j]
		if (a.Status == "alive") != (b.Status == "alive") {
			return a.Status == "alive"
		}
		if a.LatencyMS != b.LatencyMS {
			return a.LatencyMS < b.LatencyMS
		}
		return a.Name < b.Name
	})
	sort.SliceStable(s.History, func(i, j int) bool {
		if !s.History[i].LastUsed.Equal(s.History[j].LastUsed) {
			return s.History[i].LastUsed.After(s.History[j].LastUsed)
		}
		return s.History[i].IP < s.History[j].IP
	})
	return s
}

// ── settings ──────────────────────────────────────────────────────────────

// Settings are the three knobs the page owns.
type Settings struct {
	Enabled     bool
	AutoRefetch bool
	MaxRefetch  int
}

// SetSettings persists the knobs. MaxRefetch is only meaningful with
// AutoRefetch on; 0 means unlimited.
func (m *Manager) SetSettings(s Settings) {
	if s.MaxRefetch < 0 {
		s.MaxRefetch = 0
	}
	m.mu.Lock()
	m.state.Enabled = s.Enabled
	m.state.AutoRefetch = s.AutoRefetch
	m.state.MaxRefetch = s.MaxRefetch
	if !s.AutoRefetch {
		m.refetchCount = 0
	}
	m.saveLocked()
	m.mu.Unlock()
}

// Clear forgets the subscription, every node and the IP history, and stops the
// embedded box. Used when the user wants the subscription token gone.
func (m *Manager) Clear() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeBoxLocked()
	m.state = State{Version: stateVersion, History: make(map[string]*IPRecord), MaxRefetch: 3}
	m.exhausted, m.stalled, m.refetchCount = false, 0, 0
	m.stallUntil = time.Time{}
	m.lastRefetchAt, m.lastRefetchMessage = time.Time{}, ""
	m.lastError = ""
	_ = os.Remove(m.path)
}

// ImportResult reports what one import / refetch pulled in.
type ImportResult struct {
	Total       int      `json:"total"`
	Added       int      `json:"added"`
	Kept        int      `json:"kept"`
	Skipped     int      `json:"skipped"`
	Unsupported []string `json:"unsupported,omitempty"`
	Refetched   int      `json:"refetched"`
}

// Import fetches the subscription (directly: a pool that is down must still be
// refillable), parses its nodes, merges them into the pool and rebuilds the box.
// With rawURL empty, the stored URL is fetched again. It does not probe; the
// caller follows with Test.
func (m *Manager) Import(ctx context.Context, rawURL string) (ImportResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	res, err := m.importLocked(ctx, strings.TrimSpace(rawURL))
	if err == nil {
		// A manual import is a new start: the per-exhaustion pull counter and
		// the stall pause belong to the previous attempt.
		m.mu.Lock()
		m.exhausted, m.stalled, m.refetchCount = false, 0, 0
		m.stallUntil = time.Time{}
		m.mu.Unlock()
	}
	return res, err
}

func (m *Manager) importLocked(ctx context.Context, rawURL string) (ImportResult, error) {
	m.mu.Lock()
	if rawURL == "" {
		rawURL = m.state.SubscriptionURL
	}
	if rawURL == "" {
		m.mu.Unlock()
		return ImportResult{}, errors.New("no subscription URL: paste one first")
	}
	if u, err := url.Parse(rawURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		m.mu.Unlock()
		return ImportResult{}, errors.New("the subscription URL must be an http(s):// link")
	}
	firstImport := len(m.state.Nodes) == 0
	switchProvider := rawURL != m.state.SubscriptionURL
	if switchProvider {
		// A different provider's nodes and IP history are not this pool's; a
		// same-URL update keeps every measurement it already has.
		m.state.Nodes = nil
		m.state.History = make(map[string]*IPRecord)
		m.state.Current = ""
		m.rts = make(map[string]*nodeRT)
	}
	m.busy = "import"
	m.lastError = ""
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.busy = ""
		m.mu.Unlock()
	}()

	body, err := m.fetchSubscription(ctx, rawURL)
	if err != nil {
		m.setLastError(err.Error())
		return ImportResult{}, err
	}
	nodes, rep, err := ParseSubscription(body)
	if err != nil {
		m.setLastError(err.Error())
		return ImportResult{}, err
	}

	m.mu.Lock()
	old := make(map[string]*Node, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		old[n.ID] = n
	}
	merged := make([]*Node, 0, len(nodes))
	added := 0
	for _, n := range nodes {
		if o, ok := old[n.ID]; ok {
			o.Name = n.Name
			merged = append(merged, o)
		} else {
			merged = append(merged, n)
			added++
		}
	}
	m.state.Nodes = merged
	m.state.SubscriptionURL = rawURL
	m.state.UpdatedAt = time.Now()
	if firstImport || switchProvider {
		m.state.Enabled = true
	}
	m.saveLocked()
	buildErr := m.rebuildLocked()
	if buildErr != nil {
		m.lastError = buildErr.Error()
	}
	m.mu.Unlock()
	if buildErr != nil {
		return ImportResult{Total: len(merged), Added: added, Kept: len(merged) - added}, fmt.Errorf("nodes saved, but sing-box would not start: %v", buildErr)
	}
	return ImportResult{Total: len(merged), Added: added, Kept: len(merged) - added, Skipped: rep.Skipped, Unsupported: rep.Unsupported}, nil
}

func (m *Manager) setLastError(msg string) {
	m.mu.Lock()
	m.lastError = msg
	m.mu.Unlock()
}

func (m *Manager) fetchSubscription(ctx context.Context, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("bad subscription URL: %v", err)
	}
	// The common subscription servers serve a v2rayN base64 link list to this
	// user agent, which is the format ParseSubscription reads best.
	req.Header.Set("User-Agent", defaultSubAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := m.subClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch subscription: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("subscription answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read subscription: %v", err)
	}
	if len(body) > maxSubscriptionBytes {
		return nil, errors.New("subscription body is larger than 8 MB")
	}
	return body, nil
}

// Refetch pulls the stored subscription again without touching the on-disk
// settings, then probes only the nodes that are new to the pool.
func (m *Manager) Refetch(ctx context.Context) (ImportResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	before := m.snapshotIDs()
	res, err := m.importLocked(ctx, "")
	if err != nil {
		return res, err
	}
	res.Added = len(m.newIDs(before))
	m.markRefetch("manual")
	if n := res.Added; n > 0 {
		m.testIDs(ctx, m.newIDs(before))
	}
	return res, nil
}

func (m *Manager) snapshotIDs() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.state.Nodes))
	for _, n := range m.state.Nodes {
		out[n.ID] = true
	}
	return out
}

func (m *Manager) newIDs(before map[string]bool) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, n := range m.state.Nodes {
		if !before[n.ID] {
			out = append(out, n.ID)
		}
	}
	return out
}

func (m *Manager) markRefetch(why string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastRefetchAt = time.Now()
	if why == "manual" {
		m.stalled, m.stallUntil = 0, time.Time{}
		m.refetchCount = 0
	}
}

// Package ippool keeps a pool of proxy nodes in front of the app's own NetEase
// requests. It embeds sing-box as a library, but never touches the system
// proxy: every request that uses the pool is dialled through a sing-box
// outbound by this process, and nothing else on the machine is affected.
//
// The pool exists because NetEase's search endpoint answers HTTP 200 with
// {"code":405,"msg":"操作频繁，请稍候再试"} after a handful of anonymous
// searches from one IP. Blocks rotate IPv4/IPv6 egress addresses: each node is
// an outbound from the user's own subscription, and when one is refused the
// request is retried through another node whose egress IP has not been refused.
package ippool

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Node is one proxy outbound, stored in the workspace's ippool.json.
//
// Outbound holds the sing-box outbound object (JSON) without its tag. It is
// never sent to the browser: it carries the subscription's credentials. The
// API answers with NodeView instead.
type Node struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Type     string          `json:"type"`
	Server   string          `json:"server"`
	Port     int             `json:"port"`
	Outbound json.RawMessage `json:"outbound"`

	// Runtime state, persisted so a restart remembers what was measured.
	LatencyMS     int64     `json:"latencyMs,omitempty"`
	Status        string    `json:"status,omitempty"` // untested | alive | dead
	EgressIP      string    `json:"egressIp,omitempty"`
	LastTest      time.Time `json:"lastTest,omitempty"`
	LastError     string    `json:"lastError,omitempty"`
	Used          int       `json:"used,omitempty"`
	Limited       int       `json:"limited,omitempty"`
	CooldownUntil time.Time `json:"cooldownUntil,omitempty"`
}

// NodeView is what the page is allowed to see about one node.
type NodeView struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Type          string    `json:"type"`
	Server        string    `json:"server"`
	Port          int       `json:"port"`
	LatencyMS     int64     `json:"latencyMs"`
	Status        string    `json:"status"`
	EgressIP      string    `json:"egressIp"`
	LastTest      time.Time `json:"lastTest,omitempty"`
	LastError     string    `json:"lastError,omitempty"`
	Used          int       `json:"used"`
	Limited       int       `json:"limited"`
	CooldownUntil time.Time `json:"cooldownUntil,omitempty"`
}

// ParseReport says what a subscription contained beyond the nodes that parsed.
type ParseReport struct {
	Skipped     int      `json:"skipped"`
	Unsupported []string `json:"unsupported,omitempty"`
}

// nodeOutbound is the minimal shared shape used when validating.
type nodeOutbound struct {
	Type   string
	Server string
	Port   int
	ID     string
	Name   string
	Raw    json.RawMessage
}

// errUnsupportedProtocol marks a line this program cannot turn into a
// sing-box outbound; it is counted, not fatal to the rest of the list.
var errUnsupportedProtocol = errors.New("unsupported protocol")

const maxSubscriptionBytes = 8 << 20

// ParseSubscription reads a subscription body in the common formats:
//
//   - a base64-encoded (or plain) newline-separated list of share links:
//     vmess://, vless://, trojan://, ss://, hysteria2:// / hy2://, tuic://
//   - a sing-box style JSON object with an "outbounds" array
//
// Clash YAML is deliberately not guessed at: the caller gets a clear error and
// the page says what was expected.
func ParseSubscription(body []byte) ([]*Node, ParseReport, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	if trimmed == "" {
		return nil, ParseReport{}, errors.New("the subscription returned an empty body")
	}

	// JSON: either a sing-box config (outbounds array) or a Clash config we do
	// not parse. Only the first is accepted.
	if trimmed[0] == '{' || trimmed[0] == '[' {
		if strings.Contains(trimmed, `"proxies"`) && !strings.Contains(trimmed, `"outbounds"`) {
			return nil, ParseReport{}, errors.New("this looks like a Clash subscription; ask the provider for a v2rayN / base64 link list or a sing-box JSON subscription")
		}
		return parseJSONSubscription([]byte(trimmed))
	}
	if strings.Contains(trimmed, "proxies:") && !strings.Contains(trimmed, "://") {
		return nil, ParseReport{}, errors.New("this looks like a Clash subscription; ask the provider for a v2rayN / base64 link list or a sing-box JSON subscription")
	}

	text := trimmed
	if !strings.Contains(text, "://") {
		decoded, err := decodeBase64Flexible(text)
		if err != nil {
			return nil, ParseReport{}, errors.New("subscription is neither a link list nor base64-encoded text")
		}
		decodedText := strings.TrimSpace(strings.TrimPrefix(string(decoded), "\ufeff"))
		if strings.HasPrefix(decodedText, "{") {
			return parseJSONSubscription([]byte(decodedText))
		}
		text = decodedText
	}
	var (
		nodes []*Node
		rep   ParseReport
	)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		n, err := parseLink(line)
		if err != nil {
			rep.Skipped++
			if errors.Is(err, errUnsupportedProtocol) {
				scheme := line
				if i := strings.Index(scheme, "://"); i >= 0 {
					scheme = scheme[:i]
				}
				rep.Unsupported = appendUnique(rep.Unsupported, scheme)
			}
			continue
		}
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 {
		if rep.Skipped > 0 {
			return nil, rep, fmt.Errorf("no usable node among %d lines (unsupported: %s)", rep.Skipped, strings.Join(rep.Unsupported, ", "))
		}
		return nil, rep, errors.New("the subscription contained no nodes")
	}
	// Two identical outbounds are one node; providers repeat entries between
	// groups and a repeated copy would only make the pool look bigger.
	nodes = dedupeNodes(nodes)
	return nodes, rep, nil
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func dedupeNodes(nodes []*Node) []*Node {
	seen := make(map[string]bool, len(nodes))
	out := make([]*Node, 0, len(nodes))
	for _, n := range nodes {
		if seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		out = append(out, n)
	}
	return out
}

// parseJSONSubscription reads sing-box outbound objects. The tag becomes the
// node name. Types this pool does not polish are kept only when the protocol is
// one of the supported ones; anything else is skipped.
func parseJSONSubscription(body []byte) ([]*Node, ParseReport, error) {
	var root struct {
		Outbounds []json.RawMessage `json:"outbounds"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, ParseReport{}, fmt.Errorf("read JSON subscription: %v", err)
	}
	// Maybe it is a bare array of outbounds.
	if root.Outbounds == nil && len(body) > 0 && body[0] == '[' {
		_ = json.Unmarshal(body, &root.Outbounds)
	}
	var (
		nodes []*Node
		rep   ParseReport
	)
	for _, raw := range root.Outbounds {
		var ob map[string]any
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&ob); err != nil {
			rep.Skipped++
			continue
		}
		typ, _ := ob["type"].(string)
		tag, _ := ob["tag"].(string)
		switch typ {
		case "vmess", "vless", "trojan", "shadowsocks", "hysteria2", "tuic", "http", "socks":
		default:
			rep.Skipped++
			continue
		}
		server, _ := ob["server"].(string)
		port := intFromAny(ob["server_port"])
		name := tag
		if name == "" {
			name = fmt.Sprintf("%s:%d", server, port)
		}
		delete(ob, "tag")
		// A node copied out of a full sing-box config may carry a "detour"
		// pointing at a group tag that is not imported; the outbound is used
		// on its own here, so a dangling reference would only break the box.
		delete(ob, "detour")
		n, err := makeNode(name, typ, server, port, ob)
		if err != nil {
			rep.Skipped++
			continue
		}
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 {
		return nil, rep, errors.New("the JSON subscription contained no supported outbound nodes")
	}
	return dedupeNodes(nodes), rep, nil
}

func parseLink(line string) (*Node, error) {
	scheme := line
	if i := strings.Index(line, "://"); i >= 0 {
		scheme = line[:i]
	}
	switch strings.ToLower(scheme) {
	case "vmess":
		return parseVMess(line)
	case "vless":
		return parseVless(line)
	case "trojan":
		return parseTrojan(line)
	case "ss":
		return parseShadowsocks(line)
	case "hysteria2", "hy2":
		return parseHysteria2(line)
	case "tuic":
		return parseTUIC(line)
	}
	return nil, fmt.Errorf("%w: %s", errUnsupportedProtocol, scheme)
}

// makeNode validates the shared parts, hashes the outbound for a stable ID and
// names the node.
func makeNode(name, typ, server string, port int, ob map[string]any) (*Node, error) {
	server = strings.Trim(strings.TrimSpace(server), "[]")
	if server == "" {
		return nil, errors.New("empty server")
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("bad port %d", port)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("%s:%d", server, port)
	}
	if _, ok := ob["type"]; !ok {
		ob["type"] = typ
	}
	ob["server"] = server
	ob["server_port"] = port
	delete(ob, "tag")
	raw, err := json.Marshal(ob)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	id := hex.EncodeToString(sum[:])[:12]
	return &Node{ID: id, Name: name, Type: typ, Server: server, Port: port, Outbound: raw, Status: "untested"}, nil
}

// decodeBase64Flexible accepts standard and URL-safe alphabets, with or without
// padding, and ignores the line breaks subscriptions wrap their blob in.
func decodeBase64Flexible(s string) ([]byte, error) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == ' ' || r == '\t':
			continue
		case r == '-':
			b.WriteRune('+')
		case r == '_':
			b.WriteRune('/')
		default:
			b.WriteRune(r)
		}
	}
	txt := strings.TrimRight(b.String(), "=")
	if m := len(txt) % 4; m != 0 {
		txt += strings.Repeat("=", 4-m)
	}
	if out, err := base64.StdEncoding.DecodeString(txt); err == nil {
		return out, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(txt, "="))
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case json.Number:
		n, _ := strconv.Atoi(x.String())
		return n
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func qBool(q url.Values, keys ...string) bool {
	for _, k := range keys {
		switch strings.ToLower(strings.TrimSpace(q.Get(k))) {
		case "1", "true", "yes", "on":
			return true
		}
	}
	return false
}

func splitAlpn(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// tlsObject builds the "tls" object shared by vless / trojan / hysteria2 / tuic.
// reality, when non-nil, is attached as-is; the caller supplies public_key and
// short_id.
func tlsObject(sni string, insecure bool, alpn []string, fp string, reality map[string]any) map[string]any {
	t := map[string]any{"enabled": true}
	if sni != "" {
		t["server_name"] = sni
	}
	if insecure {
		t["insecure"] = true
	}
	if len(alpn) > 0 {
		t["alpn"] = alpn
	}
	if fp != "" {
		t["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	if reality != nil {
		if _, ok := reality["enabled"]; !ok {
			reality["enabled"] = true
		}
		t["reality"] = reality
		if fp == "" {
			t["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
		}
	}
	return t
}

// transportObject turns the share-link transport spellings (ws / grpc / http /
// h2 / httpupgrade) into the sing-box transport object. An empty result means
// plain TCP and is omitted from the outbound.
func transportObject(network, host, path, serviceName, headerType string) (map[string]any, error) {
	network = strings.ToLower(strings.TrimSpace(network))
	switch network {
	case "", "tcp", "raw":
		if strings.EqualFold(headerType, "http") {
			// v2ray's TCP+HTTP header camouflage maps to sing-box's HTTP transport.
			t := map[string]any{"type": "http", "path": firstNonEmpty(path, "/")}
			if host != "" {
				t["host"] = []string{host}
			}
			return t, nil
		}
		return nil, nil
	case "ws", "websocket":
		t := map[string]any{"type": "ws", "path": firstNonEmpty(path, "/")}
		if host != "" {
			t["headers"] = map[string]any{"Host": host}
		}
		return t, nil
	case "grpc", "gun":
		return map[string]any{"type": "grpc", "service_name": firstNonEmpty(serviceName, path)}, nil
	case "http", "h2":
		t := map[string]any{"type": "http", "path": firstNonEmpty(path, "/")}
		if host != "" {
			t["host"] = []string{host}
		}
		return t, nil
	case "httpupgrade":
		t := map[string]any{"type": "httpupgrade"}
		if host != "" {
			t["host"] = host
		}
		if path != "" {
			t["path"] = path
		}
		return t, nil
	}
	return nil, fmt.Errorf("unsupported transport %q", network)
}

func parseVMess(line string) (*Node, error) {
	payload := strings.TrimSpace(strings.TrimPrefix(line, "vmess://"))
	// Some providers append a fragment after the base64; it is not part of it.
	if i := strings.IndexByte(payload, '#'); i >= 0 {
		payload = payload[:i]
	}
	raw, err := decodeBase64Flexible(payload)
	if err != nil {
		return nil, fmt.Errorf("vmess payload: %v", err)
	}
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("vmess payload JSON: %v", err)
	}
	get := func(k string) string {
		if v, ok := m[k]; ok && v != nil {
			switch x := v.(type) {
			case string:
				return strings.TrimSpace(x)
			case json.Number:
				return x.String()
			}
		}
		return ""
	}
	server, port := get("add"), intFromAny(m["port"])
	uuid := firstNonEmpty(get("id"), get("uuid"))
	if uuid == "" {
		return nil, errors.New("vmess: no id")
	}
	out := map[string]any{"type": "vmess", "uuid": uuid}
	if aid := intFromAny(m["aid"]); aid > 0 {
		out["alter_id"] = aid
	}
	security := firstNonEmpty(get("scy"), get("security"))
	switch security {
	case "auto", "none", "zero", "aes-128-gcm", "chacha20-poly1305":
		if security != "" {
			out["security"] = security
		}
	default:
		out["security"] = "auto"
	}
	network := strings.ToLower(get("net"))
	host, path := get("host"), get("path")
	service := firstNonEmpty(get("serviceName"), get("path"))
	tr, err := transportObject(network, host, path, service, get("type"))
	if err != nil {
		return nil, err
	}
	if tr != nil {
		out["transport"] = tr
		if network == "ws" {
			// A websocket transport often only works over TLS in these lists;
			// if the link did not say tls, leave it as written.
			_ = tr
		}
	}
	insecure := false
	if v, ok := m["allowInsecure"]; ok {
		insecure = boolFromAny(v)
	} else if v, ok := m["skip-cert-verify"]; ok {
		insecure = boolFromAny(v)
	} else if v, ok := m["verify_cert"]; ok {
		insecure = !boolFromAny(v)
	}
	tlsOn := strings.EqualFold(get("tls"), "tls") || strings.EqualFold(get("tls"), "true") || strings.EqualFold(get("security"), "tls")
	// Some vmess JSONs put the TLS flag in "tls" = "tls"; a few use "tls" = "1".
	if get("tls") == "1" {
		tlsOn = true
	}
	if tlsOn {
		fp := firstNonEmpty(get("fp"), get("fingerprint"))
		if fp == "" {
			fp = "chrome"
		}
		out["tls"] = tlsObject(firstNonEmpty(get("sni"), host, server), insecure, splitAlpn(get("alpn")), fp, nil)
	}
	name := get("ps")
	if name == "" {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			name, _ = url.PathUnescape(line[i+1:])
		}
	}
	return makeNode(name, "vmess", server, port, out)
}

func boolFromAny(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "1", "true", "yes", "on":
			return true
		}
	case json.Number:
		n, _ := strconv.Atoi(x.String())
		return n != 0
	case float64:
		return x != 0
	}
	return false
}

// parseAuthority reads host and port out of a URL. IPv6 literals keep their
// brackets stripped for sing-box.
func hostPort(u *url.URL) (string, int, error) {
	host := u.Hostname()
	p := u.Port()
	if p == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			return host, 443, nil
		case "http":
			return host, 80, nil
		}
		return "", 0, errors.New("missing port")
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("bad port %q", p)
	}
	if host == "" {
		return "", 0, errors.New("missing host")
	}
	return host, port, nil
}

func parseVless(line string) (*Node, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, err
	}
	uuid := ""
	if u.User != nil {
		uuid = strings.TrimSpace(u.User.Username())
	}
	if uuid == "" {
		return nil, errors.New("vless: no uuid")
	}
	host, port, err := hostPort(u)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	if enc := strings.TrimSpace(q.Get("encryption")); enc != "" && !strings.EqualFold(enc, "none") {
		return nil, errUnsupportedProtocol
	}
	out := map[string]any{"type": "vless", "uuid": uuid}
	if flow := strings.TrimSpace(q.Get("flow")); flow != "" {
		out["flow"] = flow
	}
	network := q.Get("type")
	headerType := q.Get("headerType")
	tr, err := transportObject(network, q.Get("host"), q.Get("path"), firstNonEmpty(q.Get("serviceName"), q.Get("path")), headerType)
	if err != nil {
		return nil, err
	}
	if tr != nil {
		out["transport"] = tr
	}
	switch pe := strings.TrimSpace(q.Get("packetEncoding")); pe {
	case "xudp", "packetaddr":
		out["packet_encoding"] = pe
	}
	security := strings.ToLower(strings.TrimSpace(q.Get("security")))
	insecure := qBool(q, "allowInsecure", "insecure", "skip-cert-verify")
	fp := q.Get("fp")
	sni := firstNonEmpty(q.Get("sni"), q.Get("peer"), host)
	switch security {
	case "reality":
		pbk := q.Get("pbk")
		sid := q.Get("sid")
		if strings.TrimSpace(pbk) == "" {
			// Without a public key the reality handshake cannot work; a node
			// with no key is a broken line, not something to pass on.
			return nil, errors.New("vless reality without pbk")
		}
		reality := map[string]any{"public_key": pbk, "short_id": sid}
		out["tls"] = tlsObject(sni, insecure, splitAlpn(q.Get("alpn")), fp, reality)
	case "tls", "xtls":
		out["tls"] = tlsObject(sni, insecure, splitAlpn(q.Get("alpn")), fp, nil)
	case "", "none":
	default:
		return nil, errUnsupportedProtocol
	}
	return makeNode(u.Fragment, "vless", host, port, out)
}

func parseTrojan(line string) (*Node, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, err
	}
	if u.User == nil || strings.TrimSpace(u.User.Username()) == "" {
		return nil, errors.New("trojan: no password")
	}
	password := u.User.Username()
	host, port, err := hostPort(u)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	out := map[string]any{"type": "trojan", "password": password}
	tr, err := transportObject(q.Get("type"), q.Get("host"), q.Get("path"), firstNonEmpty(q.Get("serviceName"), q.Get("path")), q.Get("headerType"))
	if err != nil {
		return nil, err
	}
	if tr != nil {
		out["transport"] = tr
	}
	fp := q.Get("fp")
	if fp == "" {
		fp = "chrome"
	}
	out["tls"] = tlsObject(firstNonEmpty(q.Get("sni"), q.Get("peer"), host), qBool(q, "allowInsecure", "insecure"), splitAlpn(q.Get("alpn")), fp, nil)
	return makeNode(u.Fragment, "trojan", host, port, out)
}

func parseShadowsocks(line string) (*Node, error) {
	body := strings.TrimPrefix(line, "ss://")
	name := ""
	if i := strings.IndexByte(body, '#'); i >= 0 {
		name, _ = url.PathUnescape(body[i+1:])
		body = body[:i]
	}
	// Split off a query string (plugin etc.). It is kept to decide whether the
	// node is one we can express.
	query := ""
	if i := strings.IndexByte(body, '?'); i >= 0 {
		query = body[i+1:]
		body = body[:i]
	}
	var method, password, addr string
	if at := strings.LastIndexByte(body, '@'); at >= 0 {
		userinfo := body[:at]
		addr = body[at+1:]
		// SIP002: the method:password may be base64 or plain (percent-encoded).
		if decoded, err := decodeBase64Flexible(userinfo); err == nil && strings.Contains(string(decoded), ":") {
			userinfo = string(decoded)
		} else if unescaped, err := url.PathUnescape(userinfo); err == nil {
			userinfo = unescaped
		}
		m, p, ok := strings.Cut(userinfo, ":")
		if !ok {
			return nil, errors.New("ss: bad userinfo")
		}
		method, password = m, p
	} else {
		decoded, err := decodeBase64Flexible(body)
		if err != nil {
			return nil, fmt.Errorf("ss: bad payload: %v", err)
		}
		at := strings.LastIndexByte(string(decoded), '@')
		if at < 0 {
			return nil, errors.New("ss: no host")
		}
		userinfo := string(decoded[:at])
		addr = string(decoded[at+1:])
		m, p, ok := strings.Cut(userinfo, ":")
		if !ok {
			return nil, errors.New("ss: bad userinfo")
		}
		method, password = m, p
	}
	addr = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(addr), "/"), "?")
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("ss: bad address %q: %v", addr, err)
	}
	port, _ := strconv.Atoi(portStr)
	if !shadowsocksMethodSupported(method) {
		return nil, fmt.Errorf("%w: shadowsocks method %s", errUnsupportedProtocol, method)
	}
	// A SIP003 plugin needs a binary sing-box does not bundle; such a node
	// cannot be brought up here, so it is skipped rather than added broken.
	if query != "" {
		if vals, err := url.ParseQuery(query); err == nil && strings.TrimSpace(vals.Get("plugin")) != "" {
			return nil, fmt.Errorf("%w: shadowsocks plugin", errUnsupportedProtocol)
		}
	}
	out := map[string]any{"type": "shadowsocks", "method": method, "password": password}
	return makeNode(name, "shadowsocks", host, port, out)
}

func shadowsocksMethodSupported(m string) bool {
	switch m {
	case "none", "aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305",
		"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
		"aes-128-ctr", "aes-192-ctr", "aes-256-ctr", "aes-128-cfb", "aes-192-cfb", "aes-256-cfb",
		"rc4-md5", "chacha20-ietf", "xchacha20":
		return true
	}
	return false
}

func parseHysteria2(line string) (*Node, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, err
	}
	host, port, err := hostPort(u)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	password := ""
	if u.User != nil {
		password = u.User.Username()
	}
	password = firstNonEmpty(password, q.Get("auth"), q.Get("password"))
	if password == "" {
		return nil, errors.New("hysteria2: no password")
	}
	out := map[string]any{"type": "hysteria2", "password": password}
	if obfs := strings.TrimSpace(q.Get("obfs")); obfs != "" {
		switch obfs {
		case "salamander":
			o := map[string]any{"type": "salamander"}
			if pw := q.Get("obfs-password"); pw != "" {
				o["password"] = pw
			}
			out["obfs"] = o
		default:
			return nil, fmt.Errorf("%w: hysteria2 obfs %s", errUnsupportedProtocol, obfs)
		}
	}
	out["tls"] = tlsObject(firstNonEmpty(q.Get("sni"), q.Get("peer"), host), qBool(q, "insecure", "allowInsecure", "allow_insecure"), splitAlpn(q.Get("alpn")), q.Get("fp"), nil)
	if v := intFromAny(q.Get("up_mbps")); v > 0 {
		out["up_mbps"] = v
	} else if v := intFromAny(q.Get("up")); v > 0 {
		out["up_mbps"] = v
	}
	if v := intFromAny(q.Get("down_mbps")); v > 0 {
		out["down_mbps"] = v
	} else if v := intFromAny(q.Get("down")); v > 0 {
		out["down_mbps"] = v
	}
	return makeNode(u.Fragment, "hysteria2", host, port, out)
}

func parseTUIC(line string) (*Node, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, err
	}
	if u.User == nil {
		return nil, errors.New("tuic: no credentials")
	}
	uuid := u.User.Username()
	password, _ := u.User.Password()
	if uuid == "" || password == "" {
		return nil, errors.New("tuic: missing uuid or password")
	}
	host, port, err := hostPort(u)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	out := map[string]any{"type": "tuic", "uuid": uuid, "password": password}
	if cc := q.Get("congestion_control"); cc == "cubic" || cc == "new_reno" || cc == "bbr" {
		out["congestion_control"] = cc
	}
	if m := q.Get("udp_relay_mode"); m == "native" || m == "quic" {
		out["udp_relay_mode"] = m
	}
	alpn := splitAlpn(q.Get("alpn"))
	if len(alpn) == 0 {
		alpn = []string{"h3"}
	}
	out["tls"] = tlsObject(firstNonEmpty(q.Get("sni"), q.Get("peer"), host), qBool(q, "allow_insecure", "insecure", "allowInsecure"), alpn, "", nil)
	return makeNode(u.Fragment, "tuic", host, port, out)
}

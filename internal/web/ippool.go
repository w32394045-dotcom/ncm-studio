package web

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"ncm-studio/internal/ippool"
)

// The IP pool page's API. The pool itself lives in internal/ippool; this file
// only maps it to HTTP. Nothing here touches the system proxy: the embedded
// sing-box is dialled directly by the app's own HTTP transports.

// ipManager returns the process-wide pool, moving it to the workspace that is
// configured right now (a settings change moves its state file too).
func (s *Server) ipManager() *ippool.Manager {
	p := s.ipPool
	if p == nil {
		return nil
	}
	p.SwitchWorkspace(filepath.Join(s.store.Config().Workspace, "ippool.json"))
	return p
}

// ipPoolHTTPClient is the client the NetEase artwork download should use so
// that its requests travel through the pool like every other NetEase request.
// Nil means no pool is wired (tests, or a build without one): callers pass nil
// and keep their old direct default.
func (s *Server) ipPoolHTTPClient() *http.Client {
	p := s.ipManager()
	if p == nil {
		return nil
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: p.Transport()}
}

// ipActionResponse is the uniform answer of the mutating IP-pool endpoints:
// the fresh state plus whatever the operation measured.
type ipActionResponse struct {
	State  ippool.Snapshot      `json:"state"`
	Import *ippool.ImportResult `json:"import,omitempty"`
	Test   *ippool.TestResult   `json:"test,omitempty"`
}

func (s *Server) requireIP(w http.ResponseWriter) *ippool.Manager {
	p := s.ipManager()
	if p == nil {
		writeError(w, http.StatusServiceUnavailable, "the IP pool is not available in this build")
		return nil
	}
	return p
}

func (s *Server) handleIPState(w http.ResponseWriter, r *http.Request) {
	p := s.requireIP(w)
	if p == nil {
		return
	}
	writeJSON(w, http.StatusOK, p.Snapshot())
}

func (s *Server) handleIPImport(w http.ResponseWriter, r *http.Request) {
	p := s.requireIP(w)
	if p == nil {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	res, err := p.Import(ctx, req.URL)
	if err != nil {
		s.writeIPError(w, p, err)
		return
	}
	// First import / update: find the nodes that actually answer before any
	// search spends a request. This can take a while on a long list; the page
	// shows a busy note and disables its buttons meanwhile.
	test := p.Test(ctx)
	writeJSON(w, http.StatusOK, ipActionResponse{State: p.Snapshot(), Import: &res, Test: &test})
}

func (s *Server) handleIPTest(w http.ResponseWriter, r *http.Request) {
	p := s.requireIP(w)
	if p == nil {
		return
	}
	test := p.Test(context.WithoutCancel(r.Context()))
	writeJSON(w, http.StatusOK, ipActionResponse{State: p.Snapshot(), Test: &test})
}

func (s *Server) handleIPRefetch(w http.ResponseWriter, r *http.Request) {
	p := s.requireIP(w)
	if p == nil {
		return
	}
	res, err := p.Refetch(context.WithoutCancel(r.Context()))
	if err != nil {
		s.writeIPError(w, p, err)
		return
	}
	writeJSON(w, http.StatusOK, ipActionResponse{State: p.Snapshot(), Import: &res})
}

func (s *Server) handleIPSettings(w http.ResponseWriter, r *http.Request) {
	p := s.requireIP(w)
	if p == nil {
		return
	}
	var req struct {
		Enabled     *bool `json:"enabled"`
		AutoRefetch *bool `json:"autoRefetch"`
		MaxRefetch  *int  `json:"maxRefetch"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "%v", err)
		return
	}
	cur := p.Snapshot()
	next := ippool.Settings{Enabled: cur.Enabled, AutoRefetch: cur.AutoRefetch, MaxRefetch: cur.MaxRefetch}
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.AutoRefetch != nil {
		next.AutoRefetch = *req.AutoRefetch
	}
	if req.MaxRefetch != nil {
		m := *req.MaxRefetch
		switch {
		case m <= 0:
			m = 0 // unlimited
		case m > 1000:
			m = 1000
		}
		next.MaxRefetch = m
	}
	p.SetSettings(next)
	// Turning the pool on for the first time should not make the first search
	// fail because nobody has measured the nodes yet: if none is known alive,
	// do the latency round here, exactly as after an import.
	if next.Enabled && len(cur.Nodes) > 0 && !anyAlive(cur.Nodes) {
		res := p.Test(context.WithoutCancel(r.Context()))
		writeJSON(w, http.StatusOK, ipActionResponse{State: p.Snapshot(), Test: &res})
		return
	}
	if next.Enabled {
		p.EnsureCurrent()
	}
	writeJSON(w, http.StatusOK, p.Snapshot())
}

func anyAlive(nodes []ippool.NodeView) bool {
	for _, n := range nodes {
		if n.Status == "alive" {
			return true
		}
	}
	return false
}

func (s *Server) handleIPClear(w http.ResponseWriter, r *http.Request) {
	p := s.requireIP(w)
	if p == nil {
		return
	}
	p.Clear()
	writeJSON(w, http.StatusOK, p.Snapshot())
}

// writeIPError reports a failed import/refetch without hiding the pool state:
// the page refreshes its view from the snapshot in the error body when it can.
func (s *Server) writeIPError(w http.ResponseWriter, p *ippool.Manager, err error) {
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"error": err.Error(),
		"state": p.Snapshot(),
	})
}

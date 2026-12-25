package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/store"
)

// TestIssue167DeleteScopeDropExactID covers REV2-02: scope cleanup
// fires exactly once, with exactly the current ID, on a successful
// Delete — and never on alias 410, non-terminal 409 or load failure.
func TestIssue167DeleteScopeDropExactID(t *testing.T) {
	srv := newScopeResetServer(t, store.State{
		Version: 1,
		Worktrees: []store.ManagedWorktree{
			{ID: "wt1", Name: "wt1", Path: t.TempDir()},
		},
		Instances: []store.ManagedInstance{
			managedTestInstance("oc-cur", "opencode-web", "/wt", "stopped", nil),
			managedTestInstance("oc-starting", "opencode-web", "/wt", "starting", nil),
		},
		Replacements: map[string]string{"oc-old": "oc-cur"},
	})
	for _, id := range []string{"oc-cur", "oc-starting"} {
		srv.ocScope.Record(id, opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
	}
	var mu sync.Mutex
	var drops []string
	orig := scopeDropHook
	scopeDropHook = func(s *Server, id string) { mu.Lock(); drops = append(drops, id); mu.Unlock() }
	t.Cleanup(func() { scopeDropHook = orig })
	resetDrops := func() { mu.Lock(); drops = nil; mu.Unlock() }

	// Alias Delete → 410, no drop, current scope retained.
	w := postInstance(t, srv.handleInstanceDelete, "/api/instances/delete", `{"id":"oc-old"}`)
	if w.Code != http.StatusGone {
		t.Fatalf("alias Delete status=%d, want 410 (%s)", w.Code, w.Body.String())
	}
	if len(drops) != 0 {
		t.Errorf("alias Delete dropped %v, want no drops", drops)
	}
	if _, ok := srv.ocScope.Get("oc-cur"); !ok {
		t.Error("alias Delete cleared the current instance's scope")
	}

	// Non-terminal Delete → 409, no drop.
	resetDrops()
	w = postInstance(t, srv.handleInstanceDelete, "/api/instances/delete", `{"id":"oc-starting"}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("starting Delete status=%d, want 409 (%s)", w.Code, w.Body.String())
	}
	if len(drops) != 0 {
		t.Errorf("starting Delete dropped %v, want no drops", drops)
	}
	if _, ok := srv.ocScope.Get("oc-starting"); !ok {
		t.Error("starting Delete cleared scope state")
	}

	// Load failure → error, no drop.
	resetDrops()
	if err := os.WriteFile(srv.store.Path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	w = postInstance(t, srv.handleInstanceDelete, "/api/instances/delete", `{"id":"oc-cur"}`)
	if w.Code >= 200 && w.Code < 300 {
		t.Fatalf("corrupt-store Delete status=%d, want non-2xx", w.Code)
	}
	if len(drops) != 0 {
		t.Errorf("failed Delete dropped %v, want no drops", drops)
	}
	if _, ok := srv.ocScope.Get("oc-cur"); !ok {
		t.Error("failed Delete cleared the current instance's scope")
	}
	// Restore a valid state (current stopped + alias) for the success case.
	if err := srv.store.Save(store.State{
		Version:   2,
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: t.TempDir()}},
		Instances: []store.ManagedInstance{
			managedTestInstance("oc-cur", "opencode-web", "/wt", "stopped", nil),
		},
		Replacements: map[string]string{"oc-old": "oc-cur"},
	}); err != nil {
		t.Fatal(err)
	}

	// Current ID success → exactly one drop, exactly the current ID.
	resetDrops()
	w = postInstance(t, srv.handleInstanceDelete, "/api/instances/delete", `{"id":"oc-cur"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("current Delete status=%d, want 200 (%s)", w.Code, w.Body.String())
	}
	if len(drops) != 1 || drops[0] != "oc-cur" {
		t.Errorf("successful Delete drops=%v, want exactly [oc-cur]", drops)
	}
}

// TestIssue167MCPDeleteScopeDropAnchors covers REV2-02 for the MCP
// door: success drops the current ID once; alias 410 drops nothing.
func TestIssue167MCPDeleteScopeDropAnchors(t *testing.T) {
	srv := newScopeResetServer(t, store.State{
		Version: 1,
		Worktrees: []store.ManagedWorktree{
			{ID: "wt1", Name: "wt1", Path: t.TempDir()},
		},
		Instances: []store.ManagedInstance{
			managedTestInstance("oc-mcp-del", "opencode-web", "/wt", "stopped", nil),
		},
		Replacements: map[string]string{"oc-mcp-old": "oc-mcp-del"},
	})
	srv.ocScope.Record("oc-mcp-del", opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
	var mu sync.Mutex
	var drops []string
	orig := scopeDropHook
	scopeDropHook = func(s *Server, id string) { mu.Lock(); drops = append(drops, id); mu.Unlock() }
	t.Cleanup(func() { scopeDropHook = orig })
	call := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/mcp/call",
			strings.NewReader(`{"tool":"instance_delete","args":{"id":"`+id+`"}}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.handleMCPCall(w, req)
		return w
	}

	if w := call("oc-mcp-old"); w.Code != http.StatusGone {
		t.Fatalf("MCP alias Delete status=%d, want 410 (%s)", w.Code, w.Body.String())
	}
	mu.Lock()
	aliasDrops := append([]string(nil), drops...)
	mu.Unlock()
	if len(aliasDrops) != 0 {
		t.Errorf("MCP alias Delete dropped %v, want no drops", aliasDrops)
	}
	if _, ok := srv.ocScope.Get("oc-mcp-del"); !ok {
		t.Error("MCP alias Delete cleared the current instance's scope")
	}

	if w := call("oc-mcp-del"); w.Code != http.StatusOK {
		t.Fatalf("MCP current Delete status=%d, want 200 (%s)", w.Code, w.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(drops) != 1 || drops[0] != "oc-mcp-del" {
		t.Errorf("MCP successful Delete drops=%v, want exactly [oc-mcp-del]", drops)
	}
}

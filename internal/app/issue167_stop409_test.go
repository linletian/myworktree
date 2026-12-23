package app

import (
	"net/http"
	"testing"
	"time"

	"myworktree/internal/instance/opencode_web"
)

// F1: HTTP and MCP Stop with a gated teardown return bounded 409
// with error/id/status=stopping, keep scope state, and the
// background owner finishes the stop once the gate opens.
func TestIssue167StopHTTPAndMCPBoundedTimeout409(t *testing.T) {
	f := newIssue167APIFixture(t, nil)
	start := func() string {
		rec, body, err := issue167APIDo(f.srv, http.MethodPost, "/api/instances", map[string]any{
			"worktree_id": "wt-1", "kind": "opencode-web", "name": "f1",
		})
		if err != nil || rec.Code != http.StatusCreated {
			t.Fatalf("start: status=%d err=%v", rec.Code, err)
		}
		id, _ := body["id"].(string)
		if id == "" {
			t.Fatal("start returned no id")
		}
		return id
	}
	waitStopped := func(id string) {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			rec, body, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
			if rec.Code == http.StatusOK {
				for _, row := range issue167APIBodyIDs(body) {
					_ = row
				}
				if inst, gerr := f.srv.instanceMgr.Get(id); gerr == nil && inst.Status == "stopped" {
					return
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("instance %s did not reach stopped", id)
	}

	// HTTP door.
	id := start()
	f.kinds["opencode-web"].setStopGate(make(chan struct{}))
	f.srv.ocScope.Record(id, opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
	rec, body, _ := issue167APIDo(f.srv, http.MethodPost, "/api/instances/stop", map[string]any{"id": id})
	if rec.Code != http.StatusConflict {
		t.Fatalf("HTTP stop status=%d body=%v, want 409", rec.Code, body)
	}
	if body["error"] == "" || body["id"] != id || body["status"] != "stopping" {
		t.Fatalf("HTTP 409 body=%v, want error/id/status=stopping", body)
	}
	if _, ok := f.srv.ocScope.Get(id); !ok {
		t.Fatal("HTTP 409 cleared scope state")
	}
	// Release the gate by closing a fresh channel reference: the
	// stub captured the gate channel at Stop entry; close it.
	f.kinds["opencode-web"].mu.Lock()
	gate := f.kinds["opencode-web"].stopGate
	f.kinds["opencode-web"].mu.Unlock()
	close(gate)
	waitStopped(id)

	// MCP door.
	id2 := start()
	f.kinds["opencode-web"].setStopGate(make(chan struct{}))
	f.srv.ocScope.Record(id2, opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
	rec, body, _ = issue167APIDo(f.srv, http.MethodPost, "/api/mcp/call", map[string]any{
		"tool": "instance_stop", "args": map[string]any{"id": id2},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("MCP stop status=%d body=%v, want 409", rec.Code, body)
	}
	if body["error"] == "" || body["id"] != id2 || body["status"] != "stopping" {
		t.Fatalf("MCP 409 body=%v, want error/id/status=stopping", body)
	}
	if _, ok := f.srv.ocScope.Get(id2); !ok {
		t.Fatal("MCP 409 cleared scope state")
	}
	f.kinds["opencode-web"].mu.Lock()
	gate2 := f.kinds["opencode-web"].stopGate
	f.kinds["opencode-web"].mu.Unlock()
	close(gate2)
	waitStopped(id2)
}

package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/instance/dsh_web"
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/store"
)

// gateStubKind is a spawn-nothing Kind that counts Stop calls and
// can fail its first Stop, for the R3 gate (a) matrix.
type gateStubKind struct {
	name string
	mu   sync.Mutex

	stopCalls int
	failFirst bool
	// forceUnhealthy, when set, makes Status() report Unhealthy so
	// a test can drive the record through the lifecycle poll
	// without a real probe. Guarded by mu.
	forceUnhealthy bool
}

func (k *gateStubKind) Manifest() framework.KindInfo {
	return framework.KindInfo{Name: k.name, Label: k.name}
}

func (k *gateStubKind) Spawn(_ context.Context, p framework.SpawnParams) (framework.Handle, *framework.ReadySignal, error) {
	ready := framework.NewReadySignal()
	ready.Close()
	return framework.NewHandle(k.name, p.InstanceID), ready, nil
}

func (k *gateStubKind) Stop(framework.Handle, int) error {
	k.mu.Lock()
	k.stopCalls++
	fail := k.failFirst && k.stopCalls == 1
	k.mu.Unlock()
	if fail {
		return errors.New("gate stub first Stop failure")
	}
	return nil
}

func (k *gateStubKind) Status(framework.Handle) (framework.Status, string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.forceUnhealthy {
		return framework.StatusUnhealthy, "probe failed"
	}
	return framework.StatusRunning, ""
}

func (k *gateStubKind) setForceUnhealthy(on bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.forceUnhealthy = on
}

func (k *gateStubKind) ReadLogs(framework.Handle, int64, int64) (string, int64, error) {
	return "", 0, nil
}

func (k *gateStubKind) HTTPHint(string) string { return "" }

func (k *gateStubKind) RegisterHTTP(*http.ServeMux, string, framework.Handle) {}

func (k *gateStubKind) KindBlob(framework.Handle) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (k *gateStubKind) stops() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stopCalls
}

func newStopGateServer(t *testing.T, st store.State, kind *gateStubKind) *Server {
	t.Helper()
	dataDir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dataDir, "state.json")}
	if err := fs.Save(st); err != nil {
		t.Fatal(err)
	}
	reg := framework.NewRegistry()
	reg.Register(kind)
	m := framework.NewManager(reg, fs, nil)
	m.DataDir = dataDir
	m.Root = dataDir
	return &Server{
		cfg:         Config{ListenAddr: "127.0.0.1:0"},
		dataDir:     dataDir,
		root:        dataDir,
		store:       fs,
		instanceMgr: m,
		ocScope:     opencode_web.NewScopeTracker(),
		dshScope:    dsh_web.NewScopeTracker(),
		mux:         http.NewServeMux(),
		authFails:   map[string]authFail{},
	}
}

func gateHTTPStop(t *testing.T, srv *Server, id string) *httptest.ResponseRecorder {
	t.Helper()
	return postInstance(t, srv.handleInstanceStop, "/api/instances/stop", `{"id":"`+id+`"}`)
}

func gateMCPStop(t *testing.T, srv *Server, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/call",
		strings.NewReader(`{"tool":"instance_stop","args":{"id":"`+id+`"}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.handleMCPCall(w, req)
	return w
}

// assertExactStop409 pins the R3 gate 409 body: exactly three keys,
// error/id/status, no extras.
func assertExactStop409(t *testing.T, what string, rec *httptest.ResponseRecorder, id, status string) {
	t.Helper()
	if rec.Code != http.StatusConflict {
		t.Fatalf("%s: status=%d, want 409 (%s)", what, rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: 409 body not JSON: %v", what, err)
	}
	if len(body) != 3 || body["error"] != "invalid_instance_state" || body["id"] != id || body["status"] != status {
		t.Fatalf("%s: 409 body=%v, want exactly {error:invalid_instance_state id:%s status:%s}", what, body, id, status)
	}
}

func gateSeedState(id, status string) store.State {
	return store.State{
		Version:   1,
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: "/wt"}},
		Instances: []store.ManagedInstance{
			managedTestInstance(id, "opencode-web", "/wt", status, nil),
		},
	}
}

// TestIssue167StopGateTerminalRejected covers R3 gate (a) for both
// doors: terminal Stops are rejected at the gate with an exact 409,
// never reach Kind.Stop, and never drop scope state.
func TestIssue167StopGateTerminalRejected(t *testing.T) {
	for _, status := range []string{"stopped", "failed", "exited"} {
		for _, door := range []string{"http", "mcp"} {
			kind := &gateStubKind{name: "opencode-web"}
			srv := newStopGateServer(t, gateSeedState("gate-term", status), kind)
			srv.ocScope.Record("gate-term", opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
			var drops []string
			orig := scopeDropHook
			scopeDropHook = func(s *Server, id string) { drops = append(drops, id) }
			var rec *httptest.ResponseRecorder
			if door == "http" {
				rec = gateHTTPStop(t, srv, "gate-term")
			} else {
				rec = gateMCPStop(t, srv, "gate-term")
			}
			scopeDropHook = orig
			assertExactStop409(t, door+" terminal "+status, rec, "gate-term", status)
			if kind.stops() != 0 {
				t.Errorf("%s terminal %s: Kind.Stop calls=%d, want 0", door, status, kind.stops())
			}
			if len(drops) != 0 {
				t.Errorf("%s terminal %s: scope drops=%v, want none", door, status, drops)
			}
			if _, ok := srv.ocScope.Get("gate-term"); !ok {
				t.Errorf("%s terminal %s: scope state cleared by rejected Stop", door, status)
			}
		}
	}
}

// TestIssue167StopGateNonTerminalProceeds covers the gate's
// pass-through: running/unhealthy reach Manager.Stop (200, scope
// cleared) and an orphaned visible starting is rejected by the
// framework with the exact starting 409, no Kind.Stop, scope kept.
func TestIssue167StopGateNonTerminalProceeds(t *testing.T) {
	for _, status := range []string{"running", "unhealthy"} {
		kind := &gateStubKind{name: "opencode-web"}
		// Start a real instance so the record has an in-memory
		// handle: a seeded live record with no handle now errors
		// with instance_not_running (issue #142) instead of
		// returning a no-op 200. The gate pass-through under
		// test is unchanged.
		srv := newStopGateServer(t, store.State{
			Version:   1,
			Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: t.TempDir()}},
		}, kind)
		inst, err := srv.instanceMgr.Start(context.Background(), framework.StartParams{
			WorktreeID: "wt1", Kind: "opencode-web", Name: "gate-live",
		})
		if err != nil {
			t.Fatalf("%s start: %v", status, err)
		}
		t.Cleanup(func() { _ = srv.instanceMgr.Stop(inst.ID) })
		// Drive the record into the status under test through
		// the lifecycle poll; the handle stays registered.
		if status == "unhealthy" {
			kind.setForceUnhealthy(true)
			deadline := time.Now().Add(5 * time.Second)
			for {
				got, gerr := srv.instanceMgr.Get(inst.ID)
				if gerr == nil && got.Status == framework.StatusUnhealthy.String() {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("record did not reach unhealthy: got=%+v err=%v", got, gerr)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		srv.ocScope.Record(inst.ID, opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
		rec := gateHTTPStop(t, srv, inst.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s HTTP Stop: status=%d, want 200 (%s)", status, rec.Code, rec.Body.String())
		}
		if _, ok := srv.ocScope.Get(inst.ID); ok {
			t.Errorf("%s: successful Stop did not clear scope state", status)
		}
	}

	// Orphaned visible starting (no operation/handle): gate passes
	// (starting is stoppable), framework returns the typed 409.
	kind := &gateStubKind{name: "opencode-web"}
	srv := newStopGateServer(t, gateSeedState("gate-orphan", "starting"), kind)
	srv.ocScope.Record("gate-orphan", opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})
	rec := gateHTTPStop(t, srv, "gate-orphan")
	assertExactStop409(t, "http orphaned starting", rec, "gate-orphan", "starting")
	if kind.stops() != 0 {
		t.Errorf("orphaned starting: Kind.Stop calls=%d, want 0", kind.stops())
	}
	if _, ok := srv.ocScope.Get("gate-orphan"); !ok {
		t.Error("orphaned starting Stop cleared scope state")
	}
}

// TestIssue167StopGateStoppingRetryKeepsTwoAttempts pins that the
// gate does not truncate stopping retries: first Kind.Stop fails
// (no scope drop), retry succeeds, exactly two Kind.Stop calls.
func TestIssue167StopGateStoppingRetryKeepsTwoAttempts(t *testing.T) {
	kind := &gateStubKind{name: "opencode-web", failFirst: true}
	srv := newStopGateServer(t, store.State{
		Version:   1,
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: t.TempDir()}},
	}, kind)
	inst, err := srv.instanceMgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "opencode-web", Name: "gate-retry",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.instanceMgr.Stop(inst.ID) })
	srv.ocScope.Record(inst.ID, opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})

	if rec := gateHTTPStop(t, srv, inst.ID); rec.Code != http.StatusBadRequest {
		t.Fatalf("first Stop: status=%d, want 400 (first attempt failed)", rec.Code)
	}
	if kind.stops() != 1 {
		t.Fatalf("first Stop: Kind.Stop calls=%d, want 1", kind.stops())
	}
	if _, ok := srv.ocScope.Get(inst.ID); !ok {
		t.Error("failed first Stop cleared scope state")
	}
	if rec := gateHTTPStop(t, srv, inst.ID); rec.Code != http.StatusOK {
		t.Fatalf("retry Stop: status=%d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if kind.stops() != 2 {
		t.Errorf("retry Stop: Kind.Stop calls=%d, want exactly 2", kind.stops())
	}
	if _, ok := srv.ocScope.Get(inst.ID); ok {
		t.Error("successful retry Stop did not clear scope state")
	}
}

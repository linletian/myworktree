package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"myworktree/internal/framework"
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/store"
)

// Issue #167 PR review: writeStopError must never surface a lifecycle
// transition race as an unstructured 400 (which frontend stopInstance
// would alert). ErrInvalidLifecycleTransition maps to structured 409
// invalid_instance_state; legacy 400 mappings for Kind.Stop driver errors
// and not-found Stop are preserved per API.md.

func TestIssue167WriteStopErrorTransitionRaceMapsStructured409(t *testing.T) {
	kind := &gateStubKind{name: "opencode-web"}
	srv := newStopGateServer(t, gateSeedState("stop-race", "stopping"), kind)

	rec := httptest.NewRecorder()
	srv.writeStopError(rec, "stop-race", framework.ErrInvalidLifecycleTransition)
	assertExactStop409(t, "writeStopError ErrInvalidLifecycleTransition", rec, "stop-race", "stopping")
}

func TestIssue167HandleInstanceStopTransitionErrorKeepsScopeAnd409(t *testing.T) {
	kind := &gateStubKind{name: "opencode-web"}
	srv := newStopGateServer(t, gateSeedState("stop-race-http", "stopping"), kind)
	srv.ocScope.Record("stop-race-http", opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})

	origStop := managerStop
	origDrop := scopeDropHook
	t.Cleanup(func() {
		managerStop = origStop
		scopeDropHook = origDrop
	})
	managerStop = func(*framework.Manager, string) error { return framework.ErrInvalidLifecycleTransition }
	drops := 0
	scopeDropHook = func(*Server, string) { drops++ }

	rec := gateHTTPStop(t, srv, "stop-race-http")
	assertExactStop409(t, "HTTP Stop transition race", rec, "stop-race-http", "stopping")
	if drops != 0 {
		t.Errorf("scope drops on failed transition Stop = %d, want 0", drops)
	}
	if kind.stops() != 0 {
		t.Errorf("Kind.Stop calls via injected managerStop = %d, want 0", kind.stops())
	}
}

func TestIssue167WriteStopErrorPreservesLegacy400ForKindAndNotFound(t *testing.T) {
	kind := &gateStubKind{name: "opencode-web"}
	srv := newStopGateServer(t, gateSeedState("stop-legacy", "running"), kind)

	rec1 := httptest.NewRecorder()
	srv.writeStopError(rec1, "stop-legacy", errors.New("driver kind stop refused"))
	if rec1.Code != http.StatusBadRequest {
		t.Errorf("Kind.Stop error status=%d, want legacy 400", rec1.Code)
	}

	rec2 := httptest.NewRecorder()
	srv.writeStopError(rec2, "missing-id", store.ErrVersionConflict) // non-transition non-conflict typed -> legacy 400
	if rec2.Code != http.StatusBadRequest {
		t.Errorf("non-lifecycle error status=%d, want legacy 400", rec2.Code)
	}

	rec3 := httptest.NewRecorder()
	srv.writeStopError(rec3, "missing-id", framework.ErrInstanceNotFound)
	if rec3.Code != http.StatusBadRequest {
		t.Errorf("ErrInstanceNotFound on Stop status=%d, want legacy Stop 400 per API.md", rec3.Code)
	}
}

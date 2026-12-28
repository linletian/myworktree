package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"myworktree/internal/framework"
	"myworktree/internal/instance/opencode_web"
)

// Issue #142: a live record with no in-memory handle maps to a
// structured 409 instance_not_running, not a success and not a
// driver 400.
func TestIssue142WriteStopErrorNotRunningMapsStructured409(t *testing.T) {
	kind := &gateStubKind{name: "opencode-web"}
	srv := newStopGateServer(t, gateSeedState("nr-1", "running"), kind)

	rec := httptest.NewRecorder()
	srv.writeStopError(rec, "nr-1", framework.ErrInstanceNotRunning)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("409 body not JSON: %v", err)
	}
	if len(body) != 3 || body["error"] != "instance_not_running" || body["id"] != "nr-1" || body["status"] != "running" {
		t.Fatalf("body=%v, want exactly {error:instance_not_running id:nr-1 status:running}", body)
	}
}

// End-to-end: a seeded live record with no in-memory handle must
// surface 409 instance_not_running through both Stop doors, with
// no Kind.Stop call and scope state retained (the error returns
// before any scope drop).
func TestIssue142HandlelessLiveStopE2EKeepsScope(t *testing.T) {
	for _, door := range []string{"http", "mcp"} {
		t.Run(door, func(t *testing.T) {
			kind := &gateStubKind{name: "opencode-web"}
			srv := newStopGateServer(t, gateSeedState("nr-e2e", "running"), kind)
			srv.ocScope.Record("nr-e2e", opencode_web.ScopeState{Scope: opencode_web.ScopeOutOfScope, Directory: "/elsewhere"})

			var rec *httptest.ResponseRecorder
			if door == "http" {
				rec = gateHTTPStop(t, srv, "nr-e2e")
			} else {
				rec = gateMCPStop(t, srv, "nr-e2e")
			}
			if rec.Code != http.StatusConflict {
				t.Fatalf("%s: status=%d, want 409; body=%s", door, rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s: 409 body not JSON: %v", door, err)
			}
			if body["error"] != "instance_not_running" || body["id"] != "nr-e2e" || body["status"] != "running" {
				t.Fatalf("%s: body=%v, want instance_not_running/nr-e2e/running", door, body)
			}
			if got := kind.stops(); got != 0 {
				t.Fatalf("%s: Kind.Stop calls=%d, want 0", door, got)
			}
			if _, ok := srv.ocScope.Get("nr-e2e"); !ok {
				t.Fatalf("%s: failed Stop dropped scope state", door)
			}
		})
	}
}

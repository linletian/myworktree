package app

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"myworktree/internal/instance/dsh_web"
	"myworktree/internal/store"
)

// emptyPathDir returns a directory with no executables so PATH
// probes (dsh, npm) are host-independent.
func emptyPathDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// TestIssue167WebInfoReadinessGateMatrix covers PLAN §3.5 / T19:
// seven statuses × two Web kinds. Navigable fields (iframe_src,
// api_base, host, port, proxy_*) are exposed only for running
// (with a complete current address) and unhealthy; starting,
// stopping and terminal states never leak a stale address.
// Version/diagnostic metadata is retained for every status.
func TestIssue167WebInfoReadinessGateMatrix(t *testing.T) {
	// Force the missing-dsh branch deterministically (host PATH may
	// have dsh/npm installed).
	t.Setenv("PATH", emptyPathDir(t))
	statuses := []string{"starting", "running", "unhealthy", "stopping", "stopped", "failed", "exited"}
	raw := issue167APIRawState(30)
	var instances []any
	var order []any
	for _, st := range statuses {
		oc := issue167APIRawInstance("oc-"+st, "wt-1", "opencode-web", st)
		oc["kind_blob"] = map[string]any{
			"host": "127.0.0.1", "port": "18081",
			"version": "1.2.3", "version_supported": true,
		}
		instances = append(instances, oc)
		order = append(order, "oc-"+st)
		dsh := issue167APIRawInstance("dsh-"+st, "wt-1", "dsh-web", st)
		dsh["kind_blob"] = map[string]any{
			"host": "127.0.0.1", "port": "40001",
			"proxy_host": "127.0.0.1", "proxy_port": "40002",
			"iframe_url": "http://127.0.0.1:40002/",
			"version":    "0.2.0", "version_supported": true,
		}
		instances = append(instances, dsh)
		order = append(order, "dsh-"+st)
	}
	raw["instances"] = instances
	raw["tab_order"] = map[string]any{"wt-1": order}
	f := newIssue167APIFixture(t, raw)

	// Full expected response maps: exact key sets AND values, so a
	// leaked or extra field (e.g. a host-specific missing_dsh) fails.
	for _, st := range statuses {
		// --- opencode ---
		rec, body, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances/opencode?id=oc-"+st, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("opencode %s: status=%d, want 200", st, rec.Code)
			continue
		}
		wantOC := map[string]any{
			"iframe_src": "", "api_base": "", "worktree_path": "/synthetic/wt",
			"host": "", "port": "", "version": "1.2.3", "version_supported": true,
		}
		if st == "running" || st == "unhealthy" {
			wantOC["iframe_src"] = "/__opencode/oc-" + st + "/"
			wantOC["api_base"] = "/__opencode/oc-" + st
			wantOC["host"] = "127.0.0.1"
			wantOC["port"] = "18081"
		}
		if !reflect.DeepEqual(body, wantOC) {
			t.Errorf("opencode %s: body=%v, want exactly %v", st, body, wantOC)
		}

		// --- dsh ---
		rec, body, _ = issue167APIDo(f.srv, http.MethodGet, "/api/instances/dsh?id=dsh-"+st, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("dsh %s: status=%d, want 200", st, rec.Code)
			continue
		}
		wantDsh := map[string]any{
			"iframe_src": "", "proxy_host": "", "proxy_port": "", "host": "", "port": "",
			"worktree_path": "/synthetic/wt", "version": "0.2.0", "version_supported": true,
			"remote_capable": false, "min_remote_version": dsh_web.RemoteMinVersion(),
			"overlay_verified": false,
		}
		if st == "running" || st == "unhealthy" {
			wantDsh["iframe_src"] = "http://127.0.0.1:40002/"
			wantDsh["proxy_host"] = "127.0.0.1"
			wantDsh["proxy_port"] = "40002"
			wantDsh["host"] = "127.0.0.1"
			wantDsh["port"] = "40001"
		}
		if st == "failed" {
			// PATH is emptied above: dsh and npm are both absent.
			wantDsh["missing_dsh"] = map[string]any{
				"npm_available": false, "suggested_pin": dsh_web.NpxPin,
			}
		}
		if !reflect.DeepEqual(body, wantDsh) {
			t.Errorf("dsh %s: body=%v, want exactly %v", st, body, wantDsh)
		}
	}
}

// TestIssue167WebInfoRunningIncompleteAddress covers T19: a
// running instance whose current address is incomplete must not
// fabricate a proxy URL.
func TestIssue167WebInfoRunningIncompleteAddress(t *testing.T) {
	raw := issue167APIRawState(31)
	oc := issue167APIRawInstance("oc-run-incomplete", "wt-1", "opencode-web", "running")
	oc["kind_blob"] = map[string]any{"host": "127.0.0.1"} // no port
	dsh := issue167APIRawInstance("dsh-run-incomplete", "wt-1", "dsh-web", "running")
	dsh["kind_blob"] = map[string]any{
		"host": "127.0.0.1", "port": "40001",
		"iframe_url": "http://127.0.0.1:40002/",
	}
	raw["instances"] = []any{oc, dsh}
	raw["tab_order"] = map[string]any{"wt-1": []any{"oc-run-incomplete", "dsh-run-incomplete"}}
	f := newIssue167APIFixture(t, raw)

	rec, body, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances/opencode?id=oc-run-incomplete", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("opencode incomplete: status=%d, want 200", rec.Code)
	}
	if body["iframe_src"] != "" || body["api_base"] != "" || body["host"] != "" || body["port"] != "" {
		t.Errorf("opencode incomplete running exposed address: %v", body)
	}
	rec, body, _ = issue167APIDo(f.srv, http.MethodGet, "/api/instances/dsh?id=dsh-run-incomplete", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("dsh incomplete: status=%d, want 200", rec.Code)
	}
	if body["iframe_src"] != "" || body["proxy_host"] != "" || body["proxy_port"] != "" ||
		body["host"] != "" || body["port"] != "" {
		t.Errorf("dsh incomplete running exposed address: %v", body)
	}
}

// TestIssue167WebInfoFailedMissingDshRetained covers T19: a failed
// dsh instance keeps its structured missing_dsh recovery info even
// though navigable fields are blanked. PATH is emptied so the
// missing-dsh branch is host-independent and the object is asserted
// exactly.
func TestIssue167WebInfoFailedMissingDshRetained(t *testing.T) {
	t.Setenv("PATH", emptyPathDir(t))
	raw := issue167APIRawState(32)
	dsh := issue167APIRawInstance("dsh-failed", "wt-1", "dsh-web", "failed")
	dsh["kind_blob"] = map[string]any{
		"host": "127.0.0.1", "port": "40001", "proxy_host": "127.0.0.1",
		"proxy_port": "40002", "iframe_url": "http://127.0.0.1:40002/",
	}
	raw["instances"] = []any{dsh}
	raw["tab_order"] = map[string]any{"wt-1": []any{"dsh-failed"}}
	f := newIssue167APIFixture(t, raw)

	rec, body, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances/dsh?id=dsh-failed", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("failed dsh info: status=%d, want 200", rec.Code)
	}
	if body["iframe_src"] != "" {
		t.Errorf("failed dsh iframe_src=%v, want empty", body["iframe_src"])
	}
	wantMissing := map[string]any{"npm_available": false, "suggested_pin": dsh_web.NpxPin}
	if !reflect.DeepEqual(body["missing_dsh"], wantMissing) {
		t.Errorf("missing_dsh=%v, want exactly %v", body["missing_dsh"], wantMissing)
	}
}

// TestIssue167InstancesListExitCodeThroughMux pins exited=0 on the
// real GET /api/instances response (not just instanceView): exited
// always carries a numeric exit_code, other statuses omit it.
func TestIssue167InstancesListExitCodeThroughMux(t *testing.T) {
	raw := issue167APIRawState(34)
	mk := func(id, status string, code int) map[string]any {
		row := issue167APIRawInstance(id, "wt-1", "pty", status)
		row["exit_code"] = code
		return row
	}
	raw["instances"] = []any{
		mk("ex0", "exited", 0), mk("ex3", "exited", 3),
		mk("run0", "running", 0), mk("stop0", "stopped", 0),
	}
	raw["tab_order"] = map[string]any{"wt-1": []any{"ex0", "ex3", "run0", "stop0"}}
	f := newIssue167APIFixture(t, raw)
	rec, body, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/instances status=%d, want 200", rec.Code)
	}
	rows, _ := body["instances"].([]any)
	byID := map[string]map[string]any{}
	for _, v := range rows {
		row, _ := v.(map[string]any)
		if id, _ := row["id"].(string); id != "" {
			byID[id] = row
		}
	}
	if code, ok := byID["ex0"]["exit_code"]; !ok || code != float64(0) {
		t.Errorf("exited 0 row exit_code=%v present=%v, want numeric 0 present", code, ok)
	}
	if code, ok := byID["ex3"]["exit_code"]; !ok || code != float64(3) {
		t.Errorf("exited 3 row exit_code=%v present=%v, want 3 present", code, ok)
	}
	for _, id := range []string{"run0", "stop0"} {
		if _, ok := byID[id]["exit_code"]; ok {
			t.Errorf("%s row carries exit_code, want omitted", id)
		}
	}
}

// TestIssue167InstanceViewExitCodeMatrix pins exited=0 (and
// nonzero) across the seven statuses: only exited always carries
// exit_code; other statuses keep the omitempty rule.
func TestIssue167InstanceViewExitCodeMatrix(t *testing.T) {
	s := &Server{}
	for _, st := range []string{"starting", "running", "unhealthy", "stopping", "stopped", "failed"} {
		v := s.instanceView(store.ManagedInstance{ID: "m", Status: st, ExitCode: 0})
		if _, ok := v["exit_code"]; ok {
			t.Errorf("%s with exit_code 0: exit_code present, want omitempty", st)
		}
	}
	if code, ok := s.instanceView(store.ManagedInstance{ID: "m", Status: "exited", ExitCode: 0})["exit_code"]; !ok || code != 0 {
		t.Errorf("exited 0: exit_code=%v present=%v, want 0 present", code, ok)
	}
	if code, ok := s.instanceView(store.ManagedInstance{ID: "m", Status: "exited", ExitCode: 137})["exit_code"]; !ok || code != 137 {
		t.Errorf("exited 137: exit_code=%v present=%v, want 137 present", code, ok)
	}
}

// TestIssue167WebInfoAliasStill410AfterReadinessGate ensures the
// readiness gate did not weaken the alias contract.
func TestIssue167WebInfoAliasStill410AfterReadinessGate(t *testing.T) {
	raw := issue167APIRawState(33)
	raw["instances"] = []any{issue167APIRawInstance("cur-oc", "wt-1", "opencode-web", "running")}
	raw["tab_order"] = map[string]any{"wt-1": []any{"cur-oc"}}
	raw["replacements"] = map[string]any{"old-oc": "cur-oc"}
	f := newIssue167APIFixture(t, raw)
	rec, body, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances/opencode?id=old-oc", nil)
	if rec.Code != http.StatusGone || body["error"] != "instance_replaced" || body["new_id"] != "cur-oc" {
		t.Errorf("alias info: status=%d body=%v, want 410 instance_replaced → cur-oc", rec.Code, body)
	}
	var rawBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawBody); err == nil && len(rawBody) != 3 {
		t.Errorf("alias info key count=%d, want exactly error/id/new_id", len(rawBody))
	}
}

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/instance/dsh_web"
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/store"
)

type issue167APIStubKind struct {
	name string
	mu   sync.Mutex

	spawnCalls     int
	stopCalls      int
	inputCalls     int
	readLogsCalls  int
	subscribeCalls int
	stopGate       chan struct{}
}

func (k *issue167APIStubKind) Manifest() framework.KindInfo {
	return framework.KindInfo{Name: k.name, Label: k.name}
}

func (k *issue167APIStubKind) NeedsOutputBuffer() bool { return false }

func (k *issue167APIStubKind) Spawn(_ context.Context, params framework.SpawnParams) (framework.Handle, *framework.ReadySignal, error) {
	k.mu.Lock()
	k.spawnCalls++
	k.mu.Unlock()
	return framework.NewHandle(k.name, params.InstanceID), framework.NewReadySignal(), nil
}

func (k *issue167APIStubKind) Stop(framework.Handle, int) error {
	k.mu.Lock()
	k.stopCalls++
	gate := k.stopGate
	k.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return nil
}

func (k *issue167APIStubKind) setStopGate(gate chan struct{}) {
	k.mu.Lock()
	k.stopGate = gate
	k.mu.Unlock()
}

func (k *issue167APIStubKind) Status(framework.Handle) (framework.Status, string) {
	return framework.StatusRunning, ""
}

const issue167APILiveLogMarker = "issue167-live-pty-log-marker"

func (k *issue167APIStubKind) ReadLogs(_ framework.Handle, _, _ int64) (string, int64, error) {
	k.mu.Lock()
	k.readLogsCalls++
	k.mu.Unlock()
	return issue167APILiveLogMarker, int64(len(issue167APILiveLogMarker)), nil
}

func (k *issue167APIStubKind) SubscribeOutput(string) (<-chan string, func(), error) {
	k.mu.Lock()
	k.subscribeCalls++
	k.mu.Unlock()
	return make(chan string, 1), func() {}, nil
}

func (k *issue167APIStubKind) SendInput(framework.Handle, string) error {
	k.mu.Lock()
	k.inputCalls++
	k.mu.Unlock()
	return nil
}

func (k *issue167APIStubKind) HTTPHint(string) string { return "" }

func (k *issue167APIStubKind) RegisterHTTP(*http.ServeMux, string, framework.Handle) {}

func (k *issue167APIStubKind) KindBlob(framework.Handle) (json.RawMessage, error) {
	return json.RawMessage(`{"host":"127.0.0.1","port":"18081"}`), nil
}

func (k *issue167APIStubKind) counts() (int, int, int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.spawnCalls, k.stopCalls, k.inputCalls
}

func (k *issue167APIStubKind) streamCounts() (int, int, int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.inputCalls, k.readLogsCalls, k.subscribeCalls
}

type issue167APITrackingStore struct {
	fs store.FileStore

	mu          sync.Mutex
	onFirstLoad func()
	once        sync.Once
}

func (s *issue167APITrackingStore) Load() (store.State, error) {
	s.mu.Lock()
	hook := s.onFirstLoad
	s.mu.Unlock()
	st, err := s.fs.Load()
	if err != nil {
		return store.State{}, err
	}
	if hook != nil {
		s.once.Do(hook)
	}
	return st, nil
}

func (s *issue167APITrackingStore) SaveWithVersion(st store.State, expectedVersion int64) error {
	return s.fs.SaveWithVersion(st, expectedVersion)
}

func (s *issue167APITrackingStore) setFirstLoadHook(hook func()) {
	s.mu.Lock()
	s.onFirstLoad = hook
	s.mu.Unlock()
}

type issue167APIFixture struct {
	srv      *Server
	fs       store.FileStore
	tracking *issue167APITrackingStore
	kinds    map[string]*issue167APIStubKind
}

func issue167APIWriteRawState(fs store.FileStore, raw map[string]any) error {
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(fs.Path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(fs.Path, data, 0o600)
}

func issue167APIReadRawState(fs store.FileStore) (map[string]any, error) {
	data, err := os.ReadFile(fs.Path)
	if err != nil {
		return nil, err
	}
	raw := make(map[string]any)
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func issue167APIRawInstance(id, worktreeID, kind, status string) map[string]any {
	return map[string]any{
		"id": id, "worktree_id": worktreeID, "worktree_name": "wt1", "tag_id": "adhoc",
		"name": "synthetic-" + id, "command": "synthetic-cmd", "cwd": "/synthetic/wt",
		"kind": kind, "status": status, "created_at": "2026-01-02T03:04:05Z",
		"kind_blob": map[string]any{"host": "127.0.0.1", "port": "18081"},
	}
}

func issue167APIRawState(version int64) map[string]any {
	return map[string]any{
		"version": version,
		"worktrees": []any{map[string]any{
			"id": "wt-1", "name": "wt1", "path": "/synthetic/wt", "created_at": "2026-01-02T03:04:05Z",
		}},
		"instances": []any{},
		"tab_order": map[string]any{"wt-1": []any{}},
	}
}

func newIssue167APIFixture(t *testing.T, raw map[string]any) *issue167APIFixture {
	t.Helper()
	dataDir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dataDir, "state.json")}
	if raw == nil {
		raw = issue167APIRawState(0)
	}
	if err := issue167APIWriteRawState(fs, raw); err != nil {
		t.Errorf("API raw seed write failed=%t", err != nil)
	}
	tracking := &issue167APITrackingStore{fs: fs}
	kinds := map[string]*issue167APIStubKind{
		"pty":          {name: "pty"},
		"opencode-web": {name: "opencode-web"},
		"dsh-web":      {name: "dsh-web"},
	}
	reg := framework.NewRegistry()
	for _, name := range []string{"pty", "opencode-web", "dsh-web"} {
		reg.Register(kinds[name])
	}
	mgr := framework.NewManager(reg, tracking, nil)
	mgr.DataDir, mgr.Root = dataDir, dataDir
	mux := http.NewServeMux()
	srv := &Server{
		cfg:         Config{ListenAddr: "127.0.0.1:0"},
		logger:      log.New(io.Discard, "", 0),
		dataDir:     dataDir,
		root:        dataDir,
		store:       fs,
		instanceMgr: mgr,
		ocScope:     opencode_web.NewScopeTracker(),
		dshScope:    dsh_web.NewScopeTracker(),
		mux:         mux,
		authFails:   map[string]authFail{},
	}
	srv.registerAPIs(mux)
	fixture := &issue167APIFixture{srv: srv, fs: fs, tracking: tracking, kinds: kinds}
	t.Cleanup(func() {
		items, err := mgr.List()
		if err != nil {
			return
		}
		for _, inst := range items {
			_ = mgr.Stop(inst.ID)
		}
	})
	return fixture
}

func issue167APIDo(srv *Server, method, target string, body any) (*httptest.ResponseRecorder, map[string]any, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return httptest.NewRecorder(), nil, err
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, target, reader)
	req.RemoteAddr = "127.0.0.1:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if len(bytes.TrimSpace(rec.Body.Bytes())) == 0 {
		return rec, nil, nil
	}
	decoded := make(map[string]any)
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		return rec, nil, err
	}
	return rec, decoded, nil
}

func issue167APIReplacedProblems(rec *httptest.ResponseRecorder, body map[string]any, oldID, newID string) []string {
	var problems []string
	if rec.Code != http.StatusGone {
		problems = append(problems, fmt.Sprintf("status=%d, want 410", rec.Code))
	}
	if body == nil {
		problems = append(problems, "response is not a JSON object")
		return problems
	}
	if len(body) != 3 {
		problems = append(problems, fmt.Sprintf("JSON key count=%d, want exactly error/id/new_id", len(body)))
	}
	if body["error"] != "instance_replaced" {
		problems = append(problems, "error field does not equal instance_replaced")
	}
	if body["id"] != oldID {
		problems = append(problems, fmt.Sprintf("id=%v, want %s", body["id"], oldID))
	}
	if body["new_id"] != newID {
		problems = append(problems, fmt.Sprintf("new_id=%v, want %s", body["new_id"], newID))
	}
	return problems
}

func issue167APINotFoundProblems(rec *httptest.ResponseRecorder, body map[string]any) []string {
	var problems []string
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		problems = append(problems, fmt.Sprintf("status=%d, want 400 or 404", rec.Code))
	}
	message, ok := body["error"].(string)
	if !ok || strings.TrimSpace(message) == "" {
		problems = append(problems, "not-found response has no non-empty error string")
	}
	if message == "instance_replaced" || message == "invalid_instance_state" {
		problems = append(problems, "not-found response uses a different structured error category")
	}
	return problems
}

func issue167APIStreamEqualityProblems(aliasCode int, aliasBody, unknownBody string, kindCallDelta int) []string {
	var problems []string
	if aliasCode == http.StatusGone || strings.Contains(aliasBody, "instance_replaced") {
		problems = append(problems, "alias stream response became replacement 410")
	}
	if aliasBody != unknownBody {
		problems = append(problems, "alias and unknown stream bodies differ")
	}
	if kindCallDelta != 0 {
		problems = append(problems, fmt.Sprintf("alias/unknown kind call delta=%d, want 0", kindCallDelta))
	}
	return problems
}

func issue167APIStreamEqualityWithStatusProblems(aliasCode, unknownCode int, aliasBody, unknownBody string, kindCallDelta int) []string {
	var problems []string
	if aliasCode != unknownCode {
		problems = append(problems, fmt.Sprintf("alias/unknown status=%d/%d, want equal", aliasCode, unknownCode))
	}
	return append(problems, issue167APIStreamEqualityProblems(aliasCode, aliasBody, unknownBody, kindCallDelta)...)
}

func issue167APIBodyIDs(body map[string]any) []string {
	var ids []string
	rows, _ := body["instances"].([]any)
	for _, value := range rows {
		row, _ := value.(map[string]any)
		id, _ := row["id"].(string)
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func issue167APIHasID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func issue167APIRawHasInstance(fs store.FileStore, id string) bool {
	st, err := fs.Load()
	if err != nil {
		return false
	}
	for _, inst := range st.Instances {
		if inst.ID == id {
			return true
		}
	}
	return false
}

func issue167APIMCPSucceeded(rec *httptest.ResponseRecorder, body map[string]any) bool {
	if rec.Code != http.StatusOK || body == nil {
		return false
	}
	if message, _ := body["error"].(string); message != "" {
		return false
	}
	result, _ := body["result"].(map[string]any)
	status, _ := result["status"].(string)
	return status == "ok"
}

func issue167APIPreCancelledSSE(srv *Server, id string) (*httptest.ResponseRecorder, bool) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/instances/log/stream?id="+id, nil).WithContext(ctx)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	done := make(chan struct{}, 1)
	go func() {
		srv.mux.ServeHTTP(rec, req)
		done <- struct{}{}
	}()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return rec, true
	case <-timer.C:
		return rec, false
	}
}

func TestIssue167FixtureAPIHarness(t *testing.T) {
	raw := issue167APIRawState(1)
	raw["instances"] = []any{issue167APIRawInstance("inst-ok", "wt-1", "opencode-web", "stopped")}
	raw["tab_order"] = map[string]any{"wt-1": []any{"inst-ok"}}
	f := newIssue167APIFixture(t, raw)
	rec, body, decodeErr := issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	if decodeErr != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET instances status=%d JSON decoded=%t", rec.Code, decodeErr == nil)
	}
	if ids := issue167APIBodyIDs(body); !issue167APIHasID(ids, "inst-ok") {
		t.Fatalf("GET instances IDs=%v, want inst-ok", ids)
	}
	rec, body, _ = issue167APIDo(f.srv, http.MethodGet, "/api/instances/opencode?id=never-known", nil)
	if rec.Code == http.StatusOK {
		t.Fatalf("unknown opencode info status=%d, want non-200", rec.Code)
	}
	if src, _ := body["iframe_src"].(string); src != "" {
		t.Fatalf("unknown opencode info iframe_src=%q, want empty", src)
	}
	if got := len(issue167APIStreamEqualityProblems(http.StatusBadRequest, "err:<ID>", "err:<ID>", 0)); got != 0 {
		t.Fatalf("stream equality valid control problem count=%d, want 0", got)
	}
	if got := len(issue167APIStreamEqualityProblems(http.StatusGone, "instance_replaced", "instance_replaced", 0)); got == 0 {
		t.Fatal("stream equality failed to detect replacement classification")
	}
	if got := len(issue167APIStreamEqualityProblems(http.StatusOK, "leaked-current-log", "", 0)); got == 0 {
		t.Fatal("stream equality failed to detect current log body leakage")
	}
	if got := len(issue167APIStreamEqualityProblems(http.StatusOK, "same", "same", 1)); got == 0 {
		t.Fatal("stream equality failed to detect kind call delta")
	}
}

// TestIssue167APISingleSnapshotConsistencyAndReplacements covers PLAN §3.3 single-snapshot reads.
// Contract owner: T18.
func TestIssue167APISingleSnapshotConsistencyAndReplacements(t *testing.T) {
	raw := issue167APIRawState(10)
	raw["instances"] = []any{issue167APIRawInstance("inst-A", "wt-1", "dsh-web", "stopped")}
	raw["tab_order"] = map[string]any{"wt-1": []any{"inst-A"}}
	raw["replacements"] = map[string]any{"oldA": "inst-A"}
	f := newIssue167APIFixture(t, raw)
	var hookFailed bool
	f.tracking.setFirstLoadHook(func() {
		g2 := issue167APIRawState(99)
		g2["instances"] = []any{issue167APIRawInstance("inst-B", "wt-1", "dsh-web", "stopped")}
		g2["tab_order"] = map[string]any{"wt-1": []any{"inst-B"}}
		g2["replacements"] = map[string]any{"oldB": "inst-B"}
		hookFailed = issue167APIWriteRawState(f.fs, g2) != nil
	})
	rec, body, decodeErr := issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	if hookFailed {
		t.Errorf("generation-two seed write failed=%t, want false", hookFailed)
	}
	if rec.Code != http.StatusOK || decodeErr != nil {
		t.Errorf("GET instances status=%d JSON decoded=%t, want 200/true", rec.Code, decodeErr == nil)
	}
	if body["version"] != float64(10) {
		t.Errorf("list response mixed Store.Load generations: old list performs List followed by a second Store.Load; got version=%v, want snapshot version 10", body["version"])
	}
	ids := issue167APIBodyIDs(body)
	if !reflect.DeepEqual(ids, []string{"inst-A"}) {
		t.Errorf("single-snapshot instance IDs=%v, want only G1 inst-A without G2 or aliases", ids)
	}
	replacements, replacementsOK := body["replacements"].(map[string]any)
	if !replacementsOK || replacements["oldA"] != "inst-A" {
		t.Errorf("single-snapshot replacements=%v object=%t, want oldA=inst-A", body["replacements"], replacementsOK)
	}

	empty := issue167APIRawState(11)
	empty["instances"] = []any{issue167APIRawInstance("inst-A", "wt-1", "dsh-web", "stopped")}
	empty["tab_order"] = map[string]any{"wt-1": []any{"inst-A"}}
	if err := issue167APIWriteRawState(f.fs, empty); err != nil {
		t.Errorf("empty replacements seed write failed=%t", err != nil)
	}
	f.tracking.setFirstLoadHook(nil)
	rec, body, decodeErr = issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	value, exists := body["replacements"]
	emptyReplacements, isObject := value.(map[string]any)
	if rec.Code != http.StatusOK || decodeErr != nil || !exists || value == nil || !isObject || len(emptyReplacements) != 0 {
		t.Errorf("empty replacements status=%d decoded=%t present=%t nil=%t object=%t length=%d, want 200/true/true/false/true/0", rec.Code, decodeErr == nil, exists, value == nil, isObject, len(emptyReplacements))
	}

	if err := os.WriteFile(f.fs.Path, []byte("{corrupted-state-json"), 0o600); err != nil {
		t.Errorf("corrupted snapshot write failed=%t", err != nil)
	}
	rec, body, _ = issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	_, hasInstances := body["instances"]
	if rec.Code >= 200 && rec.Code < 300 || hasInstances {
		t.Errorf("snapshot Load failure status=%d hasSuccessInstances=%t, want non-2xx without a successful list", rec.Code, hasInstances)
	}
}

// TestIssue167APIConflictAndReplacedErrorJSON covers PLAN §3.3 structured 409/410 responses.
// Contract owner: T18.
func TestIssue167APIConflictAndReplacedErrorJSON(t *testing.T) {
	raw := issue167APIRawState(5)
	raw["instances"] = []any{
		issue167APIRawInstance("running-1", "wt-1", "opencode-web", "running"),
		issue167APIRawInstance("starting-1", "wt-1", "opencode-web", "starting"),
		issue167APIRawInstance("unhealthy-1", "wt-1", "opencode-web", "unhealthy"),
		issue167APIRawInstance("stopped-cur", "wt-1", "dsh-web", "stopped"),
	}
	raw["tab_order"] = map[string]any{"wt-1": []any{"running-1", "starting-1", "unhealthy-1", "stopped-cur"}}
	raw["replacements"] = map[string]any{"alias-to-stopped": "stopped-cur", "alias-to-running": "running-1"}
	f := newIssue167APIFixture(t, raw)
	for _, endpoint := range []string{"stop", "restart", "delete"} {
		rec, body, _ := issue167APIDo(f.srv, http.MethodPost, "/api/instances/"+endpoint, map[string]any{"id": "alias-to-stopped"})
		for _, problem := range issue167APIReplacedProblems(rec, body, "alias-to-stopped", "stopped-cur") {
			t.Errorf("alias %s: %s", endpoint, problem)
		}
		if !issue167APIRawHasInstance(f.fs, "stopped-cur") {
			t.Errorf("alias %s removed the current stopped-cur row", endpoint)
		}
		spawns, stops, _ := f.kinds["dsh-web"].counts()
		if spawns != 0 || stops != 0 {
			t.Errorf("alias %s side effects Spawn=%d Stop=%d, want 0/0", endpoint, spawns, stops)
		}
	}
	for _, status := range []string{"running", "starting", "unhealthy"} {
		id := status + "-1"
		rec, body, _ := issue167APIDo(f.srv, http.MethodPost, "/api/instances/restart", map[string]any{"id": id})
		if rec.Code != http.StatusConflict || body["error"] != "invalid_instance_state" || body["id"] != id || body["status"] != status {
			t.Errorf("current %s Restart status=%d errorMatches=%t id=%v statusField=%v, want 409 invalid_instance_state/%s/%s", id, rec.Code, body["error"] == "invalid_instance_state", body["id"], body["status"], id, status)
		}
	}
	for _, endpoint := range []string{"restart", "stop", "delete"} {
		rec, body, _ := issue167APIDo(f.srv, http.MethodPost, "/api/instances/"+endpoint, map[string]any{"id": "never-exists-9"})
		for _, problem := range issue167APINotFoundProblems(rec, body) {
			t.Errorf("unknown %s: %s", endpoint, problem)
		}
	}
}

type issue167APIRow struct {
	name     string
	category string
	call     func() (*httptest.ResponseRecorder, map[string]any, error)
	check    func(*httptest.ResponseRecorder, map[string]any, error) []string
}

// TestIssue167APIEntryMatrixAliasCurrentUnknown covers every PLAN §3.3 entry class.
// Contract owner: T18.
func TestIssue167APIEntryMatrixAliasCurrentUnknown(t *testing.T) {
	const (
		aliasDsh = "alias-dsh-i167-matrix"
		aliasOc  = "alias-oc-i167-matrix"
		aliasPty = "alias-pty-i167-matrix"
		unknown  = "pty-unknown-9z8x"
	)
	raw := issue167APIRawState(8)
	raw["instances"] = []any{
		issue167APIRawInstance("cur-dsh", "wt-1", "dsh-web", "running"),
		issue167APIRawInstance("cur-oc", "wt-1", "opencode-web", "running"),
		issue167APIRawInstance("cur-pty", "wt-1", "pty", "stopped"),
	}
	raw["tab_order"] = map[string]any{"wt-1": []any{"cur-dsh", "cur-oc", "cur-pty"}}
	raw["replacements"] = map[string]any{aliasDsh: "cur-dsh", aliasOc: "cur-oc", aliasPty: "cur-pty"}
	f := newIssue167APIFixture(t, raw)
	var rows []issue167APIRow
	add := func(name, category string, call func() (*httptest.ResponseRecorder, map[string]any, error), check func(*httptest.ResponseRecorder, map[string]any, error) []string) {
		rows = append(rows, issue167APIRow{name: name, category: category, call: call, check: check})
	}
	replacedCheck := func(oldID, newID string) func(*httptest.ResponseRecorder, map[string]any, error) []string {
		return func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
			return issue167APIReplacedProblems(rec, body, oldID, newID)
		}
	}

	add("control_stop_alias", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances/stop", map[string]any{"id": aliasDsh})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, err error) []string {
		problems := issue167APIReplacedProblems(rec, body, aliasDsh, "cur-dsh")
		_, stops, _ := f.kinds["dsh-web"].counts()
		if stops != 0 {
			problems = append(problems, fmt.Sprintf("current Kind.Stop calls=%d, want 0", stops))
		}
		return problems
	})
	add("control_restart_alias", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances/restart", map[string]any{"id": aliasDsh})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, err error) []string {
		problems := issue167APIReplacedProblems(rec, body, aliasDsh, "cur-dsh")
		spawns, _, _ := f.kinds["dsh-web"].counts()
		if spawns != 0 {
			problems = append(problems, fmt.Sprintf("Spawn calls=%d, want 0", spawns))
		}
		return problems
	})
	add("control_delete_alias", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances/delete", map[string]any{"id": aliasDsh})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, err error) []string {
		problems := issue167APIReplacedProblems(rec, body, aliasDsh, "cur-dsh")
		if !issue167APIRawHasInstance(f.fs, "cur-dsh") {
			problems = append(problems, "alias Delete removed cur-dsh")
		}
		return problems
	})
	add("control_restart_current_conflict", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances/restart", map[string]any{"id": "cur-oc"})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if rec.Code != http.StatusConflict || body["error"] != "invalid_instance_state" || body["id"] != "cur-oc" || body["status"] != "running" {
			problems = append(problems, fmt.Sprintf("status=%d errorMatches=%t id=%v statusField=%v, want structured 409", rec.Code, body["error"] == "invalid_instance_state", body["id"], body["status"]))
		}
		return problems
	})
	add("control_stop_current_not_replaced", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances/stop", map[string]any{"id": "cur-dsh"})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		if rec.Code == http.StatusGone || body["error"] == "instance_replaced" {
			return []string{"current Stop was misclassified as replacement"}
		}
		return nil
	})
	add("control_stop_unknown_not_found", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances/stop", map[string]any{"id": unknown})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		return issue167APINotFoundProblems(rec, body)
	})

	for _, web := range []struct {
		name      string
		endpoint  string
		alias     string
		currentID string
	}{
		{name: "dsh", endpoint: "dsh", alias: aliasDsh, currentID: "cur-dsh"},
		{name: "opencode", endpoint: "opencode", alias: aliasOc, currentID: "cur-oc"},
	} {
		web := web
		add("info_"+web.name+"_alias", "info", func() (*httptest.ResponseRecorder, map[string]any, error) {
			return issue167APIDo(f.srv, http.MethodGet, "/api/instances/"+web.endpoint+"?id="+web.alias, nil)
		}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
			problems := issue167APIReplacedProblems(rec, body, web.alias, web.currentID)
			if src, _ := body["iframe_src"].(string); src != "" {
				problems = append(problems, "alias info returned a stale iframe_src")
			}
			return problems
		})
		add("info_"+web.name+"_unknown", "info", func() (*httptest.ResponseRecorder, map[string]any, error) {
			return issue167APIDo(f.srv, http.MethodGet, "/api/instances/"+web.endpoint+"?id="+unknown, nil)
		}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
			var problems []string
			if rec.Code != http.StatusNotFound {
				problems = append(problems, fmt.Sprintf("unknown info status=%d, want 404", rec.Code))
			}
			if src, _ := body["iframe_src"].(string); src != "" {
				problems = append(problems, "unknown info returned an address")
			}
			return problems
		})
		add("scope_"+web.name+"_alias", "scope", func() (*httptest.ResponseRecorder, map[string]any, error) {
			return issue167APIDo(f.srv, http.MethodGet, "/api/instances/"+web.endpoint+"/scope?id="+web.alias, nil)
		}, replacedCheck(web.alias, web.currentID))
		add("scope_"+web.name+"_unknown", "scope", func() (*httptest.ResponseRecorder, map[string]any, error) {
			return issue167APIDo(f.srv, http.MethodGet, "/api/instances/"+web.endpoint+"/scope?id="+unknown, nil)
		}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
			if rec.Code != http.StatusNotFound {
				return []string{fmt.Sprintf("unknown scope status=%d, want 404", rec.Code)}
			}
			if _, succeeded := body["scope"]; succeeded {
				return []string{"unknown scope returned a successful scope state"}
			}
			return nil
		})
	}

	for _, endpoint := range []string{"launch", "install"} {
		endpoint := endpoint
		add(endpoint+"_alias", endpoint, func() (*httptest.ResponseRecorder, map[string]any, error) {
			body := map[string]any{"id": aliasDsh}
			if endpoint == "launch" {
				body["mode"] = "npx"
			}
			return issue167APIDo(f.srv, http.MethodPost, "/api/instances/dsh/"+endpoint, body)
		}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
			problems := issue167APIReplacedProblems(rec, body, aliasDsh, "cur-dsh")
			if body["status"] == "ok" {
				problems = append(problems, "alias dependency operation returned success")
			}
			return problems
		})
		add(endpoint+"_unknown", endpoint, func() (*httptest.ResponseRecorder, map[string]any, error) {
			body := map[string]any{"id": unknown}
			if endpoint == "launch" {
				body["mode"] = "npx"
			}
			return issue167APIDo(f.srv, http.MethodPost, "/api/instances/dsh/"+endpoint, body)
		}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
			if rec.Code != http.StatusNotFound || body["status"] == "ok" {
				return []string{fmt.Sprintf("unknown dependency operation status=%d success=%t, want 404/false", rec.Code, body["status"] == "ok")}
			}
			return nil
		})
	}

	add("reorder_alias_rejected", "reorder", func() (*httptest.ResponseRecorder, map[string]any, error) {
		st, _ := f.fs.Load()
		return issue167APIDo(f.srv, http.MethodPatch, "/api/instances/reorder", map[string]any{
			"worktree_id": "wt-1", "order": []string{aliasDsh, "cur-oc", "cur-pty"}, "version": st.Version,
		})
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		var problems []string
		if rec.Code >= 200 && rec.Code < 300 {
			problems = append(problems, fmt.Sprintf("alias reorder status=%d, want non-2xx", rec.Code))
		}
		st, err := f.fs.Load()
		if err != nil || !reflect.DeepEqual(st.TabOrder["wt-1"], []string{"cur-dsh", "cur-oc", "cur-pty"}) {
			problems = append(problems, fmt.Sprintf("tab_order after alias reorder=%v readable=%t, want unchanged", st.TabOrder["wt-1"], err == nil))
		}
		return problems
	})
	add("reorder_current_valid", "reorder", func() (*httptest.ResponseRecorder, map[string]any, error) {
		st, _ := f.fs.Load()
		return issue167APIDo(f.srv, http.MethodPatch, "/api/instances/reorder", map[string]any{
			"worktree_id": "wt-1", "order": []string{"cur-pty", "cur-oc", "cur-dsh"}, "version": st.Version,
		})
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		if rec.Code == http.StatusGone {
			return []string{"current reorder returned 410"}
		}
		if rec.Code == http.StatusOK {
			st, err := f.fs.Load()
			if err != nil || !reflect.DeepEqual(st.TabOrder["wt-1"], []string{"cur-pty", "cur-oc", "cur-dsh"}) {
				return []string{fmt.Sprintf("successful current reorder tab_order=%v readable=%t", st.TabOrder["wt-1"], err == nil)}
			}
		}
		return nil
	})
	add("stats_exclude_aliases", "stats", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodGet, "/api/instances/stats", nil)
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		var problems []string
		if rec.Code != http.StatusOK {
			problems = append(problems, fmt.Sprintf("stats status=%d, want 200", rec.Code))
		}
		if bytes.Contains(rec.Body.Bytes(), []byte(aliasDsh)) || bytes.Contains(rec.Body.Bytes(), []byte(aliasOc)) {
			problems = append(problems, "stats response contains an alias resource row")
		}
		return problems
	})
	add("rename_alias_rejected", "rename", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPatch, "/api/instances", map[string]any{"id": aliasDsh, "name": "renamed-via-alias"})
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		var problems []string
		if rec.Code >= 200 && rec.Code < 300 {
			problems = append(problems, fmt.Sprintf("alias rename status=%d, want non-2xx", rec.Code))
		}
		st, err := f.fs.Load()
		name := ""
		if err == nil {
			for _, inst := range st.Instances {
				if inst.ID == "cur-dsh" {
					name = inst.Name
				}
			}
		}
		if name == "renamed-via-alias" {
			problems = append(problems, "alias rename modified current name")
		}
		return problems
	})
	add("rename_unknown_rejected", "rename", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPatch, "/api/instances", map[string]any{"id": unknown, "name": "renamed-unknown"})
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		if rec.Code >= 200 && rec.Code < 300 {
			return []string{"unknown rename returned success"}
		}
		return nil
	})

	mcp := func(tool string, args map[string]any) func() (*httptest.ResponseRecorder, map[string]any, error) {
		return func() (*httptest.ResponseRecorder, map[string]any, error) {
			return issue167APIDo(f.srv, http.MethodPost, "/api/mcp/call", map[string]any{"tool": tool, "args": args})
		}
	}
	add("mcp_list_excludes_aliases", "mcp", mcp("instance_list", map[string]any{}), func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if rec.Code != http.StatusOK {
			problems = append(problems, fmt.Sprintf("MCP list status=%d, want 200", rec.Code))
		}
		result, _ := body["result"].(map[string]any)
		items, _ := result["instances"].([]any)
		for _, value := range items {
			row, _ := value.(map[string]any)
			id, _ := row["id"].(string)
			if id == aliasDsh || id == aliasOc || id == aliasPty {
				problems = append(problems, "MCP list contains alias row "+id)
			}
		}
		return problems
	})
	add("mcp_stop_alias_no_success", "mcp", mcp("instance_stop", map[string]any{"id": aliasDsh}), func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if issue167APIMCPSucceeded(rec, body) {
			problems = append(problems, "MCP Stop(alias) returned status=ok")
		}
		_, stops, _ := f.kinds["dsh-web"].counts()
		if stops != 0 {
			problems = append(problems, "MCP Stop(alias) called current Kind.Stop")
		}
		return problems
	})
	add("mcp_delete_alias_no_success", "mcp", mcp("instance_delete", map[string]any{"id": aliasDsh}), func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if issue167APIMCPSucceeded(rec, body) {
			problems = append(problems, "MCP Delete(alias) returned status=ok")
		}
		if !issue167APIRawHasInstance(f.fs, "cur-dsh") {
			problems = append(problems, "MCP Delete(alias) removed current instance")
		}
		return problems
	})
	add("mcp_stop_unknown_not_found", "mcp", mcp("instance_stop", map[string]any{"id": unknown}), func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		message, _ := body["error"].(string)
		if rec.Code < 400 || issue167APIMCPSucceeded(rec, body) || strings.TrimSpace(message) == "" {
			problems = append(problems, fmt.Sprintf("MCP Stop(unknown) status=%d succeeded=%t errorPresent=%t, want >=400/false/true", rec.Code, issue167APIMCPSucceeded(rec, body), strings.TrimSpace(message) != ""))
		}
		return problems
	})
	add("mcp_delete_unknown_not_found", "mcp", mcp("instance_delete", map[string]any{"id": unknown}), func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		message, _ := body["error"].(string)
		if rec.Code < 400 || issue167APIMCPSucceeded(rec, body) || strings.TrimSpace(message) == "" {
			problems = append(problems, fmt.Sprintf("MCP Delete(unknown) status=%d succeeded=%t errorPresent=%t, want >=400/false/true", rec.Code, issue167APIMCPSucceeded(rec, body), strings.TrimSpace(message) != ""))
		}
		return problems
	})
	add("mcp_input_alias_no_side_effect", "mcp", mcp("instance_input", map[string]any{"id": aliasDsh, "input": "x"}), func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if issue167APIMCPSucceeded(rec, body) {
			problems = append(problems, "MCP input(alias) returned status=ok")
		}
		for name, kind := range f.kinds {
			_, _, inputs := kind.counts()
			if inputs != 0 {
				problems = append(problems, fmt.Sprintf("MCP input(alias) reached kind %s", name))
			}
		}
		return problems
	})
	add("mcp_log_alias_matches_unknown", "mcp", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/mcp/call", map[string]any{"tool": "instance_log_tail", "args": map[string]any{"id": aliasPty, "n": 10}})
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		unknownRec, _, _ := issue167APIDo(f.srv, http.MethodPost, "/api/mcp/call", map[string]any{"tool": "instance_log_tail", "args": map[string]any{"id": unknown, "n": 10}})
		if rec.Code != unknownRec.Code || rec.Code == http.StatusGone || !bytes.Equal(rec.Body.Bytes(), unknownRec.Body.Bytes()) {
			return []string{fmt.Sprintf("MCP log alias/unknown status=%d/%d or bodies differ", rec.Code, unknownRec.Code)}
		}
		return nil
	})

	// CLI anchors correspond to instance list/start/stop in internal/cli/cli.go;
	// those subcommands call Manager.List/Start/Stop and have no restart verb.
	add("cli_manager_list_and_alias_stop", "cli", func() (*httptest.ResponseRecorder, map[string]any, error) {
		items, listErr := f.srv.instanceMgr.List()
		stopResult := make(chan error, 1)
		go func() { stopResult <- f.srv.instanceMgr.Stop(aliasDsh) }()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		var stopErr error
		returned := false
		select {
		case stopErr = <-stopResult:
			returned = true
		case <-timer.C:
		}
		stopUnknownResult := make(chan error, 1)
		go func() { stopUnknownResult <- f.srv.instanceMgr.Stop(unknown) }()
		unknownTimer := time.NewTimer(2 * time.Second)
		defer unknownTimer.Stop()
		var stopUnknownErr error
		unknownReturned := false
		select {
		case stopUnknownErr = <-stopUnknownResult:
			unknownReturned = true
		case <-unknownTimer.C:
		}
		disk, diskErr := f.fs.Load()
		body := map[string]any{
			"listError": listErr != nil, "diskError": diskErr != nil, "listCount": len(items), "diskCount": len(disk.Instances),
			"stopReturned": returned, "stopError": stopErr != nil,
			"stopUnknownReturned": unknownReturned, "stopUnknownNotFound": errors.Is(stopUnknownErr, framework.ErrInstanceNotFound),
		}
		aliases := false
		for _, inst := range items {
			if inst.ID == aliasDsh || inst.ID == aliasOc || inst.ID == aliasPty {
				aliases = true
			}
		}
		body["aliases"] = aliases
		return httptest.NewRecorder(), body, nil
	}, func(_ *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if body["listError"] != false || body["diskError"] != false || body["aliases"] != false || body["listCount"] != body["diskCount"] {
			problems = append(problems, "CLI Manager.List returned aliases or diverged from current disk rows")
		}
		if body["stopReturned"] != true || body["stopError"] != true {
			problems = append(problems, "CLI Manager.Stop(alias) did not return an explicit replaced error")
		}
		if body["stopUnknownReturned"] != true || body["stopUnknownNotFound"] != true {
			problems = append(problems, "CLI Manager.Stop(unknown) did not return ErrInstanceNotFound")
		}
		_, stops, _ := f.kinds["dsh-web"].counts()
		if stops != 0 {
			problems = append(problems, "CLI Manager.Stop(alias) stopped current")
		}
		return problems
	})

	var unknownInput *httptest.ResponseRecorder
	add("pty_input_alias_matches_unknown", "pty_input", func() (*httptest.ResponseRecorder, map[string]any, error) {
		rec, body, err := issue167APIDo(f.srv, http.MethodPost, "/api/instances/input", map[string]any{"id": aliasPty, "input": "ls"})
		unknownInput, _, _ = issue167APIDo(f.srv, http.MethodPost, "/api/instances/input", map[string]any{"id": unknown, "input": "ls"})
		return rec, body, err
	}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		var problems []string
		if unknownInput == nil || rec.Code != unknownInput.Code || rec.Code == http.StatusGone || body["error"] == "instance_replaced" {
			problems = append(problems, "PTY input alias no longer matches unknown-ID behavior")
		}
		_, _, inputs := f.kinds["pty"].counts()
		if inputs != 0 {
			problems = append(problems, "PTY alias/unknown input reached the current handle")
		}
		return problems
	})
	var unknownLog *httptest.ResponseRecorder
	add("pty_log_alias_matches_unknown", "pty_log", func() (*httptest.ResponseRecorder, map[string]any, error) {
		rec, body, err := issue167APIDo(f.srv, http.MethodGet, "/api/instances/log?id="+aliasPty, nil)
		unknownLog, _, _ = issue167APIDo(f.srv, http.MethodGet, "/api/instances/log?id="+unknown, nil)
		return rec, body, err
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		if unknownLog == nil || rec.Code != unknownLog.Code || rec.Code == http.StatusGone || !bytes.Equal(rec.Body.Bytes(), unknownLog.Body.Bytes()) || bytes.Contains(rec.Body.Bytes(), []byte("instance_replaced")) {
			return []string{"PTY log alias no longer matches unknown-ID behavior"}
		}
		return nil
	})
	add("pty_sse_alias_matches_unknown", "pty_sse", func() (*httptest.ResponseRecorder, map[string]any, error) {
		rec, returned := issue167APIPreCancelledSSE(f.srv, aliasPty)
		unknownRec, unknownReturned := issue167APIPreCancelledSSE(f.srv, unknown)
		body := map[string]any{"returned": returned, "unknownReturned": unknownReturned, "unknownCode": unknownRec.Code}
		return rec, body, nil
	}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		if body["returned"] != true || body["unknownReturned"] != true || rec.Code != body["unknownCode"] || rec.Code == http.StatusGone {
			return []string{fmt.Sprintf("PTY SSE alias/unknown returned=%v/%v status=%d/%v", body["returned"], body["unknownReturned"], rec.Code, body["unknownCode"])}
		}
		return nil
	})
	// This non-upgrade route smoke stops at production ws.Upgrade; it does not
	// prove WS ID resolution. The live Manager subscription rows below own that.
	var unknownWS *httptest.ResponseRecorder
	add("pty_ws_route_smoke_alias_non_410", "pty_ws", func() (*httptest.ResponseRecorder, map[string]any, error) {
		rec, body, err := issue167APIDo(f.srv, http.MethodGet, "/api/instances/tty/ws?id="+aliasPty, nil)
		unknownWS, _, _ = issue167APIDo(f.srv, http.MethodGet, "/api/instances/tty/ws?id="+unknown, nil)
		return rec, body, err
	}, func(rec *httptest.ResponseRecorder, _ map[string]any, _ error) []string {
		if unknownWS == nil || rec.Code != unknownWS.Code || rec.Code == http.StatusGone || bytes.Contains(rec.Body.Bytes(), []byte("instance_replaced")) {
			return []string{"PTY non-upgrade WS smoke changed alias behavior"}
		}
		return nil
	})
	add("control_start_create_not_replaced", "control", func() (*httptest.ResponseRecorder, map[string]any, error) {
		return issue167APIDo(f.srv, http.MethodPost, "/api/instances", map[string]any{
			"worktree_id": "wt-1", "kind": "pty", "command": "synthetic-cmd", "name": "anchor-start",
		})
	}, func(rec *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		if rec.Code == http.StatusGone || body["error"] == "instance_replaced" {
			return []string{"ordinary Start create was misclassified as replacement"}
		}
		return nil
	})

	var liveOnce sync.Once
	var liveID string
	var liveMarker string
	var setupProblems []string
	var baseInput, baseRead, baseSubscribe int
	ensureLive := func() (string, string) {
		liveOnce.Do(func() {
			inst, err := f.srv.instanceMgr.Start(context.Background(), framework.StartParams{
				WorktreeID: "wt-1", Kind: "pty", Command: "synthetic-cmd", Name: "live-pty-anchor",
			})
			if err != nil || inst.ID == "" {
				setupProblems = append(setupProblems, "live PTY Start did not return a current ID")
				return
			}
			liveID = inst.ID
			liveMarker = issue167APILiveLogMarker
			beforeInput, _, _ := f.kinds["pty"].streamCounts()
			inputErr := f.srv.instanceMgr.SendInput(liveID, "probe")
			afterInput, _, _ := f.kinds["pty"].streamCounts()
			if inputErr != nil || afterInput != beforeInput+1 {
				setupProblems = append(setupProblems, "live PTY positive SendInput probe failed")
			}
			body, _, tailErr := f.srv.instanceMgr.Tail(liveID, 100)
			if tailErr != nil || !strings.Contains(body, liveMarker) {
				setupProblems = append(setupProblems, "live PTY positive Tail probe did not return the marker")
			}
			ch, cancel, subscribeErr := f.srv.instanceMgr.SubscribeOutput(liveID)
			if cancel != nil {
				cancel()
			}
			if subscribeErr != nil || ch == nil {
				setupProblems = append(setupProblems, "live PTY positive SubscribeOutput probe failed")
			}
			probeCalled := false
			_, cancelWith, withErr := f.srv.instanceMgr.SubscribeOutputWith(liveID, func(framework.Kind) (<-chan string, func(), error) {
				probeCalled = true
				return nil, func() {}, nil
			})
			if cancelWith != nil {
				cancelWith()
			}
			if withErr != nil || !probeCalled {
				setupProblems = append(setupProblems, "live PTY positive SubscribeOutputWith callback probe failed")
			}
			baseInput, baseRead, baseSubscribe = f.kinds["pty"].streamCounts()
		})
		return liveID, liveMarker
	}
	liveResult := func(rec *httptest.ResponseRecorder, problems []string) (*httptest.ResponseRecorder, map[string]any, error) {
		all := append([]string(nil), setupProblems...)
		all = append(all, problems...)
		input, read, subscribe := f.kinds["pty"].streamCounts()
		if input != baseInput || read != baseRead || subscribe != baseSubscribe {
			all = append(all, fmt.Sprintf("live stream counts=(%d,%d,%d), want positive-probe baseline (%d,%d,%d)", input, read, subscribe, baseInput, baseRead, baseSubscribe))
		}
		return rec, map[string]any{"problems": all}, nil
	}
	liveCheck := func(_ *httptest.ResponseRecorder, body map[string]any, _ error) []string {
		problems, _ := body["problems"].([]string)
		return problems
	}

	add("pty_live_input_alias_matches_unknown", "pty_input", func() (*httptest.ResponseRecorder, map[string]any, error) {
		ensureLive()
		beforeInput, _, _ := f.kinds["pty"].streamCounts()
		aliasRec, _, _ := issue167APIDo(f.srv, http.MethodPost, "/api/instances/input", map[string]any{"id": aliasPty, "input": "ls"})
		unknownRec, _, _ := issue167APIDo(f.srv, http.MethodPost, "/api/instances/input", map[string]any{"id": unknown, "input": "ls"})
		afterInput, _, _ := f.kinds["pty"].streamCounts()
		aliasBody := strings.ReplaceAll(aliasRec.Body.String(), aliasPty, "<ID>")
		unknownBody := strings.ReplaceAll(unknownRec.Body.String(), unknown, "<ID>")
		return liveResult(aliasRec, issue167APIStreamEqualityWithStatusProblems(aliasRec.Code, unknownRec.Code, aliasBody, unknownBody, afterInput-beforeInput))
	}, liveCheck)
	add("pty_live_log_alias_matches_unknown", "pty_log", func() (*httptest.ResponseRecorder, map[string]any, error) {
		_, marker := ensureLive()
		_, beforeRead, _ := f.kinds["pty"].streamCounts()
		aliasRec, _, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances/log?id="+aliasPty, nil)
		unknownRec, _, _ := issue167APIDo(f.srv, http.MethodGet, "/api/instances/log?id="+unknown, nil)
		_, afterRead, _ := f.kinds["pty"].streamCounts()
		aliasBody := strings.ReplaceAll(aliasRec.Body.String(), aliasPty, "<ID>")
		unknownBody := strings.ReplaceAll(unknownRec.Body.String(), unknown, "<ID>")
		problems := issue167APIStreamEqualityWithStatusProblems(aliasRec.Code, unknownRec.Code, aliasBody, unknownBody, afterRead-beforeRead)
		if strings.Contains(aliasBody, marker) || strings.Contains(unknownBody, marker) {
			problems = append(problems, "alias/unknown HTTP log leaked the current marker")
		}
		return liveResult(aliasRec, problems)
	}, liveCheck)
	add("pty_live_manager_tail_readsince", "pty_log", func() (*httptest.ResponseRecorder, map[string]any, error) {
		_, marker := ensureLive()
		_, beforeRead, _ := f.kinds["pty"].streamCounts()
		aliasTail, aliasOff, aliasTailErr := f.srv.instanceMgr.Tail(aliasPty, 100)
		unknownTail, unknownOff, unknownTailErr := f.srv.instanceMgr.Tail(unknown, 100)
		aliasRead, aliasNext, aliasReadErr := f.srv.instanceMgr.ReadSince(aliasPty, 0, 100)
		unknownRead, unknownNext, unknownReadErr := f.srv.instanceMgr.ReadSince(unknown, 0, 100)
		_, afterRead, _ := f.kinds["pty"].streamCounts()
		var problems []string
		tailEqual := aliasTail == unknownTail && aliasOff == unknownOff && (aliasTailErr == nil) == (unknownTailErr == nil)
		readEqual := aliasRead == unknownRead && aliasNext == unknownNext && (aliasReadErr == nil) == (unknownReadErr == nil)
		if !tailEqual || !readEqual {
			problems = append(problems, fmt.Sprintf("Manager Tail/ReadSince alias matches unknown=%t/%t, want true/true", tailEqual, readEqual))
		}
		if afterRead-beforeRead != 0 {
			problems = append(problems, fmt.Sprintf("Manager Tail/ReadSince ReadLogs delta=%d, want 0", afterRead-beforeRead))
		}
		if strings.Contains(aliasTail, marker) || strings.Contains(aliasRead, marker) {
			problems = append(problems, "Manager Tail/ReadSince leaked the current marker to alias")
		}
		return liveResult(httptest.NewRecorder(), problems)
	}, liveCheck)
	add("pty_live_subscribe_unknown_contract", "pty_ws", func() (*httptest.ResponseRecorder, map[string]any, error) {
		ensureLive()
		_, _, beforeSubscribe := f.kinds["pty"].streamCounts()
		aliasCh, aliasCancel, aliasErr := f.srv.instanceMgr.SubscribeOutput(aliasPty)
		if aliasCancel != nil {
			aliasCancel()
		}
		unknownCh, unknownCancel, unknownErr := f.srv.instanceMgr.SubscribeOutput(unknown)
		if unknownCancel != nil {
			unknownCancel()
		}
		aliasCalled := false
		aliasWithCh, aliasWithCancel, aliasWithErr := f.srv.instanceMgr.SubscribeOutputWith(aliasPty, func(framework.Kind) (<-chan string, func(), error) {
			aliasCalled = true
			return nil, func() {}, nil
		})
		if aliasWithCancel != nil {
			aliasWithCancel()
		}
		unknownCalled := false
		unknownWithCh, unknownWithCancel, unknownWithErr := f.srv.instanceMgr.SubscribeOutputWith(unknown, func(framework.Kind) (<-chan string, func(), error) {
			unknownCalled = true
			return nil, func() {}, nil
		})
		if unknownWithCancel != nil {
			unknownWithCancel()
		}
		_, _, afterSubscribe := f.kinds["pty"].streamCounts()
		var problems []string
		if aliasErr == nil || unknownErr == nil || aliasCh != nil || unknownCh != nil {
			problems = append(problems, "SubscribeOutput alias/unknown did not both return nil channels and non-nil errors")
		}
		errText := func(err error) string {
			if err == nil {
				return "<nil>"
			}
			return err.Error()
		}
		normSubAlias := strings.ReplaceAll(errText(aliasErr), aliasPty, "<ID>")
		normSubUnknown := strings.ReplaceAll(errText(unknownErr), unknown, "<ID>")
		if aliasErr != nil && (normSubAlias != normSubUnknown || strings.Contains(errText(aliasErr), "instance_replaced")) {
			problems = append(problems, fmt.Sprintf("SubscribeOutput alias error class matches unknown=%t replaced=%t, want true/false", normSubAlias == normSubUnknown, strings.Contains(errText(aliasErr), "instance_replaced")))
		}
		// app.go:4817 is the policy-aware WS path; app.go:4853 is the plain path.
		if aliasWithErr == nil || unknownWithErr == nil || aliasWithCh != nil || unknownWithCh != nil || aliasCalled || unknownCalled {
			problems = append(problems, fmt.Sprintf("SubscribeOutputWith errorsNil=(%t,%t) channelsNil=(%t,%t) callbacks=(%t,%t), want false/false/true/true/false/false", aliasWithErr == nil, unknownWithErr == nil, aliasWithCh == nil, unknownWithCh == nil, aliasCalled, unknownCalled))
		}
		normWithAlias := strings.ReplaceAll(errText(aliasWithErr), aliasPty, "<ID>")
		normWithUnknown := strings.ReplaceAll(errText(unknownWithErr), unknown, "<ID>")
		if aliasWithErr != nil && (normWithAlias != normWithUnknown || strings.Contains(errText(aliasWithErr), "instance_replaced")) {
			problems = append(problems, fmt.Sprintf("SubscribeOutputWith alias error class matches unknown=%t replaced=%t, want true/false", normWithAlias == normWithUnknown, strings.Contains(errText(aliasWithErr), "instance_replaced")))
		}
		if afterSubscribe-beforeSubscribe != 0 {
			problems = append(problems, fmt.Sprintf("alias/unknown SubscribeOutput kind call delta=%d, want 0", afterSubscribe-beforeSubscribe))
		}
		return liveResult(httptest.NewRecorder(), problems)
	}, liveCheck)
	add("pty_live_sse_alias_matches_unknown", "pty_sse", func() (*httptest.ResponseRecorder, map[string]any, error) {
		ensureLive()
		_, beforeRead, _ := f.kinds["pty"].streamCounts()
		aliasRec, aliasReturned := issue167APIPreCancelledSSE(f.srv, aliasPty)
		unknownRec, unknownReturned := issue167APIPreCancelledSSE(f.srv, unknown)
		_, afterRead, _ := f.kinds["pty"].streamCounts()
		aliasCode, unknownCode := 0, 0
		if aliasReturned {
			aliasCode = aliasRec.Code
		}
		if unknownReturned {
			unknownCode = unknownRec.Code
		}
		var problems []string
		if !aliasReturned || !unknownReturned || aliasCode != unknownCode || aliasCode == http.StatusGone || afterRead-beforeRead != 0 {
			problems = append(problems, fmt.Sprintf("live SSE returned=%t/%t status=%d/%d ReadLogs delta=%d, want true/true/equal non-410/0", aliasReturned, unknownReturned, aliasCode, unknownCode, afterRead-beforeRead))
		}
		return liveResult(httptest.NewRecorder(), problems)
	}, liveCheck)

	requiredRowNames := []string{
		"control_stop_alias",
		"control_restart_alias",
		"control_delete_alias",
		"control_restart_current_conflict",
		"control_stop_current_not_replaced",
		"control_stop_unknown_not_found",
		"info_dsh_alias",
		"info_dsh_unknown",
		"scope_dsh_alias",
		"scope_dsh_unknown",
		"info_opencode_alias",
		"info_opencode_unknown",
		"scope_opencode_alias",
		"scope_opencode_unknown",
		"launch_alias",
		"launch_unknown",
		"install_alias",
		"install_unknown",
		"reorder_alias_rejected",
		"reorder_current_valid",
		"stats_exclude_aliases",
		"rename_alias_rejected",
		"rename_unknown_rejected",
		"mcp_list_excludes_aliases",
		"mcp_stop_alias_no_success",
		"mcp_delete_alias_no_success",
		"mcp_stop_unknown_not_found",
		"mcp_delete_unknown_not_found",
		"mcp_input_alias_no_side_effect",
		"mcp_log_alias_matches_unknown",
		"cli_manager_list_and_alias_stop",
		"pty_input_alias_matches_unknown",
		"pty_log_alias_matches_unknown",
		"pty_sse_alias_matches_unknown",
		"pty_ws_route_smoke_alias_non_410",
		"control_start_create_not_replaced",
		"pty_live_input_alias_matches_unknown",
		"pty_live_log_alias_matches_unknown",
		"pty_live_manager_tail_readsince",
		"pty_live_subscribe_unknown_contract",
		"pty_live_sse_alias_matches_unknown",
	}
	executedNames := make(map[string]int)
	categories := make(map[string]bool)
	for _, row := range rows {
		executedNames[row.name]++
		categories[row.category] = true
		rec, body, err := row.call()
		for _, problem := range row.check(rec, body, err) {
			t.Errorf("%s (%s): %s", row.name, row.category, problem)
		}
	}
	if len(executedNames) != len(requiredRowNames) {
		t.Errorf("required row name set size=%d, want %d", len(executedNames), len(requiredRowNames))
	}
	requiredSeen := make(map[string]bool, len(requiredRowNames))
	for _, name := range requiredRowNames {
		if requiredSeen[name] {
			t.Errorf("duplicate literal in requiredRowNames: %q", name)
		}
		requiredSeen[name] = true
		if executedNames[name] != 1 {
			t.Errorf("required row %q execution count=%d, want 1", name, executedNames[name])
		}
	}
	wantCategories := map[string]bool{
		"control": true, "info": true, "scope": true, "launch": true, "install": true,
		"reorder": true, "stats": true, "rename": true, "mcp": true, "cli": true,
		"pty_input": true, "pty_log": true, "pty_sse": true, "pty_ws": true,
	}
	if !reflect.DeepEqual(categories, wantCategories) {
		t.Errorf("matrix category coverage=%v, want %v", categories, wantCategories)
	}
}

// TestIssue167APIAliasTargetMissingThenNextSnapshotRecovery covers PLAN §3.4 API observation needs.
// Contract owner: T18 (with T22 API observability; frontend self-wait checks belong to T05).
func TestIssue167APIAliasTargetMissingThenNextSnapshotRecovery(t *testing.T) {
	raw := issue167APIRawState(21)
	raw["replacements"] = map[string]any{"old-page-id": "target-new"}
	f := newIssue167APIFixture(t, raw)
	rec, body, decodeErr := issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	if rec.Code != http.StatusOK || decodeErr != nil {
		t.Errorf("missing-target list status=%d decoded=%t, want 200/true", rec.Code, decodeErr == nil)
	}
	ids := issue167APIBodyIDs(body)
	if issue167APIHasID(ids, "old-page-id") || issue167APIHasID(ids, "target-new") {
		t.Errorf("missing-target list fabricated instance rows: IDs=%v", ids)
	}
	replacements, replacementsOK := body["replacements"].(map[string]any)
	if !replacementsOK || replacements["old-page-id"] != "target-new" {
		t.Errorf("missing-target replacements=%v object=%t, want old-page-id=target-new", body["replacements"], replacementsOK)
	}
	if body["version"] != float64(21) {
		t.Errorf("missing-target snapshot version=%v, want 21", body["version"])
	}

	raw["version"] = int64(22)
	raw["instances"] = []any{issue167APIRawInstance("target-new", "wt-1", "dsh-web", "starting")}
	raw["tab_order"] = map[string]any{"wt-1": []any{"target-new"}}
	if err := issue167APIWriteRawState(f.fs, raw); err != nil {
		t.Errorf("recovery snapshot write failed=%t", err != nil)
	}
	rec, body, decodeErr = issue167APIDo(f.srv, http.MethodGet, "/api/instances", nil)
	if rec.Code != http.StatusOK || decodeErr != nil {
		t.Errorf("recovered list status=%d decoded=%t, want 200/true", rec.Code, decodeErr == nil)
	}
	ids = issue167APIBodyIDs(body)
	if !reflect.DeepEqual(ids, []string{"target-new"}) {
		t.Errorf("recovered instance IDs=%v, want exactly target-new without alias rows", ids)
	}
	rows, _ := body["instances"].([]any)
	if len(rows) == 1 {
		row, _ := rows[0].(map[string]any)
		if row["status"] != "starting" {
			t.Errorf("recovered target status=%v, want starting", row["status"])
		}
	}
	replacements, replacementsOK = body["replacements"].(map[string]any)
	if !replacementsOK || replacements["old-page-id"] != "target-new" {
		t.Errorf("recovered replacements=%v object=%t, want alias preserved", body["replacements"], replacementsOK)
	}
	if body["version"] != float64(22) {
		t.Errorf("recovered snapshot version=%v, want 22 and different from prior 21", body["version"])
	}
}

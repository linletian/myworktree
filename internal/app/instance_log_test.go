package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/store"
)

// logReplayKind returns fixed ReadLogs data and records the since
// argument, pinning the issue #81 contract at the HTTP layer: a bare
// /api/instances/log request must be served from the tail (newest
// bytes) and X-Log-Offset must be the current end offset.
type logReplayKind struct {
	lastSince atomic.Int64
}

func (k *logReplayKind) Manifest() framework.KindInfo {
	return framework.KindInfo{Name: "log-replay", Label: "Log Replay"}
}

func (k *logReplayKind) Spawn(ctx context.Context, p framework.SpawnParams) (framework.Handle, *framework.ReadySignal, error) {
	ready := framework.NewReadySignal()
	ready.Close()
	return framework.NewHandle("log-replay", "inner"), ready, nil
}

func (k *logReplayKind) Stop(h framework.Handle, graceSeconds int) error { return nil }

func (k *logReplayKind) Status(h framework.Handle) (framework.Status, string) {
	return framework.StatusRunning, ""
}

func (k *logReplayKind) ReadLogs(h framework.Handle, since, max int64) (string, int64, error) {
	k.lastSince.Store(since)
	if since < 0 {
		return "newest-bytes", 4242, nil
	}
	return "chunk-from-cursor", since + 5, nil
}

// TerminalPreamble makes this fake a terminal kind for the issue #117
// follow-up: a cursorless tail attach may carry a mode preamble.
func (k *logReplayKind) TerminalPreamble(h framework.Handle) string {
	return "\x1b[?1003h"
}

func (k *logReplayKind) KindBlob(h framework.Handle) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (k *logReplayKind) HTTPHint(instanceID string) string { return "" }

func (k *logReplayKind) RegisterHTTP(mux *http.ServeMux, instanceID string, h framework.Handle) {}

// emptyLogsKind mimics the non-buffering kinds (reasonix /
// opencode-web / dsh-web): ReadLogs returns no data and echoes since.
type emptyLogsKind struct{ logReplayKind }

func (k *emptyLogsKind) Manifest() framework.KindInfo {
	return framework.KindInfo{Name: "empty-logs", Label: "Empty Logs"}
}

func (k *emptyLogsKind) Spawn(ctx context.Context, p framework.SpawnParams) (framework.Handle, *framework.ReadySignal, error) {
	ready := framework.NewReadySignal()
	ready.Close()
	return framework.NewHandle("empty-logs", "inner"), ready, nil
}

func (k *emptyLogsKind) ReadLogs(h framework.Handle, since, max int64) (string, int64, error) {
	return "", since, nil
}

// Empty (web-UI) kinds have no terminal modes to restore.
func (k *emptyLogsKind) TerminalPreamble(h framework.Handle) string { return "" }

// syncStreamWriter is a goroutine-safe http.ResponseWriter +
// http.Flusher for streaming handler tests (httptest.ResponseRecorder
// is not safe for concurrent read/write).
//
// These deadline fields exist for issue #143 T21: the log SSE handler now
// arms a per-write deadline through http.ResponseController, and a writer
// that did not answer SetWriteDeadline would make the handler end the
// connection before its first frame — which is the correct production answer
// for a dead connection, but would here just be a fixture that cannot stream.
// Answering nil keeps the fixture able to stream (its Write never blocks, so
// the armed deadline is simply never reached); deadlineErr turns the same
// answer into the failure that must end the connection, and the recorded
// pairs let a test read back what was armed.
type syncStreamWriter struct {
	mu          sync.Mutex
	header      http.Header
	buf         bytes.Buffer
	deadlineErr error
	armedAt     []time.Time
	deadlines   []time.Time
	flushes     int
}

func newSyncStreamWriter() *syncStreamWriter {
	return &syncStreamWriter{header: http.Header{}}
}

func (s *syncStreamWriter) Header() http.Header { return s.header }

func (s *syncStreamWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncStreamWriter) WriteHeader(code int) {}

// Flush counts its own calls (issue #143 T21 arbitration F2): the fixture
// buffers bytes at Write time, so a handler that wrote a frame but forgot to
// flush would still look complete to a body-content assertion. The count is
// the only observable that separates "framed and flushed" from "buffered and
// never pushed", which is exactly what the revoked frame must not be.
func (s *syncStreamWriter) Flush() {
	s.mu.Lock()
	s.flushes++
	s.mu.Unlock()
}

func (s *syncStreamWriter) flushCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushes
}

func (s *syncStreamWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *syncStreamWriter) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// armedAt records every ATTEMPT, deadlines only the arming that actually
	// succeeded, so a test can tell "tried once and was refused" apart from
	// "never tried at all".
	s.armedAt = append(s.armedAt, time.Now())
	if s.deadlineErr != nil {
		return s.deadlineErr
	}
	s.deadlines = append(s.deadlines, t)
	return nil
}

func newLogTestServer(t *testing.T, kinds ...framework.Kind) (*Server, *framework.Manager) {
	t.Helper()
	reg := framework.NewRegistry()
	for _, k := range kinds {
		reg.Register(k)
	}
	dataDir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dataDir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: t.TempDir()}},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	m := framework.NewManager(reg, fs, nil)
	m.DataDir = dataDir
	m.Root = dataDir
	return &Server{instanceMgr: m}, m
}

func startKindInstance(t *testing.T, m *framework.Manager, kind string) string {
	t.Helper()
	inst, err := m.Start(context.Background(), framework.StartParams{WorktreeID: "wt1", Kind: kind, Name: "t1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor := time.Now().Add(5 * time.Second)
	for {
		got, err := m.Get(inst.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Status == framework.StatusRunning.String() {
			break
		}
		if time.Now().After(waitFor) {
			t.Fatal("status did not reach running within 5s")
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Cleanup(func() {
		if err := m.Stop(inst.ID); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return inst.ID
}

// runStreamUntilCancel drives handleInstanceLogStream until the body
// contains want (or a 3s deadline), then cancels the request context
// and waits for the handler to return.
func runStreamUntilCancel(t *testing.T, srv *Server, url, want string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, url, nil).WithContext(ctx)
	w := newSyncStreamWriter()
	done := make(chan struct{})
	go func() {
		srv.handleInstanceLogStream(w, req)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(w.String(), want) {
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("stream body never contained %q; got %q", want, w.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	return w.String()
}

func TestHandleInstanceLog_TailReturnsNewestBytes(t *testing.T) {
	t.Parallel()
	k := &logReplayKind{}
	srv, m := newLogTestServer(t, k)
	instID := startKindInstance(t, m, "log-replay")

	req := httptest.NewRequest(http.MethodGet, "/api/instances/log?id="+instID, nil)
	w := httptest.NewRecorder()
	srv.handleInstanceLog(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if body := w.Body.String(); body != "newest-bytes" {
		t.Fatalf("tail body = %q, want newest-bytes", body)
	}
	if off := w.Header().Get("X-Log-Offset"); off != "4242" {
		t.Fatalf("X-Log-Offset = %q, want 4242 (end offset)", off)
	}
	if got := k.lastSince.Load(); got >= 0 {
		t.Fatalf("ReadLogs since = %d, want negative (tail semantics)", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/instances/log?id="+instID+"&since=7", nil)
	w = httptest.NewRecorder()
	srv.handleInstanceLog(w, req)

	if body := w.Body.String(); body != "chunk-from-cursor" {
		t.Fatalf("incremental body = %q, want chunk-from-cursor", body)
	}
	if off := w.Header().Get("X-Log-Offset"); off != "12" {
		t.Fatalf("X-Log-Offset = %q, want 12", off)
	}
}

func TestHandleInstanceLog_TailCarriesPreambleOnlyWhenOptedIn(t *testing.T) {
	t.Parallel()
	k := &logReplayKind{}
	srv, m := newLogTestServer(t, k)
	instID := startKindInstance(t, m, "log-replay")

	// Opt-in, cursorless (tail): preamble header + pure body.
	req := httptest.NewRequest(http.MethodGet, "/api/instances/log?id="+instID+"&preamble=1", nil)
	w := httptest.NewRecorder()
	srv.handleInstanceLog(w, req)
	if body := w.Body.String(); body != "newest-bytes" {
		t.Fatalf("tail body = %q, want the pure ring tail", body)
	}
	raw := w.Header().Get("X-Terminal-Preamble")
	if raw == "" {
		t.Fatal("X-Terminal-Preamble missing on an opted-in tail")
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("X-Terminal-Preamble is not base64: %v", err)
	}
	if string(decoded) != "\x1b[?1003h" {
		t.Fatalf("preamble = %q, want the kind's mode sequence", decoded)
	}

	// No opt-in: byte-for-byte legacy response.
	req = httptest.NewRequest(http.MethodGet, "/api/instances/log?id="+instID, nil)
	w = httptest.NewRecorder()
	srv.handleInstanceLog(w, req)
	if got := w.Header().Get("X-Terminal-Preamble"); got != "" {
		t.Fatalf("unexpected preamble without opt-in: %q", got)
	}

	// Explicit cursor: incremental read onto a screen that already exists.
	req = httptest.NewRequest(http.MethodGet, "/api/instances/log?id="+instID+"&since=7&preamble=1", nil)
	w = httptest.NewRecorder()
	srv.handleInstanceLog(w, req)
	if got := w.Header().Get("X-Terminal-Preamble"); got != "" {
		t.Fatalf("incremental read must not carry a preamble: %q", got)
	}
	if body := w.Body.String(); body != "chunk-from-cursor" {
		t.Fatalf("incremental body = %q", body)
	}
}

func TestHandleInstanceLogStream_TailCarriesPreambleOnlyWhenOptedIn(t *testing.T) {
	t.Parallel()
	k := &logReplayKind{}
	srv, m := newLogTestServer(t, k)
	instID := startKindInstance(t, m, "log-replay")

	body := runStreamUntilCancel(t, srv, "/api/instances/log/stream?id="+instID+"&preamble=1", `"preamble"`)
	if !strings.Contains(body, `"preamble":"\u001b[?1003h"`) {
		t.Fatalf("first SSE frame = %q, want the JSON-escaped preamble field", body)
	}
	if !strings.Contains(body, `"chunk":"newest-bytes"`) {
		t.Fatalf("first SSE frame = %q, want the pure tail chunk", body)
	}

	body = runStreamUntilCancel(t, srv, "/api/instances/log/stream?id="+instID, `"chunk":"newest-bytes"`)
	if strings.Contains(body, `"preamble"`) {
		t.Fatalf("SSE without opt-in must not carry a preamble: %q", body)
	}

	body = runStreamUntilCancel(t, srv, "/api/instances/log/stream?id="+instID+"&since=7&preamble=1", `"chunk":"chunk-from-cursor"`)
	if strings.Contains(body, `"preamble"`) {
		t.Fatalf("incremental SSE must not carry a preamble: %q", body)
	}
}

func TestHandleInstanceLogStream_StartsFromTail(t *testing.T) {
	t.Parallel()
	k := &logReplayKind{}
	srv, m := newLogTestServer(t, k)
	instID := startKindInstance(t, m, "log-replay")

	body := runStreamUntilCancel(t, srv, "/api/instances/log/stream?id="+instID, `"chunk":"newest-bytes"`)
	if !strings.HasPrefix(body, "event: log\ndata: {\"chunk\":\"newest-bytes\",\"next\":4242}") {
		t.Fatalf("first frame = %q, want tail with next=end offset", body)
	}
}

func TestHandleInstanceLogStream_NonTailKindDoesNotReplay(t *testing.T) {
	t.Parallel()
	srv, m := newLogTestServer(t, &emptyLogsKind{})
	instID := startKindInstance(t, m, "empty-logs")

	// First frame is an empty tail with the clamped 0 cursor; after
	// that only : ping keep-alives — no replay loop.
	body := runStreamUntilCancel(t, srv, "/api/instances/log/stream?id="+instID, ": ping")
	if !strings.Contains(body, `{"chunk":"","next":0}`) {
		t.Fatalf("first frame = %q, want empty chunk with next=0", body)
	}
	if n := strings.Count(body, "event: log"); n != 1 {
		t.Fatalf("log events = %d, want 1 (no replay loop)", n)
	}
}

func TestHandleMCPCallInstanceLogTail_ReturnsNewestBytes(t *testing.T) {
	t.Parallel()
	k := &logReplayKind{}
	srv, m := newLogTestServer(t, k)
	instID := startKindInstance(t, m, "log-replay")

	req := httptest.NewRequest(http.MethodPost, "/api/mcp/call",
		strings.NewReader(`{"tool":"instance_log_tail","args":{"id":"`+instID+`","n":65536}}`))
	w := httptest.NewRecorder()
	srv.handleMCPCall(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", w.Code, w.Body.String())
	}
	var out struct {
		Result struct {
			Text string `json:"text"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v (body %q)", err, w.Body.String())
	}
	if out.Result.Text != "newest-bytes" {
		t.Fatalf("MCP tail text = %q, want newest-bytes", out.Result.Text)
	}
	if got := k.lastSince.Load(); got >= 0 {
		t.Fatalf("ReadLogs since = %d, want negative (tail semantics)", got)
	}
}

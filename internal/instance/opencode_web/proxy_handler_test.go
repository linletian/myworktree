package opencode_web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"myworktree/internal/framework"
	"myworktree/internal/store"
)

// seen captures what the proxy actually forwarded to the upstream opencode
// server: the method/path, the directory as delivered via the
// x-opencode-directory header, the legacy ?directory= query and the v2
// ?location[directory]= query, including whether each pair was present
// at all (Has semantics on header map / query map, not just a decoded
// empty string — required by T05-fix1/R2-03 to prove an explicit-but-
// empty source suppresses the default instead of being overwritten).
type seen struct {
	method           string
	path             string
	dirHeader        string
	hasDirHeader     bool
	dirQuery         string
	hasDirQuery      bool
	locationQuery    string
	hasLocationQuery bool
	body             []byte // exact bytes forwarded to upstream
	contentLength    int64  // Content-Length as forwarded to upstream
}

// newProxyTestUpstream starts a fake opencode upstream and builds the full
// ProxyHandler stack (strip /__opencode prefix, manager with one running
// opencode-web instance, scope tracker). Every forwarded request is appended
// to got.
func newProxyTestUpstream(t *testing.T) (handler http.Handler, tracker *ScopeTracker, wt string, got func() []seen) {
	t.Helper()
	var mu sync.Mutex
	var records []seen
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// Capture the forwarded body byte-for-byte: batch-2 observation is
		// read-only, so what lands here must equal what the client sent.
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		mu.Lock()
		_, hasHdr := r.Header["X-Opencode-Directory"]
		records = append(records, seen{
			method:           r.Method,
			path:             r.URL.Path,
			dirHeader:        r.Header.Get("x-opencode-directory"),
			hasDirHeader:     hasHdr,
			dirQuery:         q.Get("directory"),
			hasDirQuery:      q.Has("directory"),
			locationQuery:    q.Get("location[directory]"),
			hasLocationQuery: q.Has("location[directory]"),
			body:             raw,
			contentLength:    r.ContentLength,
		})
		mu.Unlock()
		if strings.Contains(r.URL.Path, "/session") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sessions":[]}`))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
		_, _ = w.Write([]byte(`<html><head><script src="/assets/x.js"></script></head><body></body></html>`))
	}))
	t.Cleanup(upstream.Close)

	u, _ := url.Parse(upstream.URL)
	host, port, _ := net.SplitHostPort(u.Host)

	wt = t.TempDir()
	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	blob, _ := json.Marshal(Blob{Host: host, Port: port, WorktreeAbs: wt})
	if err := fs.Save(store.State{
		Instances: []store.ManagedInstance{{ID: "inst1", Kind: "opencode-web", Status: "running", KindBlob: blob}},
	}); err != nil {
		t.Fatal(err)
	}

	mgr := framework.NewManager(framework.NewRegistry(), fs, nil)
	tracker = NewScopeTracker()
	// app.go mounts the handler via http.StripPrefix("/__opencode", …).
	handler = http.StripPrefix("/__opencode", ProxyHandler(mgr, "tok", tracker))
	got = func() []seen {
		mu.Lock()
		defer mu.Unlock()
		return append([]seen(nil), records...)
	}
	return
}

// TestProxyHandlerScopeAndInject exercises the full proxy path: full-page
// HTML injection (base tag + asset rewrite + CSP hash) and the out-of-scope
// directory classification recorded in the ScopeTracker. The proxy does NOT
// rewrite client-supplied directories (opencode keeps its cross-directory
// capability); it only observes them and surfaces out-of-scope state.
func TestProxyHandlerScopeAndInject(t *testing.T) {
	handler, tracker, wt, got := newProxyTestUpstream(t)

	// Full-page navigation: base tag + asset rewrite + CSP hash.
	req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `<base href="/__opencode/inst1/">`) {
		t.Fatalf("missing base tag: %s", body)
	}
	if !strings.Contains(body, `src="/__opencode/inst1/assets/x.js"`) {
		t.Fatalf("asset not rewritten through proxy: %s", body)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "'sha256-") {
		t.Fatal("CSP hash not injected")
	}

	// In-scope request: directory == worktree → in-scope.
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?directory="+url.QueryEscape(wt), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if st, _ := tracker.Get("inst1"); st.Scope != ScopeInScope {
		t.Fatalf("in-scope request recorded scope=%q, want in-scope", st.Scope)
	}

	// Out-of-scope request: directory == other → out-of-scope, recorded, and
	// forwarded as-is (no directory rewriting).
	other := t.TempDir()
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?directory="+url.QueryEscape(other), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	st, ok := tracker.Get("inst1")
	if !ok || st.Scope != ScopeOutOfScope || st.Directory != other {
		t.Fatalf("out-of-scope request recorded (%+v, %v), want out-of-scope with %q", st, ok, other)
	}
	if last := got()[len(got())-1]; last.dirQuery != other {
		t.Fatalf("client directory was rewritten: got %q, want %q (opencode keeps cross-directory capability)", last.dirQuery, other)
	}

	// API request without a directory gets the worktree injected as the
	// x-opencode-directory header (the v1/v2 shared contract, T05) — and
	// no longer as a plain ?directory= query, which v2 upstream ignores.
	// Wire spelling matches the SDK: encodeURIComponent(worktree), i.e.
	// Go QueryEscape with '+' widened to %20; upstream's decodeURIComponent
	// (and our PathUnescape) must recover the exact worktree path.
	enc := strings.ReplaceAll(url.QueryEscape(wt), "+", "%20")
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if last := got()[len(got())-1]; last.dirHeader != enc || last.hasDirQuery {
		t.Fatalf("directory-less GET default = header %q query-present %v, want header %q with no plain directory query",
			last.dirHeader, last.hasDirQuery, enc)
	}
	if back, err := url.PathUnescape(enc); err != nil || back != wt {
		t.Fatalf("encoded default does not decode back to worktree: %q err=%v", back, err)
	}

	// HEAD API requests get the same header default.
	req = httptest.NewRequest(http.MethodHead, "http://x/__opencode/inst1/session", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if last := got()[len(got())-1]; last.dirHeader != enc || last.hasDirQuery {
		t.Fatalf("directory-less HEAD default = header %q query-present %v, want header %q with no plain directory query",
			last.dirHeader, last.hasDirQuery, enc)
	}

	// Directory-less static asset must NOT get any directory injection and
	// must not clobber the out-of-scope state.
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/assets/y.js", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if st, _ := tracker.Get("inst1"); st.Scope != ScopeOutOfScope {
		t.Fatalf("static asset clobbered state: scope=%q, want out-of-scope preserved", st.Scope)
	}
	if last := got()[len(got())-1]; last.dirHeader != "" || last.hasDirQuery || last.hasLocationQuery {
		t.Fatalf("static asset got directory injection: header=%q dirQuery=%v locQuery=%v, want none",
			last.dirHeader, last.hasDirQuery, last.hasLocationQuery)
	}
}

// TestProxyHandlerExplicitDirectorySources verifies T05: an explicit
// directory from ANY source (header, v2 location[directory], legacy
// plain directory) is forwarded untouched and never overridden by the
// default worktree header; location[directory] is monitored and classified;
// scope=project still records cross-project, while v2 project=<projectID>
// alone never does.
func TestProxyHandlerExplicitDirectorySources(t *testing.T) {
	handler, tracker, wt, got := newProxyTestUpstream(t)
	other := t.TempDir()
	last := func() seen {
		g := got()
		return g[len(g)-1]
	}

	// Explicit header with a foreign directory: forwarded verbatim, no
	// default injected, recorded out-of-scope.
	req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session", nil)
	req.Header.Set("x-opencode-directory", other)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if l := last(); l.dirHeader != other || l.hasDirQuery || l.hasLocationQuery {
		t.Fatalf("explicit header overridden: %+v, want header %q forwarded verbatim, no query", l, other)
	}
	if st, _ := tracker.Get("inst1"); st.Scope != ScopeOutOfScope || st.Directory != other {
		t.Fatalf("explicit header recorded (%+v), want out-of-scope %q", st, other)
	}

	// Explicit location[directory] (v2 spell): forwarded verbatim, no
	// default header injected, monitored as out-of-scope.
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?location[directory]="+url.QueryEscape(other), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if l := last(); l.locationQuery != other || !l.hasLocationQuery {
		t.Fatalf("location[directory] rewritten or lost: %+v, want %q preserved", l, other)
	}
	if l := last(); l.dirHeader != "" || l.hasDirQuery {
		t.Fatalf("default header injected despite explicit location[directory]: %+v", l)
	}
	if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeOutOfScope || st.Directory != other {
		t.Fatalf("location[directory] recorded (%+v, %v), want out-of-scope %q", st, ok, other)
	}

	// location[directory] pointing at the worktree: in-scope.
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?location[directory]="+url.QueryEscape(wt), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if st, _ := tracker.Get("inst1"); st.Scope != ScopeInScope {
		t.Fatalf("worktree location[directory] recorded scope=%q, want in-scope", st.Scope)
	}

	// Legacy plain directory (user-selected foreign): forwarded untouched,
	// and the default header must NOT be added on top of it.
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?directory="+url.QueryEscape(other), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if l := last(); l.dirQuery != other || l.dirHeader != "" {
		t.Fatalf("legacy explicit directory: %+v, want query %q untouched and no default header", l, other)
	}

	// v2 project=<projectID> must NOT be treated as cross-project — with
	// the current worktree it is in-scope …
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?project=proj_abc&directory="+url.QueryEscape(wt), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if st, _ := tracker.Get("inst1"); st.Scope != ScopeInScope || st.CrossProject {
		t.Fatalf("project=<id> with worktree recorded (%+v), want in-scope crossProject=false", st)
	}
	// … and with a foreign directory it is out-of-scope but still not
	// flagged cross-project (the parameter alone is not the v1
	// scope=project signal).
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?project=proj_abc&directory="+url.QueryEscape(other), nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if st, _ := tracker.Get("inst1"); st.Scope != ScopeOutOfScope || st.CrossProject {
		t.Fatalf("project=<id> with foreign dir recorded (%+v), want out-of-scope crossProject=false", st)
	}

	// v1 scope=project keeps its cross-project detection.
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?scope=project", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeCrossProject || !st.CrossProject {
		t.Fatalf("scope=project recorded (%+v, %v), want cross-project", st, ok)
	}
}

// TestProxyHandlerEmptyExplicitSourcesSuppressDefault is T05-fix1/R2-03:
// an EXPLICIT-BUT-EMPTY directory source — empty x-opencode-directory
// header, empty ?location[directory]=, empty plain ?directory= (three
// independent cases) — still suppresses the default worktree injection.
// Suppression is keyed on existence (header map key present / query Has),
// never on non-emptiness, so the upstream must never receive the default
// directory for these requests. Evidence is the forwarded-request capture
// (seen), not the response.
func TestProxyHandlerEmptyExplicitSourcesSuppressDefault(t *testing.T) {
	handler, tracker, _, got := newProxyTestUpstream(t)
	last := func() seen {
		g := got()
		return g[len(g)-1]
	}

	t.Run("empty header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session", nil)
		req.Header.Set("x-opencode-directory", "")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		l := last()
		// The empty header itself must survive verbatim (present, empty)
		// and no default worktree value may replace it.
		if !l.hasDirHeader || l.dirHeader != "" {
			t.Fatalf("empty header got (present=%v value=%q), want present=true value=\"\" (no default injected)",
				l.hasDirHeader, l.dirHeader)
		}
		if l.hasDirQuery || l.hasLocationQuery {
			t.Fatalf("empty header request got extra directory queries: dir=%v loc=%v, want none",
				l.hasDirQuery, l.hasLocationQuery)
		}
		if _, ok := tracker.Get("inst1"); ok {
			t.Fatal("empty explicit source must not record a scope state (no directory resolved)")
		}
	})

	t.Run("empty location[directory]", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?location[directory]=", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		l := last()
		if !l.hasLocationQuery || l.locationQuery != "" {
			t.Fatalf("empty location[directory] got (present=%v value=%q), want preserved present-empty",
				l.hasLocationQuery, l.locationQuery)
		}
		if l.hasDirHeader || l.dirHeader != "" {
			t.Fatalf("default header injected despite explicit empty location[directory]: (present=%v value=%q)",
				l.hasDirHeader, l.dirHeader)
		}
		if l.hasDirQuery {
			t.Fatalf("default plain query injected despite explicit empty location[directory]: %v", l.hasDirQuery)
		}
	})

	t.Run("empty plain directory", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/session?directory=", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		l := last()
		if !l.hasDirQuery || l.dirQuery != "" {
			t.Fatalf("empty plain directory got (present=%v value=%q), want preserved present-empty",
				l.hasDirQuery, l.dirQuery)
		}
		if l.hasDirHeader || l.dirHeader != "" {
			t.Fatalf("default header injected despite explicit empty plain directory: (present=%v value=%q)",
				l.hasDirHeader, l.dirHeader)
		}
		if l.hasLocationQuery {
			t.Fatalf("location[directory] invented for empty plain directory request: %v", l.hasLocationQuery)
		}
	})
}

// b2SecretMarker never reaches the tracker: batch-2 body observation reads
// ONLY location.directory and must record nothing else from the payload.
const b2SecretMarker = "MW-BATCH2-PROMPT-MARKER"

// TestProxyHandlerV2SessionCreateBodyObservation is T06 §8.1-5 / §8.2 batch
// 2: v2 session.create (POST /api/session) carries the directory the session
// is actually created in in the JSON body at location.directory — reading
// only query/header misses the real create target. The proxy OBSERVES that
// value read-only, with higher precedence than the SAME request's location
// query/header (the body is upstream's create target), records the
// classified scope, and forwards the body byte-for-byte unchanged: no
// injection, no truncation, no rejection of out-of-scope creates. A missing
// or malformed body falls back to the existing query/header observation and
// never resolves to a fabricated in-scope.
func TestProxyHandlerV2SessionCreateBodyObservation(t *testing.T) {
	handler, tracker, wt, got := newProxyTestUpstream(t)
	other := t.TempDir()
	last := func() seen {
		g := got()
		return g[len(g)-1]
	}
	send := func(target, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://x/__opencode/inst1"+target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	// assertBodyIntact: what upstream received is exactly what was sent,
	// including the declared Content-Length (no rewrite, no truncation).
	assertBodyBytes := func(t *testing.T, sent string) {
		t.Helper()
		l := last()
		if !bytes.Equal(l.body, []byte(sent)) {
			t.Fatalf("forwarded body differs from sent body: got %d bytes, want %d bytes (prefix-only compare of first 64: %q vs %q)",
				len(l.body), len(sent), string(l.body[:min(64, len(l.body))]), sent[:min(64, len(sent))])
		}
	}
	assertBodyIntact := func(t *testing.T, sent string) {
		t.Helper()
		assertBodyBytes(t, sent)
		if l := last(); l.contentLength != int64(len(sent)) {
			t.Fatalf("forwarded Content-Length = %d, want %d (body must not be re-chunked)", l.contentLength, len(sent))
		}
	}

	t.Run("body directory is observed", func(t *testing.T) {
		// Out-of-scope create target in the body → recorded out-of-scope,
		// request still forwarded with status/body from upstream.
		sent := `{"location":{"directory":"` + other + `"},"title":"b2","prompt":"` + b2SecretMarker + `"}`
		rec := send("/api/session", sent)
		if rec.Code != http.StatusOK {
			t.Fatalf("out-of-scope create was rejected upstream: status %d (observation must not block)", rec.Code)
		}
		assertBodyIntact(t, sent)
		st, ok := tracker.Get("inst1")
		if !ok || st.Scope != ScopeOutOfScope || st.Directory != other {
			t.Fatalf("session.create body recorded (%+v, %v), want out-of-scope %q", st, ok, other)
		}
		if enc, _ := json.Marshal(st); strings.Contains(string(enc), b2SecretMarker) {
			t.Fatalf("tracker leaked non-directory body content: %s", enc)
		}

		// In-scope create target → in-scope (replaces the stale state).
		sent = `{"location":{"directory":"` + wt + `"},"title":"b2"}`
		send("/api/session", sent)
		assertBodyIntact(t, sent)
		if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeInScope || st.Directory != wt {
			t.Fatalf("in-scope create recorded (%+v, %v), want in-scope %q", st, ok, wt)
		}
	})

	t.Run("body wins over query and header (dual source)", func(t *testing.T) {
		// Body is upstream's create target: on a conflicting dual-source
		// request the body value classifies, never the query/header.
		sent := `{"location":{"directory":"` + other + `"}}`
		send("/api/session?location[directory]="+url.QueryEscape(wt), sent)
		assertBodyIntact(t, sent)
		if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeOutOfScope || st.Directory != other {
			t.Fatalf("body(external)+query(worktree) recorded (%+v, %v), want out-of-scope %q", st, ok, other)
		}

		sent = `{"location":{"directory":"` + wt + `"}}`
		req := httptest.NewRequest(http.MethodPost, "http://x/__opencode/inst1/api/session?directory="+url.QueryEscape(other), strings.NewReader(sent))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(httptest.NewRecorder(), req)
		assertBodyIntact(t, sent)
		if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeInScope || st.Directory != wt {
			t.Fatalf("body(worktree)+query(external) recorded (%+v, %v), want in-scope %q", st, ok, wt)
		}
	})

	t.Run("missing or malformed body falls back to query/header", func(t *testing.T) {
		for _, body := range []string{
			`{}`,
			`{"location":{}}`,
			`{"location":null}`,
			`{"location":{"directory":123}}`,
			`{"location":{"directory":""}}`,
			`not json at all`,
			`[{"location":{"directory":"` + other + `"}}]`,
		} {
			sent := body
			send("/api/session?location[directory]="+url.QueryEscape(other), sent)
			assertBodyIntact(t, sent)
			st, ok := tracker.Get("inst1")
			if !ok || st.Scope != ScopeOutOfScope || st.Directory != other {
				t.Fatalf("body %q did not fall back to the location query: recorded (%+v, %v), want out-of-scope %q",
					sent, st, ok, other)
			}
		}

		// Malformed body + NO query/header on a fresh tracker: nothing is
		// recorded — an unparseable create target must never be reported as
		// in-scope, which would hide the very drift this batch detects.
		tracker.Reset("inst1")
		sent := `{"location":{"directory"`
		send("/api/session", sent)
		assertBodyIntact(t, sent)
		if st, ok := tracker.Get("inst1"); ok {
			t.Fatalf("malformed body with no query/header recorded %v (want no record, never a default in-scope)", st)
		}

		// Same on a dirty tracker: the previous out-of-scope stays.
		send("/api/session?location[directory]="+url.QueryEscape(other), `{"title":"seed"}`)
		trackerBefore := last()
		sent = `{bad`
		send("/api/session", sent)
		assertBodyIntact(t, sent)
		if trk := trackerBefore; trk.locationQuery != other {
			t.Fatalf("seed request lost: %+v", trk)
		}
		if st, _ := tracker.Get("inst1"); st.Scope != ScopeOutOfScope || st.Directory != other {
			t.Fatalf("malformed body clobbered the previous state (%+v), want out-of-scope %q preserved", st, other)
		}
	})

	t.Run("oversized body is forwarded whole and not observed", func(t *testing.T) {
		// Seed an out-of-scope state, then send a payload no sane create
		// request would carry (4 MiB, directory in the head). The bounded
		// read must bail out WITHOUT consuming the stream: upstream still
		// receives every byte, and the recorded state is untouched.
		send("/api/session?location[directory]="+url.QueryEscape(other), `{"title":"seed"}`)
		stSeed, ok := tracker.Get("inst1")
		if !ok || stSeed.Directory != other {
			t.Fatalf("seed state (%+v, %v), want %q", stSeed, ok, other)
		}
		filler := strings.Repeat("x", 4<<20)
		sent := `{"location":{"directory":"` + other + `"},"filler":"` + filler + `"}`
		send("/api/session", sent)
		assertBodyIntact(t, sent)
		if st, _ := tracker.Get("inst1"); st.Directory != other || st.Scope != ScopeOutOfScope {
			t.Fatalf("oversized body changed state (%+v), want the prior state untouched", st)
		}
	})

	t.Run("chunked body is observed and forwarded whole", func(t *testing.T) {
		sent := `{"location":{"directory":"` + other + `"},"prompt":"` + b2SecretMarker + `"}`
		req := httptest.NewRequest(http.MethodPost, "http://x/__opencode/inst1/api/session", io.Reader(&chunkedReader{rest: []byte(sent)}))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(httptest.NewRecorder(), req)
		if got := last(); got.contentLength != -1 {
			t.Fatalf("chunked request Content-Length = %d, want -1 (unchanged transfer encoding)", got.contentLength)
		}
		assertBodyBytes(t, sent)
		if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeOutOfScope || st.Directory != other {
			t.Fatalf("chunked create recorded (%+v, %v), want out-of-scope %q", st, ok, other)
		}
	})

	t.Run("other routes are never body-observed", func(t *testing.T) {
		// Seed out-of-scope, then POST an IN-SCOPE directory in the body of
		// routes outside the batch: a wrongly-observed route would flip the
		// state back to in-scope and hide the drift.
		send("/api/session?location[directory]="+url.QueryEscape(other), `{"title":"seed"}`)
		sent := `{"location":{"directory":"` + wt + `"}}`
		for _, route := range []string{"/api/location", "/api/session/ses_123", "/api/session/ses_123/prompt", "/api/config", "/session"} {
			rec := send(route, sent)
			assertBodyIntact(t, sent)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status %d, want 200 (forwarded unchanged)", route, rec.Code)
			}
			if st, _ := tracker.Get("inst1"); st.Scope != ScopeOutOfScope || st.Directory != other {
				t.Fatalf("route %s was body-observed: state (%+v), want out-of-scope %q preserved", route, st, other)
			}
		}
	})

	t.Run("empty body POST", func(t *testing.T) {
		send("/api/session?location[directory]="+url.QueryEscape(other), `{"title":"seed"}`)
		req := httptest.NewRequest(http.MethodPost, "http://x/__opencode/inst1/api/session", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if l := last(); len(l.body) != 0 {
			t.Fatalf("empty-body POST forwarded %d bytes, want 0", len(l.body))
		}
		if st, _ := tracker.Get("inst1"); st.Scope != ScopeOutOfScope || st.Directory != other {
			t.Fatalf("empty-body POST recorded (%+v), want the query value %q", st, other)
		}
	})
}

// ── batch 4a (T06 §8.1-1 / §8.1-3): the served-page location proof ─────────
//
// locSeen is what the UPSTREAM actually received, in arrival order: method,
// path, the RAW query string and the Accept header, plus whether the request
// carried the internal opencode Basic auth and under which user. The password
// is NEVER recorded (privacy: the token never lands in a record, a log line or
// an evidence file).
type locSeen struct {
	method   string
	path     string
	query    string
	accept   string
	authUser string
	hasAuth  bool
}

// newLocationProbeUpstream builds the full proxy stack over an upstream whose
// /api/location answer is controlled by the caller; every other path answers
// with the HTML shell a navigation gets. location == nil answers 404, which is
// exactly what a v1 upstream does — the probe must then degrade, not break.
func newLocationProbeUpstream(t *testing.T, location http.HandlerFunc, worktree string) (handler http.Handler, tracker *ScopeTracker, got func() []locSeen) {
	t.Helper()
	var mu sync.Mutex
	var records []locSeen
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, hasAuth := r.BasicAuth()
		mu.Lock()
		records = append(records, locSeen{
			method:   r.Method,
			path:     r.URL.Path,
			query:    r.URL.RawQuery,
			accept:   r.Header.Get("Accept"),
			authUser: user,
			hasAuth:  hasAuth,
		})
		mu.Unlock()
		if r.URL.Path == "/api/location" {
			if location != nil {
				location(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("no location here"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
		_, _ = w.Write([]byte(`<html><head></head><body>shell</body></html>`))
	}))
	t.Cleanup(upstream.Close)

	u, _ := url.Parse(upstream.URL)
	host, port, _ := net.SplitHostPort(u.Host)

	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	blob, _ := json.Marshal(Blob{Host: host, Port: port, WorktreeAbs: worktree})
	if err := fs.Save(store.State{
		Instances: []store.ManagedInstance{{ID: "inst1", Kind: "opencode-web", Status: "running", KindBlob: blob}},
	}); err != nil {
		t.Fatal(err)
	}
	mgr := framework.NewManager(framework.NewRegistry(), fs, nil)
	tracker = NewScopeTracker()
	handler = http.StripPrefix("/__opencode", ProxyHandler(mgr, "tok", tracker))
	got = func() []locSeen {
		mu.Lock()
		defer mu.Unlock()
		return append([]locSeen(nil), records...)
	}
	return
}

// TestProxyHandlerHTMLNavigationProvesLocationBeforeServingHTML is T06
// §8.1-1/§8.2 批次4 slice 1: upstream v2.2.7 never REGISTERS the instance
// worktree — it only maps what its project table already holds, so a fresh
// library migrates to empty and a shared one can mis-bind a foreign project
// (T06 §8.1-1). Before a navigation is delivered the proxy therefore asks the
// SAME instance upstream to resolve the instance worktree once
// (GET /api/location?location[directory]=<worktree>, internal Basic auth,
// Accept: application/json) and injects the outcome as the proof the v2 store
// and L3 must be able to name. The proof shape is the real one measured on
// v2.2.7 (.task-issue159-t05/fix1/location-probe.log):
// {"directory":…,"project":{"id":…,"directory":…,"canonical":…}}.
func TestProxyHandlerHTMLNavigationProvesLocationBeforeServingHTML(t *testing.T) {
	const realID = "470c8549ef01a2a9d3c85b22965766cefc874134"
	const realCanonical = "/srv/host"
	wt := t.TempDir()
	echoOK := func(w http.ResponseWriter, r *http.Request) {
		got := r.URL.Query().Get("location[directory]")
		w.Header().Set("Content-Type", "application/json")
		if got != wt {
			_, _ = w.Write([]byte(`{"directory":"/somewhere/else","project":{"id":"pid_elsewhere","directory":"/somewhere/else","canonical":"/somewhere/else"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"directory":"` + wt + `","project":{"id":"` + realID + `","directory":"` + wt + `","canonical":"` + realCanonical + `"}}`))
	}

	t.Run("valid proof lands in the served page and is fetched first", func(t *testing.T) {
		handler, tracker, got := newLocationProbeUpstream(t, echoOK, wt)
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/home?token=mw-token-must-not-travel", nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("navigation blocked: status %d", rec.Code)
		}
		if !strings.Contains(body, `<base href="/__opencode/inst1/">`) {
			t.Fatalf("injection missing, no proof can ride along: %s", body)
		}
		if !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"projectID":"`+realID+`"`) {
			t.Fatalf("served page carries no accepted location proof: %s", body)
		}
		if !strings.Contains(body, `"canonical":"`+realCanonical+`"`) {
			t.Fatalf("project.canonical must be recorded for the next batch (unchanged): %s", body)
		}
		g := got()
		if len(g) < 2 {
			t.Fatalf("upstream saw %+v, want the /api/location probe AND the page", g)
		}
		if g[0].path != "/api/location" || g[0].method != http.MethodGet {
			t.Fatalf("first upstream request = %s %s, want GET /api/location BEFORE the page (%+v)", g[0].method, g[0].path, g)
		}
		if g[1].path != "/home" {
			t.Fatalf("page request arrived at %q (records %+v)", g[1].path, g)
		}
		if q := g[0].query; !strings.Contains(q, "location[directory]=") || strings.Contains(q, "token=") {
			t.Fatalf("probe query = %q, want location[directory]=<worktree> and NEVER myworktree's token", q)
		}
		if !strings.Contains(g[0].query, url.QueryEscape(wt)) {
			t.Fatalf("probe query %q does not name this instance worktree %q", g[0].query, wt)
		}
		if !g[0].hasAuth || g[0].authUser != "opencode" {
			t.Fatalf("probe auth = (present=%v user=%q), want internal Basic auth as opencode", g[0].hasAuth, g[0].authUser)
		}
		if !strings.Contains(g[0].accept, "application/json") {
			t.Fatalf("probe Accept = %q, want application/json", g[0].accept)
		}
		// The internal probe is not a client request: it must never overwrite a
		// previous observation the warning bar reads. Seed an out-of-scope
		// state, navigate (which fires the probe), and the drift stays.
		tracker.Record("inst1", ScopeState{Scope: ScopeOutOfScope, Directory: "/foreign/dir"})
		handler.ServeHTTP(httptest.NewRecorder(), req)
		if st, ok := tracker.Get("inst1"); !ok || st.Scope != ScopeOutOfScope || st.Directory != "/foreign/dir" {
			t.Fatalf("location probe clobbered the recorded scope (%+v, %v), want the prior out-of-scope preserved", st, ok)
		}
	})

	t.Run("unacceptable answers are recorded as failures and never as proof", func(t *testing.T) {
		cases := []struct {
			name     string
			location http.HandlerFunc
			wantFrag string
		}{
			{"directory-mismatch", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"directory":"/somewhere/else","project":{"id":"` + realID + `","directory":"/somewhere/else","canonical":"/somewhere/else"}}`))
			}, `"reason":"directory-mismatch"`},
			{"empty-project-id", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"directory":"` + wt + `","project":{"id":"","directory":"` + wt + `","canonical":"` + wt + `"}}`))
			}, `"reason":"no-project-id"`},
			{"missing-project-object", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"directory":"` + wt + `"}`))
			}, `"reason":"no-project-id"`},
			{"not-json", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html><body>SPA shell instead of JSON</body></html>`))
			}, `"reason":"not-json"`},
			{"http-404-v1-style", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			}, `"reason":"http-404"`},
			{"http-503", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			}, `"reason":"http-503"`},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				handler, _, got := newLocationProbeUpstream(t, tc.location, wt)
				req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/", nil)
				req.Header.Set("Accept", "text/html")
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				body := rec.Body.String()
				if rec.Code != http.StatusOK {
					t.Fatalf("a failed probe must never block the page: status %d", rec.Code)
				}
				if !strings.Contains(body, `<base href="/__opencode/inst1/">`) {
					t.Fatalf("page injection lost: %s", body)
				}
				if !strings.Contains(body, `"ok":false`) || !strings.Contains(body, tc.wantFrag) {
					t.Fatalf("failed probe not reported honestly (%s): %s", tc.wantFrag, body)
				}
				if strings.Contains(body, `"projectID":"`+realID+`"`) {
					t.Fatalf("an unacceptable answer must not become a project identity: %s", body)
				}
				if len(got()) == 0 || got()[0].path != "/api/location" {
					t.Fatalf("upstream records %+v, want the probe first", got())
				}
			})
		}
	})

	t.Run("only html navigations probe", func(t *testing.T) {
		handler, _, got := newLocationProbeUpstream(t, echoOK, wt)
		// JSON API call through the proxy: no probe (the page is what needs
		// the proof, an asset/API round-trip must stay a single request).
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session", nil)
		req.Header.Set("Accept", "application/json")
		handler.ServeHTTP(httptest.NewRecorder(), req)
		// Static asset: no probe.
		req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/assets/x.js", nil)
		handler.ServeHTTP(httptest.NewRecorder(), req)
		// HEAD navigation has no body to inject a proof into: no probe.
		req = httptest.NewRequest(http.MethodHead, "http://x/__opencode/inst1/", nil)
		req.Header.Set("Accept", "text/html")
		handler.ServeHTTP(httptest.NewRecorder(), req)
		for _, s := range got() {
			if s.path == "/api/location" {
				t.Fatalf("%s %s issued an internal location probe, want none (records %+v)", s.method, s.path, got())
			}
		}
	})

	t.Run("no worktree means no probe", func(t *testing.T) {
		handler, _, got := newLocationProbeUpstream(t, echoOK, "")
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		loc := 0
		for _, s := range got() {
			if s.path == "/api/location" {
				loc++
			}
		}
		if loc != 0 {
			t.Fatalf("a blob without a worktree still probed upstream: %+v", got())
		}
		if body := rec.Body.String(); !strings.Contains(body, "lp=null") {
			t.Fatalf("proof must be absent, page: %s", body)
		}
	})
}

// ── batch 4b (T06 §8.1-2 / §8.2 批次4 slice 2): the same-project display alias ─
//
// A myworktree worktree of a Git project shares that project's identity with
// the main (canonical) checkout: upstream resolves BOTH to the SAME project ID
// and reports project.canonical = the main checkout. v2 takes the new-session
// directory from that canonical, so a session started from the current project
// lands in the main checkout instead of THIS instance's worktree (T06 §8.1-2 —
// the recorded canonical-vs-worktree gap batch 4a only documented). The
// approved fix is a DISPLAY-metadata alias for the CURRENT project only: a
// proxied JSON answer that names this instance's proven project AND is already
// sitting on the proven worktree or on that project's canonical is answered
// with the worktree. Everything else — a sibling linked worktree, an external
// directory, a foreign project, a request with no proof behind it — travels
// back byte-for-byte as upstream wrote it. No request is rewritten, no ID is
// invented, no project or session is deleted: visible, not unreachable.

// displaySeen records one upstream round-trip of the display-alias harness.
type displaySeen struct {
	method string
	path   string
	body   []byte
}

// newDisplayAliasUpstream builds the full proxy stack over an upstream that
// answers the display endpoints with the REAL shapes measured on v2.2.7
// (.task-issue159-t05/fix1/location-probe.log, reviewer2/raw/upstream-probe.log):
// /api/location → {"directory":…,"project":{"id":…,"directory":…,"canonical":…}},
// /api/project → [{"id":…,"canonical":…,…}], POST /api/session → the session.
// The same Git project is reachable under BOTH worktree and canonical with the
// SAME project id (that is the defect's precondition); a sibling worktree and
// an external directory get their own distinct project IDs.
func newDisplayAliasUpstream(t *testing.T, worktree, canonical, projectID string, api http.HandlerFunc) (http.Handler, *ScopeTracker, func() []displaySeen) {
	t.Helper()
	var mu sync.Mutex
	var reqs []displaySeen
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		mu.Lock()
		reqs = append(reqs, displaySeen{method: r.Method, path: r.URL.Path, body: raw})
		mu.Unlock()
		if api != nil {
			api(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/location":
			dir := r.URL.Query().Get("location[directory]")
			if dir == "" {
				dir = canonical
			}
			_, _ = fmt.Fprintf(w, `{"directory":%q,"project":{"id":%q,"directory":%q,"canonical":%q}}`, dir, projectID, dir, canonical)
		case "/api/project":
			_, _ = fmt.Fprintf(w, `[{"id":%q,"directory":%q,"canonical":%q},{"id":"otherpid","directory":%q,"canonical":%q}]`, projectID, worktree, canonical, canonical, canonical)
		case "/api/session":
			_, _ = w.Write([]byte(`{"id":"ses_1"}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
			_, _ = w.Write([]byte(`<html><head></head><body>shell</body></html>`))
		}
	}))
	t.Cleanup(upstream.Close)

	u, _ := url.Parse(upstream.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	blob, _ := json.Marshal(Blob{Host: host, Port: port, WorktreeAbs: worktree})
	if err := fs.Save(store.State{
		Instances: []store.ManagedInstance{{ID: "inst1", Kind: "opencode-web", Status: "running", KindBlob: blob}},
	}); err != nil {
		t.Fatal(err)
	}
	mgr := framework.NewManager(framework.NewRegistry(), fs, nil)
	tracker := NewScopeTracker()
	h := http.StripPrefix("/__opencode", ProxyHandler(mgr, "tok", tracker))
	return h, tracker, func() []displaySeen {
		mu.Lock()
		defer mu.Unlock()
		return append([]displaySeen(nil), reqs...)
	}
}

func TestProxyHandlerDisplayDirectoriesFollowTheInstanceWorktree(t *testing.T) {
	const pid = "470c8549ef01a2a9d3c85b22965766cefc874134"
	wt := t.TempDir()
	canonical := filepath.Join(filepath.Dir(wt), "host-main-checkout")
	sibling := filepath.Join(filepath.Dir(wt), "sibling-worktree")
	external := t.TempDir()

	// get issues a GET as the page would (Accept: application/json, no token)
	// and returns status + body bytes exactly as the client received them.
	get := func(t *testing.T, h http.Handler, path string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1"+path, nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, append([]byte(nil), rec.Body.Bytes()...)
	}
	navigate := func(t *testing.T, h http.Handler) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	// locationJSON decodes the two fields the alias must control.
	locationJSON := func(t *testing.T, body []byte) (string, string, string) {
		t.Helper()
		var o struct {
			Directory string `json:"directory"`
			Project   struct {
				ID        string `json:"id"`
				Directory string `json:"directory"`
				Canonical string `json:"canonical"`
			} `json:"project"`
		}
		if err := json.Unmarshal(body, &o); err != nil {
			t.Fatalf("location body is not the real JSON shape: %v (%s)", err, body)
		}
		return o.Directory, o.Project.Directory, o.Project.Canonical
	}

	t.Run("alias applies only after this instance proved its directory", func(t *testing.T) {
		h, _, _ := newDisplayAliasUpstream(t, wt, canonical, pid, nil)

		// Before any navigation there is no proof: bytes travel untouched. This
		// is also the fail-before anchor — with no alias at all every case
		// below is untouched, so the two that must change fail first.
		code, body := get(t, h, "/api/location")
		if code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		if dir, pdir, pc := locationJSON(t, body); dir != canonical || pdir != canonical || pc != canonical {
			t.Fatalf("pre-proof location answer must stay upstream's, got dir=%q project.dir=%q project.canonical=%q", dir, pdir, pc)
		}

		// A navigation collects the proof (batch 4a) and stores it for THIS
		// instance: the display alias may now apply.
		if code := navigate(t, h); code != http.StatusOK {
			t.Fatalf("navigation status %d", code)
		}

		// Answer already on the worktree: canonical still names the main
		// checkout, so a new session would open THERE. All three display
		// fields must name THIS worktree.
		code, body = get(t, h, "/api/location?location[directory]="+url.QueryEscape(wt))
		dir, pdir, pc := locationJSON(t, body)
		if code != http.StatusOK || dir != wt || pdir != wt || pc != wt {
			t.Fatalf("location on the worktree: status=%d directory=%q project.directory=%q project.canonical=%q, want all %q", code, dir, pdir, pc, wt)
		}

		// A stale/canonical draft: upstream resolves the same project under its
		// canonical. Entering it must come back to the current worktree.
		code, body = get(t, h, "/api/location?location[directory]="+url.QueryEscape(canonical))
		dir, pdir, pc = locationJSON(t, body)
		if code != http.StatusOK || dir != wt || pdir != wt || pc != wt {
			t.Fatalf("location on the canonical of the proven project: status=%d directory=%q project.directory=%q project.canonical=%q, want all %q", code, dir, pdir, pc, wt)
		}

		// The home project list: ONLY this instance's project row is aliased.
		code, body = get(t, h, "/api/project")
		if code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		var items []struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
			Canonical string `json:"canonical"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			t.Fatalf("project list is not a JSON array: %v (%s)", err, body)
		}
		if len(items) != 2 {
			t.Fatalf("project list must not be filtered, got %d items: %s", len(items), body)
		}
		if items[0].ID != pid || items[0].Canonical != wt || items[0].Directory != wt {
			t.Fatalf("current project row must alias to the worktree, got %+v", items[0])
		}
		if items[1].ID != "otherpid" || items[1].Canonical != canonical || items[1].Directory != canonical {
			t.Fatalf("a foreign project row must stay untouched, got %+v", items[1])
		}
	})

	t.Run("every other directory and project stays byte-for-byte upstream", func(t *testing.T) {
		echo := func(w http.ResponseWriter, dir, id, canon string) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"directory": %q, "project": {"id": %q, "directory": %q, "canonical": %q}}`, dir, id, dir, canon)
		}
		h, _, _ := newDisplayAliasUpstream(t, wt, canonical, pid, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/location":
				dir := r.URL.Query().Get("location[directory]")
				switch dir {
				case wt:
					echo(w, wt, pid, canonical)
				case canonical:
					echo(w, canonical, pid, canonical)
				case sibling:
					echo(w, sibling, "siblingpid", sibling)
				case external:
					echo(w, external, "extpid", external)
				default:
					echo(w, canonical, "otherpid", canonical)
				}
			case "/api/project":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `[{"id": %q, "canonical": %q},{"id": "siblingpid", "canonical": %q}]`, pid, canonical, sibling)
			case "/api/text":
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("plain text, never rewritten"))
			default:
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
				_, _ = w.Write([]byte(`<html><head></head><body>shell</body></html>`))
			}
		})
		if code := navigate(t, h); code != http.StatusOK {
			t.Fatalf("navigation status %d", code)
		}

		// Sibling linked worktree (own project): untouched.
		_, body := get(t, h, "/api/location?location[directory]="+url.QueryEscape(sibling))
		if want := fmt.Sprintf(`{"directory": %q, "project": {"id": %q, "directory": %q, "canonical": %q}}`, sibling, "siblingpid", sibling, sibling); string(body) != want {
			t.Fatalf("sibling worktree answer was rewritten:\n got %s\nwant %s", body, want)
		}
		// External directory: untouched.
		_, body = get(t, h, "/api/location?location[directory]="+url.QueryEscape(external))
		if want := fmt.Sprintf(`{"directory": %q, "project": {"id": %q, "directory": %q, "canonical": %q}}`, external, "extpid", external, external); string(body) != want {
			t.Fatalf("external directory answer was rewritten:\n got %s\nwant %s", body, want)
		}
		// Foreign project even while sitting on the worktree path: untouched.
		_, body = get(t, h, "/api/location")
		if want := fmt.Sprintf(`{"directory": %q, "project": {"id": %q, "directory": %q, "canonical": %q}}`, canonical, "otherpid", canonical, canonical); string(body) != want {
			t.Fatalf("foreign project answer was rewritten:\n got %s\nwant %s", body, want)
		}
		// Project list: only the current row changes; byte layout of the rest
		// and the array shape survive.
		_, body = get(t, h, "/api/project")
		var items []map[string]any
		if err := json.Unmarshal(body, &items); err != nil {
			t.Fatalf("project list not JSON: %v (%s)", err, body)
		}
		if len(items) != 2 {
			t.Fatalf("project list filtered: %s", body)
		}
		if items[0]["canonical"] != wt {
			t.Fatalf("current project canonical not aliased: %s", body)
		}
		if items[1]["canonical"] != sibling || items[1]["id"] != "siblingpid" {
			t.Fatalf("sibling project row must stay untouched: %s", body)
		}
		// A non-JSON endpoint through the same proxied instance: untouched.
		code, body := get(t, h, "/api/text")
		if code != http.StatusNotFound || string(body) != "plain text, never rewritten" {
			t.Fatalf("non-JSON answer rewritten: status=%d body=%q", code, body)
		}
	})

	t.Run("a refused proof clears the alias and the create body is never touched", func(t *testing.T) {
		// Upstream answers the probe with its canonical (the real v2.2.7
		// migration behaviour for a shared library): batch 4a refuses that
		// proof, so nothing here may be aliased afterwards.
		h, _, reqs := newDisplayAliasUpstream(t, wt, canonical, pid, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/location":
				_, _ = fmt.Fprintf(w, `{"directory":%q,"project":{"id":%q,"directory":%q,"canonical":%q}}`, canonical, pid, canonical, canonical)
			case "/api/project":
				_, _ = fmt.Fprintf(w, `[{"id":%q,"canonical":%q}]`, pid, canonical)
			default:
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
				_, _ = w.Write([]byte(`<html><head></head><body>shell</body></html>`))
			}
		})
		if code := navigate(t, h); code != http.StatusOK {
			t.Fatalf("navigation status %d", code)
		}
		_, body := get(t, h, "/api/location?location[directory]="+url.QueryEscape(wt))
		if dir, _, pc := locationJSON(t, body); dir != canonical || pc != canonical {
			t.Fatalf("alias applied without an accepted proof: directory=%q project.canonical=%q", dir, pc)
		}
		_, body = get(t, h, "/api/project")
		if want := fmt.Sprintf(`[{"id":%q,"canonical":%q}]`, pid, canonical); string(body) != want {
			t.Fatalf("project list aliased without an accepted proof: %s", body)
		}

		// The create request itself is never rewritten: what the client sends
		// is exactly what upstream receives.
		payload := `{"location":{"directory":"` + canonical + `"},"title":"keep my directory"}`
		req := httptest.NewRequest(http.MethodPost, "http://x/__opencode/inst1/api/session", strings.NewReader(payload))
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("create status %d", rec.Code)
		}
		sent := false
		for _, s := range reqs() {
			if s.method == http.MethodPost && s.path == "/api/session" {
				sent = true
				if string(s.body) != payload {
					t.Fatalf("create body was rewritten:\n got %q\nwant %q", s.body, payload)
				}
			}
		}
		if !sent {
			t.Fatal("the create request never reached upstream")
		}
	})
}

// ── issue159 PR#168 review R2: the display alias needs uncompressed bytes ──
//
// The Director explicitly asked for "Accept-Encoding: gzip" on every
// non-HTML/SSE request. An explicit Accept-Encoding DISABLES the Go
// Transport's transparent decompression, so a compressing upstream shipped
// gzip bytes straight into ModifyResponse, where aliasDisplayJSONBody —
// correctly, rewriting compressed bytes would corrupt them — skips any
// non-identity Content-Encoding. The display alias then silently died on
// /api/location and /api/project: the canonical kept naming the main
// checkout and a session created from that answer landed in the wrong
// directory. The two alias paths must therefore negotiate identity; an
// upstream that compresses anyway stays an honest skip (byte-for-byte
// passthrough, nothing half-rewritten).

func TestProxyHandlerDisplayAliasSurvivesCompressingUpstream(t *testing.T) {
	const pid = "470c8549ef01a2a9d3c85b22965766cefc874134"
	wt := t.TempDir()
	canonical := filepath.Join(filepath.Dir(wt), "host-main-checkout")

	locationPayload := func(dir string) string {
		return fmt.Sprintf(`{"directory":%q,"project":{"id":%q,"directory":%q,"canonical":%q}}`, dir, pid, dir, canonical)
	}
	projectPayload := func() string {
		return fmt.Sprintf(`[{"id":%q,"directory":%q,"canonical":%q},{"id":"otherpid","directory":%q,"canonical":%q}]`, pid, wt, canonical, canonical, canonical)
	}
	gzipBytes := func(payload string) []byte {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write([]byte(payload)); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		return buf.Bytes()
	}

	t.Run("alias paths must negotiate identity, not gzip", func(t *testing.T) {
		// The upstream honors what the proxy asks: gzip answer iff the
		// request carries a gzip-accepting Accept-Encoding.
		var mu sync.Mutex
		var locAE, projAE, sessAE []string
		h, _, _ := newDisplayAliasUpstream(t, wt, canonical, pid, func(w http.ResponseWriter, r *http.Request) {
			compress := strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
			switch r.URL.Path {
			case "/api/session":
				// A JSON route OUTSIDE the alias pair: its negotiation
				// must stay the untouched default (guardrail below).
				mu.Lock()
				sessAE = append(sessAE, r.Header.Get("Accept-Encoding"))
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"ses_1"}`))
			case "/api/location":
				dir := r.URL.Query().Get("location[directory]")
				if dir == "" {
					dir = canonical
				}
				mu.Lock()
				locAE = append(locAE, r.Header.Get("Accept-Encoding"))
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if compress {
					w.Header().Set("Content-Encoding", "gzip")
					_, _ = w.Write(gzipBytes(locationPayload(dir)))
					return
				}
				_, _ = w.Write([]byte(locationPayload(dir)))
			case "/api/project":
				mu.Lock()
				projAE = append(projAE, r.Header.Get("Accept-Encoding"))
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if compress {
					w.Header().Set("Content-Encoding", "gzip")
					_, _ = w.Write(gzipBytes(projectPayload()))
					return
				}
				_, _ = w.Write([]byte(projectPayload()))
			default:
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
				_, _ = w.Write([]byte(`<html><head></head><body>shell</body></html>`))
			}
		})

		// Navigation proves the worktree (fetchLocationProof runs on its
		// own client: the Transport adds gzip itself and transparently
		// decompresses, so a compressing probe answer still proves OK).
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("navigation status %d", rec.Code)
		}

		// The page's own GET /api/location (Accept: application/json, the
		// SDK/SPA shape). With the old explicit gzip the answer came back
		// compressed, the alias skipped it, and these three fields still
		// named the main checkout — the exact defect.
		req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/location?location[directory]="+url.QueryEscape(wt), nil)
		req.Header.Set("Accept", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var o struct {
			Directory string `json:"directory"`
			Project   struct {
				ID        string `json:"id"`
				Directory string `json:"directory"`
				Canonical string `json:"canonical"`
			} `json:"project"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
			t.Fatalf("location body is not plain JSON (alias skipped by compression?): encoding=%q body=%q: %v", rec.Header().Get("Content-Encoding"), rec.Body.Bytes(), err)
		}
		if rec.Code != http.StatusOK || o.Directory != wt || o.Project.Directory != wt || o.Project.Canonical != wt {
			t.Fatalf("compressing upstream disabled the location alias: status=%d directory=%q project.directory=%q project.canonical=%q, want all %q",
				rec.Code, o.Directory, o.Project.Directory, o.Project.Canonical, wt)
		}

		// Same for the project list: the proven row aliases, the foreign
		// row survives.
		req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/project", nil)
		req.Header.Set("Accept", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var items []struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
			Canonical string `json:"canonical"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
			t.Fatalf("project body is not plain JSON (alias skipped by compression?): encoding=%q body=%q: %v", rec.Header().Get("Content-Encoding"), rec.Body.Bytes(), err)
		}
		if len(items) != 2 || items[0].ID != pid || items[0].Canonical != wt || items[0].Directory != wt {
			t.Fatalf("compressing upstream disabled the project alias: %+v", items)
		}
		if items[1].ID != "otherpid" || items[1].Canonical != canonical {
			t.Fatalf("foreign project row must stay untouched: %+v", items[1])
		}

		// Guardrail for the untouched default branch: a JSON route OUTSIDE
		// the alias pair must still be sent with Accept-Encoding: gzip —
		// the identity force is scoped to the two alias routes only.
		req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session", nil)
		req.Header.Set("Accept", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("session list status %d", rec.Code)
		}

		// Mechanism pin: the Director forwarded identity on BOTH alias
		// routes (the probe request observed gzip from its own Transport
		// and is the first entry, not the last).
		mu.Lock()
		defer mu.Unlock()
		if len(locAE) < 2 || locAE[len(locAE)-1] != "identity" {
			t.Fatalf("Director did not force identity on GET /api/location: observed %v", locAE)
		}
		if len(projAE) < 1 || projAE[len(projAE)-1] != "identity" {
			t.Fatalf("Director did not force identity on GET /api/project: observed %v", projAE)
		}
		if len(sessAE) < 1 || sessAE[len(sessAE)-1] != "gzip" {
			t.Fatalf("non-alias JSON route lost its gzip negotiation (default branch changed?): observed %v", sessAE)
		}
	})

	t.Run("an upstream that ignores identity stays an honest untouched skip", func(t *testing.T) {
		// The boundary of the identity demand: a server that compresses
		// regardless. The alias must skip and the upstream bytes — gzip
		// payload AND Content-Encoding header — must reach the client
		// byte-for-byte, never half-rewritten.
		payload := locationPayload(wt)
		gz := gzipBytes(payload)
		var mu sync.Mutex
		var sawIdentity bool
		h, _, _ := newDisplayAliasUpstream(t, wt, canonical, pid, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/location":
				if strings.Contains(r.URL.RawQuery, url.QueryEscape(wt)) {
					mu.Lock()
					sawIdentity = strings.Contains(r.Header.Get("Accept-Encoding"), "identity")
					mu.Unlock()
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(gz)
			default:
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'")
				_, _ = w.Write([]byte(`<html><head></head><body>shell</body></html>`))
			}
		})

		// The proof probe still lands (its own Transport decompresses
		// transparently), so this isolates exactly the display path.
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("navigation status %d", rec.Code)
		}

		req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/location?location[directory]="+url.QueryEscape(wt), nil)
		req.Header.Set("Accept", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("compressed answer must keep its Content-Encoding, got %q", got)
		}
		if !bytes.Equal(rec.Body.Bytes(), gz) {
			t.Fatalf("compressed answer was altered:\n got %d bytes %x\nwant %d bytes %x", len(rec.Body.Bytes()), rec.Body.Bytes(), len(gz), gz)
		}
		// The skip was the alias declining to touch bytes it cannot
		// verify, not the Director having asked for anything but identity.
		mu.Lock()
		defer mu.Unlock()
		if !sawIdentity {
			t.Fatal("Director must still demand identity on the alias route even against a stubbornly compressing upstream")
		}
	})
}

// ── issue159: the v2 Home session list is directory-agnostic upstream ──────
//
// OpenCode v2 GET /api/session filters its list ONLY on the plain `directory`
// query of ListInput — location[directory] and the x-opencode-directory header
// do not substitute for that field (user ruling). The directory-less list a
// proxied Home page sends therefore answered with sessions of EVERY worktree.
// The fix is request-side and exact: for GET /api/session (and /api/session/)
// carrying no plain directory, the proxy fills plain directory with the
// request's current effective directory — explicit non-empty
// location[directory] first, then explicit non-empty x-opencode-directory
// (percent-decoded), and only when NEITHER source is present the instance's
// own worktree. An explicit plain directory is never overridden; an
// explicit-but-empty source keeps the status quo (no fill). Nothing else on
// the route changes, no response is filtered, and every other route (other
// GETs, per-session subroutes, POST create) behaves exactly as before.

// newSessionListUpstream builds the full proxy stack over one fake upstream
// with TWO running instances, each with its own worktree, so the same
// directory-less list forwarded for each instance can be told apart.
func newSessionListUpstream(t *testing.T) (http.Handler, string, string, func() []seen) {
	t.Helper()
	var mu sync.Mutex
	var records []seen
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		_, hasHdr := r.Header["X-Opencode-Directory"]
		records = append(records, seen{
			method:           r.Method,
			path:             r.URL.Path,
			dirHeader:        r.Header.Get("x-opencode-directory"),
			hasDirHeader:     hasHdr,
			dirQuery:         q.Get("directory"),
			hasDirQuery:      q.Has("directory"),
			locationQuery:    q.Get("location[directory]"),
			hasLocationQuery: q.Has("location[directory]"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sessions":[]}`))
	}))
	t.Cleanup(upstream.Close)

	u, _ := url.Parse(upstream.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	wt1, wt2 := "/worktrees/alpha", "/worktrees/beta"
	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	blob1, _ := json.Marshal(Blob{Host: host, Port: port, WorktreeAbs: wt1})
	blob2, _ := json.Marshal(Blob{Host: host, Port: port, WorktreeAbs: wt2})
	if err := fs.Save(store.State{
		Instances: []store.ManagedInstance{
			{ID: "inst1", Kind: "opencode-web", Status: "running", KindBlob: blob1},
			{ID: "inst2", Kind: "opencode-web", Status: "running", KindBlob: blob2},
		},
	}); err != nil {
		t.Fatal(err)
	}
	mgr := framework.NewManager(framework.NewRegistry(), fs, nil)
	handler := http.StripPrefix("/__opencode", ProxyHandler(mgr, "tok", NewScopeTracker()))
	got := func() []seen {
		mu.Lock()
		defer mu.Unlock()
		return append([]seen(nil), records...)
	}
	return handler, wt1, wt2, got
}

// TestProxyHandlerV2SessionListPlainDirectoryDefault is issue159: the
// directory evidence is the request the UPSTREAM actually receives.
func TestProxyHandlerV2SessionListPlainDirectoryDefault(t *testing.T) {
	handler, _, wt, got := newProxyTestUpstream(t)
	other := "/external/dir"
	last := func() seen {
		g := got()
		if len(g) == 0 {
			t.Fatal("no request reached upstream")
		}
		return g[len(g)-1]
	}

	t.Run("directory-less list defaults to the worktree", func(t *testing.T) {
		for _, path := range []string{"/api/session", "/api/session/"} {
			req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1"+path, nil)
			handler.ServeHTTP(httptest.NewRecorder(), req)
			l := last()
			if !l.hasDirQuery || l.dirQuery != wt {
				t.Fatalf("%s upstream plain directory got (present=%v value=%q), want the instance worktree %q",
					path, l.hasDirQuery, l.dirQuery, wt)
			}
			if l.hasLocationQuery {
				t.Fatalf("%s invented location[directory]: %v", path, l.locationQuery)
			}
		}
	})

	t.Run("explicit location[directory] lists that directory not the worktree", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session?location[directory]="+url.QueryEscape(other), nil)
		handler.ServeHTTP(httptest.NewRecorder(), req)
		l := last()
		if !l.hasDirQuery || l.dirQuery != other {
			t.Fatalf("explicit location[directory]: upstream plain directory got (present=%v value=%q), want %q (never the worktree %q)",
				l.hasDirQuery, l.dirQuery, other, wt)
		}
		if l.locationQuery != other {
			t.Fatalf("explicit location[directory] lost: %q", l.locationQuery)
		}
	})

	t.Run("explicit header lists that directory not the worktree", func(t *testing.T) {
		enc := strings.ReplaceAll(url.QueryEscape(other), "+", "%20")
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session", nil)
		req.Header.Set("x-opencode-directory", enc)
		handler.ServeHTTP(httptest.NewRecorder(), req)
		l := last()
		if l.dirHeader != enc {
			t.Fatalf("explicit header was not forwarded verbatim: %q, want %q", l.dirHeader, enc)
		}
		if !l.hasDirQuery || l.dirQuery != other {
			t.Fatalf("explicit header: upstream plain directory got (present=%v value=%q), want the decoded %q (never the worktree %q)",
				l.hasDirQuery, l.dirQuery, other, wt)
		}
	})

	t.Run("explicit plain directory wins and is never rewritten", func(t *testing.T) {
		for _, path := range []string{
			"/api/session?directory=" + url.QueryEscape(other),
			"/api/session?directory=" + url.QueryEscape(other) + "&location[directory]=" + url.QueryEscape(wt),
		} {
			req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1"+path, nil)
			handler.ServeHTTP(httptest.NewRecorder(), req)
			l := last()
			if l.dirQuery != other {
				t.Fatalf("%s plain directory rewritten: %q, want %q untouched", path, l.dirQuery, other)
			}
		}
	})

	t.Run("explicit empty sources keep the status quo", func(t *testing.T) {
		t.Run("empty plain directory", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session?directory=", nil)
			handler.ServeHTTP(httptest.NewRecorder(), req)
			l := last()
			if !l.hasDirQuery || l.dirQuery != "" {
				t.Fatalf("empty plain directory got (present=%v value=%q), want preserved present-empty", l.hasDirQuery, l.dirQuery)
			}
		})
		t.Run("empty location[directory]", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session?location[directory]=", nil)
			handler.ServeHTTP(httptest.NewRecorder(), req)
			l := last()
			if l.hasDirQuery {
				t.Fatalf("filled plain directory despite explicit empty location[directory]: %q", l.dirQuery)
			}
			if !l.hasLocationQuery || l.locationQuery != "" {
				t.Fatalf("explicit empty location[directory] lost: (present=%v value=%q)", l.hasLocationQuery, l.locationQuery)
			}
		})
		t.Run("empty header", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session", nil)
			req.Header.Set("x-opencode-directory", "")
			handler.ServeHTTP(httptest.NewRecorder(), req)
			l := last()
			if l.hasDirQuery {
				t.Fatalf("filled plain directory despite explicit empty header: %q", l.dirQuery)
			}
			if !l.hasDirHeader || l.dirHeader != "" {
				t.Fatalf("explicit empty header lost: (present=%v value=%q)", l.hasDirHeader, l.dirHeader)
			}
		})
	})

	t.Run("other routes and POST create are untouched", func(t *testing.T) {
		// GET without a directory on other API routes: no plain directory
		// is invented (the default header contract stays as before).
		req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session/ses_123", nil)
		handler.ServeHTTP(httptest.NewRecorder(), req)
		if l := last(); l.hasDirQuery {
			t.Fatalf("per-session GET got an invented plain directory: %q", l.dirQuery)
		}
		req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/location", nil)
		handler.ServeHTTP(httptest.NewRecorder(), req)
		if l := last(); l.hasDirQuery {
			t.Fatalf("/api/location got an invented plain directory: %q", l.dirQuery)
		}
		// POST create: the plain directory must NOT be appended — the create
		// target lives in the body and is never rewritten.
		payload := `{"title":"seed"}`
		req = httptest.NewRequest(http.MethodPost, "http://x/__opencode/inst1/api/session", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(httptest.NewRecorder(), req)
		l := last()
		if l.method != http.MethodPost || l.path != "/api/session" {
			t.Fatalf("create became %s %s, want POST /api/session", l.method, l.path)
		}
		if l.hasDirQuery {
			t.Fatalf("POST create got an invented plain directory: %q", l.dirQuery)
		}
		if string(l.body) != payload {
			t.Fatalf("POST create body rewritten: %q, want %q", l.body, payload)
		}
	})
}

// TestProxyHandlerV2SessionListTwoInstancesOwnWorktrees: the injected default
// comes from EACH instance's own blob — two instances listing at the same
// upstream must each be scoped to their own worktree.
func TestProxyHandlerV2SessionListTwoInstancesOwnWorktrees(t *testing.T) {
	handler, wt1, wt2, got := newSessionListUpstream(t)

	req := httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst1/api/session", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)
	req = httptest.NewRequest(http.MethodGet, "http://x/__opencode/inst2/api/session", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	g := got()
	if len(g) != 2 {
		t.Fatalf("upstream saw %d requests, want 2", len(g))
	}
	if g[0].dirQuery != wt1 {
		t.Fatalf("inst1 upstream plain directory = %q, want its own worktree %q", g[0].dirQuery, wt1)
	}
	if g[1].dirQuery != wt2 {
		t.Fatalf("inst2 upstream plain directory = %q, want its own worktree %q", g[1].dirQuery, wt2)
	}
}

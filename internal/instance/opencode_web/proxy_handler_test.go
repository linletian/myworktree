package opencode_web

import (
	"encoding/json"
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

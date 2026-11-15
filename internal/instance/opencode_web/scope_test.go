package opencode_web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestNormalizeDir(t *testing.T) {
	dir := t.TempDir()
	// Canonicalize the base the same way normalizeDir does: on macOS
	// os.TempDir() lives under /var, which is a symlink to /private/var,
	// so EvalSymlinks rewrites the prefix and a raw comparison fails.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"trailing slash", dir + "/", dir},
		{"dot segments", filepath.Join(dir, "a", ".."), dir},
		{"plain", sub, sub},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeDir(tt.in); got != tt.want {
				t.Fatalf("normalizeDir(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizeDirSymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if got := normalizeDir(link); got != normalizeDir(real) {
		t.Fatalf("normalizeDir(symlink) = %q, want %q", got, normalizeDir(real))
	}
}

func TestParseDirectory(t *testing.T) {
	// Header source (no location present), percent-decoded.
	r := httptest.NewRequest(http.MethodPost, "/session", nil)
	r.Header.Set("x-opencode-directory", "/home%2Fuser%2Frepo")
	dir, ok := parseDirectory(r)
	if !ok || dir != "/home/user/repo" {
		t.Fatalf("header parse = (%q, %v), want (/home/user/repo, true)", dir, ok)
	}

	// Query fallback (already decoded by net/url).
	r = httptest.NewRequest(http.MethodGet, "/session?directory=%2Ftmp%2Fother", nil)
	dir, ok = parseDirectory(r)
	if !ok || dir != "/tmp/other" {
		t.Fatalf("query parse = (%q, %v), want (/tmp/other, true)", dir, ok)
	}

	// Header takes precedence over the legacy plain query (no location).
	r = httptest.NewRequest(http.MethodGet, "/session?directory=%2Ftmp%2Fquery", nil)
	r.Header.Set("x-opencode-directory", "/tmp/header")
	dir, _ = parseDirectory(r)
	if dir != "/tmp/header" {
		t.Fatalf("precedence = %q, want /tmp/header", dir)
	}

	// T05-fix1 (R2-02) — location[directory] takes precedence over the
	// header, matching upstream v2.2.7 (Yo(): location[directory] ||
	// x-opencode-directory || cwd; real-service precedence probe:
	// reviewer2/raw/precedence-probe.log — header=wtA+loc=wtB → wtB).
	// The previous "header wins" assertion was the user-arbitrated
	// reversal of that deviation.
	r = httptest.NewRequest(http.MethodGet, "/session?location%5Bdirectory%5D=%2Ftmp%2Floc", nil)
	r.Header.Set("x-opencode-directory", "/tmp/header")
	dir, ok = parseDirectory(r)
	if !ok || dir != "/tmp/loc" {
		t.Fatalf("location vs header precedence = (%q, %v), want (/tmp/loc, true)", dir, ok)
	}

	// T05 — location[directory] alone, percent-decoded once. Brackets may
	// arrive raw or percent-encoded (encodeURIComponent of the param name);
	// both spellings must resolve identically.
	for _, spell := range []string{"location[directory]", "location%5Bdirectory%5D"} {
		r = httptest.NewRequest(http.MethodGet, "/session?"+spell+"=%2Ftmp%2Floc%20a%2Bb", nil)
		dir, ok = parseDirectory(r)
		if !ok || dir != "/tmp/loc a+b" {
			t.Fatalf("location[%s] parse = (%q, %v), want (/tmp/loc a+b, true)", spell, dir, ok)
		}
	}

	// T05 — location[directory] wins over the legacy plain directory query.
	r = httptest.NewRequest(http.MethodGet, "/session?location[directory]=%2Ftmp%2Floc&directory=%2Ftmp%2Flegacy", nil)
	dir, _ = parseDirectory(r)
	if dir != "/tmp/loc" {
		t.Fatalf("location vs legacy precedence = %q, want /tmp/loc", dir)
	}

	// T05 — empty location[directory] falls back to the legacy query.
	r = httptest.NewRequest(http.MethodGet, "/session?location[directory]=&directory=%2Ftmp%2Flegacy", nil)
	dir, ok = parseDirectory(r)
	if !ok || dir != "/tmp/legacy" {
		t.Fatalf("empty-location fallback = (%q, %v), want (/tmp/legacy, true)", dir, ok)
	}

	// T05 — malformed location escape falls through to the legacy query
	// without aborting the request parse.
	r = httptest.NewRequest(http.MethodGet, "/session?location[directory]=%zz&directory=%2Ftmp%2Flegacy", nil)
	dir, ok = parseDirectory(r)
	if !ok || dir != "/tmp/legacy" {
		t.Fatalf("malformed-location fallback = (%q, %v), want (/tmp/legacy, true)", dir, ok)
	}

	// T05 — header with a malformed escape keeps the existing semantics:
	// the raw value is returned with ok=true (unchanged behavior).
	r = httptest.NewRequest(http.MethodGet, "/session", nil)
	r.Header.Set("x-opencode-directory", "%zz")
	dir, ok = parseDirectory(r)
	if !ok || dir != "%zz" {
		t.Fatalf("malformed header = (%q, %v), want (%q, true)", dir, ok, "%zz")
	}

	// No directory: all three sources empty/absent.
	r = httptest.NewRequest(http.MethodGet, "/session?location[directory]=&directory=", nil)
	if _, ok = parseDirectory(r); ok {
		t.Fatal("expected ok=false when all directory sources are empty")
	}
	r = httptest.NewRequest(http.MethodGet, "/session", nil)
	if _, ok = parseDirectory(r); ok {
		t.Fatal("expected ok=false for request without directory")
	}
}

func TestClassify(t *testing.T) {
	wt := t.TempDir()
	sub := filepath.Join(wt, "sandbox")
	other := t.TempDir()

	tests := []struct {
		name         string
		worktree     string
		dir          string
		crossProject bool
		want         Scope
	}{
		{"equal worktree", wt, wt, false, ScopeInScope},
		{"worktree trailing slash", wt, wt + "/", false, ScopeInScope},
		{"subdirectory out of scope", wt, sub, false, ScopeOutOfScope},
		{"other directory out of scope", wt, other, false, ScopeOutOfScope},
		{"empty directory in scope", wt, "", false, ScopeInScope},
		{"empty worktree in scope", "", wt, false, ScopeInScope},
		{"cross project", wt, other, true, ScopeCrossProject},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classify(tt.worktree, tt.dir, tt.crossProject); got != tt.want {
				t.Fatalf("classify(%q, %q, %v) = %q, want %q",
					tt.worktree, tt.dir, tt.crossProject, got, tt.want)
			}
		})
	}
}

func TestScopeTracker(t *testing.T) {
	tr := NewScopeTracker()

	if _, ok := tr.Get("nope"); ok {
		t.Fatal("Get on empty tracker should return ok=false")
	}

	tr.Record("id1", ScopeState{Scope: ScopeOutOfScope, Directory: "/tmp/x"})
	st, ok := tr.Get("id1")
	if !ok || st.Scope != ScopeOutOfScope || st.Directory != "/tmp/x" {
		t.Fatalf("Get(id1) = (%+v, %v)", st, ok)
	}
	if st.At == 0 {
		t.Fatal("expected At to be populated")
	}

	// Concurrent writes/reads must not race.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			tr.Record("id2", ScopeState{Scope: ScopeInScope})
			tr.Get("id2")
		}(i)
	}
	wg.Wait()

	tr.Reset("id1")
	if _, ok := tr.Get("id1"); ok {
		t.Fatal("Get after Reset should return ok=false")
	}

	// nil tracker is safe.
	var nilT *ScopeTracker
	nilT.Record("x", ScopeState{})
	nilT.Reset("x")
}

// TestIsSessionCreateRequest pins the route gate of the batch-2 body
// observation (T06 §8.2 batch 2): ONLY the v2 session.create endpoint is
// body-observed, nothing else — not the per-session subroutes (prompt,
// delete), not /api/location, not the v1 bare /session spelling, not any
// other method.
func TestIsSessionCreateRequest(t *testing.T) {
	yes := [][2]string{
		{http.MethodPost, "/api/session"},
		{http.MethodPost, "/api/session/"}, // trailing slash is the same endpoint
	}
	no := [][2]string{
		{http.MethodPost, "/api/session/ses_123"},
		{http.MethodPost, "/api/session/ses_123/prompt"},
		{http.MethodPost, "/api/session/list"},
		{http.MethodPost, "/session"}, // v1 spelling: out of this batch
		{http.MethodPost, "/api/location"},
		{http.MethodPost, "/api/config"},
		{http.MethodPost, "/api/session/abort"},
		{http.MethodPost, "/session/create"},
		{http.MethodPost, ""},
		{http.MethodPost, "/"},
		{http.MethodGet, "/api/session"},
		{http.MethodGet, "/api/session/"},
		{http.MethodHead, "/api/session"},
		{http.MethodDelete, "/api/session/ses_123"},
		{http.MethodPut, "/api/session"},
		{http.MethodPatch, "/api/session"},
	}
	for _, tt := range yes {
		if !isSessionCreateRequest(tt[0], tt[1]) {
			t.Fatalf("isSessionCreateRequest(%q, %q) = false, want true", tt[0], tt[1])
		}
	}
	for _, tt := range no {
		if isSessionCreateRequest(tt[0], tt[1]) {
			t.Fatalf("isSessionCreateRequest(%q, %q) = true, want false (observation must not extend to other routes)", tt[0], tt[1])
		}
	}
}

// TestParseSessionCreateDirectory covers the pure body reader: it resolves
// ONLY the expected shape — location.directory, a non-empty string — and
// reports ok=false for everything else so the caller falls back to the
// query/header observation instead of inventing an in-scope.
func TestParseSessionCreateDirectory(t *testing.T) {
	valid := []struct {
		body string
		want string
	}{
		{`{"location":{"directory":"/tmp/a"},"prompt":"secret"}`, "/tmp/a"},
		{`{"location":{"directory":"/tmp/a b+c"}}`, "/tmp/a b+c"},
		{`{"location":{"directory":"/tmp/中文","worktree":"/tmp/中文","project":"proj_1"}}`, "/tmp/中文"},
		{`{"title":"t","location":{"directory":"/srv/x"},"messageID":"msg_1"}`, "/srv/x"},
		{" \n\t{\"location\":{\"directory\":\"/tmp/ws\"}}\r\n", "/tmp/ws"},
		{`{"location":{"directory":"/tmp/a","directory":"/tmp/b"}}`, "/tmp/b"}, // last wins (encoding/json)
	}
	for _, tt := range valid {
		if got, ok := parseSessionCreateDirectory([]byte(tt.body)); !ok || got != tt.want {
			t.Fatalf("parseSessionCreateDirectory(%q) = (%q, %v), want (%q, true)", tt.body, got, ok, tt.want)
		}
	}

	invalid := []string{
		``,                                      // empty body
		`{}`,                                    // no location
		`{"title":"t"}`,                         // no location
		`{"location":{}}`,                       // location without directory
		`{"location":null}`,                     // null location
		`{"location":"string"}`,                 // wrong type
		`{"location":{"directory":123}}`,        // wrong type (number)
		`{"location":{"directory":null}}`,       // null directory
		`{"location":{"directory":""}}`,         // empty value: not a resolved directory
		`{"location":{"directory":[]}}`,         // wrong type (array)
		`{"location":"str","prompt":"x"}`,       // wrong type + noise
		`[{"location":{"directory":"/tmp/a"}}]`, // array, not the expected object
		`"just-a-string"`,
		`123`,
		`null`,
		`true`,
		`not json`,
		`{"location":{"directory":"/tmp/a"}`, // truncated object
		`{"location":{"directory":"/tmp/a"}}extra`, // trailing garbage
	}
	for _, body := range invalid {
		if got, ok := parseSessionCreateDirectory([]byte(body)); ok {
			t.Fatalf("parseSessionCreateDirectory(%q) = (%q, true), want ok=false (fall back to query/header)", body, got)
		}
	}

	// The parse is read-only and leaks nothing: the returned value is only
	// the directory, and the input slice is not mutated.
	src := []byte(`{"location":{"directory":"/tmp/a"},"prompt":"secret-prompt"}`)
	before := append([]byte(nil), src...)
	got, ok := parseSessionCreateDirectory(src)
	if !ok || got != "/tmp/a" || strings.Contains(got, "secret") {
		t.Fatalf("parse = (%q, %v), want (/tmp/a, true) with no other body content", got, ok)
	}
	if !bytes.Equal(src, before) {
		t.Fatal("input body was mutated by the parser")
	}
}

// TestObserveCreateSessionDirectory covers the Reader/Close contract of the
// batch-2 observation: the body is consumed for inspection and handed back
// intact and re-readable, exactly once, for every outcome — observed,
// missing field, malformed, oversized, chunked, non-matching route, read
// error. The proxy must never forward a truncated or rewritten body.
func TestObserveCreateSessionDirectory(t *testing.T) {
	other := "/tmp/mw-b2-target"
	newReq := func(method, target, body string) *http.Request {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	t.Run("observed and restorable", func(t *testing.T) {
		sent := `{"location":{"directory":"` + other + `"},"prompt":"secret-prompt"}`
		r := newReq(http.MethodPost, "http://x/api/session", sent)
		dir, ok := observeCreateSessionDirectory(r, "/api/session")
		if !ok || dir != other {
			t.Fatalf("observe = (%q, %v), want (%q, true)", dir, ok, other)
		}
		// Reader semantics restored: fully readable, Close works, and a
		// second read after Close yields the same bytes (the test re-feeds
		// them; the restored body itself is a read-once stream).
		for pass := 1; pass <= 2; pass++ {
			if r.Body == nil {
				t.Fatalf("pass %d: r.Body is nil", pass)
			}
			got, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("pass %d: read restored body: %v", pass, err)
			}
			if !bytes.Equal(got, []byte(sent)) {
				t.Fatalf("pass %d: restored body = %q, want %q", pass, got, sent)
			}
			if err := r.Body.Close(); err != nil {
				t.Fatalf("pass %d: Close: %v", pass, err)
			}
			r.Body = io.NopCloser(bytes.NewReader(got))
		}
	})

	t.Run("not observed falls back without touching the stream", func(t *testing.T) {
		for _, tc := range []struct{ name, method, target, rest, sent string }{
			{"missing directory", http.MethodPost, "http://x/api/session", "/api/session", `{"title":"t"}`},
			{"malformed json", http.MethodPost, "http://x/api/session", "/api/session", `{bad`},
			{"empty body", http.MethodPost, "http://x/api/session", "/api/session", ``},
			{"wrong route", http.MethodPost, "http://x/api/location", "/api/location", `{"location":{"directory":"` + other + `"}}`},
			{"wrong route subpath", http.MethodPost, "http://x/api/session/ses_1/prompt", "/api/session/ses_1/prompt", `{"location":{"directory":"` + other + `"}}`},
			{"v1 route", http.MethodPost, "http://x/session", "/session", `{"location":{"directory":"` + other + `"}}`},
			{"GET on create route", http.MethodGet, "http://x/api/session", "/api/session", `{"location":{"directory":"` + other + `"}}`},
		} {
			r := newReq(tc.method, tc.target, tc.sent)
			if dir, ok := observeCreateSessionDirectory(r, tc.rest); ok {
				t.Fatalf("%s: observe = (%q, true), want ok=false", tc.name, dir)
			}
			got, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("%s: read restored body: %v", tc.name, err)
			}
			if !bytes.Equal(got, []byte(tc.sent)) {
				t.Fatalf("%s: body = %q, want %q", tc.name, got, tc.sent)
			}
		}
	})

	t.Run("oversized body is never truncated", func(t *testing.T) {
		filler := strings.Repeat("y", maxScopeBodyBytes+1024)
		sent := `{"location":{"directory":"` + other + `"},"filler":"` + filler + `"}`
		r := newReq(http.MethodPost, "http://x/api/session", sent)
		if dir, ok := observeCreateSessionDirectory(r, "/api/session"); ok {
			t.Fatalf("oversized body observed (%q, true), want ok=false", dir)
		}
		got, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read restored oversized body: %v", err)
		}
		if !bytes.Equal(got, []byte(sent)) {
			t.Fatalf("oversized body forwarded short: got %d bytes, want %d", len(got), len(sent))
		}
		if err := r.Body.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})

	t.Run("chunked body without a length", func(t *testing.T) {
		sent := `{"location":{"directory":"` + other + `"},"prompt":"secret-prompt"}`
		r := httptest.NewRequest(http.MethodPost, "http://x/api/session", io.Reader(&chunkedReader{rest: []byte(sent)}))
		if r.ContentLength != -1 {
			t.Fatalf("ContentLength = %d, want -1", r.ContentLength)
		}
		dir, ok := observeCreateSessionDirectory(r, "/api/session")
		if !ok || dir != other {
			t.Fatalf("observe = (%q, %v), want (%q, true)", dir, ok, other)
		}
		got, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(got, []byte(sent)) {
			t.Fatalf("restored chunked body = %q err=%v, want %q", got, err, sent)
		}
	})

	t.Run("broken stream is not observed and never panics", func(t *testing.T) {
		prefix := `{"location":{"directory":"` + other + `"}`
		r := httptest.NewRequest(http.MethodPost, "http://x/api/session", io.Reader(&brokenReader{rest: []byte(prefix)}))
		dir, ok := observeCreateSessionDirectory(r, "/api/session")
		if ok {
			t.Fatalf("broken stream observed (%q, true), want ok=false", dir)
		}
		// Whatever was readable before the break stays readable for the
		// upstream (the observation must not swallow bytes silently).
		got, _ := io.ReadAll(r.Body)
		if !bytes.Equal(got, []byte(prefix)) {
			t.Fatalf("broken stream swallowed bytes: got %q, want %q", got, prefix)
		}
	})

	// Close contract (repair1, review R1): io.NopCloser made the restored
	// body unreadable-by-side-effects only — Close became a no-op and the
	// ORIGINAL stream was never closed. Every path that replaces r.Body
	// must delegate Close to the original body; untouched paths must not
	// replace it at all. countingBody proves both by counting on orig.
	t.Run("replaced bodies delegate Close to the original stream", func(t *testing.T) {
		t.Run("fully read", func(t *testing.T) {
			sent := `{"location":{"directory":"` + other + `"},"prompt":"secret-prompt"}`
			orig := &countingBody{src: strings.NewReader(sent)}
			r := httptest.NewRequest(http.MethodPost, "http://x/api/session", orig)
			r.Header.Set("Content-Type", "application/json")
			r.ContentLength = int64(len(sent))
			if dir, ok := observeCreateSessionDirectory(r, "/api/session"); !ok || dir != other {
				t.Fatalf("observe = (%q, %v), want (%q, true)", dir, ok, other)
			}
			assertForwardReadableThenClosed(t, r, orig, sent)
		})
		t.Run("oversized beyond 1MiB", func(t *testing.T) {
			filler := strings.Repeat("y", maxScopeBodyBytes+1024)
			sent := `{"location":{"directory":"` + other + `"},"filler":"` + filler + `"}`
			orig := &countingBody{src: strings.NewReader(sent)}
			r := httptest.NewRequest(http.MethodPost, "http://x/api/session", orig)
			r.Header.Set("Content-Type", "application/json")
			r.ContentLength = int64(len(sent))
			if dir, ok := observeCreateSessionDirectory(r, "/api/session"); ok {
				t.Fatalf("oversized body observed (%q, true), want ok=false", dir)
			}
			assertForwardReadableThenClosed(t, r, orig, sent)
		})
		t.Run("read error", func(t *testing.T) {
			prefix := `{"location":{"directory":"` + other + `"}`
			orig := &countingBody{src: &brokenReader{rest: []byte(prefix)}}
			r := httptest.NewRequest(http.MethodPost, "http://x/api/session", orig)
			r.Header.Set("Content-Type", "application/json")
			if dir, ok := observeCreateSessionDirectory(r, "/api/session"); ok {
				t.Fatalf("broken stream observed (%q, true), want ok=false", dir)
			}
			// Forwarder still gets every byte that arrived before the
			// break, then the original error again — and Close still
			// reaches the original stream.
			got, err := io.ReadAll(r.Body)
			if !bytes.Equal(got, []byte(prefix)) || err == nil {
				t.Fatalf("restored broken stream = %q err=%v, want prefix %q then error", got, err, prefix)
			}
			if err := r.Body.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if orig.closes != 1 {
				t.Fatalf("original body Close count = %d, want 1 (Close must reach the original stream)", orig.closes)
			}
		})
		t.Run("untouched paths keep the original body object", func(t *testing.T) {
			for _, tc := range []struct{ name, method, rest, sent string }{
				{"wrong route", http.MethodPost, "/api/location", `{"location":{"directory":"` + other + `"}}`},
				{"non-create method on create route", http.MethodGet, "/api/session", `{"location":{"directory":"` + other + `"}}`},
				{"declared empty body", http.MethodPost, "/api/session", ``},
			} {
				orig := &countingBody{src: strings.NewReader(tc.sent)}
				r := httptest.NewRequest(tc.method, "http://x"+tc.rest, orig)
				if tc.sent == "" {
					r.ContentLength = 0 // httptest only declares 0 for known reader types
				}
				if r.Body != io.ReadCloser(orig) {
					t.Fatalf("%s: body replaced before observation", tc.name)
				}
				if dir, ok := observeCreateSessionDirectory(r, tc.rest); ok {
					t.Fatalf("%s: observe = (%q, true), want ok=false", tc.name, dir)
				}
				if r.Body != io.ReadCloser(orig) {
					t.Fatalf("%s: untouched path replaced r.Body", tc.name)
				}
				got, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(got, []byte(tc.sent)) {
					t.Fatalf("%s: untouched body = %q err=%v, want %q", tc.name, got, err, tc.sent)
				}
				if err := r.Body.Close(); err != nil || orig.closes != 1 {
					t.Fatalf("%s: Close err=%v orig closes=%d, want nil and 1", tc.name, err, orig.closes)
				}
			}
		})
	})
}

// chunkedReader yields one byte per Read and is a plain io.Reader (no
// WriteTo / length hint), so httptest.NewRequest leaves ContentLength = -1.
type chunkedReader struct{ rest []byte }

func (c *chunkedReader) Read(p []byte) (int, error) {
	if len(c.rest) == 0 {
		return 0, io.EOF
	}
	p[0] = c.rest[0]
	c.rest = c.rest[1:]
	return 1, nil
}

// brokenReader serves its prefix, then fails like a severed connection.
type brokenReader struct{ rest []byte }

func (b *brokenReader) Read(p []byte) (int, error) {
	if len(b.rest) == 0 {
		return 0, errors.New("mw-b2-connection-reset")
	}
	n := copy(p, b.rest)
	b.rest = b.rest[n:]
	return n, nil
}

// countingBody is an io.ReadCloser fixture that counts Close calls on the
// ORIGINAL request body, so tests can prove the restored body delegates
// Close to the original stream instead of io.NopCloser swallowing it
// (repair1, review R1). Reads pass through untouched.
type countingBody struct {
	src    io.Reader
	closes int
}

func (b *countingBody) Read(p []byte) (int, error) { return b.src.Read(p) }

func (b *countingBody) Close() error {
	b.closes++
	return nil
}

// assertForwardReadableThenClosed proves the forwarded-side contract: the
// proxy reads back exactly the bytes the client sent, and one Close on the
// handed-back body reaches the ORIGINAL stream (count must go 0 → 1).
func assertForwardReadableThenClosed(t *testing.T, r *http.Request, orig *countingBody, want string) {
	t.Helper()
	if r.Body == nil {
		t.Fatal("r.Body is nil after observation")
	}
	got, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read forwarded body: %v", err)
	}
	if !bytes.Equal(got, []byte(want)) {
		t.Fatalf("forwarded body = %d bytes, want %d identical to sent", len(got), len(want))
	}
	if err := r.Body.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if orig.closes != 1 {
		t.Fatalf("original body Close count = %d, want 1 (restored body must delegate Close, not swallow it)", orig.closes)
	}
}

// TestScopeTrackerProofLifecycle is batch 4b (T06 §8.1-2): the accepted
// location proof lives in the SAME tracker as the scope state, per instance,
// and it is proxy-internal display-metadata input — it must never reach the
// frontend scope payload, and it must die with Reset like the scope state does.
func TestScopeTrackerProofLifecycle(t *testing.T) {
	tr := NewScopeTracker()

	// Nothing proven yet: no proof, so nothing can be aliased anywhere.
	if p, ok := tr.GetProof("A"); ok || p.ProjectID != "" {
		t.Fatalf("a fresh tracker already has a proof: %+v %v", p, ok)
	}
	if p, ok := tr.GetProof("unknown"); ok || p.SameProject("anything", "/any/dir") {
		t.Fatal("an empty proof matched a project")
	}

	// Per instance, no cross-talk.
	tr.SaveProof("A", InstanceProof{ProjectID: "pA", Directory: "/wtA", Canonical: "/host"})
	tr.SaveProof("B", InstanceProof{ProjectID: "pB", Directory: "/wtB", Canonical: "/host"})
	if p, ok := tr.GetProof("A"); !ok || p.ProjectID != "pA" || p.Directory != "/wtA" || p.Canonical != "/host" {
		t.Fatalf("instance A proof = %+v (%v)", p, ok)
	}
	if p, ok := tr.GetProof("B"); !ok || p.ProjectID != "pB" || p.Directory != "/wtB" {
		t.Fatalf("instance B proof leaked across instances: %+v", p)
	}
	// Refresh replaces (a re-proved directory never keeps the old identity).
	tr.SaveProof("A", InstanceProof{ProjectID: "pA2", Directory: "/wtA", Canonical: "/host2"})
	if p, _ := tr.GetProof("A"); p.ProjectID != "pA2" || p.Canonical != "/host2" || p.At == 0 {
		t.Fatalf("proof not refreshed: %+v", p)
	}

	// SameProject: own worktree and own canonical only.
	p, _ := tr.GetProof("A")
	if !p.SameProject("pA2", "/wtA") || !p.SameProject("pA2", "/host2/") {
		t.Fatalf("same-project must match the worktree and the canonical: %+v", p)
	}
	if p.SameProject("pB", "/wtA") || p.SameProject("pA2", "/wtB") || p.SameProject("pA2", "/host2/sub") {
		t.Fatal("same-project matched another project, another worktree or a subdirectory")
	}

	// Clear on a refused proof, and Reset wipes proof AND scope state together.
	tr.ClearProof("A")
	if _, ok := tr.GetProof("A"); ok {
		t.Fatal("proof survived ClearProof")
	}
	tr.SaveProof("A", InstanceProof{ProjectID: "pA", Directory: "/wtA"})
	tr.Record("A", ScopeState{Scope: ScopeOutOfScope, Directory: "/foreign"})
	tr.Reset("A")
	if _, ok := tr.GetProof("A"); ok {
		t.Fatal("Reset left a proof behind")
	}
	if _, ok := tr.Get("A"); ok {
		t.Fatal("Reset left the scope state behind")
	}
	if p, ok := tr.GetProof("B"); !ok || p.ProjectID != "pB" {
		t.Fatalf("Reset of A destroyed B: %+v %v", p, ok)
	}

	// Frontend contract: the scope payload gains no proof field.
	stB, _ := tr.Get("B")
	b, err := json.Marshal(stB)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"proof", "canonical", "project", "Proof", "Canonical"} {
		if strings.Contains(string(b), forbidden) {
			t.Fatalf("scope payload exposes %q: %s", forbidden, b)
		}
	}

	// nil receiver stays safe (the proxy keeps running without a tracker).
	var nilT *ScopeTracker
	nilT.SaveProof("A", InstanceProof{ProjectID: "p"})
	nilT.ClearProof("A")
	nilT.Reset("A")
	if _, ok := nilT.GetProof("A"); ok {
		t.Fatal("nil tracker reported a proof")
	}
}

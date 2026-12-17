package portal

// T20 (PLAN §2.4, §3 第 1/2/6 条, T20/T32 cards): /api/list is a typed DTO
// with a SERVER-SIDE field whitelist. These tests pin, against a private
// temporary registry and fake credentials only:
//
//   - allowed-keys: self is EXACTLY scope/repo_name/open_port/instance_id/
//     pid/repo_hash/started_at/path/alive; external is EXACTLY
//     scope/repo_name/open_port, with every withheld field ABSENT (never
//     null, "" or masked) and its sensitive marker values absent from the
//     raw body;
//   - the strict parse + content-ID dedup + filename cross-check order,
//     including the duplicate-holder 503 that refuses the whole list;
//   - alive (PID) and open_port (valid port AND live PID AND one successful
//     1 s TCP probe) as separate judgements, with at most one probe per row
//     and ZERO probes for dead-PID / invalid-port rows;
//   - Cache-Control: no-store on every /api/list answer — 200, 401, the
//     unknown-token 503 and the duplicate-holder 503 — set by listHandler
//     BEFORE withAuth, and refusal bodies that name no registered process.
//
// No real config, registry, daemon or browser is touched: every fixture uses
// t.TempDir(), an explicit ClientToken bridge (never the retired
// Config.AuthToken field is gone), and the injectable tcpProbe seam,
// restored through t.Cleanup.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const listFixtureToken = "LIST-SCOPE-TOKEN-0123456789abcdef"

// deadPID is this package's pre-existing "obviously not running" PID (the
// same value portal_test.go pins for isProcessAlive); the fixture asserts
// the verdict instead of trusting it.
const deadPID = 999999

// newListScopePortal builds a fixture Portal on a private registry with a
// fixed ClientToken bridge.
func newListScopePortal(t *testing.T) (*Portal, string) {
	t.Helper()
	dir := t.TempDir()
	p := newTestPortal(Config{
		PortalPort:  12345,
		Host:        "localhost",
		RegistryDir: dir,
		ClientToken: func() (string, uint64, bool) { return listFixtureToken, 1, true },
	})
	if pidAlive(deadPID) {
		t.Fatalf("fixture PID %d unexpectedly looks alive", deadPID)
	}
	return p, dir
}

func writeRegFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// regJSON is the full field set production writes, for the rows that must
// parse; the malformed matrix hands JSON over by hand instead.
func regJSON(id, repo, hash, startedAt, path string, pid, port int) string {
	return fmt.Sprintf(`{"instance_id":%q,"pid":%d,"port":%d,"repo_name":%q,`+
		`"repo_hash":%q,"started_at":%q,"path":%q}`, id, pid, port, repo, hash, startedAt, path)
}

func listGet(t *testing.T, p *Portal, token string) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/list"
	if token != "" {
		target += "?token=" + url.QueryEscape(token)
	}
	rec := httptest.NewRecorder()
	p.listHandler()(rec, httptest.NewRequest("GET", target, nil))
	return rec
}

// listRawDecoded is the response as KEY SETS, which is what the whitelist
// contract is about: a withheld field must be absent, not empty.
type listRawDecoded struct {
	top   map[string]json.RawMessage
	procs []map[string]json.RawMessage
}

func decodeListRaw(t *testing.T, rec *httptest.ResponseRecorder) listRawDecoded {
	t.Helper()
	var out listRawDecoded
	if err := json.Unmarshal(rec.Body.Bytes(), &out.top); err != nil {
		t.Fatalf("top level is not a JSON object: %v (%s)", err, rec.Body.String())
	}
	if err := json.Unmarshal(out.top["processes"], &out.procs); err != nil {
		t.Fatalf("processes is not a JSON array: %v (%s)", err, rec.Body.String())
	}
	return out
}

func keySet(row map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(row))
	for k := range row {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// wantKeys fails with the ACTUAL key set, so a red run shows whether the
// backend added a field or forgot one.
func wantKeys(t *testing.T, row map[string]json.RawMessage, want []string, where string) {
	t.Helper()
	got := keySet(row)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(got, ",") != strings.Join(wantSorted, ",") {
		t.Errorf("%s keys = %v, want exactly %v", where, got, wantSorted)
	}
}

var (
	selfKeys     = []string{"alive", "instance_id", "open_port", "path", "pid", "repo_hash", "repo_name", "scope", "started_at"}
	externalKeys = []string{"open_port", "repo_name", "scope"}
	topKeys      = []string{"is_portal", "portal_port", "processes"}
)

// rowsByRepo indexes decoded rows by repo_name (the only handle an external
// row offers).
func rowsByRepo(procs []map[string]json.RawMessage) map[string]map[string]json.RawMessage {
	out := map[string]map[string]json.RawMessage{}
	for _, row := range procs {
		out[strings.Trim(string(row["repo_name"]), `"`)] = row
	}
	return out
}

func scopeOf(row map[string]json.RawMessage) string {
	return strings.Trim(string(row["scope"]), `"`)
}

// --- probe seam -------------------------------------------------------------

type probeCall struct {
	port    int
	timeout time.Duration
}

// installProbeStub replaces the package tcpProbe seam for one test and
// restores it through t.Cleanup. ok decides the answer; every call is
// recorded, so the matrix counts probes instead of inferring them from
// open_port.
func installProbeStub(t *testing.T, ok func(port int) bool) *[]probeCall {
	t.Helper()
	orig := tcpProbe
	calls := &[]probeCall{}
	tcpProbe = func(port int, timeout time.Duration) error {
		*calls = append(*calls, probeCall{port: port, timeout: timeout})
		if ok != nil && ok(port) {
			return nil
		}
		return fmt.Errorf("stub refused port %d", port)
	}
	t.Cleanup(func() { tcpProbe = orig })
	return calls
}

// --- the whitelist ----------------------------------------------------------

// TestListScopeWhitelistIsTheGoType pins §3 第 1 条 on the SERVED body, not
// on a rendered page: self carries its nine fields with their real values,
// external carries exactly three, and the withheld values (instance id,
// path, hash, started_at) appear nowhere in the raw response.
func TestListScopeWhitelistIsTheGoType(t *testing.T) {
	p, dir := newListScopePortal(t)
	holder := p.instanceID
	other := fixturePortalID()
	// Ports with nothing behind them: this test runs the REAL probe, and a
	// refused dial is exactly the state it wants (entry 0 while the PID is
	// alive), so it must not depend on which ports happen to be free.
	selfPort, extPort := closedPort(t), closedPort(t)

	writeRegFile(t, dir, holder+".json", regJSON(holder, "self-repo", "SELFHASH-1111", "2026-01-01T00:00:00Z", "/tmp/self-path-AAA", os.Getpid(), selfPort))
	writeRegFile(t, dir, other+".json", regJSON(other, "ext-repo", "EXTHASH-SENSITIVE-2222", "2026-02-02T00:00:00Z", "/tmp/ext-path-SENSITIVE-BBB", os.Getpid(), extPort))

	rec := listGet(t, p, listFixtureToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated list: status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	raw := decodeListRaw(t, rec)
	wantKeys(t, raw.top, topKeys, "top level")
	if len(raw.procs) != 2 {
		t.Fatalf("rows = %d, want 2 (%s)", len(raw.procs), rec.Body.String())
	}

	var resp listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("typed decode: %v", err)
	}
	if resp.PortalPort != 12345 {
		t.Errorf("portal_port = %d, want 12345", resp.PortalPort)
	}
	if resp.IsPortal {
		t.Errorf("is_portal = true on a never-started Portal")
	}

	// Row identity comes from scope, the only discriminator the page may use.
	var self, external map[string]json.RawMessage
	for _, row := range raw.procs {
		switch scopeOf(row) {
		case "self":
			if self != nil {
				t.Fatalf("two self rows in one list")
			}
			self = row
		case "external":
			external = row
		default:
			t.Fatalf("scope = %s, want self or external", scopeOf(row))
		}
	}
	if self == nil || external == nil {
		t.Fatalf("self/external rows missing: %s", rec.Body.String())
	}

	wantKeys(t, self, selfKeys, "self row")
	wantKeys(t, external, externalKeys, "external row")

	// Self keeps every detail with its true value, including pid and port.
	for key, wantVal := range map[string]string{
		"instance_id": strconv.Quote(holder),
		"path":        strconv.Quote("/tmp/self-path-AAA"),
		"repo_hash":   strconv.Quote("SELFHASH-1111"),
		"started_at":  strconv.Quote("2026-01-01T00:00:00Z"),
		"repo_name":   strconv.Quote("self-repo"),
		"pid":         strconv.Itoa(os.Getpid()),
		"alive":       "true",
		"scope":       `"self"`,
		// Both fixtures sit on a closed port, so the entry reads 0 while
		// alive stays true — the two judgements are separate.
		"open_port": "0",
	} {
		if got := string(self[key]); got != wantVal {
			t.Errorf("self %s = %s, want %s", key, got, wantVal)
		}
	}

	// External: the withheld NAMES and the withheld VALUES are both gone.
	body := rec.Body.String()
	for _, forbiddenKey := range []string{"instance_id", "pid", "repo_hash", "started_at", "path", "alive", "port", "host", "token", "lease"} {
		if _, present := external[forbiddenKey]; present {
			t.Errorf("external row carries %q: keys=%v", forbiddenKey, keySet(external))
		}
	}
	for _, marker := range []string{other, "/tmp/ext-path-SENSITIVE-BBB", "EXTHASH-SENSITIVE-2222", "2026-02-02T00:00:00Z"} {
		if strings.Contains(body, marker) {
			t.Errorf("raw body leaks external marker %q", marker)
		}
	}
	if scopeOf(external) != "external" {
		t.Errorf("external scope = %s", external["scope"])
	}
	if string(external["repo_name"]) != strconv.Quote("ext-repo") {
		t.Errorf("external repo_name = %s", external["repo_name"])
	}

	// The retired `port` response field must be gone everywhere.
	for _, row := range raw.procs {
		if _, present := row["port"]; present {
			t.Errorf("a row still carries the retired port field: keys=%v", keySet(row))
		}
	}
}

// TestListEmptyRegistryEncodesEmptyArray pins the other half of "no data": an
// empty registry answers [], never null, inside the same typed envelope.
func TestListEmptyRegistryEncodesEmptyArray(t *testing.T) {
	p, _ := newListScopePortal(t)
	rec := listGet(t, p, listFixtureToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"processes":[]`) {
		t.Fatalf("empty registry must encode processes as [], body=%s", rec.Body.String())
	}
}

// TestListSameRepoMultipleProcesses pins §2.4's central sentence: processes of
// the SAME repo other than the holder are external, and exactly one row —
// the holder's own, matched by content instance_id — is self. It also pins
// that a holder whose own row is gone gets no self invented for it, and the
// deterministic order (repo_name, then self before external).
func TestListSameRepoMultipleProcesses(t *testing.T) {
	p, dir := newListScopePortal(t)
	holder := p.instanceID
	sibling := fixturePortalID()
	otherRepo := fixturePortalID()

	writeRegFile(t, dir, holder+".json", regJSON(holder, "one-repo", "H1", "2026-01-01T00:00:00Z", "/p/self", os.Getpid(), 0))
	writeRegFile(t, dir, sibling+".json", regJSON(sibling, "one-repo", "H2", "2026-01-01T00:00:00Z", "/p/sibling", os.Getpid(), 0))
	writeRegFile(t, dir, otherRepo+".json", regJSON(otherRepo, "aaa-repo", "H3", "2026-01-01T00:00:00Z", "/p/other", os.Getpid(), 0))

	rec := listGet(t, p, listFixtureToken)
	raw := decodeListRaw(t, rec)
	if len(raw.procs) != 3 {
		t.Fatalf("rows = %d, want 3 (%s)", len(raw.procs), rec.Body.String())
	}
	names, scopes := []string{}, []string{}
	for _, row := range raw.procs {
		names = append(names, strings.Trim(string(row["repo_name"]), `"`))
		scopes = append(scopes, scopeOf(row))
	}
	selfCount := 0
	for _, s := range scopes {
		if s == "self" {
			selfCount++
		}
	}
	if selfCount != 1 {
		t.Fatalf("self rows = %d, want exactly 1 (scopes=%v)", selfCount, scopes)
	}
	wantNames := []string{"aaa-repo", "one-repo", "one-repo"}
	wantScopes := []string{"external", "self", "external"}
	for i := range wantNames {
		if names[i] != wantNames[i] || scopes[i] != wantScopes[i] {
			t.Fatalf("row %d = (%s,%s), want (%s,%s); names=%v scopes=%v",
				i, names[i], scopes[i], wantNames[i], wantScopes[i], names, scopes)
		}
	}

	// Holder registration gone (crash, Stop, or a hand-edited registry): no
	// self row may be invented out of the sibling that shares the repo.
	if err := os.Remove(filepath.Join(dir, holder+".json")); err != nil {
		t.Fatalf("remove holder registration: %v", err)
	}
	rec = listGet(t, p, listFixtureToken)
	raw = decodeListRaw(t, rec)
	if len(raw.procs) != 2 {
		t.Fatalf("rows after removing the holder row = %d, want 2", len(raw.procs))
	}
	for _, row := range raw.procs {
		if scopeOf(row) == "self" {
			t.Fatalf("a non-holder row became self once the holder row vanished: %v", keySet(row))
		}
		wantKeys(t, row, externalKeys, "row with no holder present")
	}
}

// --- malformed / dedup / filename matrix ------------------------------------

// TestListMalformedDedupAndFilenameMatrix walks the §2.4 decision order:
// parse every field first, count CONTENT ids across every surviving row
// (filename mismatches included), then drop the rows whose file name does
// not match their content. Each case states the external repo_names that
// must survive and how many self rows, so a case fails on the exact row it
// wrongly kept or dropped.
func TestListMalformedDedupAndFilenameMatrix(t *testing.T) {
	alive := os.Getpid()
	cases := []struct {
		name string
		// write drops the case's files; holder is THIS fixture's audience.
		write func(t *testing.T, holder, dir string)
		// wantNames are the external rows that must survive (sorted),
		// wantSelf the self rows, and wantProbes the TCP dials the case may
		// cost — skipped and entry-invalid rows must never dial.
		wantNames  []string
		wantSelf   int
		wantProbes int
	}{
		{
			name: "json-parse-failure",
			write: func(t *testing.T, _, dir string) {
				writeRegFile(t, dir, "broken.json", `{"instance_id": `)
				writeRegFile(t, dir, "array.json", `[{"instance_id":"x"}]`)
				writeRegFile(t, dir, "string.json", `"just a string"`)
				writeRegFile(t, dir, "trailing.json", `{"instance_id":"a"`)
			},
		},
		{
			name: "instance-id-absent-or-wrong-type",
			write: func(t *testing.T, _, dir string) {
				writeRegFile(t, dir, "noid.json", `{"pid":1,"port":40001,"repo_name":"gone"}`)
				writeRegFile(t, dir, "numid.json", `{"instance_id":42,"pid":1,"port":40001,"repo_name":"gone"}`)
				writeRegFile(t, dir, "nullid.json", `{"instance_id":null,"pid":1,"port":40001,"repo_name":"gone"}`)
			},
		},
		{
			name: "instance-id-fails-the-daemon-id-rule",
			write: func(t *testing.T, _, dir string) {
				for name, id := range map[string]string{
					"short.json":   "deadbeef",
					"upper.json":   strings.ToUpper(strings.Repeat("ab", 32)),
					"space.json":   strings.Repeat("ab", 31) + " ",
					"dashes.json":  strings.Repeat("ab", 29) + "-cd",
					"trav.json":    "../../etc/passwd",
					"long.json":    strings.Repeat("ab", 33),
					"nonhex.json":  strings.Repeat("zz", 32),
					"dots.json":    "..",
					"blankid.json": "   ",
				} {
					writeRegFile(t, dir, name, regJSON(id, "gone", "h", "2026-01-01T00:00:00Z", "/p", 1, 40001))
				}
			},
		},
		{
			name: "repo-name-blank-absent-or-wrong-type",
			write: func(t *testing.T, _, dir string) {
				a, b, c := fixturePortalID(), fixturePortalID(), fixturePortalID()
				writeRegFile(t, dir, a+".json", regJSON(a, "   ", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
				writeRegFile(t, dir, b+".json", fmt.Sprintf(`{"instance_id":%q,"pid":%d,"port":40001}`, b, alive))
				writeRegFile(t, dir, c+".json", fmt.Sprintf(`{"instance_id":%q,"pid":%d,"port":40001,"repo_name":404}`, c, alive))
			},
		},
		{
			name: "port-wrong-json-type-skips-the-row",
			write: func(t *testing.T, _, dir string) {
				for _, variant := range []string{"null", `"40001"`, "40001.5", "true", `{"n":40001}`, "[40001]"} {
					id := fixturePortalID()
					writeRegFile(t, dir, id+".json", fmt.Sprintf(
						`{"instance_id":%q,"pid":%d,"port":%s,"repo_name":"port-%s"}`, id, alive, variant, strings.Trim(variant, `"{}[]`)))
				}
			},
		},
		{
			name: "port-absent-or-out-of-range-kept-with-zero-entry",
			write: func(t *testing.T, _, dir string) {
				a, b, c, d := fixturePortalID(), fixturePortalID(), fixturePortalID(), fixturePortalID()
				writeRegFile(t, dir, a+".json", fmt.Sprintf(`{"instance_id":%q,"pid":%d,"repo_name":"port-absent"}`, a, alive))
				writeRegFile(t, dir, b+".json", fmt.Sprintf(`{"instance_id":%q,"pid":%d,"port":0,"repo_name":"port-zero"}`, b, alive))
				writeRegFile(t, dir, c+".json", fmt.Sprintf(`{"instance_id":%q,"pid":%d,"port":-7,"repo_name":"port-negative"}`, c, alive))
				writeRegFile(t, dir, d+".json", fmt.Sprintf(`{"instance_id":%q,"pid":%d,"port":70000,"repo_name":"port-too-big"}`, d, alive))
			},
			wantNames: []string{"port-absent", "port-negative", "port-too-big", "port-zero"},
			// Kept but unusable: the entry rule answers 0 without dialling.
			wantProbes: 0,
		},
		{
			name: "pid-wrong-json-type-skips-the-row",
			write: func(t *testing.T, _, dir string) {
				for _, variant := range []string{`"1"`, "1.5", "[1]", "true", `{"p":1}`} {
					id := fixturePortalID()
					writeRegFile(t, dir, id+".json", fmt.Sprintf(
						`{"instance_id":%q,"pid":%s,"port":40001,"repo_name":"pid-bad"}`, id, variant))
				}
			},
		},
		{
			name: "pid-null-or-absent-kept-as-dead",
			write: func(t *testing.T, _, dir string) {
				a, b := fixturePortalID(), fixturePortalID()
				writeRegFile(t, dir, a+".json", fmt.Sprintf(`{"instance_id":%q,"pid":null,"port":40001,"repo_name":"pid-null"}`, a))
				writeRegFile(t, dir, b+".json", fmt.Sprintf(`{"instance_id":%q,"port":40001,"repo_name":"pid-absent"}`, b))
			},
			wantNames: []string{"pid-absent", "pid-null"},
			// pid 0 / absent reads dead, and a dead PID never dials.
			wantProbes: 0,
		},
		{
			name: "duplicate-external-content-id-skips-every-copy",
			write: func(t *testing.T, _, dir string) {
				twin := fixturePortalID()
				keep := fixturePortalID()
				writeRegFile(t, dir, twin+".json", regJSON(twin, "dup-1", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
				writeRegFile(t, dir, "copy-of-twin.json", regJSON(twin, "dup-2", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
				writeRegFile(t, dir, keep+".json", regJSON(keep, "unique", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
			},
			wantNames: []string{"unique"},
			// Exactly the one surviving row dials; both duplicate copies are
			// dropped before any probe.
			wantProbes: 1,
		},
		{
			name: "duplicate-counted-across-filename-mismatch",
			write: func(t *testing.T, _, dir string) {
				twin := fixturePortalID()
				writeRegFile(t, dir, "wrongname-a.json", regJSON(twin, "dup-1", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
				writeRegFile(t, dir, "wrongname-b.json", regJSON(twin, "dup-2", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
			},
		},
		{
			name: "malformed-row-does-not-create-a-duplicate",
			write: func(t *testing.T, _, dir string) {
				id := fixturePortalID()
				writeRegFile(t, dir, id+".json", regJSON(id, "kept", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
				// Same content id, but blank repo_name → malformed, so it
				// never reaches the dedup count and `kept` survives.
				writeRegFile(t, dir, "junk.json", regJSON(id, "", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
			},
			wantNames:  []string{"kept"},
			wantProbes: 1,
		},
		{
			name: "unique-content-id-but-filename-mismatch",
			write: func(t *testing.T, _, dir string) {
				writeRegFile(t, dir, "nottheid.json", regJSON(fixturePortalID(), "wrong-name", "h", "2026-01-01T00:00:00Z", "/p", alive, 40001))
			},
		},
		{
			name: "ignored-entries-and-portal-status-file",
			write: func(t *testing.T, _, dir string) {
				writeRegFile(t, dir, "portal.json", regJSON(fixturePortalID(), "portal-status", "h", "2026-01-01T00:00:00Z", "/p", alive, 1))
				writeRegFile(t, dir, "note.txt", regJSON(fixturePortalID(), "not-json-ext", "h", "2026-01-01T00:00:00Z", "/p", alive, 1))
				writeRegFile(t, dir, fixturePortalID()+".json.tmp", regJSON(fixturePortalID(), "tmp-file", "h", "2026-01-01T00:00:00Z", "/p", alive, 1))
				if err := os.Mkdir(filepath.Join(dir, "subdir.json"), 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
			},
		},
		{
			name: "holder-row-and-sibling-both-valid",
			write: func(t *testing.T, holder, dir string) {
				writeRegFile(t, dir, holder+".json", regJSON(holder, "self-repo", "h", "2026-01-01T00:00:00Z", "/p", alive, 0))
				writeRegFile(t, dir, fixturePortalID()+".json", regJSON(fixturePortalID(), "ext-repo", "h", "2026-01-01T00:00:00Z", "/p", alive, 0))
			},
			wantNames: nil,
			wantSelf:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A refusing stub makes the probe count observable, and keeps a
			// malformed-file case from dialling a real port by accident.
			calls := installProbeStub(t, func(int) bool { return false })
			p, dir := newListScopePortal(t)
			tc.write(t, p.instanceID, dir)
			rec := listGet(t, p, listFixtureToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d want 200 (%s)", rec.Code, rec.Body.String())
			}
			raw := decodeListRaw(t, rec)
			names := []string{}
			self := 0
			for _, row := range raw.procs {
				if scopeOf(row) == "self" {
					self++
					continue
				}
				names = append(names, strings.Trim(string(row["repo_name"]), `"`))
				wantKeys(t, row, externalKeys, "external row in "+tc.name)
			}
			sort.Strings(names)
			if self != tc.wantSelf {
				t.Errorf("self rows = %d, want %d (rows=%s)", self, tc.wantSelf, rec.Body.String())
			}
			if strings.Join(names, ",") != strings.Join(tc.wantNames, ",") {
				t.Errorf("external rows = %v, want %v (body=%s)", names, tc.wantNames, rec.Body.String())
			}
			if len(*calls) != tc.wantProbes {
				t.Errorf("probe calls = %d (%v), want %d", len(*calls), *calls, tc.wantProbes)
			}
		})
	}
}

// TestListDuplicateHolderIDRefusesTheWholeList pins the one state that turns
// /api/list into a 503: two registration rows whose CONTENT id is this
// holder's. No subset may be returned, the body is static text naming
// nothing, and no-store rides the refusal.
func TestListDuplicateHolderIDRefusesTheWholeList(t *testing.T) {
	p, dir := newListScopePortal(t)
	holder := p.instanceID

	writeRegFile(t, dir, holder+".json", regJSON(holder, "SENSITIVE-HOLDER-REPO", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 0))
	writeRegFile(t, dir, "lookalike.json", regJSON(holder, "SENSITIVE-TWIN-REPO", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 0))
	writeRegFile(t, dir, fixturePortalID()+".json", regJSON(fixturePortalID(), "SENSITIVE-OTHER-REPO", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 0))

	rec := listGet(t, p, listFixtureToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("duplicate holder: status=%d want 503 (%s)", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("duplicate holder 503 Cache-Control = %q, want no-store", cc)
	}
	body := rec.Body.String()
	for _, marker := range []string{"SENSITIVE-HOLDER-REPO", "SENSITIVE-TWIN-REPO", "SENSITIVE-OTHER-REPO", holder, "processes"} {
		if strings.Contains(body, marker) {
			t.Errorf("duplicate holder body leaks %q: %q", marker, body)
		}
	}
	if !strings.Contains(body, "Service unavailable") {
		t.Errorf("duplicate holder body = %q, want the static Service unavailable", body)
	}

	// Unauthenticated in the same state is still the auth refusal (401), and
	// it is no-store too: the duplicate never opens the surface.
	unauth := listGet(t, p, "")
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate holder, no credential: status=%d want 401", unauth.Code)
	}
	if cc := unauth.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("duplicate holder 401 Cache-Control = %q, want no-store", cc)
	}
}

// --- probe matrix -----------------------------------------------------------

// TestListProbeMatrix pins §2.4's entry rules and the probe budget: one probe
// per row at the existing 1 s timeout, and ZERO probes when the PID is dead
// or the port is missing/out of range. alive and open_port are separate
// answers: PID alive + TCP refused is alive=true with open_port=0.
func TestListProbeMatrix(t *testing.T) {
	accepted := map[int]bool{40101: true}
	calls := installProbeStub(t, func(port int) bool { return accepted[port] })

	p, dir := newListScopePortal(t)
	ext := fixturePortalID()
	extDead := fixturePortalID()
	extBadPort := fixturePortalID()

	writeRegFile(t, dir, p.instanceID+".json", regJSON(p.instanceID, "self-alive", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 40101))
	writeRegFile(t, dir, ext+".json", regJSON(ext, "ext-alive-tcp-fail", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 40102))
	writeRegFile(t, dir, extDead+".json", regJSON(extDead, "ext-dead-pid", "h", "2026-01-01T00:00:00Z", "/p", deadPID, 40103))
	writeRegFile(t, dir, extBadPort+".json", regJSON(extBadPort, "ext-bad-port", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 65536))

	rec := listGet(t, p, listFixtureToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	var resp listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("typed decode: %v", err)
	}
	if len(resp.Processes) != 4 {
		t.Fatalf("rows = %d, want 4", len(resp.Processes))
	}

	raw := decodeListRaw(t, rec)
	byName := rowsByRepo(raw.procs)
	self := byName["self-alive"]
	if string(self["open_port"]) != "40101" {
		t.Errorf("self open_port = %s, want 40101 (live PID + accepted probe)", self["open_port"])
	}
	if string(self["alive"]) != "true" {
		t.Errorf("self alive = %s, want true", self["alive"])
	}
	tcpFail := byName["ext-alive-tcp-fail"]
	if string(tcpFail["open_port"]) != "0" {
		t.Errorf("external open_port = %s, want 0 when the probe fails", tcpFail["open_port"])
	}
	if _, present := tcpFail["alive"]; present {
		t.Errorf("external row carries alive: keys=%v", keySet(tcpFail))
	}
	if string(byName["ext-dead-pid"]["open_port"]) != "0" {
		t.Errorf("dead external open_port = %s, want 0", byName["ext-dead-pid"]["open_port"])
	}
	if string(byName["ext-bad-port"]["open_port"]) != "0" {
		t.Errorf("out-of-range external open_port = %s, want 0", byName["ext-bad-port"]["open_port"])
	}

	// Probe budget: only the two live rows with an in-range port dial — the
	// dead PID and the out-of-range port cost nothing — and each dial uses
	// the existing 1 s bound, once per row. The dial ORDER is deliberately
	// not pinned: probing follows registry read order, while the response is
	// sorted, so only the multiset of ports is contractual here.
	wantPorts := []int{40101, 40102}
	if len(*calls) != len(wantPorts) {
		t.Fatalf("probe calls = %d (%v), want exactly %d", len(*calls), *calls, len(wantPorts))
	}
	dialed := make([]int, 0, len(*calls))
	for _, call := range *calls {
		dialed = append(dialed, call.port)
		if call.timeout != tcpProbeTimeout {
			t.Errorf("probe timeout = %v, want the existing tcpProbeTimeout %v", call.timeout, tcpProbeTimeout)
		}
	}
	sort.Ints(dialed)
	sort.Ints(wantPorts)
	for i := range dialed {
		if dialed[i] != wantPorts[i] {
			t.Errorf("dialed ports = %v, want %v", dialed, wantPorts)
			break
		}
	}
	if tcpProbeTimeout != time.Second {
		t.Errorf("tcpProbeTimeout = %v, want the 1 s bound §2.4 keeps", tcpProbeTimeout)
	}
}

// TestListSelfStaleRowKeepsItsDetails pins the stale half of §2.4: a dead
// holder row stays in the list with alive=false and open_port=0, with every
// detail intact, and its PID alone decides (zero probes).
func TestListSelfStaleRowKeepsItsDetails(t *testing.T) {
	calls := installProbeStub(t, func(int) bool { return true })
	p, dir := newListScopePortal(t)
	writeRegFile(t, dir, p.instanceID+".json", regJSON(p.instanceID, "stale-self", "STALEHASH", "2026-01-01T00:00:00Z", "/tmp/stale", deadPID, 40201))

	rec := listGet(t, p, listFixtureToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	raw := decodeListRaw(t, rec)
	if len(raw.procs) != 1 {
		t.Fatalf("rows = %d, want 1", len(raw.procs))
	}
	row := raw.procs[0]
	wantKeys(t, row, selfKeys, "stale self row")
	if string(row["alive"]) != "false" {
		t.Errorf("stale self alive = %s, want false", row["alive"])
	}
	if string(row["open_port"]) != "0" {
		t.Errorf("stale self open_port = %s, want 0", row["open_port"])
	}
	if string(row["path"]) != strconv.Quote("/tmp/stale") || string(row["repo_hash"]) != strconv.Quote("STALEHASH") {
		t.Errorf("stale self lost its details: %v", keySet(row))
	}
	if len(*calls) != 0 {
		t.Errorf("a dead PID cost %d probes, want zero", len(*calls))
	}
}

// TestListRealProbeUsesRealSockets is the no-stub cross-check against real
// loopback sockets: an open port yields its own open_port, a closed one
// yields 0, and each row still costs exactly one dial.
func TestListRealProbeUsesRealSockets(t *testing.T) {
	p, dir := newListScopePortal(t)
	open, closed := openPort(t), closedPort(t)
	writeRegFile(t, dir, p.instanceID+".json", regJSON(p.instanceID, "self-real", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), open))
	other := fixturePortalID()
	writeRegFile(t, dir, other+".json", regJSON(other, "ext-real", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), closed))

	rec := listGet(t, p, listFixtureToken)
	raw := decodeListRaw(t, rec)
	if len(raw.procs) != 2 {
		t.Fatalf("rows = %d, want 2", len(raw.procs))
	}
	byName := rowsByRepo(raw.procs)
	if got := string(byName["self-real"]["open_port"]); got != strconv.Itoa(open) {
		t.Errorf("self open_port = %s, want the real open port %d", got, open)
	}
	if got := string(byName["ext-real"]["open_port"]); got != "0" {
		t.Errorf("external open_port = %s, want 0 for a closed port", got)
	}
}

// --- no-store coverage ------------------------------------------------------

// TestListNoStoreCoversEveryAnswer pins §2.4's header rule on the route
// entry, not on handleList: 200, 401, the unknown-token 503 and the
// duplicate-holder 503 all come from listHandler, so the header is set
// before any early return, and no refusal names a registered process.
func TestListNoStoreCoversEveryAnswer(t *testing.T) {
	centre := &dynCentre{token: listFixtureToken, loadOK: true}
	dir := t.TempDir()
	p := newTestPortal(Config{
		PortalPort:  12346,
		Host:        "localhost",
		RegistryDir: dir,
		ClientToken: centre.source(),
	})
	writeRegFile(t, dir, p.instanceID+".json", regJSON(p.instanceID, "SENSITIVE-LISTED-REPO", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 0))

	check := func(where string, rec *httptest.ResponseRecorder, code int) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: status=%d want %d (%s)", where, rec.Code, code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", where, cc)
		}
		// Only the REFUSALS owe an empty body: the 200 answer of PLAN §2.4
		// does name the holder's own repo, so the marker check would prove
		// nothing there — §3 第 1/2 条 scope it to what an unauthenticated
		// or failed request may learn.
		if code == http.StatusOK {
			return
		}
		if strings.Contains(rec.Body.String(), "SENSITIVE-LISTED-REPO") || strings.Contains(rec.Body.String(), "SENSITIVE-TWIN-REPO") {
			t.Errorf("%s: refusal body names a registered process: %q", where, rec.Body.String())
		}
	}

	check("200", listGet(t, p, listFixtureToken), http.StatusOK)
	check("401 wrong credential", listGet(t, p, "WRONG-TOKEN-9999"), http.StatusUnauthorized)
	check("401 no credential", listGet(t, p, ""), http.StatusUnauthorized)

	centre.setLoadOK(false)
	check("503 unknown token state", listGet(t, p, listFixtureToken), http.StatusServiceUnavailable)
	centre.setLoadOK(true)

	// The same answers through the ROUTE the server registers, which is what
	// proves newServer wires listHandler rather than the bare handler.
	srv := p.newServer()
	route := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/list?token="+url.QueryEscape(token), nil)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)
		return rec
	}
	check("route 200", route(listFixtureToken), http.StatusOK)
	check("route 401", route("WRONG-TOKEN-9999"), http.StatusUnauthorized)

	// Duplicate holder through the route as well: 503 + no-store + no names.
	writeRegFile(t, dir, "twin.json", regJSON(p.instanceID, "SENSITIVE-TWIN-REPO", "h", "2026-01-01T00:00:00Z", "/p", os.Getpid(), 0))
	check("route duplicate-holder 503", route(listFixtureToken), http.StatusServiceUnavailable)
}

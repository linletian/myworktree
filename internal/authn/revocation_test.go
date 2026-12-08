package authn

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"myworktree/internal/config"
)

// All tokens in this file are fake literals used only as in-memory fixtures.
// No test here constructs, reads or references a real user configuration path,
// and no assertion helper prints a token value.

// scriptLoader replays a fixed sequence of (token, error) outcomes and fails
// the test if it is called more often than the script provides.
func scriptLoader(t *testing.T, steps ...outcome) Loader {
	t.Helper()
	i := 0
	return func() (string, error) {
		t.Helper()
		if i >= len(steps) {
			t.Fatalf("scriptLoader called %d times, script has %d steps", i+1, len(steps))
		}
		s := steps[i]
		i++
		return s.token, s.err
	}
}

type outcome struct {
	token     string
	err       error
	nilLoader bool
}

func okStep(token string) outcome { return outcome{token: token} }

func errStep(err error) outcome { return outcome{err: err} }

var (
	errRead = errors.New("authn-test: simulated read failure")
	errJSON = errors.New("authn-test: simulated parse failure")
)

// expectGen asserts the generation outcome of one Refresh against the
// generation observed before it, and validates the snapshot fields that the
// §2.1 matrix cares about without printing any token value.
func expectGen(t *testing.T, r *Revocation, load Loader, prevGen uint64, wantGen uint64, wantBumped, wantOK bool) ApplyResult {
	t.Helper()
	res := r.Refresh(load)
	if res.OK != wantOK {
		t.Errorf("OK = %v, want %v", res.OK, wantOK)
	}
	if res.Bumped != wantBumped {
		t.Errorf("Bumped = %v, want %v (gen %d -> %d)", res.Bumped, wantBumped, res.PrevGen, res.Gen)
	}
	if res.PrevGen != prevGen {
		t.Errorf("PrevGen = %d, want %d", res.PrevGen, prevGen)
	}
	if res.Gen != wantGen {
		t.Errorf("Gen = %d, want %d", res.Gen, wantGen)
	}
	if !wantOK && !errors.Is(res.Err, errRead) && !errors.Is(res.Err, errJSON) && !errors.Is(res.Err, ErrNoLoader) {
		t.Errorf("unclassified load error: %v", res.Err)
	}
	snap := r.Snapshot()
	if snap.AuthGen != wantGen {
		t.Errorf("Snapshot().AuthGen = %d, want %d", snap.AuthGen, wantGen)
	}
	if snap.LastLoadOK != wantOK {
		t.Errorf("Snapshot().LastLoadOK = %v, want %v", snap.LastLoadOK, wantOK)
	}
	if wantOK && snap.LastLoadErr != nil {
		t.Errorf("Snapshot().LastLoadErr set after success: %v", snap.LastLoadErr)
	}
	if !wantOK && snap.LastLoadErr == nil {
		t.Error("Snapshot().LastLoadErr nil after failure")
	}
	return res
}

// TestInitEstablishesBaselineWithoutFalseChange covers PLAN §5.A 第 3 条 and
// the §6.1 row "初始化无误撤销": the first successful load only records a
// baseline at generation 0 and never reports a bump.
func TestInitEstablishesBaselineWithoutFalseChange(t *testing.T) {
	cases := []struct {
		name          string
		first         outcome
		wantEmpty     bool
		wantLoadOK    bool
		wantBaselined bool
	}{
		{name: "first non-empty", first: okStep("tok-initial"), wantEmpty: false, wantLoadOK: true, wantBaselined: true},
		{name: "first empty", first: okStep(""), wantEmpty: true, wantLoadOK: true, wantBaselined: true},
		{name: "first whitespace only", first: okStep("   "), wantEmpty: true, wantLoadOK: true, wantBaselined: true},
		{name: "first read error", first: errStep(errRead), wantLoadOK: false, wantBaselined: false},
		{name: "first parse error", first: errStep(errJSON), wantLoadOK: false, wantBaselined: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			res := r.Refresh(scriptLoader(t, tc.first))
			if res.Initialized != tc.wantBaselined {
				t.Errorf("Initialized = %v, want %v", res.Initialized, tc.wantBaselined)
			}
			if res.Bumped {
				t.Error("initialization must never bump the generation")
			}
			if res.OK != tc.wantLoadOK {
				t.Errorf("OK = %v, want %v", res.OK, tc.wantLoadOK)
			}
			if res.Gen != 0 || res.PrevGen != 0 {
				t.Errorf("gen = %d->%d, want 0->0 on initialization", res.PrevGen, res.Gen)
			}
			snap := r.Snapshot()
			if snap.BaselineSet != tc.wantBaselined {
				t.Errorf("BaselineSet = %v, want %v", snap.BaselineSet, tc.wantBaselined)
			}
			if snap.AuthGen != 0 {
				t.Errorf("AuthGen = %d, want 0", snap.AuthGen)
			}
			if snap.LastLoadOK != tc.wantLoadOK {
				t.Errorf("LastLoadOK = %v, want %v", snap.LastLoadOK, tc.wantLoadOK)
			}
			if res.OK {
				if res.Empty != tc.wantEmpty {
					t.Errorf("Empty = %v, want %v", res.Empty, tc.wantEmpty)
				}
				if snap.Token != tc.first.token {
					t.Errorf("baseline token not recorded (len %d, want len %d)", len(snap.Token), len(tc.first.token))
				}
			} else {
				if !errors.Is(res.Err, tc.first.err) {
					t.Errorf("Err = %v, want %v", res.Err, tc.first.err)
				}
				if snap.Token != "" {
					t.Error("a failed very first load must not record a token")
				}
			}
		})
	}
}

// TestSuccessValueMatrix is the PLAN §2.1 translation table for the
// generation rule, including the whitespace corner cases from §6.1:
// emptiness uses TrimSpace, while the change comparison is exact bytes.
func TestSuccessValueMatrix(t *testing.T) {
	cases := []struct {
		name      string
		prev      string
		next      string
		wantDelta uint64
		wantEmpty bool
	}{
		{"token unchanged", "tok-alpha", "tok-alpha", 0, false},
		{"empty unchanged", "", "", 0, true},
		{"whitespace unchanged", "  ", "  ", 0, true},
		{"non-empty to different non-empty", "tok-alpha", "tok-beta", 1, false},
		{"non-empty to empty", "tok-alpha", "", 1, true},
		{"empty to non-empty", "", "tok-alpha", 1, false},
		{"empty to whitespace", "", "   ", 1, true},
		{"whitespace to empty", "   ", "", 1, true},
		{"different whitespace only", "  ", " ", 1, true},
		{"leading whitespace differs", " tok", "tok", 1, false},
		{"trailing whitespace differs", "tok", "tok ", 1, false},
		{"case differs", "Tok", "tok", 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			if res := r.Refresh(scriptLoader(t, okStep(tc.prev))); !res.OK || res.Bumped || res.Gen != 0 {
				t.Fatalf("baseline setup failed: %+v", res)
			}
			res := expectGen(t, r, scriptLoader(t, okStep(tc.next)), 0, tc.wantDelta, tc.wantDelta == 1, true)
			if res.Initialized {
				t.Error("a second load is not an initialization")
			}
			if res.Empty != tc.wantEmpty {
				t.Errorf("Empty = %v, want %v", res.Empty, tc.wantEmpty)
			}
			if got := r.Snapshot().Token; got != tc.next {
				t.Errorf("snapshot token not updated to newest successful raw value (len %d, want len %d)", len(got), len(tc.next))
			}
		})
	}
}

// TestDualCasesBlankVsTrimmed states the §6.1 dual cases as their own tests
// so a regression cannot hide behind the shared table above.
func TestDualCasesBlankVsTrimmed(t *testing.T) {
	t.Run("empty vs whitespace both trim-empty but raw differs", func(t *testing.T) {
		if !IsTokenEmpty("") || !IsTokenEmpty("  ") {
			t.Fatal("both fixtures must be TrimSpace-empty")
		}
		r := New()
		r.Refresh(scriptLoader(t, okStep("")))
		expectGen(t, r, scriptLoader(t, okStep("  ")), 0, 1, true, true)
	})

	t.Run("trimmed-equal non-empty raw differs", func(t *testing.T) {
		if IsTokenEmpty(" abc") || IsTokenEmpty("abc") {
			t.Fatal("both fixtures must be TrimSpace-non-empty")
		}
		if strings.TrimSpace(" abc") != strings.TrimSpace("abc") {
			t.Fatal("fixtures must be equal after TrimSpace")
		}
		r := New()
		r.Refresh(scriptLoader(t, okStep(" abc")))
		expectGen(t, r, scriptLoader(t, okStep("abc")), 0, 1, true, true)
	})
}

// TestLoadErrorKeepsLastSuccessfulState covers the §2.1 failure row: read and
// parse errors never bump the generation and never evict the last successful
// token, because "not known" must not become "revoked".
func TestLoadErrorKeepsLastSuccessfulState(t *testing.T) {
	r := New()
	r.Refresh(scriptLoader(t, okStep("tok-steady")))

	for _, err := range []error{errRead, errJSON, ErrNoLoader} {
		t.Run(err.Error(), func(t *testing.T) {
			var load Loader
			switch err {
			case ErrNoLoader:
				load = nil
			default:
				load = scriptLoader(t, errStep(err))
			}
			res := expectGen(t, r, load, 0, 0, false, false)
			if !errors.Is(res.Err, err) {
				t.Errorf("Err = %v, want %v", res.Err, err)
			}
			if snap := r.Snapshot(); snap.Token != "tok-steady" {
				t.Error("last successful token must survive a failed load")
			}
		})
	}
}

// TestErrorThenSuccessMatrix covers the follow-up rows: after a failure a
// reload of the same value stays flat, while a different value bumps once.
func TestErrorThenSuccessMatrix(t *testing.T) {
	cases := []struct {
		name      string
		baseline  string
		reloaded  string
		wantDelta uint64
	}{
		{"error then same non-empty", "tok-one", "tok-one", 0},
		{"error then different non-empty", "tok-one", "tok-two", 1},
		{"error then empty", "tok-one", "", 1},
		{"error after empty then same empty", "", "", 0},
		{"error after empty then non-empty", "", "tok-one", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			r.Refresh(scriptLoader(t, okStep(tc.baseline)))
			expectGen(t, r, scriptLoader(t, errStep(errRead)), 0, 0, false, false)
			expectGen(t, r, scriptLoader(t, errStep(errJSON)), 0, 0, false, false)
			res := expectGen(t, r, scriptLoader(t, okStep(tc.reloaded)), 0, tc.wantDelta, tc.wantDelta == 1, true)
			if res.Initialized {
				t.Error("reload after errors is not an initialization")
			}
		})
	}
}

// TestLongMixedSequence walks a long alternating success/error history and
// asserts the cumulative generation at every step.
func TestLongMixedSequence(t *testing.T) {
	steps := []outcome{
		okStep("tok-A"),  // gen 0 baseline
		okStep("tok-A"),  // +0 same
		errStep(errRead), // +0
		errStep(errJSON), // +0
		okStep("tok-A"),  // +0 still same as last success
		okStep("tok-B"),  // +1
		okStep(""),       // +1 non-empty -> empty
		errStep(errRead), // +0
		okStep(""),       // +0
		okStep(" "),      // +1 raw differs
		okStep("tok-C"),  // +1
		nilLoaderStep(),  // +0 unknown
		okStep("tok-C "), // +1 trailing space
		okStep("tok-C "), // +0
		errStep(errJSON), // +0
		okStep(""),       // +1
		okStep("tok-D"),  // +1
	}
	wantGen := []uint64{0, 0, 0, 0, 0, 1, 2, 2, 2, 3, 4, 4, 5, 5, 5, 6, 7}

	r := New()
	if len(steps) != len(wantGen) {
		t.Fatalf("fixture length mismatch: %d steps, %d expectations", len(steps), len(wantGen))
	}
	prev := uint64(0)
	for i, st := range steps {
		var load Loader
		if st.nilLoader {
			load = nil
		} else {
			load = scriptLoader(t, st)
		}
		res := r.Refresh(load)
		if res.Gen != wantGen[i] {
			t.Fatalf("step %d: Gen = %d, want %d (prev %d)", i, res.Gen, wantGen[i], prev)
		}
		if res.PrevGen != prev {
			t.Fatalf("step %d: PrevGen = %d, want %d", i, res.PrevGen, prev)
		}
		if want := res.OK && res.Gen > prev; res.Bumped != want {
			t.Fatalf("step %d: Bumped = %v, want %v", i, res.Bumped, want)
		}
		prev = res.Gen
	}
	if snap := r.Snapshot(); snap.AuthGen != prev || snap.AuthGen != 7 || !snap.LastLoadOK {
		t.Errorf("final snapshot gen/ok = %d/%v, want 7/true", snap.AuthGen, snap.LastLoadOK)
	}
}

func nilLoaderStep() outcome { return outcome{nilLoader: true} }

// assertSameState compares two state values field by field. The lastLoadErr
// field holds an error interface, so it is compared with errors.Is semantics
// rather than interface equality. No failure message ever prints a token
// value; only lengths are reported.
func assertSameState(t *testing.T, got, want state, msg string) {
	t.Helper()
	if got.token != want.token {
		t.Errorf("%s: token changed (len %d, want len %d)", msg, len(got.token), len(want.token))
	}
	if got.authGen != want.authGen {
		t.Errorf("%s: authGen = %d, want %d", msg, got.authGen, want.authGen)
	}
	if got.baselineSet != want.baselineSet {
		t.Errorf("%s: baselineSet = %v, want %v", msg, got.baselineSet, want.baselineSet)
	}
	if got.lastLoadOK != want.lastLoadOK {
		t.Errorf("%s: lastLoadOK = %v, want %v", msg, got.lastLoadOK, want.lastLoadOK)
	}
	switch {
	case want.lastLoadErr == nil && got.lastLoadErr != nil:
		t.Errorf("%s: lastLoadErr unexpectedly set: %v", msg, got.lastLoadErr)
	case want.lastLoadErr != nil && !errors.Is(got.lastLoadErr, want.lastLoadErr):
		t.Errorf("%s: lastLoadErr does not match the expected error", msg)
	}
}

// TestApplyLoadResultIsPure guards the §5.A 第 2 条 requirement that the
// transition itself carries no hidden state or normalisation.
func TestApplyLoadResultIsPure(t *testing.T) {
	prev := state{token: "tok-base", authGen: 4, baselineSet: true, lastLoadOK: false, lastLoadErr: errRead}

	next, res := applyLoadResult(prev, "tok-base", nil)
	assertSameState(t, prev, state{token: "tok-base", authGen: 4, baselineSet: true, lastLoadOK: false, lastLoadErr: errRead},
		"applyLoadResult mutated its input state")
	if next.authGen != 4 || res.Bumped || !res.OK || res.Initialized {
		t.Errorf("same value must be a no-op bump-wise: %+v", res)
	}
	if !next.lastLoadOK || next.lastLoadErr != nil {
		t.Error("success must clear the recorded load error")
	}
	if next.token != "tok-base" {
		t.Error("token must be retained on an unchanged value")
	}

	again, resAgain := applyLoadResult(prev, "tok-new", nil)
	if again.authGen != 5 || !resAgain.Bumped || resAgain.PrevGen != 4 || resAgain.Gen != 5 {
		t.Errorf("different value must bump exactly once: %+v", resAgain)
	}
	if next.authGen != 4 {
		t.Error("a second apply must not retroactively change the first result")
	}

	errNext, errRes := applyLoadResult(prev, "", errRead)
	assertSameState(t, errNext, prev, "a failed load must freeze token and generation")
	if errRes.OK || errRes.Bumped || errRes.Gen != 4 || errRes.PrevGen != 4 || errRes.Empty {
		t.Errorf("failed load result wrong: %+v", errRes)
	}
	if !errors.Is(errRes.Err, errRead) {
		t.Errorf("failed load must carry the loader error: %v", errRes.Err)
	}
}

// TestConfigLoaderProjectionStaysOffTheFilesystem checks the production seam
// shape without performing any file I/O: config.Load semantics (missing file
// is a successful empty load, other errors propagate) are preserved verbatim.
func TestConfigLoaderProjectionStaysOffTheFilesystem(t *testing.T) {
	if ConfigLoader() == nil {
		t.Fatal("ConfigLoader must return a usable loader")
	}

	cases := []struct {
		name    string
		cfg     *config.GlobalConfig
		inErr   error
		wantTok string
		wantErr error
	}{
		{name: "missing file is success with empty token", cfg: &config.GlobalConfig{}, wantTok: ""},
		{name: "token preserved raw", cfg: &config.GlobalConfig{AuthToken: " tok-raw "}, wantTok: " tok-raw "},
		{name: "nil config is empty", cfg: nil, wantTok: ""},
		{name: "read error propagates", cfg: &config.GlobalConfig{}, inErr: errRead, wantTok: "", wantErr: errRead},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok, err := authTokenFromConfig(tc.cfg, tc.inErr)
			if tok != tc.wantTok {
				t.Errorf("token length %d, want %d", len(tok), len(tc.wantTok))
			}
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

// TestNothingButSnapshotCarriesTokenValue supports §2.2 第 8 条: only the
// snapshot is allowed to hold the credential; results and errors must stay
// free of it.
func TestNothingButSnapshotCarriesTokenValue(t *testing.T) {
	const secret = "tok-secret-value-9f3a"
	r := New()
	if res := r.Refresh(scriptLoader(t, okStep(secret))); carriesToken(res, secret) {
		t.Error("ApplyResult must not carry the token value")
	}
	r.Refresh(scriptLoader(t, okStep(secret+"-rotated")))
	r.Refresh(scriptLoader(t, errStep(errRead)))
	if res := r.Refresh(scriptLoader(t, errStep(errJSON))); carriesToken(res, secret) {
		t.Error("failed ApplyResult must not carry the token value")
	}
	if s := fmt.Sprint(r.Snapshot().LastLoadErr); strings.Contains(s, secret) {
		t.Error("recorded load error must not carry the token value")
	}
	if got := r.Snapshot().Token; got == secret {
		t.Error("a rotated token should have replaced the baseline")
	}
}

func carriesToken(res ApplyResult, secret string) bool {
	return strings.Contains(fmt.Sprintf("%+v", res), secret)
}

// TestConfigLoaderProductionWiringOnTempDir exercises the production seam
// ConfigLoader end to end. config.SetPathForTest redirects the config path
// that config.Load reads to a fresh t.TempDir(), so the real user
// configuration file is never touched, and the redirect is restored via
// t.Cleanup. The subtests run sequentially on purpose because the redirect is
// package level state, so this test must not call t.Parallel.
func TestConfigLoaderProductionWiringOnTempDir(t *testing.T) {
	const rawToken = "  tok-edge-raw\t"

	cases := []struct {
		name        string
		fileContent *string
		wantToken   *string
		wantErr     bool
	}{
		{
			name:        "missing file loads an empty token successfully",
			fileContent: nil,
			wantToken:   nil,
		},
		{
			name:        "corrupt json is a load error, not an empty token",
			fileContent: strPtr("{not json"),
			wantErr:     true,
		},
		{
			name:        "valid file yields the raw token without trimming",
			fileContent: strPtr(`{"auth_token":"  tok-edge-raw\t"}`),
			wantToken:   strPtr(rawToken),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "auth.json")
			if tc.fileContent != nil {
				if err := os.WriteFile(path, []byte(*tc.fileContent), 0o600); err != nil {
					t.Fatalf("setup: write failed: %v", err)
				}
			}
			t.Cleanup(config.SetPathForTest(func() (string, error) { return path, nil }))

			tok, err := ConfigLoader()()

			switch {
			case tc.wantErr:
				if err == nil {
					t.Fatal("corrupt config must surface an error")
				}
				if tok != "" {
					t.Errorf("a failed load must yield no token (len %d)", len(tok))
				}
				if strings.Contains(err.Error(), "tok-edge-raw") {
					t.Error("load error must not echo the token value")
				}
			case tc.wantToken == nil:
				if err != nil {
					t.Fatalf("a missing config file is a successful empty load: %v", err)
				}
				if tok != "" || !IsTokenEmpty(tok) {
					t.Error("missing file must load the empty token")
				}
			default:
				if err != nil {
					t.Fatalf("valid config must load: %v", err)
				}
				if tok != *tc.wantToken {
					t.Errorf("raw token must arrive untrimmed: len %d, want len %d", len(tok), len(*tc.wantToken))
				}
				if IsTokenEmpty(tok) {
					t.Error("fixture token is non-empty after TrimSpace")
				}
			}

			// Same loader, wired through the state machine: a missing file is a
			// successful empty baseline, a parse error stays "unknown".
			res := New().Refresh(ConfigLoader())
			if res.OK == tc.wantErr {
				t.Errorf("Refresh OK = %v, want %v", res.OK, !tc.wantErr)
			}
			if res.Gen != 0 || res.Bumped || res.PrevGen != 0 {
				t.Errorf("gen = %d->%d bumped=%v, want 0->0 bumped=false", res.PrevGen, res.Gen, res.Bumped)
			}
			if res.OK && !res.Initialized {
				t.Error("a first successful Refresh must initialize the baseline")
			}
			if !res.OK && res.Initialized {
				t.Error("a failed load must not initialize the baseline")
			}
		})
	}
}

func strPtr(s string) *string { return &s }

package authn

// Direct tests for the production per-process Loader (T11). Every case runs
// against config.SetProcessAuthConfigDirForTest redirected to a fresh
// t.TempDir(), so the real user configuration directory is never read or
// written, and every token below is an obvious fake fixture. Assertion
// failures report lengths and sentinels only — never token values. The
// redirect is package-level state, so these tests must not call t.Parallel
// (nothing in this package does).

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"myworktree/internal/config"
)

// Fake daemon IDs in the exact mint format (64 lowercase hex chars).
const (
	fakeDaemonA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fakeDaemonB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// processAuthSandbox points the per-process auth store at a fresh temp dir
// and creates the 0700 myworktree/auth directory the loader requires. It
// returns the auth dir path.
func processAuthSandbox(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Cleanup(config.SetProcessAuthConfigDirForTest(func() (string, error) { return base, nil }))
	authDir := filepath.Join(base, "myworktree", "auth")
	if err := os.MkdirAll(filepath.Dir(authDir), 0o700); err != nil {
		t.Fatalf("sandbox setup: %v", err)
	}
	if err := os.Mkdir(authDir, 0o700); err != nil {
		t.Fatalf("sandbox setup: %v", err)
	}
	// Re-assert the mode: Mkdir honours the process umask on some systems.
	if err := os.Chmod(authDir, 0o700); err != nil {
		t.Fatalf("sandbox setup: %v", err)
	}
	return authDir
}

// writeProcessToken writes <authDir>/<daemonID>.json as a strict 0600
// {"auth_token":...} document with the token JSON-escaped, so any raw token
// (whitespace, quotes, Unicode) round-trips verbatim through the loader.
func writeProcessToken(t *testing.T, authDir, daemonID, token string) {
	t.Helper()
	data, err := json.Marshal(map[string]string{"auth_token": token})
	if err != nil {
		t.Fatalf("fixture marshal: %v", err)
	}
	path := filepath.Join(authDir, daemonID+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("fixture write: %v", err)
	}
	// WriteFile keeps a pre-existing file's mode; assert the exact 0600.
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("fixture chmod: %v", err)
	}
}

// TestProcessConfigLoaderRawTokenIntoSnapshot covers contract 1: a legal
// non-empty raw token with leading/trailing whitespace, quotes and Unicode
// arrives at Snapshot.Token verbatim through Revocation.Refresh.
func TestProcessConfigLoaderRawTokenIntoSnapshot(t *testing.T) {
	authDir := processAuthSandbox(t)
	const raw = " \t\"tok-proc-raw\" 日本語é \\ \n trailing "
	writeProcessToken(t, authDir, fakeDaemonA, raw)

	r := New()
	res := r.Refresh(ProcessConfigLoader(fakeDaemonA))
	if !res.OK || !res.Initialized || res.Bumped || res.Gen != 0 {
		t.Fatalf("first Refresh: %+v, want OK initialized gen 0", res)
	}
	snap := r.Snapshot()
	if snap.Token != raw {
		t.Errorf("snapshot token != raw file value (len %d, want len %d)", len(snap.Token), len(raw))
	}
	if IsTokenEmpty(snap.Token) {
		t.Error("fixture token must not be empty after TrimSpace")
	}

	// The bare loader projects the same value with a nil error.
	tok, err := ProcessConfigLoader(fakeDaemonA)()
	if err != nil {
		t.Fatalf("valid file must load: %v", err)
	}
	if tok != raw {
		t.Errorf("loader token != raw file value (len %d, want len %d)", len(tok), len(raw))
	}
}

// TestProcessConfigLoaderGenerationMatrix covers contract 2 driven entirely
// through the file-backed loader: same value does not bump, A->B bumps,
// empty->non-empty and non-empty->empty bump, empty->empty does not.
func TestProcessConfigLoaderGenerationMatrix(t *testing.T) {
	authDir := processAuthSandbox(t)
	const tokOne = "tok-proc-matrix-one"
	const tokTwo = "tok-proc-matrix-two"

	load := ProcessConfigLoader(fakeDaemonA)
	r := New()

	writeProcessToken(t, authDir, fakeDaemonA, tokOne)
	if res := r.Refresh(load); !res.Initialized || res.Bumped || res.Gen != 0 {
		t.Fatalf("baseline: %+v", res)
	}

	writeProcessToken(t, authDir, fakeDaemonA, tokOne)
	expectGen(t, r, load, 0, 0, false, true) // same value: no bump

	writeProcessToken(t, authDir, fakeDaemonA, tokTwo)
	expectGen(t, r, load, 0, 1, true, true) // A -> B: bump

	writeProcessToken(t, authDir, fakeDaemonA, "")
	expectGen(t, r, load, 1, 2, true, true) // non-empty -> empty: bump

	writeProcessToken(t, authDir, fakeDaemonA, "")
	expectGen(t, r, load, 2, 2, false, true) // empty -> empty: no bump

	writeProcessToken(t, authDir, fakeDaemonA, tokOne)
	expectGen(t, r, load, 2, 3, true, true) // empty -> non-empty: bump

	if snap := r.Snapshot(); snap.Token != tokOne || snap.AuthGen != 3 {
		t.Errorf("final state wrong: gen=%d tokenLen=%d", snap.AuthGen, len(snap.Token))
	}
}

// TestProcessConfigLoaderErrorsFreezeState covers contract 3: missing file,
// damaged JSON, over-permissive file and over-permissive directory each
// return config's classified error, freeze the previous token and authGen,
// and leave LastLoadOK=false; a later good load recovers. The loader never
// repairs permissions or recreates files.
func TestProcessConfigLoaderErrorsFreezeState(t *testing.T) {
	authDir := processAuthSandbox(t)
	const frozen = "tok-proc-frozen-9f3a"
	writeProcessToken(t, authDir, fakeDaemonA, frozen)

	load := ProcessConfigLoader(fakeDaemonA)
	r := New()
	if res := r.Refresh(load); !res.Initialized || res.Gen != 0 {
		t.Fatalf("baseline: %+v", res)
	}

	tokenPath := filepath.Join(authDir, fakeDaemonA+".json")

	cases := []struct {
		name    string
		corrupt func(t *testing.T)
		wantErr error
	}{
		{
			name: "damaged json",
			corrupt: func(t *testing.T) {
				if err := os.WriteFile(tokenPath, []byte("{not json"), 0o600); err != nil {
					t.Fatalf("corrupt setup: %v", err)
				}
			},
			wantErr: config.ErrProcessAuthParse,
		},
		{
			name:    "missing file",
			corrupt: func(t *testing.T) { _ = os.Remove(tokenPath) },
			wantErr: config.ErrProcessAuthFileMissing,
		},
		{
			name: "over-permissive file",
			corrupt: func(t *testing.T) {
				writeProcessToken(t, authDir, fakeDaemonA, frozen)
				if err := os.Chmod(tokenPath, 0o644); err != nil {
					t.Fatalf("chmod setup: %v", err)
				}
			},
			wantErr: config.ErrProcessAuthFilePerms,
		},
		{
			name: "over-permissive directory",
			corrupt: func(t *testing.T) {
				writeProcessToken(t, authDir, fakeDaemonA, frozen)
				if err := os.Chmod(authDir, 0o755); err != nil {
					t.Fatalf("chmod setup: %v", err)
				}
			},
			wantErr: config.ErrProcessAuthDirPerms,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.corrupt(t)
			res := r.Refresh(load)
			if res.OK || res.Bumped || res.Initialized {
				t.Errorf("failed load must not succeed, bump or initialize: %+v", res)
			}
			if !errors.Is(res.Err, tc.wantErr) {
				t.Errorf("error not classified as %v: %v", tc.wantErr, res.Err)
			}
			if strings.Contains(res.Err.Error(), frozen) || strings.Contains(res.Err.Error(), fakeDaemonA) {
				t.Error("loader error must not echo the token value or daemon id")
			}
			snap := r.Snapshot()
			if snap.Token != frozen || snap.AuthGen != 0 {
				t.Errorf("failed load must freeze token and gen: gen=%d tokenLen=%d", snap.AuthGen, len(snap.Token))
			}
			if snap.LastLoadOK || snap.LastLoadErr == nil {
				t.Errorf("failed load must record LastLoadOK=false with the error: ok=%v", snap.LastLoadOK)
			}

			// The loader must not repair the directory on its own.
			info, err := os.Stat(authDir)
			if err != nil {
				t.Fatalf("stat auth dir: %v", err)
			}
			if tc.name == "over-permissive directory" && info.Mode().Perm() != 0o755 {
				t.Errorf("load must not chmod the auth dir: perm changed to %o", info.Mode().Perm())
			}

			// Restore a legal 0600 file in a legal 0700 directory: the next
			// load succeeds again at the same generation.
			if err := os.Chmod(authDir, 0o700); err != nil {
				t.Fatalf("restore chmod: %v", err)
			}
			writeProcessToken(t, authDir, fakeDaemonA, frozen)
			if res := r.Refresh(load); !res.OK || res.Bumped || res.Gen != 0 {
				t.Fatalf("recovery after %s: %+v, want OK no-bump gen 0", tc.name, res)
			}
		})
	}
}

// TestProcessConfigLoaderTwoDaemonsIndependent covers contract 4: each
// loader reads only its own file, rotating A never moves B, and loader
// instances share no state (no caching across calls or instances).
func TestProcessConfigLoaderTwoDaemonsIndependent(t *testing.T) {
	authDir := processAuthSandbox(t)
	const tokA1 = "tok-proc-A-first"
	const tokA2 = "tok-proc-A-rotated"
	const tokB = "tok-proc-B-untouched"

	writeProcessToken(t, authDir, fakeDaemonA, tokA1)
	writeProcessToken(t, authDir, fakeDaemonB, tokB)

	loaderA := ProcessConfigLoader(fakeDaemonA)
	loaderB := ProcessConfigLoader(fakeDaemonB)
	rA, rB := New(), New()

	if res := rA.Refresh(loaderA); !res.Initialized || res.Gen != 0 {
		t.Fatalf("A baseline: %+v", res)
	}
	if res := rB.Refresh(loaderB); !res.Initialized || res.Gen != 0 {
		t.Fatalf("B baseline: %+v", res)
	}

	// Rotate only A's file.
	writeProcessToken(t, authDir, fakeDaemonA, tokA2)

	resA := rA.Refresh(loaderA)
	if !resA.Bumped || resA.Gen != 1 {
		t.Fatalf("A rotation must bump only A: %+v", resA)
	}
	resB := rB.Refresh(loaderB)
	if resB.Bumped || resB.Gen != 0 {
		t.Fatalf("B must not move on A's rotation: %+v", resB)
	}
	if snapB := rB.Snapshot(); snapB.Token != tokB {
		t.Errorf("B snapshot token changed (len %d, want len %d)", len(snapB.Token), len(tokB))
	}
	if tok, err := loaderB(); err != nil || tok != tokB {
		t.Errorf("B loader must still read B only (err %v, len %d)", err, len(tok))
	}

	// No caching and no shared state: a fresh instance for A sees the
	// rotated value, and the same instance re-reads on every call.
	loaderA2 := ProcessConfigLoader(fakeDaemonA)
	if tok, err := loaderA2(); err != nil || tok != tokA2 {
		t.Errorf("fresh A loader instance must read current file (err %v, len %d)", err, len(tok))
	}
	if tok, err := loaderA(); err != nil || tok != tokA2 {
		t.Errorf("original A loader must not cache (err %v, len %d)", err, len(tok))
	}
	writeProcessToken(t, authDir, fakeDaemonB, tokB+"-later")
	if tok, err := loaderB(); err != nil || tok != tokB+"-later" {
		t.Errorf("B loader must observe its own later change (err %v, len %d)", err, len(tok))
	}
	if tok, err := loaderA(); err != nil || tok != tokA2 {
		t.Errorf("A loader must be unaffected by B (err %v, len %d)", err, len(tok))
	}
}

// TestProcessConfigLoaderInvalidIDAndNoFileCreation covers contract 5:
// illegal daemon IDs surface config's validation error, and a load — legal
// or not — never creates the auth directory or any token file.
func TestProcessConfigLoaderInvalidIDAndNoFileCreation(t *testing.T) {
	base := t.TempDir()
	t.Cleanup(config.SetProcessAuthConfigDirForTest(func() (string, error) { return base, nil }))
	// Deliberately no myworktree/auth directory here.

	invalid := []string{
		"",
		".",
		"..",
		"../" + fakeDaemonA,
		fakeDaemonA[:63],             // 63 chars
		fakeDaemonA + "aa",           // 66 chars
		strings.ToUpper(fakeDaemonA), // uppercase hex
		fakeDaemonA[:63] + "g",       // non-hex
		" " + fakeDaemonA[:63],       // whitespace padded
		"sub/dir/" + fakeDaemonA[:60],
	}
	for _, id := range invalid {
		tok, err := ProcessConfigLoader(id)()
		if !errors.Is(err, config.ErrProcessAuthDaemonID) {
			t.Errorf("invalid id %q must hit the id sentinel, got %v", id, err)
		}
		if tok != "" {
			t.Errorf("a failed load must yield no token (len %d)", len(tok))
		}
	}

	// A legal ID with a missing store is an error, and nothing is created:
	// only startup initialization may create the file (PLAN §2.1 第 4 条).
	tok, err := ProcessConfigLoader(fakeDaemonA)()
	if !errors.Is(err, config.ErrProcessAuthDirMissing) {
		t.Errorf("missing store must error, got %v", err)
	}
	if tok != "" {
		t.Errorf("a failed load must yield no token (len %d)", len(tok))
	}
	if _, err := os.Stat(filepath.Join(base, "myworktree")); !os.IsNotExist(err) {
		t.Error("the loader must never create the config/myworktree tree")
	}

	// A Refresh with this failing loader stays unbaselined: the error is
	// "unknown", never an empty-token baseline.
	r := New()
	res := r.Refresh(ProcessConfigLoader(fakeDaemonA))
	if res.OK || res.Initialized || res.Bumped {
		t.Errorf("failing loader must not initialize or bump: %+v", res)
	}
	if snap := r.Snapshot(); snap.BaselineSet || snap.AuthGen != 0 || snap.LastLoadOK {
		t.Errorf("snapshot must stay frozen at the zero state: gen=%d ok=%v", snap.AuthGen, snap.LastLoadOK)
	}
}

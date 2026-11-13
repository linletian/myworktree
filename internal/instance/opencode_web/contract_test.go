package opencode_web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestOpencodeUpstreamContract verifies the upstream opencode behaviors the
// reverse proxy depends on (WORKTREE-ISOLATION.md §2): the `--version`
// output is parseable by parseVersion, and the served SPA homepage is
// injectable — it has a <head> and a CSP whose script-src carries the
// 'wasm-unsafe-eval' token that fixProxyHTML appends its hash after.
//
// OPT-IN: it spawns a real `opencode serve` subprocess, so it is skipped
// unless OPENCODE_CONTRACT=1 is set (and an opencode binary is found). Run:
//
//	OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ -run TestOpencodeUpstreamContract -v
func TestOpencodeUpstreamContract(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping opencode upstream contract check in -short mode")
	}
	if os.Getenv("OPENCODE_CONTRACT") != "1" {
		t.Skip("opencode upstream contract check is opt-in: set OPENCODE_CONTRACT=1")
	}
	bin, err := exec.LookPath("opencode")
	if err != nil {
		t.Skip("opencode binary not found on PATH; skipping upstream contract check")
	}

	// 1. --version must be parseable.
	verOut, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatalf("opencode --version: %v", err)
	}
	version, ok := parseVersion(string(verOut))
	if !ok {
		t.Fatalf("parseVersion(%q) failed — version output format changed?", strings.TrimSpace(string(verOut)))
	}
	t.Logf("opencode version: %s (supported=%v)", version, isSupportedVersion(version))

	// 2. Spawn `opencode serve` on an isolated data dir and probe the homepage.
	dataDir := t.TempDir()
	wt := t.TempDir()
	cmd := exec.Command(bin, "serve", "--hostname", "127.0.0.1", "--port", "0")
	cmd.Dir = wt
	cmd.Env = append(os.Environ(), "XDG_DATA_HOME="+dataDir, "OPENCODE_SERVER_PASSWORD=contract-test-token")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatalf("opencode serve: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	var host, port string
	deadline := time.Now().Add(20 * time.Second)
	sc := bufio.NewScanner(stdout)
	listening := make(chan struct{})
	go func() {
		for sc.Scan() {
			if h, p, ok := extractListeningAddress(sc.Text()); ok {
				host, port = h, p
				close(listening)
				return
			}
		}
	}()

	select {
	case <-listening:
	case <-time.After(deadline.Sub(time.Now())):
		t.Fatalf("opencode serve did not print listening address within 20s")
	}

	url := "http://" + host + ":" + port + "/"
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.SetBasicAuth("opencode", "contract-test-token")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "'wasm-unsafe-eval'") {
		t.Fatalf("CSP missing 'wasm-unsafe-eval' anchor: %q", csp)
	}
	if !strings.Contains(string(body), "<head>") {
		t.Fatal("homepage missing <head> — fixProxyHTML injection anchor gone")
	}

	// 3. Health endpoint contract (issue #159), selected from the observed
	// major version and never assumed: on major >= 2 /api/info answers 200
	// with a JSON object and probeHealth accepts it, while the v1
	// /global/health path falls back to the SPA HTML shell and must never
	// be judged healthy. On major == 1 /api/info does not exist (404 is
	// legal there), so only /global/health is required to answer 200 with
	// a JSON object.
	getJSON := func(path string) (int, string, bool) {
		req, err := http.NewRequest(http.MethodGet, "http://"+host+":"+port+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("opencode", "contract-test-token")
		rr, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer rr.Body.Close()
		b, _ := io.ReadAll(rr.Body)
		var obj map[string]json.RawMessage
		return rr.StatusCode, rr.Header.Get("Content-Type"), json.Unmarshal(b, &obj) == nil
	}

	majorParts, majorOK := splitVersion(version)
	if !majorOK {
		t.Fatalf("splitVersion(%q) failed after parseVersion succeeded", version)
	}
	major := majorParts[0]

	if major >= 2 {
		code, ct, isObj := getJSON(healthPathV2)
		t.Logf("contract %s (major=%d): status=%d content-type=%q json_object=%v", healthPathV2, major, code, ct, isObj)
		if code != http.StatusOK || !strings.Contains(ct, "application/json") || !isObj {
			t.Fatalf("%s contract broken on v2: status=%d content-type=%q json_object=%v", healthPathV2, code, ct, isObj)
		}
		if got := probeHealth(context.Background(), host, port, "contract-test-token", healthPathV2); got != probeOK {
			t.Fatalf("probeHealth(%s) = %v, want probeOK against the real v2 server", healthPathV2, got)
		}
	}

	v1Code, v1CT, v1IsObj := getJSON(healthPathV1)
	v1Res := probeHealth(context.Background(), host, port, "contract-test-token", healthPathV1)
	t.Logf("contract %s (major=%d): status=%d content-type=%q json_object=%v probe=%v", healthPathV1, major, v1Code, v1CT, v1IsObj, v1Res)
	if major >= 2 && v1Res == probeOK {
		t.Fatalf("issue #159 regression: probeHealth judged %s healthy on a v2 server (status=%d content-type=%q)", healthPathV1, v1Code, v1CT)
	}
	if major == 1 {
		if v1Code != http.StatusOK || !strings.Contains(v1CT, "application/json") || !v1IsObj {
			t.Fatalf("v1 %s contract broken: status=%d content-type=%q json_object=%v", healthPathV1, v1Code, v1CT, v1IsObj)
		}
		if v1Res != probeOK {
			t.Fatalf("v1 server must stay healthy on %s: probe=%v status=%d content-type=%q", healthPathV1, v1Res, v1Code, v1CT)
		}
	}
}

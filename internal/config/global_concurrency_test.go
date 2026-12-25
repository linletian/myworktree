package config

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	resolveHelperEnv        = "MYWORKTREE_TEST_RESOLVE_HELPER"
	resolveHelperPathEnv    = "MYWORKTREE_TEST_RESOLVE_PATH"
	resolveHelperReadyEnv   = "MYWORKTREE_TEST_RESOLVE_READY"
	resolveHelperHashMarker = "RESOLVED_TOKEN_HASH="
)

func resolveTestToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func TestResolveGlobalAuthTokenHelperProcess(t *testing.T) {
	if os.Getenv(resolveHelperEnv) == "" {
		return
	}
	path := os.Getenv(resolveHelperPathEnv)
	configPath = func() (string, error) { return path, nil }
	if err := os.WriteFile(os.Getenv(resolveHelperReadyEnv), []byte("ready"), 0o600); err != nil {
		t.Errorf("write readiness marker: %v", err)
		return
	}
	cfg, token, err := ResolveGlobalAuthToken(resolveTestToken)
	if err != nil {
		t.Errorf("ResolveGlobalAuthToken: %v", err)
		return
	}
	if cfg.AuthToken != token {
		t.Error("resolved config and token differ")
		return
	}
	sum := sha256.Sum256([]byte(token))
	fmt.Printf("%s%x\n", resolveHelperHashMarker, sum)
}

func TestResolveGlobalAuthTokenConcurrentProcesses(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "auth.json")
	restore := SetPathForTest(func() (string, error) { return path, nil })
	defer restore()

	unlock, err := lockGlobalConfig()
	if err != nil {
		t.Fatalf("lock global config: %v", err)
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	type child struct {
		cmd    *exec.Cmd
		ready  string
		output *bytes.Buffer
	}
	var children []child
	defer func() {
		for _, c := range children {
			if c.cmd.ProcessState == nil {
				_ = c.cmd.Process.Kill()
			}
		}
	}()

	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		c := child{
			ready:  filepath.Join(root, fmt.Sprintf("ready-%d", i)),
			output: &bytes.Buffer{},
		}
		c.cmd = exec.Command(os.Args[0], "-test.run=^TestResolveGlobalAuthTokenHelperProcess$")
		c.cmd.Env = append(os.Environ(),
			resolveHelperEnv+"=1",
			resolveHelperPathEnv+"="+path,
			resolveHelperReadyEnv+"="+c.ready,
		)
		c.cmd.Stdout = c.output
		c.cmd.Stderr = c.output
		if err := c.cmd.Start(); err != nil {
			t.Fatalf("start helper %d: %v", i, err)
		}
		children = append(children, c)
		go func(cmd *exec.Cmd) { results <- cmd.Wait() }(c.cmd)
	}

	for i, c := range children {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(c.ready); err == nil {
				break
			} else if !os.IsNotExist(err) {
				t.Fatalf("stat helper %d readiness marker: %v", i, err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("helper %d did not become ready", i)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	select {
	case err := <-results:
		t.Fatalf("helper completed while the initialization lock was held: %v", err)
	default:
	}

	unlock()
	locked = false
	for i := 0; i < 2; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("helper %d failed: %v", i, err)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("helper %d did not finish after unlock", i)
		}
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load final global config: %v", err)
	}
	if len(cfg.AuthToken) != 32 {
		t.Fatalf("final global token length = %d, want 32", len(cfg.AuthToken))
	}
	if _, err := hex.DecodeString(cfg.AuthToken); err != nil {
		t.Fatalf("final global token is not hex: %v", err)
	}
	sum := sha256.Sum256([]byte(cfg.AuthToken))
	marker := fmt.Sprintf("%s%x", resolveHelperHashMarker, sum)
	for i, c := range children {
		if !strings.Contains(c.output.String(), marker) {
			t.Fatalf("helper %d did not inherit the final global token", i)
		}
	}
}

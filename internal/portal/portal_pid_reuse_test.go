package portal

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func installProcessStartTimeStub(t *testing.T, fn func(pid int) (time.Time, error)) {
	t.Helper()
	orig := processStartTime
	processStartTime = fn
	t.Cleanup(func() { processStartTime = orig })
}

// genuineOwnerProcessStart models a live owner process that has been running
// since 3 h ago — strictly BEFORE staleHeartbeat()'s fixed 2 h stamp, so the
// expired-lease fixtures in portal_test.go keep exercising cells 4/5 rather
// than the PID-reuse gate.
func genuineOwnerProcessStart(int) (time.Time, error) {
	return time.Now().Add(-3 * time.Hour), nil
}

func TestPIDReuseStartTolerancePinned(t *testing.T) {
	if pidReuseStartTolerance < 5*time.Second {
		t.Fatalf("pidReuseStartTolerance = %v, want >= 5 s to clear RFC3339 second truncation and Linux btime/jiffies rounding (~2 s combined)", pidReuseStartTolerance)
	}
	if pidReuseStartTolerance > time.Minute || pidReuseStartTolerance >= registrationLease {
		t.Fatalf("pidReuseStartTolerance = %v, want <= 1 min and < registrationLease (%v) so clock tolerance cannot swallow real PID reuse windows", pidReuseStartTolerance, registrationLease)
	}
}

func TestDecideRegistrationCleanup_PIDReuseMatrix(t *testing.T) {
	dead := deadPID
	if pidAlive(dead) {
		t.Fatalf("fixture PID %d unexpectedly alive", dead)
	}

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	hbTime := now.Add(-2 * time.Hour)
	staleHB := hbTime.Format(time.RFC3339)
	alivePID := os.Getpid()
	lookupErr := errors.New("synthetic process start lookup failure")

	cases := []struct {
		name           string
		pid            int
		port           int
		heartbeat      string
		procStart      time.Time
		procErr        error
		tcpOK          bool
		wantRemove     bool
		wantReason     string
		wantStartCalls int
		wantTCPCalls   int
	}{
		{
			name: "reused PID with reachable port is removed without TCP dial (issue #171 cell 4 trap)",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now.Add(-time.Hour), tcpOK: true,
			wantRemove: true, wantReason: "pid-reused", wantStartCalls: 1, wantTCPCalls: 0,
		},
		{
			name: "reused PID with unreachable port is removed with pid-reused",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now.Add(-time.Hour), tcpOK: false,
			wantRemove: true, wantReason: "pid-reused", wantStartCalls: 1, wantTCPCalls: 0,
		},
		{
			name: "reused PID with port 0 is still removed once owner death is proven",
			pid:  alivePID, port: 0, heartbeat: staleHB,
			procStart: now.Add(-time.Hour), tcpOK: false,
			wantRemove: true, wantReason: "pid-reused", wantStartCalls: 1, wantTCPCalls: 0,
		},
		{
			name: "genuine owner started before heartbeat with reachable TCP stays kept (cell 4)",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now.Add(-3 * time.Hour), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "genuine owner started before heartbeat with unreachable TCP still reaps (cell 5)",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now.Add(-3 * time.Hour), tcpOK: false,
			wantRemove: true, wantReason: "lease-expired-tcp-unreachable", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "genuine owner with port 0 stays kept",
			pid:  alivePID, port: 0, heartbeat: staleHB,
			procStart: now.Add(-3 * time.Hour), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 1, wantTCPCalls: 0,
		},
		{
			name: "boundary start exactly at heartbeat+tolerance is not strictly after",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: hbTime.Add(pidReuseStartTolerance), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "boundary start 1ms past heartbeat+tolerance is reused",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: hbTime.Add(pidReuseStartTolerance + time.Millisecond), tcpOK: true,
			wantRemove: true, wantReason: "pid-reused", wantStartCalls: 1, wantTCPCalls: 0,
		},
		{
			name: "start within tolerance after heartbeat falls through to TCP",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: hbTime.Add(pidReuseStartTolerance - time.Second), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "future-dated process start (backward clock step guard) does not trigger reuse on TCP OK",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now.Add(time.Hour), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "future-dated process start still falls back to cell 5 on TCP failure",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now.Add(time.Millisecond), tcpOK: false,
			wantRemove: true, wantReason: "lease-expired-tcp-unreachable", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "start exactly equal to now is not future-dated",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procStart: now, tcpOK: true,
			wantRemove: true, wantReason: "pid-reused", wantStartCalls: 1, wantTCPCalls: 0,
		},
		{
			name: "fresh heartbeat skips start lookup and TCP entirely even for later process start",
			pid:  alivePID, port: 49521, heartbeat: now.Add(-time.Minute).Format(time.RFC3339),
			procStart: now, tcpOK: false,
			wantRemove: false, wantReason: "", wantStartCalls: 0, wantTCPCalls: 0,
		},
		{
			name: "legacy empty heartbeat skips start lookup",
			pid:  alivePID, port: 49521, heartbeat: "",
			procStart: now.Add(-time.Hour), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 0, wantTCPCalls: 0,
		},
		{
			name: "unparseable heartbeat skips start lookup",
			pid:  alivePID, port: 49521, heartbeat: "not-a-timestamp",
			procStart: now.Add(-time.Hour), tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 0, wantTCPCalls: 0,
		},
		{
			name: "processStartTime error falls back to cell 4 TCP keep",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procErr: lookupErr, tcpOK: true,
			wantRemove: false, wantReason: "", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "processStartTime error falls back to cell 5 TCP removal",
			pid:  alivePID, port: 49521, heartbeat: staleHB,
			procErr: lookupErr, tcpOK: false,
			wantRemove: true, wantReason: "lease-expired-tcp-unreachable", wantStartCalls: 1, wantTCPCalls: 1,
		},
		{
			name: "dead PID removes as pid-exited before processStartTime is consulted",
			pid:  dead, port: 49521, heartbeat: staleHB,
			procStart: now.Add(-time.Hour), tcpOK: true,
			wantRemove: true, wantReason: "pid-exited", wantStartCalls: 0, wantTCPCalls: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			startCalls := 0
			installProcessStartTimeStub(t, func(pid int) (time.Time, error) {
				startCalls++
				return tc.procStart, tc.procErr
			})
			tcpCalls := 0
			installProbeStub(t, func(int) bool {
				tcpCalls++
				return tc.tcpOK
			})

			remove, reason := decideRegistrationCleanup(registration{
				InstanceID:  "matrix-pid-reuse",
				PID:         tc.pid,
				Port:        tc.port,
				HeartbeatAt: tc.heartbeat,
			}, now)

			if remove != tc.wantRemove || reason != tc.wantReason {
				t.Errorf("decideRegistrationCleanup = (%v, %q), want (%v, %q)", remove, reason, tc.wantRemove, tc.wantReason)
			}
			if startCalls != tc.wantStartCalls {
				t.Errorf("processStartTime calls = %d, want %d", startCalls, tc.wantStartCalls)
			}
			if tcpCalls != tc.wantTCPCalls {
				t.Errorf("tcpProbe calls = %d, want %d", tcpCalls, tc.wantTCPCalls)
			}
		})
	}
}

func TestProcessStartTimeRealLookup(t *testing.T) {
	selfStart, err := processStartTime(os.Getpid())
	if err != nil {
		t.Fatalf("processStartTime(self): %v", err)
	}
	if selfStart.IsZero() || selfStart.After(time.Now()) {
		t.Fatalf("self start time = %v, want non-zero and not after now", selfStart)
	}

	cmd := exec.Command("sleep", "30")
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep helper: %v", err)
	}
	t1 := time.Now()
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	childStart, err := processStartTime(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("processStartTime(child %d): %v", cmd.Process.Pid, err)
	}
	if childStart.Before(t0.Add(-2*time.Second)) || childStart.After(t1.Add(2*time.Second)) {
		t.Fatalf("child start %v outside launch window [%v, %v]", childStart, t0.Add(-2*time.Second), t1.Add(2*time.Second))
	}

	big := int64(1)<<32 + 1
	badPIDs := []int{0, -1}
	if int64(int(big)) == big {
		badPIDs = append(badPIDs, int(big))
	}
	for _, badPID := range badPIDs {
		got, err := processStartTime(badPID)
		if err == nil || !got.IsZero() {
			t.Errorf("processStartTime(%d) = (%v, %v), want zero time and error", badPID, got, err)
		}
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill own sleep helper: %v", err)
	}
	waitErr := cmd.Wait()
	waited = true
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("killed sleep helper Wait error = %v, want *exec.ExitError", waitErr)
	}
}

// TestCleanupStaleRegistrations_PIDReusedRealFilesListAndLog reproduces the
// exact issue #171 topology with REAL OS facts and no liveness stubs: a live
// non-mw helper process (our `sleep` child, standing in for the system process
// that recycled the old daemon's PID) holds reg.PID, a real listener owned by
// THIS test process (standing in for the successor mw daemon) answers TCP on
// reg.Port, and heartbeat_at stopped 2 h ago. Neither process is touched by
// cleanup; only registry files inside t.TempDir() are read/unlinked.
func TestCleanupStaleRegistrations_PIDReusedRealFilesListAndLog(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep helper: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	childPID := cmd.Process.Pid
	if !pidAlive(childPID) {
		t.Fatalf("helper PID %d not alive right after Start", childPID)
	}

	port := openPort(t)
	p, dir := newListScopePortal(t)
	p.cfg.InstancePort = port
	p.cfg.RepoName = "shared-repo"

	staleHB := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	oldStart := time.Now().Add(-3 * time.Hour).Format(time.RFC3339)

	writeReg := func(name string, reg registration) {
		t.Helper()
		data, err := json.Marshal(reg)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		writeRegFile(t, dir, name, string(data))
	}

	selfFile := p.instanceID + ".json"
	writeReg(selfFile, registration{
		InstanceID: p.instanceID, PID: os.Getpid(), Port: port,
		RepoName: "shared-repo", StartedAt: freshHeartbeat(), HeartbeatAt: freshHeartbeat(),
	})

	// Legacy filename/content-ID shape from issue #171: skipped by develop's
	// /api/list strict ID parse, but STILL scanned by cleanupStaleRegistrations.
	legacyFile := "legacy-pid-reuse-1270.json"
	writeReg(legacyFile, registration{
		InstanceID: "1270-legacy-format-fixture", PID: childPID, Port: port,
		RepoName: "shared-repo", StartedAt: oldStart, HeartbeatAt: staleHB,
	})

	// Current-format 64-hex registration with reused PID and reused port:
	// BEFORE cleanup this really does render a second openable row on /api/list.
	reusedID := fixturePortalID()
	reusedFile := reusedID + ".json"
	writeReg(reusedFile, registration{
		InstanceID: reusedID, PID: childPID, Port: port,
		RepoName: "shared-repo", StartedAt: oldStart, HeartbeatAt: staleHB,
	})

	// Cell-3 control: live PID, fresh heartbeat, unreachable TCP -> must keep.
	freshID := fixturePortalID()
	freshFile := freshID + ".json"
	writeReg(freshFile, registration{
		InstanceID: freshID, PID: os.Getpid(), Port: closedPort(t),
		RepoName: "other-live-repo", StartedAt: freshHeartbeat(), HeartbeatAt: freshHeartbeat(),
	})

	writeRegFile(t, dir, "portal.json", "{}")
	writeRegFile(t, dir, "notes.txt", "keep me")

	countRepoRows := func(rows []map[string]json.RawMessage, repo string) (self, ext, extOpen, selfOpen int) {
		t.Helper()
		for _, row := range rows {
			if strings.Trim(string(row["repo_name"]), `"`) != repo {
				continue
			}
			switch scopeOf(row) {
			case listScopeSelf:
				self++
				var op int
				if err := json.Unmarshal(row["open_port"], &op); err != nil {
					t.Fatalf("decode self open_port: %v", err)
				}
				if op == port {
					selfOpen++
				}
			case listScopeExternal:
				ext++
				var op int
				if err := json.Unmarshal(row["open_port"], &op); err != nil {
					t.Fatalf("decode open_port: %v", err)
				}
				if op == port {
					extOpen++
				}
			}
		}
		return self, ext, extOpen, selfOpen
	}

	pre := decodeListRaw(t, listGet(t, p, listFixtureToken))
	selfN, extN, extOpenN, selfOpenN := countRepoRows(pre.procs, "shared-repo")
	if selfN != 1 || extN != 1 || extOpenN != 1 || selfOpenN != 1 {
		t.Fatalf("pre-sweep fixture must have 1 openable self + 1 openable duplicate external row, got self=%d ext=%d extOpen=%d selfOpen=%d (%v)",
			selfN, extN, extOpenN, selfOpenN, pre.procs)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	p.cleanupStaleRegistrations()
	log.SetOutput(origOut)

	if _, err := os.Stat(filepath.Join(dir, legacyFile)); !os.IsNotExist(err) {
		t.Errorf("legacy PID-reused registration %s not removed: %v", legacyFile, err)
	}
	if _, err := os.Stat(filepath.Join(dir, reusedFile)); !os.IsNotExist(err) {
		t.Errorf("current-format PID-reused registration %s not removed: %v", reusedFile, err)
	}
	for _, kept := range []string{selfFile, freshFile, "portal.json", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("expected %s kept: %v", kept, err)
		}
	}
	if !pidAlive(childPID) {
		t.Errorf("sweep killed or reaped the unrelated process holding recycled PID %d", childPID)
	}

	out := logBuf.String()
	if n := strings.Count(out, cleanupSuccessLogPrefix); n != 2 {
		t.Errorf("expected exactly 2 removal log lines, got %d:\n%s", n, out)
	}
	if n := strings.Count(out, cleanupFailureLogPrefix); n != 0 {
		t.Errorf("expected 0 failure lines, got %d:\n%s", n, out)
	}
	if n := strings.Count(out, cleanupBenignGonePrefix); n != 0 {
		t.Errorf("expected 0 benign-gone lines, got %d:\n%s", n, out)
	}
	for _, file := range []string{legacyFile, reusedFile} {
		found := false
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, cleanupSuccessLogPrefix) && strings.Contains(line, "file="+file+" ") {
				found = true
				if !strings.Contains(line, "reason=pid-reused") {
					t.Errorf("removal of %s must log reason=pid-reused: %s", file, line)
				}
			}
		}
		if !found {
			t.Errorf("no removal line for file=%s:\n%s", file, out)
		}
	}

	post := decodeListRaw(t, listGet(t, p, listFixtureToken))
	selfN, extN, _, selfOpenN = countRepoRows(post.procs, "shared-repo")
	if selfN != 1 || extN != 0 || selfOpenN != 1 {
		t.Fatalf("post-sweep shared-repo rows must be self=1 (open_port=%d) ext=0, got self=%d selfOpen=%d ext=%d (%v)", port, selfN, selfOpenN, extN, post.procs)
	}
	_, otherExt, _, _ := countRepoRows(post.procs, "other-live-repo")
	if otherExt != 1 {
		t.Fatalf("fresh-heartbeat external control row must still be listed, got %d", otherExt)
	}
}

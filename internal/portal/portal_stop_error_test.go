package portal

// portal_stop_error_test.go — T12b (PLAN §2.1 第 6 条, §7.1 行「关闭清理顺序」):
// Portal.Stop now REPORTS its HTTP shutdown outcome instead of swallowing it,
// because the owning daemon must retain its per-process token file when a Portal
// request outlived the bound. The bound itself is untouched: production keeps the
// pre-T12b 5 s, and the only override is the pre-Start test field, the same
// discipline as heartbeatInterval.
//
// A Portal whose shutdown times out must still do the rest of Stop's job — the
// loops joined, the registration unlinked — and a second Stop stays the clean
// no-op it always was, repeating neither the warning nor an error.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// t12bWaitHolder waits for claimerLoop to take the port (its initial delay is
// random up to 5 s, so the bound is generous).
func t12bWaitHolder(t *testing.T, p *Portal) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if p.isPortalHolder() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("claimerLoop never bound the portal port")
}

func t12bFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("release the reserved port: %v", err)
	}
	return port
}

// TestPortalStopReportsShutdownBoundError: a request that never finishes (a
// half-written request line, so the server is still reading headers) forces the
// shutdown bound, and Stop hands that error to the caller — the fact the daemon
// needs in order to KEEP its token file.
func TestPortalStopReportsShutdownBoundError(t *testing.T) {
	registry := t.TempDir()
	port := t12bFreePort(t)
	p := newTestPortal(Config{
		PortalPort:  port,
		Host:        "127.0.0.1",
		RegistryDir: registry,
		DataDir:     t.TempDir(),
	})
	p.shutdownTimeout = 120 * time.Millisecond
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t12bWaitHolder(t, p)

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("dial the portal: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /api/list HTTP/1.1\r\nHost: portal\r\n")); err != nil {
		t.Fatalf("stall the request: %v", err)
	}

	err = p.Stop()
	if err == nil {
		t.Fatal("Stop must report the shutdown bound it hit")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop must report the bound error, got %v", err)
	}

	// Stop's other job is untouched by the error path: the loops are joined and
	// the registration unlink happened, so a dead daemon cannot stay listed.
	if _, err := os.Stat(filepath.Join(registry, p.instanceID+".json")); !os.IsNotExist(err) {
		t.Fatal("a shutdown error must not skip the registration unlink")
	}
	// A second Stop repeats nothing — not the warning, not an error.
	if again := p.Stop(); again != nil {
		t.Fatalf("a second Stop must be a clean no-op, got %v", again)
	}
}

// TestPortalStopIsCleanNilOnQuietShutdown: with nothing in flight, Stop reports
// nil — the daemon may then remove its own token file.
func TestPortalStopIsCleanNilOnQuietShutdown(t *testing.T) {
	p := newTestPortal(Config{
		PortalPort:  t12bFreePort(t),
		Host:        "127.0.0.1",
		RegistryDir: t.TempDir(),
		DataDir:     t.TempDir(),
	})
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t12bWaitHolder(t, p)
	if err := p.Stop(); err != nil {
		t.Fatalf("a quiet shutdown must report nil, got %v", err)
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("a second Stop must report nil too, got %v", err)
	}
}

// TestPortalStopBoundIsProductionDefault: a hand-assembled Portal (zero
// shutdownTimeout, the shape no New() produces but every hand-built fixture
// has) still gets the production bound rather than an instant give-up.
func TestPortalStopBoundIsProductionDefault(t *testing.T) {
	if defaultPortalShutdownTimeout != 5*time.Second {
		t.Fatalf("the Portal's own bound must stay 5 s, got %v", defaultPortalShutdownTimeout)
	}
	port := t12bFreePort(t)
	p := &Portal{
		cfg:        Config{PortalPort: port, Host: "127.0.0.1", RegistryDir: t.TempDir(), DataDir: t.TempDir()},
		instanceID: fixturePortalID(),
		done:       make(chan struct{}),
		ready:      make(chan struct{}),
		csrfState:  newCSRFState(),
		// Seeded exactly as New() does: this test pins ONLY the zero
		// shutdownTimeout fallback, and the heartbeat loop needs its real
		// interval to run at all.
		heartbeatInterval: defaultHeartbeatInterval,
	}
	// Deliberately no shutdownTimeout: the zero value must fall back to the
	// production bound, so a stalled request is waited for (and the error
	// reported), not answered instantly.
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t12bWaitHolder(t, p)
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("dial the portal: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /api/list HTTP/1.1\r\nHost: portal\r\n")); err != nil {
		t.Fatalf("stall the request: %v", err)
	}
	t0 := time.Now()
	err = p.Stop()
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatal("a stalled request must be reported")
	}
	if elapsed < 4500*time.Millisecond {
		t.Fatalf("the zero shutdownTimeout must fall back to ~5 s, waited %v", elapsed)
	}
}

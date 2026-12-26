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
	"net/http"
	"os"
	"path/filepath"
	"sync"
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

// t12bHandlerBarrier installs a pre-Start wrapHandler seam and returns a stall
// function that blocks until one real client request has been Accepted and is
// executing inside the barrier handler (issue #194). Dial/Write success alone
// only proves the kernel listen backlog holds the connection: if Stop closes
// the listener before Accept, Shutdown sees no non-idle activeConn and returns
// nil. Once the handler has signalled entered and blocks on unblock, the
// connection is StateActive until release runs, so Stop's Shutdown must wait
// for its bound.
func t12bHandlerBarrier(p *Portal) func(t *testing.T, port int) (release func()) {
	entered := make(chan struct{})
	unblock := make(chan struct{})
	const stallPath = "/t12b-stop-bound-barrier"
	p.wrapHandler = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != stallPath {
				next.ServeHTTP(w, r)
				return
			}
			close(entered)
			<-unblock
		})
	}
	return func(t *testing.T, port int) (release func()) {
		t.Helper()
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			close(unblock)
			t.Fatalf("dial the portal: %v", err)
		}
		if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: portal\r\nConnection: close\r\n\r\n", stallPath); err != nil {
			_ = conn.Close()
			close(unblock)
			t.Fatalf("send the barrier request: %v", err)
		}
		var once sync.Once
		release = func() {
			once.Do(func() {
				close(unblock)
				_ = conn.Close()
			})
		}
		select {
		case <-entered:
			return release
		case <-time.After(15 * time.Second):
			release()
			t.Fatal("server never entered the barrier handler")
			return nil
		}
	}
}

// TestPortalStopReportsShutdownBoundError: a request that never finishes (a
// handler blocked on the barrier's release channel, so the connection stays
// StateActive) forces the shutdown bound, and Stop hands that error to the
// caller — the fact the daemon needs in order to KEEP its token file.
func TestPortalStopReportsShutdownBoundError(t *testing.T) {
	registry := t.TempDir()
	port := t12bFreePort(t)
	p := newTestPortal(Config{
		PortalPort:  port,
		Host:        "127.0.0.1",
		RegistryDir: registry,
		DataDir:     t.TempDir(),
	})
	stall := t12bHandlerBarrier(p)
	p.shutdownTimeout = 120 * time.Millisecond
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t12bWaitHolder(t, p)

	release := stall(t, port)
	defer release()

	err := p.Stop()
	release()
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
	stall := t12bHandlerBarrier(p)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t12bWaitHolder(t, p)
	release := stall(t, port)
	defer release()
	t0 := time.Now()
	err := p.Stop()
	elapsed := time.Since(t0)
	release()
	if err == nil {
		t.Fatal("a stalled request must be reported")
	}
	if elapsed < 4500*time.Millisecond {
		t.Fatalf("the zero shutdownTimeout must fall back to ~5 s, waited %v", elapsed)
	}
}

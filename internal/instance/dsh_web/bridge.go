package dsh_web

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"myworktree/internal/ws"
)

const maxBridgeBodyBytes = 4 << 20

// bridgeWriteTimeout caps each SSE downlink write: a client that
// stopped reading must not wedge pump/keepAlive on a blocking write
// forever. A var (not const) so tests can shrink the 60 s default.
var bridgeWriteTimeout = 60 * time.Second

var bridgeConnPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

//go:embed static/dsh-bridge.js
var bridgeAssets embed.FS

type muxBridge struct {
	authority string
	auth      *upstreamAuth
	logger    *log.Logger
	mu        sync.Mutex
	conns     map[string]*bridgeConn
}

type bridgeConn struct {
	id         string
	bridge     *muxBridge
	upstream   *ws.Conn
	downstream net.Conn
	// revoked is the T43 generation registration of THIS bridge connection
	// (T43 卡 "每条 bridgeConn 绑定代际"; PLAN §5.C.3 第 1 条): the channel
	// ProxyConfig.RemoteBind handed back at the proxy's own token gate, carried
	// verbatim — the bridge owns no authority, re-reads no generation and
	// publishes nothing (§2.2 第 4 条). nil means unbound (loopback, gate off,
	// unwired bridge, or a direct mount through ServeHTTP) and is inert: a nil
	// channel never fires, so the connection keeps today's exact lifetime.
	//
	// It is only ever CONSUMED here, and its single action is the existing
	// idempotent close() — no second lifecycle, no listener close, no
	// Handle/process stop (T43 卡 禁止项). close() ends both ends and wakes
	// every parked goroutine of this conn: pump unblocks in upstream.ReadMessage
	// (ws.Conn embeds net.Conn, so Close breaks the read), keepAlive and the
	// downlink watcher unblock on the closed `done` that pump's return closes,
	// watchDownstream unblocks in its Read on the closed downstream, and a pump
	// parked on a stalled SSE write unblocks because close() closes that too.
	revoked <-chan struct{}
	writeMu sync.Mutex
	cleanup sync.Once
}

func newMuxBridge(authority string, auth *upstreamAuth, logger *log.Logger) *muxBridge {
	return &muxBridge{authority: authority, auth: auth, logger: logger, conns: make(map[string]*bridgeConn)}
}

// ServeHTTP is the UNBOUND entry point: it answers a `mwbridge=1` request with
// no generation at all, which is the pre-T43 lifetime verbatim (a nil revoke
// channel never fires). It exists for the http.Handler mount the fixtures use
// and as the honest answer of "no authority wired"; production traffic reaches
// the bridge through the proxy, which has already run its token gate and hands
// that gate's channel to serveHTTP below.
func (b *muxBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.serveHTTP(w, r, nil)
}

// serveHTTP is the T43 entry (T43 卡; PLAN §5.C.3 第 1 条): the same dispatch,
// plus the ONE datum revocation needs — `revoke`, the channel RemoteBind
// returned when THIS request's generation entered the auth centre's ledger at
// the proxy's gate. The bridge never produces or interprets it (§2.2 第 4 条);
// it only makes sure that when it closes, the connection it belongs to is
// already closed (see bridgeConn.revoked for why close() also wakes pump,
// keepAlive and watchDownstream). nil is unbound and inert.
func (b *muxBridge) serveHTTP(w http.ResponseWriter, r *http.Request, revoke <-chan struct{}) {
	connID := r.URL.Query().Get("conn")
	if !bridgeConnPattern.MatchString(connID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bridge conn"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		b.serveDownlink(w, r, connID, revoke)
	case http.MethodPost:
		b.serveUplink(w, r, connID, revoke)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func (b *muxBridge) serveDownlink(w http.ResponseWriter, r *http.Request, connID string, revoke <-chan struct{}) {
	b.mu.Lock()
	old := b.conns[connID]
	delete(b.conns, connID)
	b.mu.Unlock()
	if old != nil {
		old.close()
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	downstream, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	// No `retry:` preamble: the shim's terminal-teardown semantics (any
	// EventSource error -> close -> es.close()) mean the browser retry
	// interval never fires, so the line would be dead weight that
	// contradicts those semantics. The first frame is `event: open`,
	// written after the upstream WS is dialed and the conn registered.
	if _, err = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-cache\r\nConnection: keep-alive\r\n\r\n"); err != nil {
		_ = downstream.Close()
		return
	}
	if err = rw.Flush(); err != nil {
		_ = downstream.Close()
		return
	}

	upstream, err := b.dial(r.Context())
	if err != nil {
		_, _ = rw.WriteString("event: bridgeerror\ndata: {\"reason\":\"dial\"}\n\n")
		_ = rw.Flush()
		_ = downstream.Close()
		b.logf("dsh bridge dial %s: %v", b.authority, err)
		return
	}
	// The gate's channel rides the conn (T43 卡): the same registration the
	// proxy already holds at this generation, no second read anywhere.
	conn := &bridgeConn{id: connID, bridge: b, upstream: upstream, downstream: downstream, revoked: revoke}
	b.mu.Lock()
	b.conns[connID] = conn
	b.mu.Unlock()
	if err := conn.writeSSE("event: open\ndata: {}\n\n"); err != nil {
		conn.close()
		return
	}

	done := make(chan struct{})
	// The single teardown watcher of this conn. T43 adds ONE case to it —
	// `revoked` — instead of arming a second watcher or a second lifecycle: the
	// action is identical to the client-gone case (the idempotent close), the
	// goroutine is the one that already existed, and a closed channel fires
	// immediately, so a revocation landing before this line still ends the conn
	// here. `revoked` nil (unbound) never fires: today's exact behaviour.
	go func() {
		select {
		case <-r.Context().Done():
			conn.close()
		case <-revoke:
			conn.close()
		case <-done:
		}
	}()
	go conn.watchDownstream(done)
	go conn.keepAlive(done)
	conn.pump()
	close(done)
	conn.close()
}

func (c *bridgeConn) watchDownstream(done <-chan struct{}) {
	buf := make([]byte, 1)
	if _, err := c.downstream.Read(buf); err != nil {
		select {
		case <-done:
		default:
			c.close()
		}
	}
}

func (b *muxBridge) dial(ctx context.Context) (*ws.Conn, error) {
	makeHeader := func() (http.Header, error) {
		header := make(http.Header)
		if b.auth == nil || !b.auth.Enabled() {
			return header, nil
		}
		cookie, err := b.auth.Cookie(ctx)
		if err != nil {
			return nil, err
		}
		header.Set("Cookie", cookie)
		return header, nil
	}
	header, err := makeHeader()
	if err != nil {
		return nil, err
	}
	conn, err := ws.Dial(ctx, b.authority, "/api/remote.mux", header)
	var dialErr *ws.DialError
	if err == nil || b.auth == nil || !errors.As(err, &dialErr) || dialErr.Status != http.StatusUnauthorized {
		return conn, err
	}
	b.auth.Invalidate()
	header, err = makeHeader()
	if err != nil {
		return nil, err
	}
	return ws.Dial(ctx, b.authority, "/api/remote.mux", header)
}

// serveUplink relays one uplink POST for a live conn. `revoke` is the same
// gate channel the downlink conn carries (see the fail-closed check below).
func (b *muxBridge) serveUplink(w http.ResponseWriter, r *http.Request, connID string, revoke <-chan struct{}) {
	b.mu.Lock()
	conn := b.conns[connID]
	b.mu.Unlock()
	if conn == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "unknown bridge conn"})
		return
	}
	// T43 fail-closed, the uplink half (T43 卡 "撤销…关闭 downstream/upstream"):
	// a generation revoked after the gate's bind but before this relay ends the
	// conn HERE, so not one byte reaches upstream. The answer is the bridge's
	// own already-closed shape (409), not the gate's 401: the credential was
	// valid when the gate checked it — the session it belongs to ended, which is
	// exactly what `close=1` and the write failure below already report. A
	// REFUSED bind never gets this far: the proxy answers 401 before dispatch
	// (T42 R2-F2), so no conn exists to close. Two channels are consulted, one
	// branch (R2-F1): the revocation that ended this CONN counts even when the
	// ticket on THIS POST is still fresh.
	var refused bool
	select {
	case <-revoke:
		// This request's own ticket was revoked between the gate and here.
		refused = true
	case <-conn.revoked:
		// R2-F1: the ticket that survives is THIS request's, but the CONN it
		// wants to feed belongs to a session a revocation already ended. A fresh
		// generation must not keep a revoked tunnel pumping bytes upstream, so
		// the conn's own registration answers here too, through the SAME
		// close/409 branch. Nil is inert (unbound conn).
		refused = true
	default:
	}
	if refused {
		conn.close()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "bridge conn closed"})
		return
	}
	if r.URL.Query().Get("close") == "1" {
		conn.close()
		writeJSON(w, http.StatusAccepted, map[string]string{})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBridgeBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bridge body"})
		return
	}
	if len(body) > maxBridgeBodyBytes {
		// Request-scoped rejection, like the malformed-base64 case: the
		// conn stays open so smaller follow-ups still relay. Without the
		// cap+1 read an oversized body would be silently truncated and
		// forwarded as a corrupt WS frame.
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "bridge body too large"})
		return
	}
	if r.URL.Query().Get("bin") == "1" {
		body, err = base64.StdEncoding.DecodeString(string(body))
		if err != nil {
			// A garbage body is the request's fault, not the conn's:
			// answer 400 and leave the bridge conn open for retries.
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid base64"})
			return
		}
		err = conn.upstream.WriteBinary(body)
	} else {
		err = conn.upstream.WriteText(body)
	}
	if err != nil {
		conn.close()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "bridge conn closed"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{})
}

func (c *bridgeConn) pump() {
	for {
		opcode, payload, err := c.upstream.ReadMessage()
		if err != nil {
			return
		}
		switch {
		case ws.IsPing(opcode):
			if c.upstream.WritePong(payload) != nil {
				return
			}
		case ws.IsClose(opcode):
			code := uint16(1000)
			if len(payload) >= 2 {
				code = binary.BigEndian.Uint16(payload[:2])
			}
			_ = c.writeSSE(fmt.Sprintf("event: close\ndata: {\"code\":%d}\n\n", code))
			return
		case ws.IsDataOpcode(opcode):
			var event string
			if opcode == 0x2 {
				event = "event: bin\ndata: " + base64.StdEncoding.EncodeToString(payload) + "\n\n"
			} else {
				lines := strings.Split(string(payload), "\n")
				event = "data: " + strings.Join(lines, "\ndata: ") + "\n\n"
			}
			if c.writeSSE(event) != nil {
				return
			}
		}
	}
}

func (c *bridgeConn) keepAlive(done <-chan struct{}) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if c.writeSSE(": ka\n\n") != nil {
				c.close()
				return
			}
		case <-done:
			return
		}
	}
}

func (c *bridgeConn) writeSSE(event string) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// Bounded writes: every caller (pump, keepAlive, serveDownlink)
	// already flows a write error/timeout into conn.close(), so a dead
	// or stalled reader tears the conn down instead of leaking it.
	_ = c.downstream.SetWriteDeadline(time.Now().Add(bridgeWriteTimeout))
	_, err := io.WriteString(c.downstream, event)
	return err
}

func (c *bridgeConn) close() {
	c.cleanup.Do(func() {
		_ = c.upstream.WriteClose(ws.CloseMessage(1000, ""))
		_ = c.upstream.Close()
		_ = c.downstream.Close()
		c.bridge.mu.Lock()
		if c.bridge.conns[c.id] == c {
			delete(c.bridge.conns, c.id)
		}
		c.bridge.mu.Unlock()
	})
}

func (b *muxBridge) logf(format string, args ...any) {
	if b.logger != nil {
		b.logger.Printf(format, args...)
	}
}

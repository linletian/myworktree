package app

// auth_lifecycle.go — T13: the main site's authentication decisions are made
// by the daemon-wide authentication centre (internal/authn) instead of each
// call site reading auth.json on its own (PLAN §2.1 状态矩阵, §4.2 第 4/7/8
// 条, §5.B 第 1/2/7 条, §5.A 第 6/7 条).
//
// What lives here, and what deliberately does NOT:
//
//   - One handle: Server.authRev (the *authn.Revocation published by
//     AuthnCenter) is the single client-token truth for the main site. withAuth
//     and POST /login ask the centre to refresh and then read its snapshot;
//     neither calls config.Load() to decide a gate any more. The dsh proxy,
//     the dsh iframe src and the opencode upstream credential keep using
//     s.cfg.AuthToken unchanged — that value is the upstream process
//     credential (§4.2 第 7 条), not a client gate, and rewriting it is the
//     job of T40/T41/T62, not of this file.
//   - Request-level refresh is RETAINED, not replaced: the main site keeps the
//     hot-reload behaviour it always had, it just now publishes through the
//     authority (so a per-request change also bumps authGen and feeds the
//     revocation fan-out of T14). The poller added in Start is the detector
//     for rotations that happen while nobody is requesting (§2.2 第 2 条).
//   - Semantics preserved verbatim (T10's pure state machine): read/parse error
//     freezes token and generation and the caller answers 503; a successfully
//     loaded empty token keeps the remote gate off (§2.1 空 token 行); a token
//     mismatch keeps 401 / 429 / redirect. The one intentional change is
//     POST /login's config-error classification, 401 → 503 (§4.2 第 4 条).
//   - No registrations yet: T13 binds no connection to a generation, so
//     Revocation.Register is not called from here (T14 does that). Nothing in
//     this file may therefore assume a registration handle, and the
//     ErrFutureGeneration / nil-handle hardening (arbitration G2/H4) has no
//     call site yet — recorded as "未触发" rather than silently skipped.
//
// Token discipline: no function here formats, stores or logs a token. The one
// print surface is the poller event hook (authPollEventLog), which renders
// authn.PollEvent.String() — generations and counts only — and never calls
// Stop, never waits and never touches the network (T12 arbitration K1,
// poller.go's verbatim contract). Loader errors are deliberately not printed
// either: config's error text embeds the absolute path of auth.json, which
// carries the account name (AGENTS.md §9), and the per-request 503 path must
// not spam the log anyway (§6.1 行「错误不连续刷敏感日志」 — the poller's
// debounced edge events are the reporting channel).

import (
	"myworktree/internal/authn"
)

// AuthnCenter returns the daemon-wide authentication authority: the single
// source of the client token, of authGen and of the connection ledger.
//
// It is exported on purpose — T40 (dsh) and T50 (Portal) must consume THIS
// handle instead of keeping their own copy of the token — but this task wires
// nothing but the main site through it. The handle is created lazily so a
// Server assembled without New() (the package's hand-wired test servers)
// still answers through one authority rather than panicking or falling back
// to a second, drifting token source.
func (s *Server) AuthnCenter() *authn.Revocation {
	return s.authAuthority()
}

// authAuthority returns the authority, creating it on first use. Guarded by
// authLifeMu; the returned handle is immutable afterwards.
func (s *Server) authAuthority() *authn.Revocation {
	s.authLifeMu.Lock()
	defer s.authLifeMu.Unlock()
	if s.authRev == nil {
		s.authRev = authn.New()
	}
	return s.authRev
}

// tokenLoader returns the Loader bound to the authority. Production is
// authn.ConfigLoader (config.Load semantics verbatim: a missing file is a
// successful EMPTY load, a permission or parse error is "unknown").
//
// authLoader is written once — in New(), or by a test before the server
// serves its first request — and never mutated afterwards, so the poller's
// goroutine and the request path may read it without synchronisation.
//
// The ConfigLoader fallback serves the REQUEST path only: it keeps a
// hand-assembled Server (the package's `&Server{}` and newIsolatedTestServer
// fixtures) answering its gate through one authority instead of panicking or
// inventing a second token source. It is deliberately NOT what the background
// poller uses — see startAuthPoller, which starts nothing without an explicit
// loader (rework M3①) so no fixture puts a 1-second poll on the real
// ~/.config/myworktree/auth.json.
func (s *Server) tokenLoader() authn.Loader {
	if s.authLoader != nil {
		return s.authLoader
	}
	return authn.ConfigLoader()
}

// authInitialize performs the one baseline refresh of startup (PLAN §5.B 第 1
// 条): it establishes authGen AND the initial client token — the
// auth.json-successfully-loaded value — that validateSecurity answers with.
// It is called from New(), i.e. before Start can bind anything.
//
// A failed load is not fatal here: the authority keeps its empty, unbaselined
// state, every remote request then answers 503, and validateSecurity refuses a
// non-loopback listener (§5.B 第 7 条). Returning the result lets New log a
// token-free summary once.
func (s *Server) authInitialize() authn.ApplyResult {
	return s.authAuthority().Refresh(s.tokenLoader())
}

// authRefreshForRequest refreshes the authority the way the main site always
// did, and returns the client token to gate this request against. ok=false
// means "unknown" — a failed or absent load — and the caller must answer 503
// rather than treating the request as unauthenticated (§2.1 读取失败行).
//
// The Snapshot read is a second lock pass after Refresh, so a concurrent bump
// can land in between; that is benign and safe: the token returned is then
// the newest successfully loaded value, which is exactly what a gate must
// compare against. The reverse ordering (snapshot before refresh) is not safe
// and is not used.
func (s *Server) authRefreshForRequest() (token string, ok bool) {
	rev := s.authAuthority()
	res := rev.Refresh(s.tokenLoader())
	if !res.OK {
		return "", false
	}
	return rev.Snapshot().Token, true
}

// authClientToken returns the initial client token for the non-loopback
// startup check (§5.B 第 7 条). ok=false means the authority never observed a
// successful load, which must fail a non-loopback start just as an empty token
// does. The initial refresh of New() normally supplies it; the refresh here
// only covers a Server whose authority was created lazily.
func (s *Server) authClientToken() (token string, ok bool) {
	rev := s.authAuthority()
	snap := rev.Snapshot()
	if !snap.BaselineSet || !snap.LastLoadOK {
		if res := rev.Refresh(s.tokenLoader()); !res.OK {
			return "", false
		}
		snap = rev.Snapshot()
	}
	return snap.Token, snap.BaselineSet
}

// startAuthPoller starts the daemon's ONE background token poller (PLAN §5.A
// 第 6 条, §2.2 第 2 条); the interval defaults to authn.DefaultPollInterval
// (1 second) and authPollInterval is the test seam for a compressed period.
//
// The poller is created once and reused, so a repeated Start is the poller's
// own idempotent no-op instead of a second goroutine competing for the
// authority's single poller slot. A non-nil error means that slot is held by
// another poller — a wiring bug with no sane fallback, since a daemon without
// its detector silently stops honouring §2.2 第 2 条 — and Start propagates
// it so the daemon fails loudly instead.
//
// REWORK M3① — a server whose authLoader was never set starts NO poller and
// returns nil. The earlier "fall back to ConfigLoader" reading of the seam is
// withdrawn here and only here: it turned every hand-assembled fixture in this
// package into a live 1-second poller on the REAL ~/.config/myworktree/auth.json
// (§2.2 第 2 条的检测机制被复制到了填充上), i.e. an amplified read of a credential
// file no test asked to touch (AGENTS.md §8). Production is unaffected: New()
// is the only production constructor and it always assigns authLoader next to
// the authority, so "no loader" means "nobody configured a token source", and
// polling nothing is the honest reading rather than a silent guess.
func (s *Server) startAuthPoller() error {
	// M3①: no explicit loader, no background poller — NOT ConfigLoader. The
	// per-request gate still resolves a loader through tokenLoader(), so this
	// withdraws the background poll only, never the authentication decision.
	if s.authLoader == nil {
		return nil
	}

	// Resolved before authLifeMu is taken: authAuthority locks it itself, and
	// sync.Mutex is not reentrant. A Server assembled without New() (the
	// package's hand-wired test servers) therefore still gets an authority
	// instead of a refused start.
	rev := s.authAuthority()
	s.authLifeMu.Lock()
	if s.authPoller == nil {
		interval := s.authPollInterval
		if interval <= 0 {
			interval = authn.DefaultPollInterval
		}
		p := authn.NewPollerWithInterval(rev, s.tokenLoader(), interval)
		// Hook set before Start, so the seed refresh's baseline event is not
		// missed. This is the only log surface this task adds.
		p.SetEventHook(s.authPollEventLog)
		s.authPoller = p
	}
	p := s.authPoller
	s.authLifeMu.Unlock()
	return p.Start()
}

// authPollEventLog is the poller's token-free event sink (PLAN §5.A 第 7 条).
//
// Re-checked against the hard contract T12 delivered (arbitration K1), point
// by point, because this hook runs inline on the daemon's only detector:
//   - it does NOT call Poller.Stop — not on this poller, not on any other;
//     a Stop here would self-join the goroutine invoking it and leak the
//     authority's poller slot forever;
//   - it waits for nothing: no network, no client, no instance Manager/Stop,
//     no lock held across I/O;
//   - it returns promptly: one buffered logger write of a pre-rendered
//     string;
//   - it cannot print a token: PollEvent carries generations and counts only,
//     and String() is authn's sanctioned renderer for exactly this purpose.
func (s *Server) authPollEventLog(ev authn.PollEvent) {
	if s.logger == nil {
		return
	}
	s.logger.Printf("[authn] %s", ev)
}

// stopAuthPoller stops and JOINS the poller (PLAN §5.A 第 6 条 "停止并 join"),
// idempotently: after it returns there is no tick, no goroutine and no held
// poller slot, and the field is kept so a later Start reuses the same poller.
// Stop is joined outside authLifeMu so a slow in-flight config.Load never
// blocks an unrelated accessor.
func (s *Server) stopAuthPoller() {
	s.authLifeMu.Lock()
	p := s.authPoller
	s.authLifeMu.Unlock()
	if p != nil {
		p.Stop()
	}
}

// authPollerRunning reports whether the poller loop is live (test/diagnostic).
func (s *Server) authPollerRunning() bool {
	s.authLifeMu.Lock()
	defer s.authLifeMu.Unlock()
	return s.authPoller != nil && s.authPoller.Running()
}

// authPollerStats returns the poller's token-free counters (test/diagnostic).
// ok=false when no poller has been built yet.
func (s *Server) authPollerStats() (authn.PollStats, bool) {
	s.authLifeMu.Lock()
	defer s.authLifeMu.Unlock()
	if s.authPoller == nil {
		return authn.PollStats{}, false
	}
	return s.authPoller.Stats(), true
}

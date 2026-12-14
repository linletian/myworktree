// Package authq centralizes the removal of myworktree's credentials —
// the ?token= auth parameter, the one-shot ?mw_lease= bootstrap
// parameter and every mw_-prefixed Cookie — from requests before reverse
// proxies forward them upstream. Every proxy path MUST route outgoing
// queries through StripToken and outgoing Cookie headers through
// StripMyworktreeCookies — a forgotten path leaks the credential to the
// upstream subprocess. Grep for RawQuery assignments and Cookie header
// writes in proxy code when adding a new proxied route.
package authq

import (
	"net/http"
	"net/url"
	"strings"
)

// CookiePrefix is the name prefix of every Cookie myworktree mints: the
// legacy mw_token, the per-audience leases
// (mw_main_<instance_id>_lease, mw_dsh_<instance_id>_lease,
// mw_portal_<instance_id>_lease) and the mw_tty_metrics flag. It is
// matched against the cookie name verbatim — see StripMyworktreeCookies.
const CookiePrefix = "mw_"

// LeaseQueryParam is the one-shot dsh bootstrap lease carried in the URL
// and stripped on the way upstream alongside the master token. Ordering
// constraint: the dsh bootstrap handler must consume the INBOUND raw query
// (validate the lease off r.URL.RawQuery) before the proxy calls StripToken
// on the OUTBOUND query — StripToken is the last gate before upstream, not
// a source of the credential, so calling it earlier leaves the handler
// without the lease it has to verify.
const LeaseQueryParam = "mw_lease"

// StripToken removes the master token and the mw_lease bootstrap
// parameters from rawQuery. When the query parses cleanly it round-trips
// through url.Values (only touched when a credential is present, so
// unrelated parameters keep their original encoding and order otherwise).
// On a parse failure (e.g. a malformed %-escape) the whole query is dropped
// — fail-closed: StripToken returns "". A query the parser could not
// understand is never forwarded, because the credential it may carry cannot
// be identified reliably from raw bytes.
//
// That fail-closed decision is the PR #166 review fix (arbitration VALID).
// The previous fallback stripped token/mw_lease segments verbatim with a
// regex over the raw query, which a percent-encoded credential key defeated:
// `to%6ben=<value>` does not match the literal `token=` segment, so the
// credential survived the fallback and a downstream decoder resolved the key
// back to token and forwarded to upstream. Only a query that url.ParseQuery
// understood can be proven credential-free, so a malformed query is dropped
// as a whole rather than forwarded with an unidentifiable credential.
//
// Ordering constraint: callers must consume the INBOUND raw query first —
// the dsh bootstrap validates the mw_lease it was handed off the original
// r.URL.RawQuery — and only then call StripToken on the OUTBOUND query the
// proxy sends upstream. Stripping earlier robs the handler of the very
// credential it has to verify; stripping later leaks it.
func StripToken(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return ""
	}
	if !q.Has("token") && !q.Has(LeaseQueryParam) {
		return rawQuery
	}
	q.Del("token")
	q.Del(LeaseQueryParam)
	return q.Encode()
}

// StripMyworktreeCookies is the single shared Cookie-header filter every
// reverse proxy must call before forwarding a request upstream (opencode
// and the dsh Director; the dsh proxy additionally drops its own dsh-auth-*
// names, which are upstream credentials with their own rules). No caller
// exists yet — T27/T32/T42 wire it in; until then it stands as the only
// sanctioned rule set, so a new proxy has one place to call rather than
// inventing its own. It walks each Cookie header and each cookie inside it,
// dropping every cookie whose name starts with CookiePrefix and preserving
// the remaining cookies in their original header split and order. Each
// surviving cookie segment is TrimSpace'd and the segments are rejoined by
// "; "; nothing else inside a segment changes — no percent-decoding or
// re-encoding of names or values, so a malformed escape survives byte for
// byte. A Cookie header left with no cookies is deleted as a whole header,
// so upstream sees no empty Cookie header either.
//
// Name matching is an exact prefix test on the raw cookie name, mirroring
// the auth side: myworktree mints mw_ names in lower case only and
// net/http's cookie lookup / lease verification compares names
// case-sensitively, so a differently cased MW_ cookie is neither a
// myworktree credential nor something the proxy may delete — unrelated
// cookies must survive untouched. This diverges deliberately from the dsh
// Director's existing EqualFold rule for mw_token: that filter is an
// additional belt on the dsh side and case-fold there only removes a
// legacy name this package no longer mints, whereas the mw_ prefix here is
// a boundary around every cookie myworktree could own — folding it would
// silently delete third-party MW_/Mw_ cookies the proxy has no right to
// touch. Both directions of the divergence are fail-safe for leakage; only
// the over-deletion risk differs, and that one is not ours to take.
//
// h must not be nil.
//
// h must not be nil.
func StripMyworktreeCookies(h http.Header) {
	vals := h.Values("Cookie")
	if len(vals) == 0 {
		return
	}
	// Values returns a copy, so Del/Add below cannot alias the slice being
	// read above.
	kept := make([]string, 0, len(vals))
	for _, v := range vals {
		if filtered := stripCookieHeader(v); filtered != "" {
			kept = append(kept, filtered)
		}
	}
	h.Del("Cookie")
	for _, v := range kept {
		h.Add("Cookie", v)
	}
}

// stripCookieHeader filters one Cookie header value. Each ";"-separated
// segment is TrimSpace'd around its edges, the surviving segments are
// rejoined by "; " and the result is returned ("" when none survive), which
// normalizes separator padding only: every other byte inside a kept segment —
// inner runs of spaces, the value after the first "=", quoted values,
// malformed %-escapes — passes through unchanged, never decoded or
// re-encoded.
func stripCookieHeader(value string) string {
	parts := strings.Split(value, ";")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, _, _ := strings.Cut(part, "=")
		if strings.HasPrefix(name, CookiePrefix) {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "; ")
}

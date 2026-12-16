package authn

// Versioned signing lease primitive (T15, PLAN §2.5 第 1/3 条, §5.F 第 1 条,
// §4.3.1 八项口径, §6.1 行「lease 原语与 purpose/audience 隔离」).
//
// A lease is a stateless, self-contained bearer token that a later task (T16
// main site, T27/T51 dsh, T45/T52 Portal) puts into a per-daemon Cookie value
// or a one-shot query parameter. This file is a pure function library: it
// starts no goroutines, owns no timers, performs no I/O, speaks no HTTP and
// mints no instance_id — generating and wiring the per-process audience is
// T28, Set-Cookie/MaxAge/Path is T16+, and expiry callbacks are T17.
//
// Token format (deterministic, '.'-separated, exactly five segments):
//
//	v1.<purpose>.<audience>.<expiry>.<signature>
//
//   - version  — the literal "v1"; anything else is unknown and rejected.
//   - purpose  — "main", "dsh" or "portal"; validated against the enum on
//     mint and on verify, so leases of different purposes are not
//     interchangeable (§2.5 第 1 条).
//   - audience — the caller-supplied instance_id of the myworktree process
//     that minted the lease. It is restricted to the Cookie-name-safe set
//     [A-Za-z0-9_-] (1..128 bytes) so that it can appear verbatim in both
//     the Cookie name and the Cookie value; dots, spaces, '=' and ';' are
//     therefore forbidden (§5.F 第 1 条, Cookie naming below).
//   - expiry   — absolute expiry, canonical decimal Unix seconds. The decoder
//     demands digits only, so a signed-off "+EPOCH"/"-EPOCH" wire form is
//     malformed even though the canonical body would verify; a multi-digit
//     value may not carry leading zeros. Second precision is a deliberate
//     tradeoff: the longest lease in the product is 24h, so a sub-second
//     rounding is irrelevant to the contract, and it makes mint deterministic —
//     the same (key, purpose, audience, ttl, now) always yields byte-identical
//     output.
//   - signature — base64url (unpadded, Strict) HMAC-SHA256 over the ASCII
//     signing string "v1.<purpose>.<audience>.<expiry>", i.e. every preceding
//     field including the version tag (§5.F 第 1 条 "HMAC 输入覆盖全部字段").
//
// The HMAC key is the current raw master token (§5.F 第 1 条). An empty or
// whitespace-only master token refuses both minting and verification, matching
// IsTokenEmpty semantics. Because the key never enters the payload, a token
// rotation makes old leases fail the signature check naturally (§2.5 第 1 条,
// 第 4 条). The master token appears nowhere in the lease, in any error
// string, or in any returned structure.
//
// Verification order is fixed and documented: key → expected purpose/audience
// (caller arguments) → structure → signature → purpose/audience match → expiry
// window. Authentication is always decided before time is consulted. The
// signature comparison is constant time (hmac.Equal); purpose and audience are
// public labels, so they are compared with ordinary string equality.
//
// Time discipline: minting caps the TTL at 24h (MaxLeaseTTL) and every call
// takes an injected Clock, defaulting to the real clock when the argument is
// nil. Verification rejects an expiry further ahead than now + 24h + 5min
// (MaxVerifiedLeaseLifetime: the 5 minutes is the tolerance for a mint whose
// clock is slightly ahead of the verifier's, not a grace period) and rejects an
// expiry already reached at the injected now, with no grace.
//
// Verification is stateless: validity is decided solely by the injected now
// against the absolute expiry, which is a signed component of the token and not
// a sliding window. There is therefore no memory of a previous verdict — a
// clock that runs backwards can make a lease that was just refused valid again,
// exactly as a clock that jumps forwards retires a live one. Both directions are
// the intended consequence of the stateless contract of PLAN §5.F 第 1 条, and
// neither is a renewal: only minting produces a new expiry.
//
// Documented test construction path: sealLease (seal with an explicit expiry)
// and the raw HMAC recipe above are how lease_test.go builds adversarial
// tokens — a beyond-cap expiry, an unknown version, an unknown purpose or a
// tampered segment. Production code must not reach for sealLease; it must
// call IssueLease so the TTL cap is enforced.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Purpose selects which subsystem a lease protects. The three values are the
// complete enum of PLAN §2.5 第 1 条; unknown purposes fail mint and verify.
type Purpose string

const (
	// PurposeMain protects the main-site browser session of one daemon.
	PurposeMain Purpose = "main"
	// PurposeDsh protects the dsh web iframe session of the same daemon.
	PurposeDsh Purpose = "dsh"
	// PurposePortal protects the Portal dashboard session of its holder.
	PurposePortal Purpose = "portal"
)

const (
	// MaxLeaseTTL is the minting cap of PLAN §5.F 第 1 条: main/dsh use a
	// fixed 24h and Portal slides 24h, so no lease is ever minted longer.
	MaxLeaseTTL = 24 * time.Hour

	// MaxLeaseFutureSkew is the slack verification allows for a mint clock
	// that runs slightly ahead of the verifying clock. It is not a grace
	// period for an expired lease.
	MaxLeaseFutureSkew = 5 * time.Minute

	// MaxVerifiedLeaseLifetime is the verification ceiling for a lease's
	// absolute expiry: now + 24h + 5min. A larger horizon means a forged
	// long-lived lease and is rejected (§5.F 第 1 条).
	MaxVerifiedLeaseLifetime = MaxLeaseTTL + MaxLeaseFutureSkew

	// minLeaseTTL exists because expiry carries second precision: a shorter
	// TTL would mint a lease that is already expired at its own epoch.
	minLeaseTTL = time.Second

	// maxAudienceLen bounds the instance_id so the derived Cookie name stays
	// inside the conservative Cookie-name budget of §2.5 第 13 条.
	maxAudienceLen = 128

	// leaseVersionTag and the segment layout are the wire format above.
	leaseVersionTag   = "v1"
	leaseSegmentCount = 5
	leaseSep          = "."

	// cookieNamePrefix/Suffix build mw_<purpose>_<audience>_lease (§2.5 第 3
	// 条): the audience inside the name is what keeps different daemons from
	// overwriting each other's Cookies in one shared jar.
	cookieNamePrefix = "mw_"
	cookieNameSuffix = "_lease"

	// cookieNameSep joins the fixed purpose word and the audience inside the
	// Cookie name. Consumers look Cookies up by exact name, so underscores
	// inside the audience are harmless here.
	cookieNameSep = "_"
)

// Lease errors. Every one is a static string: none of them echoes a lease, an
// audience-derived secret or the master token, so they are safe to log.
var (
	// ErrEmptyLeaseKey is returned by IssueLease and VerifyLease when the
	// master token is empty or whitespace-only (§5.F 第 1 条).
	ErrEmptyLeaseKey = errors.New("authn: lease master token is empty")

	// ErrUnknownPurpose is returned for a purpose outside main/dsh/portal.
	ErrUnknownPurpose = errors.New("authn: unknown lease purpose")

	// ErrInvalidAudience is returned when an audience is empty, oversized or
	// contains a character outside the Cookie-name-safe set.
	ErrInvalidAudience = errors.New("authn: lease audience is not cookie-name safe")

	// ErrLeaseTTLTooShort and ErrLeaseTTLTooLong bound the minted TTL to
	// [1s, 24h].
	ErrLeaseTTLTooShort = errors.New("authn: lease ttl is shorter than one second")
	ErrLeaseTTLTooLong  = errors.New("authn: lease ttl exceeds the 24 hour maximum")

	// ErrLeaseMalformed is returned when a lease string does not parse: wrong
	// segment count, unknown version, an expiry that is not canonical decimal
	// seconds (signed, zero-padded or non-digit), an invalid on-the-wire
	// audience, an unknown purpose, invalid base64 or a signature of the wrong
	// length.
	ErrLeaseMalformed = errors.New("authn: lease is malformed")

	// ErrLeaseSignature is returned when the HMAC does not verify, which is
	// also how a tampered field, a rotated master token or another daemon's
	// lease presents (§2.5 第 1/4 条).
	ErrLeaseSignature = errors.New("authn: lease signature does not verify")

	// ErrPurposeMismatch and ErrAudienceMismatch are returned when a
	// correctly signed lease is offered to the wrong subsystem or the wrong
	// process (§2.5 第 4 条).
	ErrPurposeMismatch  = errors.New("authn: lease purpose does not match the expected purpose")
	ErrAudienceMismatch = errors.New("authn: lease audience does not match this process")

	// ErrLeaseExpired is returned once the injected clock reaches the expiry
	// second. There is no grace period.
	ErrLeaseExpired = errors.New("authn: lease has expired")

	// ErrLeaseExpiryTooFar is returned when the signed expiry lies beyond
	// now + 24h + 5min (§5.F 第 1 条).
	ErrLeaseExpiryTooFar = errors.New("authn: lease expiry is beyond the verified horizon")
)

// Clock is the injected time source of IssueLease, VerifyLease and
// CookieWindow-style helpers, mirroring the injectable seams already used in
// this package (Loader, tickSource). A nil Clock means "use the real clock".
type Clock func() time.Time

// SystemClock is the real-clock Clock used when a caller passes nil.
func SystemClock() time.Time { return time.Now() }

func clockNow(clock Clock) time.Time {
	if clock == nil {
		return SystemClock()
	}
	return clock()
}

// LeaseClaims is the verified content of one lease. It deliberately holds no
// key material and has no String()/GoString(), so it cannot accidentally be
// formatted into a log next to a credential.
type LeaseClaims struct {
	// Purpose is the subsystem the lease was minted for.
	Purpose Purpose

	// Audience is the instance_id of the process the lease belongs to.
	Audience string

	// Expiry is the absolute expiry, UTC and truncated to whole seconds. A
	// lease is valid while now.Unix() < Expiry.Unix() (§2.5 第 1 条).
	Expiry time.Time
}

// ValidPurpose reports whether p is one of main/dsh/portal.
func ValidPurpose(p Purpose) bool {
	switch p {
	case PurposeMain, PurposeDsh, PurposePortal:
		return true
	}
	return false
}

// IssueLease mints a lease for purpose/audience that lives ttl past now,
// signed with the raw master token (§5.F 第 1 条).
//
// ttl must be within [1s, 24h]; the expiry is recorded at second precision, so
// the same arguments always produce the same bytes. Callers that need the
// browser-facing attributes use the returned string with CookieName for the
// Cookie name and time.Until(claims.Expiry) for MaxAge (T16+); this function
// touches no HTTP types.
func IssueLease(masterToken string, purpose Purpose, audience string, ttl time.Duration, clock Clock) (string, error) {
	if IsTokenEmpty(masterToken) {
		return "", ErrEmptyLeaseKey
	}
	if !ValidPurpose(purpose) {
		return "", ErrUnknownPurpose
	}
	if err := validateAudience(audience); err != nil {
		return "", err
	}
	if ttl < minLeaseTTL {
		return "", ErrLeaseTTLTooShort
	}
	if ttl > MaxLeaseTTL {
		return "", ErrLeaseTTLTooLong
	}
	expiry := wholeSecond(clockNow(clock).Add(ttl))
	return sealLease(masterToken, purpose, audience, expiry)
}

// VerifyLease authenticates a lease string against the current master token and
// the caller's own purpose/audience, and returns its claims (§2.5 第 4 条).
//
// It fails on a malformed lease, an unknown version or purpose, a bad
// signature (tampering, token rotation, another daemon's lease), a purpose or
// audience that does not match the caller, an expiry already reached at the
// injected now, and an expiry beyond now + 24h + 5min. The master token and
// the lease value never appear in any returned error.
func VerifyLease(masterToken, lease string, purpose Purpose, audience string, clock Clock) (LeaseClaims, error) {
	var zero LeaseClaims
	if IsTokenEmpty(masterToken) {
		return zero, ErrEmptyLeaseKey
	}
	if !ValidPurpose(purpose) {
		return zero, ErrUnknownPurpose
	}
	if err := validateAudience(audience); err != nil {
		return zero, err
	}

	claims, sig, err := openLease(lease)
	if err != nil {
		return zero, err
	}
	if !hmac.Equal(sig, leaseSignature(masterToken, claims)) {
		return zero, ErrLeaseSignature
	}
	if claims.Purpose != purpose {
		return zero, ErrPurposeMismatch
	}
	if claims.Audience != audience {
		return zero, ErrAudienceMismatch
	}

	now := clockNow(clock)
	if now.Unix() >= claims.Expiry.Unix() {
		return zero, ErrLeaseExpired
	}
	if claims.Expiry.Sub(now) > MaxVerifiedLeaseLifetime {
		return zero, ErrLeaseExpiryTooFar
	}
	return claims, nil
}

// CookieName returns the per-daemon Cookie name mw_<purpose>_<audience>_lease
// of PLAN §2.5 第 3 条.
//
// Because the audience is in the name, two daemons on one host keep distinct
// Cookies that coexist in a shared jar, while the same daemon plus purpose
// always yields the same name — so a newly minted lease replaces the previous
// one for that pair (the overwrite itself is the consumer's concern, T16+).
// The audience must be Cookie-name safe, which is also what makes the lease
// string itself a legal Cookie value: the format uses only
// [A-Za-z0-9._-] and no comma, semicolon, quote, backslash or space.
func CookieName(purpose Purpose, audience string) (string, error) {
	if !ValidPurpose(purpose) {
		return "", ErrUnknownPurpose
	}
	if err := validateAudience(audience); err != nil {
		return "", err
	}
	return cookieNamePrefix + string(purpose) + cookieNameSep + audience + cookieNameSuffix, nil
}

// sealLease signs an explicit expiry. IssueLease is the production path;
// sealLease is the documented construction seam for lease_test.go's
// adversarial fixtures (beyond-cap expiry, unknown purpose) that IssueLease
// refuses to mint. It still validates purpose, audience and key.
func sealLease(masterToken string, purpose Purpose, audience string, expiry time.Time) (string, error) {
	if IsTokenEmpty(masterToken) {
		return "", ErrEmptyLeaseKey
	}
	if !ValidPurpose(purpose) {
		return "", ErrUnknownPurpose
	}
	if err := validateAudience(audience); err != nil {
		return "", err
	}
	claims := LeaseClaims{Purpose: purpose, Audience: audience, Expiry: wholeSecond(expiry)}
	sig := leaseSignature(masterToken, claims)
	return leaseSigningString(claims) + leaseSep + base64.RawURLEncoding.EncodeToString(sig), nil
}

// openLease parses a lease into claims plus the raw signature bytes, without
// consulting any key. It enforces the wire format of the header comment.
func openLease(lease string) (LeaseClaims, []byte, error) {
	var zero LeaseClaims
	parts := strings.Split(lease, leaseSep)
	if len(parts) != leaseSegmentCount {
		return zero, nil, ErrLeaseMalformed
	}
	if parts[0] != leaseVersionTag {
		return zero, nil, ErrLeaseMalformed
	}
	purpose := Purpose(parts[1])
	if !ValidPurpose(purpose) {
		return zero, nil, ErrLeaseMalformed
	}
	if err := validateAudience(parts[2]); err != nil {
		return zero, nil, ErrLeaseMalformed
	}
	expiryUnix, err := parseCanonicalSeconds(parts[3])
	if err != nil {
		return zero, nil, ErrLeaseMalformed
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[4])
	if err != nil || len(sig) != sha256.Size {
		return zero, nil, ErrLeaseMalformed
	}
	return LeaseClaims{Purpose: purpose, Audience: parts[2], Expiry: time.Unix(expiryUnix, 0).UTC()}, sig, nil
}

// leaseSigningString is the HMAC input: version, purpose, audience and expiry,
// i.e. the whole token minus the signature segment (§5.F 第 1 条).
func leaseSigningString(c LeaseClaims) string {
	return leaseVersionTag + leaseSep + string(c.Purpose) + leaseSep + c.Audience + leaseSep +
		strconv.FormatInt(c.Expiry.Unix(), 10)
}

// leaseSignature is HMAC-SHA256 over the signing string with the raw master
// token as key. The key is never copied into any result or error.
func leaseSignature(masterToken string, c LeaseClaims) []byte {
	mac := hmac.New(sha256.New, []byte(masterToken))
	mac.Write([]byte(leaseSigningString(c)))
	return mac.Sum(nil)
}

// validateAudience enforces the Cookie-name-safe charset [A-Za-z0-9_-] and a
// 1..128 byte length, so the audience is legal both in mw_<purpose>_<audience>
// _lease and verbatim inside the lease string. Dots, '=' and spaces are the
// practical rejections: they would break the segment layout or the Cookie name.
func validateAudience(audience string) error {
	if len(audience) == 0 || len(audience) > maxAudienceLen {
		return ErrInvalidAudience
	}
	for i := 0; i < len(audience); i++ {
		c := audience[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '_', c == '-':
		default:
			return ErrInvalidAudience
		}
	}
	return nil
}

// wholeSecond floors a time instant to whole seconds, the precision the lease
// wire format stores.
func wholeSecond(t time.Time) time.Time { return time.Unix(t.Unix(), 0).UTC() }

// parseCanonicalSeconds accepts only a plain non-negative decimal second count:
// every byte must be a digit (so a leading '+' or '-' is rejected on the wire
// even when the signature was computed over the canonical body — otherwise a
// malleable "+EPOCH" would verify against the signature over "EPOCH"), a
// multi-digit value may not start with '0', and an over-long value is refused
// before it can overflow int64.
func parseCanonicalSeconds(s string) (int64, error) {
	if len(s) == 0 || len(s) > 19 {
		return 0, ErrLeaseMalformed
	}
	// Digit guard first: it rejects '+', '-', whitespace and any other non-digit
	// in any position, so the wire form must equal the canonical body the HMAC
	// was computed over.
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, ErrLeaseMalformed
		}
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, ErrLeaseMalformed
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0, ErrLeaseMalformed
	}
	return v, nil
}

package authn

// Lease primitive tests for T15 (PLAN §2.5 第 1/3 条, §5.F 第 1 条, §6.1 行
// 「lease 原语与 purpose/audience 隔离」).
//
// Every token here is an invented fake declared below; no test reads a real
// configuration file and no assertion ever prints a token. The credential
// assertions search for the full value plus fixed prefix, middle and suffix
// windows, so a partially redacted leak at any offset still fails, and they
// report only byte counts.
//
// All timing comes from fakeClock: the expiry instant, the 24h mint cap, the
// now+24h+5min verification horizon and the clock-jump rows are decided
// arithmetically, never by a sleep. Adversarial fixtures (beyond-horizon
// expiry, unknown version, unknown purpose, tampered segment) are built
// through sealLease — the documented construction seam of lease.go — or
// through forgedLease, which recomputes the documented HMAC recipe directly and
// thereby proves the signature covers version, purpose, audience and expiry.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// --- harness -------------------------------------------------------------

const (
	fakeMasterToken    = "fake-master-token-3f9c1a7e5b2d8c40"
	rotatedMasterToken = "fake-master-token-77aa00bb11cc22dd"
)

// fakeClock is an immutable injected clock.
func fakeClock(t time.Time) Clock { return func() time.Time { return t } }

// baseTime is a fixed instant with a non-zero nanosecond component, so second
// truncation stays visible in the assertions.
var baseTime = time.Date(2026, 12, 9, 10, 30, 17, 123456789, time.UTC)

// allPurposes is the complete enum of PLAN §2.5 第 1 条.
var allPurposes = []Purpose{PurposeMain, PurposeDsh, PurposePortal}

// credentialWindows returns the full value plus fixed prefix, middle and suffix
// windows of each token, so "partial" redaction at any offset cannot pass. The
// middle window is centered and guarded against a short token.
func credentialWindows(tokens ...string) []string {
	var out []string
	for _, tok := range tokens {
		out = append(out, tok)
		if len(tok) > 8 {
			out = append(out, tok[:4], tok[:8], tok[len(tok)-4:], tok[len(tok)-8:])
		}
		if mid := len(tok) / 2; mid >= 6 && mid+6 <= len(tok) {
			out = append(out, tok[mid-6:mid+6], tok[mid:mid+6], tok[mid-6:mid])
		}
	}
	return out
}

// assertNoCredential fails when got carries a fragment of a master token; it
// reports byte counts only.
func assertNoCredential(t *testing.T, where, got string, tokens ...string) {
	t.Helper()
	for _, frag := range credentialWindows(tokens...) {
		if strings.Contains(got, frag) {
			t.Fatalf("%s leaks a credential fragment (%d bytes)", where, len(frag))
		}
	}
}

// errText renders an error for absence-assertions without any input echoed.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// mint mints or fails the test.
func mint(t *testing.T, token string, purpose Purpose, audience string, ttl time.Duration, now time.Time) string {
	t.Helper()
	lease, err := IssueLease(token, purpose, audience, ttl, fakeClock(now))
	if err != nil {
		t.Fatalf("IssueLease(%s, audience %d chars, ttl=%s) failed: %v", purpose, len(audience), ttl, err)
	}
	return lease
}

// forgedLease assembles a lease with an arbitrary version tag or purpose,
// signing it with the documented HMAC recipe. It is the only way to obtain the
// unknown-version and unknown-purpose fixtures the API refuses to mint.
func forgedLease(t *testing.T, masterToken, version, purpose, audience string, expiry time.Time) string {
	t.Helper()
	raw := version + leaseSep + purpose + leaseSep + audience + leaseSep +
		strconv.FormatInt(expiry.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(masterToken))
	if _, err := mac.Write([]byte(raw)); err != nil {
		t.Fatalf("hmac write: %v", err)
	}
	return raw + leaseSep + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// flipDigit changes the last decimal digit; flipHead64 changes the first
// character of a base64url segment. Both are minimal tamper operators.
func flipDigit(s string) string {
	if s == "" {
		return "1"
	}
	if s[len(s)-1] == '1' {
		return s[:len(s)-1] + "2"
	}
	return s[:len(s)-1] + "1"
}

func flipHead64(s string) string {
	if s == "" {
		return "A"
	}
	if s[0] == 'A' {
		return "B" + s[1:]
	}
	return "A" + s[1:]
}

// b64urlAlphabet is the unpadded base64url alphabet in canonical order.
const b64urlAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// tailBitAlias rewrites only the trailing padding bits of a base64url
// signature. A 32-byte HMAC encodes to 43 characters, i.e. 258 bits, so the
// last character carries 4 payload bits plus 2 padding bits that
// base64.RawURLEncoding.Strict requires to be zero. A lenient decoder reads
// back the identical 32 bytes from the alias, which is exactly the leniency
// these fixtures exist to refuse.
func tailBitAlias(t *testing.T, sig string, mask byte) string {
	t.Helper()
	if sig == "" || mask == 0 || mask > 3 {
		t.Fatalf("tailBitAlias: empty signature or mask %d", mask)
	}
	last := strings.IndexByte(b64urlAlphabet, sig[len(sig)-1])
	if last < 0 {
		t.Fatalf("signature tail byte %#x is not base64url", sig[len(sig)-1])
	}
	if byte(last)&0x03 != 0 {
		t.Fatalf("fixture signature tail already carries non-zero padding bits")
	}
	alias := sig[:len(sig)-1] + string(b64urlAlphabet[byte(last)|mask])
	lenient, err := base64.RawURLEncoding.DecodeString(alias)
	if err != nil {
		t.Fatalf("lenient decode of the alias failed: %v", err)
	}
	original, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		t.Fatalf("lenient decode of the fixture failed: %v", err)
	}
	if !bytes.Equal(original, lenient) {
		t.Fatalf("alias does not decode to the original %d signature bytes", len(original))
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(alias); err == nil {
		t.Fatalf("alias is accepted by Strict decoding, so it proves nothing")
	}
	return alias
}

// --- happy path ----------------------------------------------------------

func TestLeaseIssueVerifyRoundTripEveryPurpose(t *testing.T) {
	audiences := []string{"i7a3f9c1", "daemon_A-1", "a", strings.Repeat("z", 128)}
	for _, purpose := range allPurposes {
		for _, audience := range audiences {
			lease := mint(t, fakeMasterToken, purpose, audience, 24*time.Hour, baseTime)

			if again := mint(t, fakeMasterToken, purpose, audience, 24*time.Hour, baseTime); lease != again {
				t.Fatalf("%s/audience %d chars: mint is not deterministic", purpose, len(audience))
			}
			if got := len(strings.Split(lease, ".")); got != leaseSegmentCount {
				t.Fatalf("%s: %d segments, want %d", purpose, got, leaseSegmentCount)
			}
			for i := 0; i < len(lease); i++ {
				c := lease[i]
				safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
					c == '.' || c == '_' || c == '-'
				if !safe {
					t.Fatalf("%s: lease byte #%d (%#x) is not cookie-value safe", purpose, i, c)
				}
			}
			assertNoCredential(t, "lease string", lease, fakeMasterToken)

			claims, err := VerifyLease(fakeMasterToken, lease, purpose, audience, fakeClock(baseTime))
			if err != nil {
				t.Fatalf("verify(%s) failed: %v", purpose, err)
			}
			if claims.Purpose != purpose || claims.Audience != audience {
				t.Fatalf("%s: claims round-trip mismatch", purpose)
			}
			if want := wholeSecond(baseTime.Add(24 * time.Hour)); !claims.Expiry.Equal(want) {
				t.Fatalf("%s: expiry %v, want %v", purpose, claims.Expiry, want)
			}
		}
	}
}

func TestLeaseDefaultClockIsRealClock(t *testing.T) {
	audience := "i7a3f9c1"
	lease, err := IssueLease(fakeMasterToken, PurposeMain, audience, time.Hour, nil)
	if err != nil {
		t.Fatalf("mint with nil clock failed: %v", err)
	}
	claims, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience, nil)
	if err != nil {
		t.Fatalf("verify with nil clock failed: %v", err)
	}
	// nil clock must read the wall clock, so expiry-minus-ttl is ≈ now.
	if skew := time.Since(claims.Expiry.Add(-time.Hour)); skew < 0 || skew > time.Minute {
		t.Fatalf("nil clock did not track the real clock: skew %v", skew)
	}
	// A lease minted by the real clock is still refused by an injected clock
	// placed past its expiry — injection wins over the default.
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience,
		fakeClock(wholeSecond(time.Now()).Add(time.Hour))); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("injected expiry: err %v, want ErrLeaseExpired", err)
	}
}

// --- expiry boundary -----------------------------------------------------

func TestLeaseExpiryInstantBoundary(t *testing.T) {
	audience := "i7a3f9c1"
	lease := mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, baseTime)
	expiry := wholeSecond(baseTime.Add(time.Hour))
	if !expiry.Equal(expiry.Truncate(time.Second)) {
		t.Fatal("expiry is not held at second precision")
	}

	cases := []struct {
		name string
		now  time.Time
		want error
	}{
		{"one second before expiry", expiry.Add(-time.Second), nil},
		{"at the expiry second", expiry, ErrLeaseExpired},
		{"one second after expiry", expiry.Add(time.Second), ErrLeaseExpired},
		{"a day after expiry", expiry.Add(24 * time.Hour), ErrLeaseExpired},
	}
	for _, tc := range cases {
		_, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience, fakeClock(tc.now))
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err %v, want %v", tc.name, err, tc.want)
		}
		assertNoCredential(t, tc.name+" error", errText(err), fakeMasterToken)
	}
}

func TestLeaseClockJumpGetsNoGrace(t *testing.T) {
	audience := "i7a3f9c1"
	lease := mint(t, fakeMasterToken, PurposeDsh, audience, 10*time.Minute, baseTime)
	expiry := wholeSecond(baseTime.Add(10 * time.Minute))

	// Forward jump past expiry: expired at once, no grace.
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeDsh, audience, fakeClock(expiry)); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("forward jump: err %v, want ErrLeaseExpired", err)
	}
	// Backward jump: verification is stateless and decided by the injected now,
	// so an instant inside the window is valid again; nothing memoizes the
	// refusal. See TestLeaseVerificationIsStatelessAcrossRewind for the pinned
	// semantics.
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeDsh, audience,
		fakeClock(baseTime.Add(time.Minute))); err != nil {
		t.Fatalf("backward jump inside window: err %v, want valid", err)
	}
	// A mint clock more than 5min ahead trips the horizon even though the
	// signature is intact; exactly 5min of skew is the tolerated margin.
	ahead := mint(t, fakeMasterToken, PurposeDsh, audience, 24*time.Hour, baseTime.Add(10*time.Minute))
	if _, err := VerifyLease(fakeMasterToken, ahead, PurposeDsh, audience, fakeClock(baseTime)); !errors.Is(err, ErrLeaseExpiryTooFar) {
		t.Fatalf("mint clock 10min ahead: err %v, want ErrLeaseExpiryTooFar", err)
	}
	ok := mint(t, fakeMasterToken, PurposeDsh, audience, 24*time.Hour, baseTime.Add(5*time.Minute))
	if _, err := VerifyLease(fakeMasterToken, ok, PurposeDsh, audience, fakeClock(baseTime)); err != nil {
		t.Fatalf("mint clock 5min ahead: err %v, want valid", err)
	}
}

// TestLeaseVerificationIsStatelessAcrossRewind pins the semantics documented in
// lease.go: validity is a pure function of the injected now and the signed
// absolute expiry. A lease is refused the moment the clock reaches its expiry
// and becomes acceptable again if that clock is then rewound — there is no
// memory of the refusal, and no rewind ever extends the expiry itself. This is
// the accepted consequence of a stateless lease (§4.3.1 第 7 条, §5.F 第 1 条);
// the only way to a later expiry is a fresh mint.
func TestLeaseVerificationIsStatelessAcrossRewind(t *testing.T) {
	audience := "i7a3f9c1"
	lease := mint(t, fakeMasterToken, PurposeMain, audience, 10*time.Minute, baseTime)
	expiry := wholeSecond(baseTime.Add(10 * time.Minute))

	// 1. Valid before expiry.
	first, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience, fakeClock(baseTime))
	if err != nil {
		t.Fatalf("at mint time: err %v, want valid", err)
	}
	if !first.Expiry.Equal(expiry) {
		t.Fatalf("claims expiry %v, want %v", first.Expiry, expiry)
	}
	// 2. Pushed to expiry: refused.
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience, fakeClock(expiry)); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("at expiry: err %v, want ErrLeaseExpired", err)
	}
	// 3. Pushed further past expiry: still refused.
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience,
		fakeClock(expiry.Add(3*time.Minute))); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("3min past expiry: err %v, want ErrLeaseExpired", err)
	}
	// 4. Rewound to just before expiry: acceptable again, with the very same
	// signed expiry — no sliding renewal.
	after, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience,
		fakeClock(expiry.Add(-time.Second)))
	if err != nil {
		t.Fatalf("rewound before expiry: err %v, want valid", err)
	}
	if !after.Expiry.Equal(first.Expiry) {
		t.Fatalf("rewind changed the expiry: %v vs %v", after.Expiry, first.Expiry)
	}
	// 5. A rewind that stops past the expiry keeps it refused.
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience,
		fakeClock(expiry.Add(time.Hour))); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("rewound but still past expiry: err %v, want ErrLeaseExpired", err)
	}
	// 6. Only minting produces a new horizon, and it is capped at 24h.
	renewed, err := VerifyLease(fakeMasterToken, mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, expiry),
		PurposeMain, audience, fakeClock(expiry))
	if err != nil {
		t.Fatalf("freshly minted lease at the old expiry: err %v, want valid", err)
	}
	if !renewed.Expiry.After(expiry) {
		t.Fatalf("renewal did not move the expiry past %v", expiry)
	}
}

func TestLeaseVerifyHorizonIsNowPlus24h5min(t *testing.T) {
	audience := "i7a3f9c1"
	// IssueLease refuses past the 24h mint cap, so beyond-horizon fixtures come
	// from sealLease, the documented construction seam.
	cases := []struct {
		name   string
		expiry time.Time
		want   error
	}{
		{"exactly now+24h", baseTime.Add(24 * time.Hour), nil},
		{"exactly now+24h+5min", baseTime.Add(24*time.Hour + 5*time.Minute), nil},
		{"now+24h+5min+1s", baseTime.Add(24*time.Hour + 5*time.Minute + time.Second), ErrLeaseExpiryTooFar},
		{"now+30d", baseTime.Add(30 * 24 * time.Hour), ErrLeaseExpiryTooFar},
		{"already past an old expiry", baseTime.Add(-time.Second), ErrLeaseExpired},
	}
	for _, tc := range cases {
		lease, err := sealLease(fakeMasterToken, PurposeMain, audience, tc.expiry)
		if err != nil {
			t.Fatalf("%s: seal failed: %v", tc.name, err)
		}
		_, err = VerifyLease(fakeMasterToken, lease, PurposeMain, audience, fakeClock(baseTime))
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err %v, want %v", tc.name, err, tc.want)
		}
		assertNoCredential(t, tc.name+" error", errText(err), fakeMasterToken)
	}
}

// --- tampering -----------------------------------------------------------

func TestLeaseTamperedEveryFieldFails(t *testing.T) {
	audience := "i7a3f9c1"
	lease := mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, baseTime)
	parts := strings.Split(lease, ".")
	if len(parts) != leaseSegmentCount {
		t.Fatalf("format changed: %d segments", len(parts))
	}
	rejoin := func(version, purpose, aud, expiry, sig string) string {
		return strings.Join([]string{version, purpose, aud, expiry, sig}, leaseSep)
	}

	// Each row names the exact sentinel the verifier must return, so a row that
	// is rejected by the wrong layer (a signature check where the shape check
	// belongs, or the reverse) still fails the test.
	tampered := []struct {
		name string
		got  string
		want error
	}{
		{"version", rejoin("v2", parts[1], parts[2], parts[3], parts[4]), ErrLeaseMalformed},
		{"purpose", rejoin(parts[0], string(PurposePortal), parts[2], parts[3], parts[4]), ErrLeaseSignature},
		{"audience", rejoin(parts[0], parts[1], "i7a3f9c2", parts[3], parts[4]), ErrLeaseSignature},
		{"expiry", rejoin(parts[0], parts[1], parts[2], flipDigit(parts[3]), parts[4]), ErrLeaseSignature},
		{"signature", rejoin(parts[0], parts[1], parts[2], parts[3], flipHead64(parts[4])), ErrLeaseSignature},
		{"empty seg", rejoin(parts[0], parts[1], "", parts[3], parts[4]), ErrLeaseMalformed},
		{"truncated", lease[:len(lease)-4], ErrLeaseMalformed},
		{"prefix cut", lease[3:], ErrLeaseMalformed},
		{"appended", lease + leaseSep + "AAAA", ErrLeaseMalformed},
		{"no sig", strings.Join(parts[:4], leaseSep), ErrLeaseMalformed},
		{"empty sig", rejoin(parts[0], parts[1], parts[2], parts[3], ""), ErrLeaseMalformed},
		{"short sig", rejoin(parts[0], parts[1], parts[2], parts[3], parts[4][:len(parts[4])-1]), ErrLeaseMalformed},
		{"long sig", rejoin(parts[0], parts[1], parts[2], parts[3], parts[4]+"AA"), ErrLeaseMalformed},
		{"padded sig", rejoin(parts[0], parts[1], parts[2], parts[3], parts[4]+"=="), ErrLeaseMalformed},
		{"std base64", rejoin(parts[0], parts[1], parts[2], parts[3], "+/+/"+"A"), ErrLeaseMalformed},
		{"leading zero", rejoin(parts[0], parts[1], parts[2], "0"+parts[3], parts[4]), ErrLeaseMalformed},
		// A signed expiry must be canonical decimal: "+EPOCH" re-encodes to the
		// canonical body, so only the digit guard can refuse it. Without that
		// guard this row reaches the signature check and verifies.
		{"leading plus", rejoin(parts[0], parts[1], parts[2], "+"+parts[3], parts[4]), ErrLeaseMalformed},
		{"negative", rejoin(parts[0], parts[1], parts[2], "-1", parts[4]), ErrLeaseMalformed},
		{"space expiry", rejoin(parts[0], parts[1], parts[2], " "+parts[3], parts[4]), ErrLeaseMalformed},
		{"empty", "", ErrLeaseMalformed},
		{"dots only", ".....", ErrLeaseMalformed},
	}
	// Base64 tail-bit aliases: the 43rd character of the signature carries 4
	// payload bits plus 2 padding bits that Strict decoding requires to be zero.
	// These three rows differ only in those padding bits, so a lenient decoder
	// reads back the identical 32 bytes and the lease would verify — the rows
	// that kill dropping .Strict().
	tailRows := 0
	for _, mask := range []byte{1, 2, 3} {
		alias := tailBitAlias(t, parts[4], mask)
		tailRows++
		tampered = append(tampered, struct {
			name string
			got  string
			want error
		}{fmt.Sprintf("sig tail padding bits %d", mask),
			rejoin(parts[0], parts[1], parts[2], parts[3], alias), ErrLeaseMalformed})
	}
	if tailRows != 3 {
		t.Fatalf("only %d tail-padding fixtures, want 3 distinct masks", tailRows)
	}

	for _, tc := range tampered {
		_, err := VerifyLease(fakeMasterToken, tc.got, PurposeMain, audience, fakeClock(baseTime))
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err %v, want %v", tc.name, err, tc.want)
		}
		assertNoCredential(t, tc.name+" error", errText(err), fakeMasterToken)
	}

	// Coverage proof for §5.F 第 1 条 "HMAC 输入覆盖全部字段": the documented
	// signing input is version+purpose+audience+expiry, so a signature computed
	// over any input that drops one of them must fail, while the documented
	// recipe over the very same fields verifies.
	body := strings.Join(parts[:4], leaseSep)
	hmacOver := func(input string) string {
		mac := hmac.New(sha256.New, []byte(fakeMasterToken))
		if _, err := mac.Write([]byte(input)); err != nil {
			t.Fatalf("hmac write: %v", err)
		}
		return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}
	for _, input := range []string{
		parts[1] + leaseSep + parts[2] + leaseSep + parts[3], // version dropped
		leaseVersionTag + leaseSep + parts[2] + leaseSep + parts[3],
		leaseVersionTag + leaseSep + parts[1] + leaseSep + parts[3],
		leaseVersionTag + leaseSep + parts[1] + leaseSep + parts[2],
	} {
		if body+leaseSep+hmacOver(input) == lease {
			t.Fatalf("shortened signing input %q is the documented one", input)
		}
		if _, err := VerifyLease(fakeMasterToken, body+leaseSep+hmacOver(input), PurposeMain, audience,
			fakeClock(baseTime)); !errors.Is(err, ErrLeaseSignature) {
			t.Fatalf("signature over input missing a field: err %v, want ErrLeaseSignature", err)
		}
	}
	if _, err := VerifyLease(fakeMasterToken, body+leaseSep+hmacOver(body), PurposeMain, audience,
		fakeClock(baseTime)); err != nil {
		t.Fatalf("documented signing input did not verify: %v", err)
	}
	// Tampering while keeping the original signature fails on the signature,
	// not on a post-hoc field comparison.
	for _, got := range []string{
		rejoin(parts[0], string(PurposeDsh), parts[2], parts[3], parts[4]),
		rejoin(parts[0], parts[1], "i7a3f9c9", parts[3], parts[4]),
		rejoin(parts[0], parts[1], parts[2], flipDigit(parts[3]), parts[4]),
	} {
		if _, err := VerifyLease(fakeMasterToken, got, PurposeMain, audience, fakeClock(baseTime)); !errors.Is(err, ErrLeaseSignature) {
			t.Fatalf("field tampered with the original signature: err %v, want ErrLeaseSignature", err)
		}
	}
	// Holding the key is the trust root, so a re-signed lease is genuine: the
	// mint-side 24h cap (TestLeaseTTLBound) and the verify-side horizon
	// (TestLeaseVerifyHorizonIsNowPlus24h5min) are what bound it, and purpose
	// and audience still have to match the caller.
	reSigned := forgedLease(t, fakeMasterToken, leaseVersionTag, string(PurposeDsh), audience,
		wholeSecond(baseTime.Add(time.Hour)))
	if _, err := VerifyLease(fakeMasterToken, reSigned, PurposeDsh, audience, fakeClock(baseTime)); err != nil {
		t.Fatalf("re-signed dsh lease at dsh: err %v, want valid", err)
	}
	if _, err := VerifyLease(fakeMasterToken, reSigned, PurposeMain, audience, fakeClock(baseTime)); !errors.Is(err, ErrPurposeMismatch) {
		t.Fatalf("re-signed dsh lease at main: err %v, want ErrPurposeMismatch", err)
	}
}

func TestLeaseUnknownVersionAndPurposeFail(t *testing.T) {
	audience := "i7a3f9c1"
	expiry := wholeSecond(baseTime.Add(time.Hour))

	// The mint path refuses every purpose outside the enum...
	for _, purpose := range []Purpose{"admin", "", "MAIN", "main ", "portal1", "dsh/"} {
		if _, err := IssueLease(fakeMasterToken, purpose, audience, time.Hour, fakeClock(baseTime)); !errors.Is(err, ErrUnknownPurpose) {
			t.Fatalf("mint purpose (%d chars): err %v, want ErrUnknownPurpose", len(purpose), err)
		}
		if _, err := CookieName(purpose, audience); !errors.Is(err, ErrUnknownPurpose) {
			t.Fatalf("CookieName purpose (%d chars): err %v, want ErrUnknownPurpose", len(purpose), err)
		}
	}
	// ...and a forged, correctly signed unknown purpose never verifies.
	for _, purpose := range []string{"admin", "", "MAIN", "main "} {
		forged := forgedLease(t, fakeMasterToken, leaseVersionTag, purpose, audience, expiry)
		_, err := VerifyLease(fakeMasterToken, forged, PurposeMain, audience, fakeClock(baseTime))
		if !errors.Is(err, ErrLeaseMalformed) {
			t.Fatalf("forged purpose (%d chars): err %v, want ErrLeaseMalformed", len(purpose), err)
		}
	}
	// Unknown versions never verify, whichever shape they take.
	for _, version := range []string{"v0", "v2", "V1", "", "1", "v1.0"} {
		forged := forgedLease(t, fakeMasterToken, version, string(PurposeMain), audience, expiry)
		_, err := VerifyLease(fakeMasterToken, forged, PurposeMain, audience, fakeClock(baseTime))
		if !errors.Is(err, ErrLeaseMalformed) {
			t.Fatalf("version %q: err %v, want ErrLeaseMalformed", version, err)
		}
	}
	// Verify also refuses a caller asking for a purpose it must not use.
	lease := mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, baseTime)
	if _, err := VerifyLease(fakeMasterToken, lease, Purpose("admin"), audience, fakeClock(baseTime)); !errors.Is(err, ErrUnknownPurpose) {
		t.Fatalf("verify with unknown expected purpose: err %v, want ErrUnknownPurpose", err)
	}
	if _, err := VerifyLease(fakeMasterToken, lease, PurposeMain, "bad.aud", fakeClock(baseTime)); !errors.Is(err, ErrInvalidAudience) {
		t.Fatalf("verify with invalid expected audience: err %v, want ErrInvalidAudience", err)
	}
}

func TestLeasePurposeNotInterchangeable(t *testing.T) {
	audience := "i7a3f9c1"
	for _, minted := range allPurposes {
		lease := mint(t, fakeMasterToken, minted, audience, time.Hour, baseTime)
		for _, offered := range allPurposes {
			_, err := VerifyLease(fakeMasterToken, lease, offered, audience, fakeClock(baseTime))
			if offered == minted {
				if err != nil {
					t.Fatalf("%s lease offered to itself: err %v, want valid", minted, err)
				}
				continue
			}
			if !errors.Is(err, ErrPurposeMismatch) {
				t.Fatalf("%s lease offered to %s: err %v, want ErrPurposeMismatch", minted, offered, err)
			}
			assertNoCredential(t, "purpose swap error", errText(err), fakeMasterToken)
		}
	}
}

func TestLeaseAudienceIsolationAcrossDaemons(t *testing.T) {
	// One token, several processes: the audience is what keeps them apart, so a
	// restart (new instance_id) invalidates that daemon's own leases while
	// other daemons are untouched (§2.5 第 8 条).
	const daemonA, daemonB = "inst-a1", "inst-b2"
	leaseA := mint(t, fakeMasterToken, PurposeMain, daemonA, time.Hour, baseTime)

	if _, err := VerifyLease(fakeMasterToken, leaseA, PurposeMain, daemonA, fakeClock(baseTime)); err != nil {
		t.Fatalf("own audience: err %v, want valid", err)
	}
	if _, err := VerifyLease(fakeMasterToken, leaseA, PurposeMain, daemonB, fakeClock(baseTime)); !errors.Is(err, ErrAudienceMismatch) {
		t.Fatalf("cross daemon: err %v, want ErrAudienceMismatch", err)
	}
	if _, err := VerifyLease(fakeMasterToken, leaseA, PurposeMain, "inst-a3", fakeClock(baseTime)); !errors.Is(err, ErrAudienceMismatch) {
		t.Fatalf("restarted daemon: err %v, want ErrAudienceMismatch", err)
	}
	leaseB := mint(t, fakeMasterToken, PurposePortal, daemonB, time.Hour, baseTime)
	if _, err := VerifyLease(fakeMasterToken, leaseB, PurposePortal, daemonA, fakeClock(baseTime)); !errors.Is(err, ErrAudienceMismatch) {
		t.Fatalf("daemon B portal lease at daemon A: err %v, want ErrAudienceMismatch", err)
	}
	// Both daemons keep working with their own audience and Cookie name.
	nameA, err := CookieName(PurposeMain, daemonA)
	if err != nil || nameA != "mw_main_inst-a1_lease" {
		t.Fatalf("daemon A cookie: %q %v", nameA, err)
	}
	nameB, err := CookieName(PurposePortal, daemonB)
	if err != nil || nameB != "mw_portal_inst-b2_lease" {
		t.Fatalf("daemon B cookie: %q %v", nameB, err)
	}
	if nameA == nameB {
		t.Fatal("cookie names collide across daemons")
	}
}

// --- key handling --------------------------------------------------------

func TestLeaseMasterTokenRotationInvalidates(t *testing.T) {
	audience := "i7a3f9c1"
	lease := mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, baseTime)

	if _, err := VerifyLease(rotatedMasterToken, lease, PurposeMain, audience, fakeClock(baseTime)); !errors.Is(err, ErrLeaseSignature) {
		t.Fatalf("rotated key: err %v, want ErrLeaseSignature", err)
	}
	fresh := mint(t, rotatedMasterToken, PurposeMain, audience, time.Hour, baseTime)
	if _, err := VerifyLease(fakeMasterToken, fresh, PurposeMain, audience, fakeClock(baseTime)); !errors.Is(err, ErrLeaseSignature) {
		t.Fatalf("old key on fresh lease: err %v, want ErrLeaseSignature", err)
	}
	if _, err := VerifyLease(rotatedMasterToken, fresh, PurposeMain, audience, fakeClock(baseTime)); err != nil {
		t.Fatalf("new key on fresh lease: err %v, want valid", err)
	}
	// A lease minted before rotation must not gain a second life under the new
	// key by way of a re-verify loop.
	if _, err := VerifyLease(rotatedMasterToken, lease, PurposeMain, audience,
		fakeClock(baseTime.Add(time.Minute))); err == nil {
		t.Fatal("pre-rotation lease verified under the rotated key")
	}
}

func TestLeaseEmptyMasterTokenRefusesEverywhere(t *testing.T) {
	audience := "i7a3f9c1"
	valid := mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, baseTime)
	for _, token := range []string{"", "   ", "\t", "\n"} {
		lease, err := IssueLease(token, PurposeMain, audience, time.Hour, fakeClock(baseTime))
		if !errors.Is(err, ErrEmptyLeaseKey) || lease != "" {
			t.Fatalf("mint with key of %d blanks: lease len %d err %v, want refusal", len(token), len(lease), err)
		}
		if _, err := VerifyLease(token, valid, PurposeMain, audience, fakeClock(baseTime)); !errors.Is(err, ErrEmptyLeaseKey) {
			t.Fatalf("verify with key of %d blanks: err %v, want ErrEmptyLeaseKey", len(token), err)
		}
		if _, err := sealLease(token, PurposeMain, audience, baseTime.Add(time.Hour)); !errors.Is(err, ErrEmptyLeaseKey) {
			t.Fatalf("seal with key of %d blanks: err %v", len(token), err)
		}
	}
}

func TestLeaseTTLBound(t *testing.T) {
	audience := "i7a3f9c1"
	cases := []struct {
		ttl  time.Duration
		want error
	}{
		{time.Second, nil},
		{15 * time.Second, nil},
		{24 * time.Hour, nil},
		{24*time.Hour + time.Second, ErrLeaseTTLTooLong},
		{48 * time.Hour, ErrLeaseTTLTooLong},
		{365 * 24 * time.Hour, ErrLeaseTTLTooLong},
		{0, ErrLeaseTTLTooShort},
		{-time.Hour, ErrLeaseTTLTooShort},
		{999 * time.Millisecond, ErrLeaseTTLTooShort},
	}
	for _, tc := range cases {
		lease, err := IssueLease(fakeMasterToken, PurposeMain, audience, tc.ttl, fakeClock(baseTime))
		if !errors.Is(err, tc.want) {
			t.Fatalf("ttl %v: err %v, want %v", tc.ttl, err, tc.want)
		}
		if tc.want == nil && lease == "" {
			t.Fatalf("ttl %v: empty lease", tc.ttl)
		}
		assertNoCredential(t, "ttl error", errText(err), fakeMasterToken)
	}
	// The longest minted lease still lands inside the verification horizon.
	longest := mint(t, fakeMasterToken, PurposeMain, audience, MaxLeaseTTL, baseTime)
	if _, err := VerifyLease(fakeMasterToken, longest, PurposeMain, audience, fakeClock(baseTime)); err != nil {
		t.Fatalf("24h lease at mint time: err %v, want valid", err)
	}
}

// --- cookie naming -------------------------------------------------------

func TestCookieNamePerDaemon(t *testing.T) {
	name, err := CookieName(PurposeMain, "i7a3f9c1")
	if err != nil {
		t.Fatalf("CookieName failed: %v", err)
	}
	if name != "mw_main_i7a3f9c1_lease" {
		t.Fatalf("name %q, want mw_main_i7a3f9c1_lease", name)
	}
	for i := 0; i < 3; i++ {
		if again, err := CookieName(PurposeMain, "i7a3f9c1"); err != nil || again != name {
			t.Fatalf("unstable name for one daemon+purpose: %q %v", again, err)
		}
	}

	seen := map[string]string{}
	for _, purpose := range allPurposes {
		for _, audience := range []string{"i7a3f9c1", "inst-b2", "daemon_A-1"} {
			got, err := CookieName(purpose, audience)
			if err != nil {
				t.Fatalf("CookieName(%s): %v", purpose, err)
			}
			want := cookieNamePrefix + string(purpose) + cookieNameSep + audience + cookieNameSuffix
			if got != want {
				t.Fatalf("CookieName(%s) = %q, want %q", purpose, got, want)
			}
			if prev, dup := seen[got]; dup {
				t.Fatalf("cookie name %q reused by %q", got, prev)
			}
			seen[got] = string(purpose) + "/" + audience
		}
	}

	// Illegal audiences are refused so no caller can smuggle '.', '=', a space
	// or a non-ASCII byte into a Cookie name — the same rule mint enforces, so
	// every nameable audience also yields a legal Cookie value.
	for _, bad := range []string{"", "a.b", "a b", "a=b", "a;b", "a,b", "a/b", "a\\b", "é", "带 token", strings.Repeat("x", 129)} {
		if _, err := CookieName(PurposeDsh, bad); !errors.Is(err, ErrInvalidAudience) {
			t.Fatalf("audience %d bytes: err %v, want ErrInvalidAudience", len(bad), err)
		}
		if _, err := IssueLease(fakeMasterToken, PurposeDsh, bad, time.Hour, fakeClock(baseTime)); !errors.Is(err, ErrInvalidAudience) {
			t.Fatalf("mint audience %d bytes: err %v, want ErrInvalidAudience", len(bad), err)
		}
	}
	if _, err := CookieName(Purpose("admin"), "i7a3f9c1"); !errors.Is(err, ErrUnknownPurpose) {
		t.Fatalf("unknown purpose: err %v, want ErrUnknownPurpose", err)
	}
}

// --- credential hygiene --------------------------------------------------

func TestLeaseNothingLeaksAcrossEveryFailure(t *testing.T) {
	audience := "i7a3f9c1"
	tokens := []string{fakeMasterToken, rotatedMasterToken}
	lease := mint(t, fakeMasterToken, PurposeMain, audience, time.Hour, baseTime)
	farLease, err := sealLease(fakeMasterToken, PurposeMain, audience, baseTime.Add(30*24*time.Hour))
	if err != nil {
		t.Fatalf("seal far lease: %v", err)
	}

	failures := []struct {
		name string
		err  error
	}{
		{"empty key mint", func() error { _, e := IssueLease("", PurposeMain, audience, time.Hour, fakeClock(baseTime)); return e }()},
		{"empty key verify", func() error { _, e := VerifyLease("", lease, PurposeMain, audience, fakeClock(baseTime)); return e }()},
		{"unknown purpose mint", func() error {
			_, e := IssueLease(fakeMasterToken, Purpose("admin"), audience, time.Hour, fakeClock(baseTime))
			return e
		}()},
		{"bad audience mint", func() error {
			_, e := IssueLease(fakeMasterToken, PurposeMain, "bad.aud", time.Hour, fakeClock(baseTime))
			return e
		}()},
		{"ttl too long", func() error {
			_, e := IssueLease(fakeMasterToken, PurposeMain, audience, 25*time.Hour, fakeClock(baseTime))
			return e
		}()},
		{"ttl too short", func() error {
			_, e := IssueLease(fakeMasterToken, PurposeMain, audience, 0, fakeClock(baseTime))
			return e
		}()},
		{"malformed", func() error {
			_, e := VerifyLease(fakeMasterToken, "nonsense", PurposeMain, audience, fakeClock(baseTime))
			return e
		}()},
		{"signature", func() error {
			_, e := VerifyLease(rotatedMasterToken, lease, PurposeMain, audience, fakeClock(baseTime))
			return e
		}()},
		{"purpose swap", func() error {
			_, e := VerifyLease(fakeMasterToken, lease, PurposeDsh, audience, fakeClock(baseTime))
			return e
		}()},
		{"audience mismatch", func() error {
			_, e := VerifyLease(fakeMasterToken, lease, PurposeMain, "other1", fakeClock(baseTime))
			return e
		}()},
		{"expired", func() error {
			_, e := VerifyLease(fakeMasterToken, lease, PurposeMain, audience, fakeClock(baseTime.Add(2*time.Hour)))
			return e
		}()},
		{"too far", func() error {
			_, e := VerifyLease(fakeMasterToken, farLease, PurposeMain, audience, fakeClock(baseTime))
			return e
		}()},
		{"cookie bad audience", func() error { _, e := CookieName(PurposePortal, "bad.aud"); return e }()},
	}
	for _, tc := range failures {
		if tc.err == nil {
			t.Fatalf("%s: expected a failure", tc.name)
		}
		text := errText(tc.err)
		assertNoCredential(t, tc.name+" error", text, tokens...)
		// No error may echo the lease, its head or its tail.
		for _, frag := range []string{lease, lease[:6], lease[len(lease)-6:], farLease[:6]} {
			if strings.Contains(text, frag) {
				t.Fatalf("%s error echoes the lease (%d bytes)", tc.name, len(frag))
			}
		}
	}

	// Claims expose only purpose/audience/expiry; the key is nowhere in them.
	claims, err := VerifyLease(fakeMasterToken, lease, PurposeMain, audience, fakeClock(baseTime))
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	assertNoCredential(t, "claims", string(claims.Purpose)+claims.Audience, tokens...)
	// Every sentinel error is a static string that mentions neither credential.
	for _, sentinel := range []error{ErrEmptyLeaseKey, ErrUnknownPurpose, ErrInvalidAudience,
		ErrLeaseTTLTooShort, ErrLeaseTTLTooLong, ErrLeaseMalformed, ErrLeaseSignature,
		ErrPurposeMismatch, ErrAudienceMismatch, ErrLeaseExpired, ErrLeaseExpiryTooFar} {
		assertNoCredential(t, "sentinel "+sentinel.Error(), sentinel.Error(), tokens...)
	}
}

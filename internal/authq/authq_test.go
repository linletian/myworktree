package authq

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// previewQuery renders a query as `name=<len N>` per parameter, so a
// failing assertion can never echo a token or lease value.
func previewQuery(raw string) string {
	if raw == "" {
		return ""
	}
	segs := strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' })
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		name, _, _ := strings.Cut(s, "=")
		out = append(out, fmt.Sprintf("%s=<%d>", name, len(s)-len(name)-1))
	}
	return strings.Join(out, "&")
}

// cookieNames lists every cookie name across h's Cookie headers, in order.
// Names carry no credential value; they are what failures report.
func cookieNames(h http.Header) []string {
	var names []string
	for _, v := range h.Values("Cookie") {
		for _, part := range strings.Split(v, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, _, _ := strings.Cut(part, "=")
			names = append(names, name)
		}
	}
	return names
}

// credentialParamNames lists the token/mw_lease parameters present.
func credentialParamNames(raw string) []string {
	var names []string
	for _, s := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' }) {
		name, _, _ := strings.Cut(s, "=")
		if name == "token" || name == LeaseQueryParam {
			names = append(names, name)
		}
	}
	return names
}

func TestStripToken(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"directory=/x", "directory=/x"},
		{"token=secret123", ""},
		{"directory=/x&token=secret123", "directory=%2Fx"},
		{"token=secret123&session=abc", "session=abc"},
		{"session=abc&token=secret123&plan=1", "plan=1&session=abc"},
		// semicolon separators: url.ParseQuery treats ";" as a separator and
		// rejects the query as malformed ("; is not a valid separator"), so
		// StripToken drops the whole query (fail-closed, PR #166).
		{"a=1;token=sec;b=2", ""},
		// malformed %-escape: parse fails, the whole query is dropped
		// (fail-closed, PR #166) — a credential-free malformed query is
		// dropped too, because it cannot be proven credential-free.
		{"token=abc%zz&dir=x", ""},
		{"dir=x&token=abc%zz", ""},
		{"a=1;token=abc%zz;b=2", ""},
		{"dir=%zz&x=1", ""},
		// PR #166 review input: a percent-encoded credential key inside a
		// malformed query must not survive the fail-closed path.
		{"token=visible&to%6ben=encoded-secret&bad=%", ""},
		{"mw%5flease=x&token=a&bad=%", ""},
		// percent-encoded credential keys in a cleanly parsed query still
		// decode to token/mw_lease and are deleted; unrelated parameters are
		// preserved. (A clean parse with a credential-free decoded key set
		// round-trips verbatim — see TestStripTokenCleanQueryWithoutCredentialRoundTrips.)
		{"to%6ben=secret&keep=1", "keep=1"},
		{"keep=1&to%6ben=secret", "keep=1"},
		{"mw%5flease=x&keep=1", "keep=1"},
		{"keep=1&mw%5flease=x&keep2=2&keep=3", "keep=1&keep=3&keep2=2"},

		// mw_lease rides the same path as token (PLAN §5.F 第 9 条):
		// both credentials go, unrelated parameters keep order and
		// original encoding.
		{"mw_lease=L1", ""},
		{"a=1&mw_lease=L1", "a=1"},
		{"mw_lease=L1&a=1", "a=1"},
		{"directory=/x&mw_lease=L1&token=secret123", "directory=%2Fx"},
		{"token=T&mw_lease=L&a=1", "a=1"},
		{"mw_lease=L1&mw_lease=L2&a=1", "a=1"},
		{"a=1&mw_lease=L1&b=2&token=T&c=3", "a=1&b=2&c=3"},
		// unrelated mw_ / lookalike parameter names are NOT credentials
		// and must survive.
		{"mw_other=keep&mw_lease=L1", "mw_other=keep"},
		{"mw_leased=keep", "mw_leased=keep"},
		{"MW_lease=keep&token=T", "MW_lease=keep"},
		// semicolon separators with mw_lease: url.ParseQuery rejects ";"
		// separators as malformed, so the whole query is dropped
		// (fail-closed, PR #166).
		{"a=1;mw_lease=L1;b=2", ""},
		{"a=1&mw_lease=L%zz;b=2", ""},
		{"a=1;mw_lease=L1&token=%zz", ""},
		// Malformed query with no credential at all: still dropped
		// (fail-closed, PR #166 — a query the parser rejects cannot be
		// proven credential-free, so nothing about it is preserved).
		{"dir=%zz&mw_other=1", ""},
	}
	for i, c := range cases {
		got := StripToken(c.in)
		if got != c.want {
			t.Fatalf("case %d: got %d param(s) [%s], want [%s]",
				i, len(credentialParamNames(got))+len(otherParamNames(got)),
				previewQuery(got), previewQuery(c.want))
		}
		if names := credentialParamNames(got); len(names) > 0 {
			t.Fatalf("case %d: credential parameter(s) %v survived stripping", i, names)
		}
	}
}

// otherParamNames lists every non-credential parameter name in order.
func otherParamNames(raw string) []string {
	var names []string
	for _, s := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' }) {
		name, _, _ := strings.Cut(s, "=")
		if name != "token" && name != LeaseQueryParam {
			names = append(names, name)
		}
	}
	return names
}

// TestStripTokenNoCredentialInOutput proves the return value carries
// neither the master token nor the lease, whatever the shape of the query.
//
// The percent-encoded credential-key inputs are part of the PR #166 review
// fix: credentialParamNames only recognizes the literal token/mw_lease
// names, so an encoded key (`to%6ben`, `mw%5flease`) that a downstream
// decoder would resolve is NOT a credential by its name test — the value
// scan below is what must catch the leak for those shapes.
func TestStripTokenNoCredentialInOutput(t *testing.T) {
	token := "mw_secret_token_value_1234"
	lease := "v1.main.audience.12345.sig"
	for _, in := range []string{
		"token=" + token,
		"token=" + token + "&mw_lease=" + lease,
		"mw_lease=" + lease + "&a=1",
		"a=1;token=" + token + ";mw_lease=" + lease,
		"token=" + token + "%zz&mw_lease=" + lease,
		"dir=%zz&token=" + token,
		// percent-encoded credential keys, in a malformed query (the PR #166
		// review's bypass input) and alone.
		"token=visible&to%6ben=" + token + "&mw%5flease=" + lease + "&bad=%",
	} {
		got := StripToken(in)
		if strings.Contains(got, token) || strings.Contains(got, lease) {
			t.Fatalf("credential survived in %d other param(s) (%s)",
				len(otherParamNames(got)), previewQuery(got))
		}
		if names := credentialParamNames(got); len(names) > 0 {
			t.Fatalf("credential parameter(s) %v survived", names)
		}
	}
}

// TestStripTokenCleanQueryWithoutCredentialRoundTrips pins the other half of
// the fail-closed change: a query that parses cleanly and carries no
// credential is returned verbatim, so unrelated encoding and order survive.
func TestStripTokenCleanQueryWithoutCredentialRoundTrips(t *testing.T) {
	for _, in := range []string{
		"directory=/x",
		"mw_leased=keep",
		"MW_lease=keep",
		"mw_other=keep",
		"a=1&b=%2F",
	} {
		if got := StripToken(in); got != in {
			t.Fatalf("clean credential-free query must round-trip verbatim: got %s, want %s",
				previewQuery(got), previewQuery(in))
		}
	}
}

func TestStripMyworktreeCookies(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"no headers", nil, nil},
		{"single mw_ cookie only", []string{"mw_token=abc"}, nil},
		{"mixed keeps order", []string{"theme=dark; mw_token=abc; sid=s1"}, []string{"theme=dark; sid=s1"}},
		{"all cookies in one header removed", []string{"mw_token=a; mw_lease=b"}, nil},
		{"multiple headers, per header filter", []string{
			"mw_main_inst1_lease=L1; theme=dark",
			"mw_dsh_inst1_lease=L2",
			"sid=s1; mw_portal_inst1_lease=L3; pref=2",
		}, []string{
			"theme=dark",
			"sid=s1; pref=2",
		}},
		{"every mw_ name pattern", []string{
			"keep=1; mw_token=a; mw_lease=b; mw_main_X_lease=c; mw_dsh_X_lease=d; mw_portal_X_lease=e; keep2=2",
		}, []string{"keep=1; keep2=2"}},
		{"empty header stays absent", []string{""}, nil},
		{"empty segments", []string{"theme=dark;;sid=s1"}, []string{"theme=dark; sid=s1"}},
		{"whitespace padded", []string{"  theme=dark  ;  mw_token=a  "}, []string{"theme=dark"}},
		// Only separator/edge padding is normalized: a value that itself
		// contains a run of spaces keeps those bytes.
		{"inner space run kept", []string{"a=1  2; mw_token=x"}, []string{"a=1  2"}},
		// case: cookie names match verbatim — MW_ is not our prefix.
		{"case variant name kept", []string{"MW_token=a; Mw_Lease=b; mw_token=c"}, []string{"MW_token=a; Mw_Lease=b"}},
		// unrelated cookie values kept verbatim: = inside the value,
		// malformed %-escapes, quoted values, empty values.
		{"verbatim values", []string{
			"sig=a=b=c; esc=%zz%41; q=\"a b\"; empty=; mw_token=x",
		}, []string{"sig=a=b=c; esc=%zz%41; q=\"a b\"; empty="}},
		{"name only cookie kept", []string{"flag; mw_lease=L"}, []string{"flag"}},
		{"mw_ exact prefix name removed", []string{"mw_=x; keep=1"}, []string{"keep=1"}},
		{"lookalike names kept", []string{"mw=1; mwtoken=2; _mw_token=4"}, []string{"mw=1; mwtoken=2; _mw_token=4"}},
		// mw_leased starts with the mw_ prefix, so it goes too: the
		// cookie rule is a prefix test, unlike the exact-name query rule.
		{"mw_ prefixed lookalike removed", []string{"mw_leased=3; keep=1"}, []string{"keep=1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range c.in {
				h.Add("Cookie", v)
			}
			StripMyworktreeCookies(h)
			got := h.Values("Cookie")
			if len(got) == 0 && len(c.want) == 0 {
				if _, ok := h["Cookie"]; ok {
					t.Fatalf("empty result must delete the Cookie header entirely")
				}
				return
			}
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("got %d header(s) names=%v, want %d header(s) %q",
					len(got), cookieNames(h), len(c.want), c.want)
			}
			if _, ok := h["Cookie"]; !ok {
				t.Fatalf("expected the Cookie header to survive")
			}
			for _, v := range got {
				for _, part := range strings.Split(v, ";") {
					name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
					if strings.HasPrefix(name, CookiePrefix) {
						t.Fatalf("myworktree cookie %q survived the filter", name)
					}
				}
			}
		})
	}
}

// TestStripMyworktreeCookiesLeakProof feeds realistic lease-shaped values
// and proves nothing myworktree-minted reaches the upstream header set,
// while an unrelated credential of someone else's survives untouched.
func TestStripMyworktreeCookiesLeakProof(t *testing.T) {
	lease := "v1.main.0f1e2d3c4b5a.1798761600." + strings.Repeat("s", 43) + "sig"
	h := http.Header{}
	h.Add("Cookie", "mw_main_0f1e2d3c4b5a_lease="+lease)
	h.Add("Cookie", "mw_dsh_0f1e2d3c4b5a_lease="+lease+"; theme=dark")
	h.Add("Cookie", "legacy_upstream_auth=not-ours; mw_token="+lease)
	StripMyworktreeCookies(h)
	for _, v := range h.Values("Cookie") {
		if strings.Contains(v, lease) || strings.Contains(v, CookiePrefix) {
			t.Fatalf("myworktree credential survived in %d cookie(s) named %v",
				len(cookieNames(h)), cookieNames(h))
		}
	}
	if got := cookieNames(h); strings.Join(got, ",") != "theme,legacy_upstream_auth" {
		t.Fatalf("kept cookie names = %v, want the two unrelated cookies in header order", got)
	}
	if v := strings.Join(h.Values("Cookie"), "; "); !strings.Contains(v, "legacy_upstream_auth=not-ours") ||
		!strings.Contains(v, "theme=dark") {
		t.Fatalf("unrelated cookies must survive verbatim, got names %v", cookieNames(h))
	}
}

// TestStripMyworktreeCookiesLeavesOtherHeadersAlone proves the filter
// touches nothing but Cookie.
func TestStripMyworktreeCookiesLeavesOtherHeadersAlone(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer abc")
	h.Set("X-Upstream", "mw_-shaped-value; mw_token=x")
	h.Add("Cookie", "mw_lease=L")
	StripMyworktreeCookies(h)
	if _, ok := h["Cookie"]; ok {
		t.Fatalf("Cookie header should have been deleted, names=%v", cookieNames(h))
	}
	if h.Get("Authorization") != "Bearer abc" {
		t.Fatalf("Authorization header must be untouched")
	}
	if h.Get("X-Upstream") != "mw_-shaped-value; mw_token=x" {
		t.Fatalf("non-Cookie header must be untouched")
	}
}

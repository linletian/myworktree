package portal

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPortalLoginProjectHint pins the one-line, pre-auth project hint on the
// Portal login card (issue #139 follow-up): only the holder's own masked
// project label, HTML-escaped, no daemonID/copy command/token, no old
// "Enter your auth token to continue" subtitle, and no-store so a holder
// migration cannot leave a cached identity behind.
func TestPortalLoginProjectHint(t *testing.T) {
	cases := []struct {
		repo string
		want string
		full string
	}{
		{"ABC-project-XYZ", "This Portal belongs to ABC***XYZ.", "ABC-project-XYZ"},
		{"app", "This Portal belongs to ***.", ""},
		{"项目名称测试", "This Portal belongs to 项***试.", "项目名称测试"},
		{"AB<project>XYZ", "This Portal belongs to AB&lt;***XYZ.", "AB<project>XYZ"},
		{"AB&project&XYZ", "This Portal belongs to AB&amp;***XYZ.", "AB&project&XYZ"},
	}
	for _, tc := range cases {
		t.Run(tc.repo, func(t *testing.T) {
			p := newTestPortal(Config{PortalPort: 12345, RegistryDir: t.TempDir(), RepoName: tc.repo})
			rec := httptest.NewRecorder()
			p.handleDashboard(rec, httptest.NewRequest(http.MethodGet, "/", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET / status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tc.want) {
				t.Errorf("login page missing hint %q", tc.want)
			}
			if strings.Contains(body, "{{PORTAL_PROJECT}}") {
				t.Error("PORTAL_PROJECT placeholder is not substituted")
			}
			if strings.Contains(body, "Enter your auth token to continue") {
				t.Error("the old explanatory subtitle must be removed")
			}
			if tc.full != "" && strings.Contains(body, tc.full) {
				t.Errorf("login page exposes the full project name %q", tc.full)
			}
			if strings.Contains(body, "daemonID") || strings.Contains(body, "get-auth") {
				t.Error("login hint must not include daemonID/get-auth instructions")
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", cc)
			}
			if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
				t.Errorf("CSP missing/empty: %q", csp)
			}
		})
	}
}

package opencode_web

import (
	"regexp"
	"strconv"
	"strings"
)

// Supported version ranges [min, max) for the injected hide script
// (WORKTREE-ISOLATION.md §4.7 L1). The hide script targets specific DOM
// anchors in the new layout; outside these ranges it may silently stop hiding,
// so the frontend shows a persistent "hiding not verified" warning. Unlike
// reasonix's fail-fast gate, this is advisory only: the instance still starts
// and serves.
//
// The 2.x entries (2.2.7, 2.4.4) are exact verified points, not a promise
// about an entire major series: each half-open range [min, min+patch) means
// the hide script's injection/hiding has been verified for exactly that min
// version, and every version between the points stays unverified and keeps
// the warning. [1.18.0,1.19.0) predates T07: it is a legacy 1.18-series
// window kept as-is, covering the whole 1.18.x minor rather than a per-point
// acceptance, so it carries no acceptance-record binding.
// The 2.x bindings are independent, one per acceptance record:
//   - 2.2.7: T06 acceptance, bound to commit 75695f9
//     (docs/plans/fix-issue159/evidence/acceptance-v2.2.7.md).
//   - 2.4.4: T06b acceptance, bound to commit 44908d4
//     (docs/plans/fix-issue159/evidence/acceptance-v2.4.4.md).
var supportedVersionRanges = [][2]string{
	{"1.18.0", "1.19.0"},
	{"2.2.7", "2.2.8"},
	{"2.4.4", "2.4.5"},
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// parseVersion extracts the first x.y.z semver from `opencode --version`
// output ("1.18.16" / "opencode 1.18.16" / "dev").
func parseVersion(out string) (string, bool) {
	m := versionRe.FindStringSubmatch(out)
	if len(m) != 4 {
		return "", false
	}
	return m[1] + "." + m[2] + "." + m[3], true
}

// versionLess reports whether a < b for x.y.z versions.
func versionLess(a, b string) bool {
	pa, oka := splitVersion(a)
	pb, okb := splitVersion(b)
	if !oka || !okb {
		return false
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func splitVersion(v string) ([3]int, bool) {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// isSupportedVersion reports whether v is within any supported [min, max)
// range. An unknown (empty) version is tolerated so a "dev" build cannot be
// blocked.
func isSupportedVersion(v string) bool {
	if v == "" {
		return true
	}
	for _, r := range supportedVersionRanges {
		if !versionLess(v, r[0]) && versionLess(v, r[1]) {
			return true
		}
	}
	return false
}

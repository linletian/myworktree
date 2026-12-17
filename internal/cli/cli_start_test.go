package cli

import (
	"errors"
	"io"
	"log"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"myworktree/internal/app"
)

// This file pins T15 (PLAN §2.3 第 7 条, TASK T15): `mw start <flags>` is
// equivalent to bare `mw <flags>`, and any extra positional argument is a
// usage error instead of a daemon started with flags silently ignored past the
// first positional. Nothing here starts a daemon: Run is exercised through the
// startCmdFn seam, and the startup grammar through parseStartConfig.

type startCall struct {
	prog string
	args []string
}

// swapStartCmd replaces the launch path for the duration of one test and
// restores the production default afterwards, so a forgotten cleanup cannot
// leak into another test.
func swapStartCmd(t *testing.T, fn func(*log.Logger, string, []string) error) {
	t.Helper()
	old := startCmdFn
	t.Cleanup(func() { startCmdFn = old })
	startCmdFn = fn
}

// TestRunStartSubcommandIsStrippedAndEquivalentToBareForm pins the dispatch
// contract: the exact lowercase `start` token is removed and the remaining
// vector is byte-identical to the bare form; prog is still args[0].
func TestRunStartSubcommandIsStrippedAndEquivalentToBareForm(t *testing.T) {
	var calls []startCall
	swapStartCmd(t, func(_ *log.Logger, prog string, args []string) error {
		calls = append(calls, startCall{prog: prog, args: append([]string(nil), args...)})
		return nil
	})
	discard := log.New(io.Discard, "", 0)

	if code := Run([]string{"mw", "--listen", "127.0.0.1:8787", "--portal-port", "12346"}, discard); code != 0 {
		t.Fatalf("bare form: exit code %d, want 0", code)
	}
	if code := Run([]string{"mw", "start", "--listen", "127.0.0.1:8787", "--portal-port", "12346"}, discard); code != 0 {
		t.Fatalf("start form: exit code %d, want 0", code)
	}
	if code := Run([]string{"mw", "start"}, discard); code != 0 {
		t.Fatalf("`mw start` with no flags: exit code %d, want 0", code)
	}
	if code := Run([]string{"mw"}, discard); code != 0 {
		t.Fatalf("bare `mw` with no flags: exit code %d, want 0", code)
	}

	if len(calls) != 4 {
		t.Fatalf("expected 4 dispatches, got %d", len(calls))
	}
	bare, start, startEmpty, bareEmpty := calls[0], calls[1], calls[2], calls[3]
	if bare.prog != "mw" || start.prog != "mw" {
		t.Fatalf("prog must stay args[0]: bare %q start %q", bare.prog, start.prog)
	}
	if !reflect.DeepEqual(bare.args, start.args) {
		t.Fatalf("start form args %v must equal bare form %v", start.args, bare.args)
	}
	for _, a := range start.args {
		if a == "start" {
			t.Fatalf("`start` token leaked into the startup vector: %v", start.args)
		}
	}
	if len(startEmpty.args) != 0 {
		t.Fatalf("`mw start` must reach the launch path with no args, got %v", startEmpty.args)
	}
	if len(bareEmpty.args) != 0 {
		t.Fatalf("bare `mw` must reach the launch path with no args, got %v", bareEmpty.args)
	}
}

// TestRunDoesNotTreatOtherFirstArgsAsStart pins the exact-match rule: only the
// precise lowercase token `start` is stripped, so `startfoo`, `Start` and any
// other positional reach the launch path intact (and are then rejected by the
// parser, pinned separately below).
func TestRunDoesNotTreatOtherFirstArgsAsStart(t *testing.T) {
	var calls []startCall
	swapStartCmd(t, func(_ *log.Logger, prog string, args []string) error {
		calls = append(calls, startCall{prog: prog, args: append([]string(nil), args...)})
		return nil
	})
	discard := log.New(io.Discard, "", 0)

	for _, first := range []string{"startfoo", "Start", "started", "star"} {
		Run([]string{"mw", first}, discard) // code is pinned in the exit-code test
		last := calls[len(calls)-1]
		want := []string{first}
		if !reflect.DeepEqual(last.args, want) {
			t.Fatalf("%q must reach the launch path unstripped as %v, got %v", first, want, last.args)
		}
	}
}

// TestRunKnownSubcommandsNeverReachStart pins that T15 did not disturb the
// existing dispatch: version and config are handled by their own paths and the
// launch path is never entered.
func TestRunKnownSubcommandsNeverReachStart(t *testing.T) {
	calls := 0
	swapStartCmd(t, func(_ *log.Logger, prog string, args []string) error {
		calls++
		return nil
	})
	discard := log.New(io.Discard, "", 0)
	stdout := captureStdout(t)

	if code := Run([]string{"mw", "version"}, discard); code != 0 {
		_ = stdout()
		t.Fatalf("version: exit code %d, want 0", code)
	}
	_ = stdout()
	// A config auth command with no --instance is a static usage error; it must
	// not touch the filesystem and must not fall through to the startup path.
	if code := Run([]string{"mw", "config", "get-auth"}, discard); code != 1 {
		t.Fatalf("config get-auth without --instance: exit code %d, want 1", code)
	}
	if calls != 0 {
		t.Fatalf("known subcommands must not reach the launch path, got %d dispatches", calls)
	}
}

// TestRunStartErrorsMapToExitCodeOne pins the exit-code contract for the whole
// startup path, including the new grammar errors.
func TestRunStartErrorsMapToExitCodeOne(t *testing.T) {
	swapStartCmd(t, func(_ *log.Logger, prog string, args []string) error {
		if _, err := parseStartConfig(prog, args); err != nil {
			return err
		}
		return errors.New("launch reached with otherwise valid flags")
	})
	discard := log.New(io.Discard, "", 0)

	for _, args := range [][]string{
		{"mw", "foo"},
		{"mw", "startfoo"},
		{"mw", "start", "--listen", "127.0.0.1:0", "extra"},
		{"mw", "--bogus-flag"},
	} {
		if code := Run(args, discard); code != 1 {
			t.Fatalf("Run(%v): exit code %d, want 1", args, code)
		}
	}
}

// TestRunStartAndBareFormsParseToTheSameConfig runs the production Run dispatch
// plus the production parser, and only suppresses the actual launch: both
// spellings must yield the same app.Config.
func TestRunStartAndBareFormsParseToTheSameConfig(t *testing.T) {
	var cfgs []app.Config
	swapStartCmd(t, func(_ *log.Logger, prog string, args []string) error {
		cfg, err := parseStartConfig(prog, args)
		if err != nil {
			return err
		}
		cfgs = append(cfgs, cfg)
		return nil // launch suppressed: no daemon, no port, no config writes
	})
	discard := log.New(io.Discard, "", 0)

	forms := [][]string{
		{"--listen", "127.0.0.1:8787", "--portal-port", "12346"},
		{"--listen", "127.0.0.1:0", "--opencode-auth", "upstream-cred", "--open=false"},
		{"--auth", ""},
		{},
	}
	for _, flags := range forms {
		bare := append([]string{"mw"}, flags...)
		start := append([]string{"mw", "start"}, flags...)
		if code := Run(bare, discard); code != 0 {
			t.Fatalf("bare %v: exit code %d, want 0", bare, code)
		}
		if code := Run(start, discard); code != 0 {
			t.Fatalf("start %v: exit code %d, want 0", start, code)
		}
	}
	if len(cfgs) != 2*len(forms) {
		t.Fatalf("expected %d parses, got %d", 2*len(forms), len(cfgs))
	}
	for i, flags := range forms {
		b, s := cfgs[2*i], cfgs[2*i+1]
		if !reflect.DeepEqual(b, s) {
			t.Fatalf("flags %v: bare %+v != start %+v", flags, b, s)
		}
	}
	// Spot-check the semantics survived the refactor.
	if !cfgs[4].ClientAuthTokenSet || cfgs[4].ClientAuthToken != "" {
		t.Fatalf("`--auth \"\"` must stay an explicit empty token, got %+v", cfgs[4])
	}
	if cfgs[2].OpencodeAuthToken != "upstream-cred" {
		t.Fatalf("--opencode-auth not passed through: %+v", cfgs[2])
	}
}

func TestParseStartConfigDefaultsAndSpellings(t *testing.T) {
	base := app.Config{
		ListenAddr: "0.0.0.0:0",
		Open:       true, // prog basename is `mw`
		PortalPort: 12345,
	}
	pin := func(mut func(*app.Config)) app.Config {
		c := base
		mut(&c)
		return c
	}

	cases := []struct {
		name string
		prog string
		args []string
		want app.Config
	}{
		{name: "no flags", prog: "mw", args: nil, want: base},
		{name: "lone dashdash terminator", prog: "mw", args: []string{"--"}, want: base},
		{name: "prog basename not mw", prog: "myworktree", args: nil, want: app.Config{ListenAddr: "0.0.0.0:0", PortalPort: 12345}},
		{name: "prog with suffix", prog: "/usr/local/bin/myworktree-mw", args: nil, want: app.Config{ListenAddr: "0.0.0.0:0", PortalPort: 12345}},
		{name: "blank prog keeps default open", prog: "  mw  ", args: nil, want: base},
		{name: "listen space", prog: "mw", args: []string{"--listen", "127.0.0.1:8787"}, want: pin(func(c *app.Config) { c.ListenAddr = "127.0.0.1:8787" })},
		{name: "listen equals", prog: "mw", args: []string{"--listen=127.0.0.1:8787"}, want: pin(func(c *app.Config) { c.ListenAddr = "127.0.0.1:8787" })},
		{name: "listen single dash", prog: "mw", args: []string{"-listen", "127.0.0.1:8787"}, want: pin(func(c *app.Config) { c.ListenAddr = "127.0.0.1:8787" })},
		{name: "auth explicit value", prog: "mw", args: []string{"--auth", "explicit-value"}, want: pin(func(c *app.Config) { c.ClientAuthToken = "explicit-value"; c.ClientAuthTokenSet = true })},
		{name: "auth explicit empty", prog: "mw", args: []string{"--auth", ""}, want: pin(func(c *app.Config) { c.ClientAuthTokenSet = true })},
		{name: "auth equals empty", prog: "mw", args: []string{"--auth="}, want: pin(func(c *app.Config) { c.ClientAuthTokenSet = true })},
		{name: "opencode only", prog: "mw", args: []string{"--opencode-auth", "upstream-cred"}, want: pin(func(c *app.Config) { c.OpencodeAuthToken = "upstream-cred" })},
		{name: "opencode single dash", prog: "mw", args: []string{"-opencode-auth", "upstream-cred"}, want: pin(func(c *app.Config) { c.OpencodeAuthToken = "upstream-cred" })},
		{name: "tls pair", prog: "mw", args: []string{"--tls-cert", "cert.pem", "--tls-key=key.pem"}, want: pin(func(c *app.Config) { c.TLSCert = "cert.pem"; c.TLSKey = "key.pem" })},
		{name: "open false overrides mw default", prog: "mw", args: []string{"--open=false"}, want: pin(func(c *app.Config) { c.Open = false })},
		{name: "open false single dash equals", prog: "mw", args: []string{"-open=false"}, want: pin(func(c *app.Config) { c.Open = false })},
		{name: "open true overrides non-mw default", prog: "myworktree", args: []string{"--open"}, want: app.Config{ListenAddr: "0.0.0.0:0", Open: true, PortalPort: 12345}},
		{name: "worktrees dir", prog: "mw", args: []string{"--worktrees-dir", "data"}, want: pin(func(c *app.Config) { c.WorktreesDir = "data" })},
		{name: "portal disabled", prog: "mw", args: []string{"--portal-port", "0"}, want: pin(func(c *app.Config) { c.PortalPort = 0 })},
		{name: "portal equals", prog: "mw", args: []string{"--portal-port=12346"}, want: pin(func(c *app.Config) { c.PortalPort = 12346 })},
		{name: "portal single dash space", prog: "mw", args: []string{"-portal-port", "12346"}, want: pin(func(c *app.Config) { c.PortalPort = 12346 })},
		{
			name: "everything together", prog: "mw",
			args: []string{"--listen", "0.0.0.0:9", "--auth", "v", "--opencode-auth", "oc", "--tls-cert", "c", "--tls-key", "k", "--open=false", "--worktrees-dir", "wt", "--portal-port", "1"},
			want: app.Config{ListenAddr: "0.0.0.0:9", ClientAuthToken: "v", ClientAuthTokenSet: true, OpencodeAuthToken: "oc", TLSCert: "c", TLSKey: "k", WorktreesDir: "wt", PortalPort: 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseStartConfig(tc.prog, tc.args)
			if err != nil {
				t.Fatalf("parseStartConfig(%q, %v): unexpected error %v", tc.prog, tc.args, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseStartConfig(%q, %v) = %+v, want %+v", tc.prog, tc.args, got, tc.want)
			}
		})
	}
}

func TestParseStartConfigRejectsBadGrammar(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantSubstr string
	}{
		{name: "unknown flag", args: []string{"--bogus"}, wantSubstr: "invalid start flags"},
		{name: "unknown single dash flag", args: []string{"-bogus=1"}, wantSubstr: "invalid start flags"},
		{name: "missing listen value", args: []string{"--listen"}, wantSubstr: "invalid start flags"},
		{name: "missing auth value", args: []string{"-auth"}, wantSubstr: "invalid start flags"},
		{name: "non integer portal port", args: []string{"--portal-port", "abc"}, wantSubstr: "invalid start flags"},
		{name: "invalid bool value", args: []string{"--open=maybe"}, wantSubstr: "invalid start flags"},
		{name: "bare positional", args: []string{"foo"}, wantSubstr: "unexpected positional argument(s)"},
		{name: "start token here is a duplicate", args: []string{"start"}, wantSubstr: "unexpected positional argument(s)"},
		{name: "near-miss subcommand", args: []string{"startfoo"}, wantSubstr: "unexpected positional argument(s)"},
		{name: "positional after valid flags", args: []string{"--listen", "127.0.0.1:0", "extra"}, wantSubstr: "unexpected positional argument(s)"},
		{name: "flags hidden behind a positional", args: []string{"extra", "--open"}, wantSubstr: "unexpected positional argument(s)"},
		{name: "positional behind the terminator", args: []string{"--", "extra"}, wantSubstr: "unexpected positional argument(s)"},
		{name: "many positionals", args: []string{"a", "b", "--listen", "127.0.0.1:0"}, wantSubstr: "unexpected positional argument(s)"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parseStartConfig("mw", tc.args)
			if err == nil {
				t.Fatalf("parseStartConfig(%v) accepted bad input: %+v", tc.args, cfg)
			}
			if cfg != (app.Config{}) {
				t.Fatalf("a rejected parse must return the zero Config, got %+v", cfg)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error %q must contain %q", err.Error(), tc.wantSubstr)
			}
			if !strings.Contains(err.Error(), "usage: mw [start]") {
				t.Fatalf("error %q must carry the static usage line", err.Error())
			}
		})
	}
}

// TestParseStartConfigErrorsNeverEchoValues is the privacy half of T15: the
// rejected text may never contain a user-supplied value, because a stray
// positional or a mistyped flag name can itself be a token.
func TestParseStartConfigErrorsNeverEchoValues(t *testing.T) {
	secret := "Zk9qT7wP2xL5nB8mR3vC6yH1jF4sD0gU"
	cases := [][]string{
		{"--listen", "127.0.0.1:0", secret},
		{"--listen", "127.0.0.1:0", "--auth", "kept-value", secret + "-tail"},
		{"--" + secret},
		{"--" + secret + "=1"},
		{"--open=" + secret},
		{"--portal-port=" + secret},
		{"--portal-port", secret},
		{"--", secret},
		{secret, "--listen", "127.0.0.1:0"},
	}

	for _, args := range cases {
		t.Run(strings.Join(args, "|"), func(t *testing.T) {
			_, err := parseStartConfig("mw", args)
			if err == nil {
				t.Fatalf("parseStartConfig(%v) must be rejected", args)
			}
			msg := err.Error()
			if strings.Contains(msg, secret) {
				t.Fatalf("error text echoes the value: %q", msg)
			}
			for _, frag := range []string{secret[:8], secret[len(secret)-8:], secret[:4]} {
				if strings.Contains(msg, frag) {
					t.Fatalf("error text echoes a fragment %q of the value: %q", frag, msg)
				}
			}
		})
	}
}

// TestParseStartConfigWritesNoUsageAnywhere pins the "no usage dump, no
// stdout/stderr writes" half of the seam: the flag package would otherwise
// print its own error line plus a full usage block, and that text echoes the
// offending flag name or value.
func TestParseStartConfigWritesNoUsageAnywhere(t *testing.T) {
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW

	_, perr := parseStartConfig("mw", []string{"--bogus-value-flag", "extra"})

	os.Stdout, os.Stderr = oldOut, oldErr
	_ = outW.Close()
	_ = errW.Close()
	stdout, _ := io.ReadAll(outR)
	stderr, _ := io.ReadAll(errR)

	if perr == nil {
		t.Fatal("expected a grammar error for an unknown flag plus a positional")
	}
	if len(stdout) != 0 || len(stderr) != 0 {
		t.Fatalf("parse must write nothing to stdout/stderr, got stdout=%q stderr=%q", stdout, stderr)
	}
}

// TestParseStartConfigHelpIsSentinelNotFailure pins the help split: `-h` and
// `--help` (either spelling, trailing args included) come back as the help
// sentinel, never as the grammar failure, while an unknown flag stays a failure
// even when `--help` follows it.
func TestParseStartConfigHelpIsSentinelNotFailure(t *testing.T) {
	helpForms := [][]string{
		{"--help"},
		{"-h"},
		{"-help"},
		{"--help", "--listen", "127.0.0.1:0"},
		{"--listen", "127.0.0.1:0", "--help"},
		{"--help", "extra"},
	}
	for _, args := range helpForms {
		_, err := parseStartConfig("mw", args)
		if !errors.Is(err, errStartHelp) {
			t.Fatalf("parseStartConfig(%v) = %v, want the help sentinel", args, err)
		}
		if strings.Contains(err.Error(), "invalid start flags") || strings.Contains(err.Error(), "unexpected positional") {
			t.Fatalf("help must not be reported as a grammar failure: %v", err)
		}
	}

	failureForms := [][]string{
		{"--bogus-flag", "--help"},
		{"--bogus-flag", "-h"},
		{"--bogus-flag", "--auth"},
		{"--bogus-flag", "extra"},
	}
	for _, args := range failureForms {
		_, err := parseStartConfig("mw", args)
		if err == nil {
			t.Fatalf("parseStartConfig(%v) must fail", args)
		}
		if errors.Is(err, errStartHelp) {
			t.Fatalf("parseStartConfig(%v) must not be treated as help", args)
		}
		if !strings.Contains(err.Error(), "invalid start flags") {
			t.Fatalf("parseStartConfig(%v) error %q must be the static flag error", args, err)
		}
	}
}

// TestStartHelpTextMatchesParserDefaultsAndFlagNames is the drift guard: the
// static help must carry every startup flag and the defaults the parser really
// uses, so adding or re-defaulting a flag without documenting it fails here.
func TestStartHelpTextMatchesParserDefaultsAndFlagNames(t *testing.T) {
	cfg, err := parseStartConfig("mw", nil)
	if err != nil {
		t.Fatalf("default parse: %v", err)
	}
	help := startHelpText("mw")

	for _, name := range []string{"-listen", "-auth", "-opencode-auth", "-tls-cert", "-tls-key", "-open", "-worktrees-dir", "-portal-port"} {
		if !strings.Contains(help, name) {
			t.Fatalf("help text is missing flag %s:\n%s", name, help)
		}
	}
	if !strings.Contains(help, strconv.Quote(cfg.ListenAddr)) {
		t.Fatalf("help text must state the real listen default %q", cfg.ListenAddr)
	}
	if !strings.Contains(help, "(default "+strconv.Itoa(cfg.PortalPort)+")") {
		t.Fatalf("help text must state the real portal-port default %d", cfg.PortalPort)
	}
	if cfg.Open != true || !strings.Contains(help, `default true here, because the program basename is "mw"`) {
		t.Fatalf("help text disagrees with the --open default for prog mw: %+v\n%s", cfg, help)
	}
	other, err := parseStartConfig("myworktree", nil)
	if err != nil {
		t.Fatalf("default parse for myworktree: %v", err)
	}
	if other.Open != false || !strings.Contains(startHelpText("myworktree"), "default false here") {
		t.Fatalf("help text disagrees with the --open default for prog myworktree: %+v", other)
	}
}

// TestRunHelpFormsExitZeroAndPrintStaticHelpOnStdout is the regression pin for
// the reviewed P1: every help spelling exits 0 through the REAL production
// launch path, prints the static flag help on stdout, and starts nothing.
func TestRunHelpFormsExitZeroAndPrintStaticHelpOnStdout(t *testing.T) {
	// Explicitly install the production default (and restore it) so this test
	// also proves nothing leaked in from another test's seam swap.
	old := startCmdFn
	startCmdFn = startCmd
	t.Cleanup(func() { startCmdFn = old })
	discard := log.New(io.Discard, "", 0)

	var out string
	for _, argv := range [][]string{
		{"mw", "--help"},
		{"mw", "-h"},
		{"mw", "start", "--help"},
		{"mw", "start", "-h"},
		{"mw", "-help"},
	} {
		stdout := captureStdout(t)
		if code := Run(argv, discard); code != 0 {
			_ = stdout()
			t.Fatalf("%v: exit code %d, want 0", argv, code)
		}
		got := stdout()
		if !strings.HasPrefix(got, "Usage: mw [start] [flags]") {
			t.Fatalf("%v: stdout is not the static help:\n%s", argv, got)
		}
		if strings.Contains(got, "Server running at:") || strings.Contains(got, "Press 'o' + Enter") || strings.Contains(got, "Per-process client auth token") {
			t.Fatalf("%v: help must not start or announce a daemon:\n%s", argv, got)
		}
		out = got
	}

	// The two spellings render the same text, and that text carries the flags
	// plus their defaults.
	if !strings.Contains(out, "0.0.0.0:0") || !strings.Contains(out, "12345") {
		t.Fatalf("help must show the listen/portal defaults:\n%s", out)
	}
	for _, name := range []string{"-listen", "-auth", "-opencode-auth", "-tls-cert", "-tls-key", "-open", "-worktrees-dir", "-portal-port"} {
		if !strings.Contains(out, name) {
			t.Fatalf("help must document %s:\n%s", name, out)
		}
	}

	// Nothing that looks like a credential, a home path or an account name.
	if home := os.Getenv("HOME"); home != "" && strings.Contains(out, home) {
		t.Fatalf("help echoes the home directory: %q", out)
	}
	if strings.Contains(out, "/home/") || strings.Contains(out, "/Users/") {
		t.Fatalf("help echoes an absolute local path: %q", out)
	}
	if hex := regexp.MustCompile(`[0-9a-f]{16,}`); hex.MatchString(out) {
		t.Fatalf("help contains a token-shaped hex run: %q", out)
	}
}

// TestRunUnknownFlagWithHelpStillExitsOneWithoutStdout pins that help never
// rescues a real grammar error: exit 1, and no help/usage text on stdout.
func TestRunUnknownFlagWithHelpStillExitsOneWithoutStdout(t *testing.T) {
	old := startCmdFn
	startCmdFn = startCmd
	t.Cleanup(func() { startCmdFn = old })
	discard := log.New(io.Discard, "", 0)
	secret := "Zk9qT7wP2xL5nB8mR3vC6yH1jF4sD0gU"

	for _, argv := range [][]string{
		{"mw", "--bogus-flag", "--help"},
		{"mw", "start", "--bogus-flag", "--help"},
		{"mw", "--" + secret},
		{"mw", "start", "--listen", "127.0.0.1:0", secret},
	} {
		stdout := captureStdout(t)
		if code := Run(argv, discard); code != 1 {
			_ = stdout()
			t.Fatalf("%v: exit code %d, want 1", argv, code)
		}
		got := stdout()
		if got != "" {
			t.Fatalf("%v: stdout must stay empty, got %q", argv, got)
		}
		if strings.Contains(got, secret) {
			t.Fatalf("%v: stdout echoes the value", argv)
		}
	}
}

// TestStartCmdFailsBeforeAnyLaunch proves the launch path itself refuses bad
// grammar without touching app.New: an accepted vector would try to bind and
// this package has no business starting a daemon, so only the rejection branch
// is exercised here (the parse table covers the accepted branch).
func TestStartCmdFailsBeforeAnyLaunch(t *testing.T) {
	for _, args := range [][]string{
		{"startfoo"},
		{"--listen", "127.0.0.1:0", "extra"},
		{"--nope"},
	} {
		err := startCmd(log.New(io.Discard, "", 0), "mw", args)
		if err == nil {
			t.Fatalf("startCmd(%v) must fail before launching anything", args)
		}
		if !strings.Contains(err.Error(), "usage: mw [start]") {
			t.Fatalf("startCmd(%v) error %q must be the static usage error", args, err)
		}
	}
}

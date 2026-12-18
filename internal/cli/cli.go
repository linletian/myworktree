package cli

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/term"

	"context"
	"myworktree/internal/app"
	"myworktree/internal/config"
	"myworktree/internal/framework"
	"myworktree/internal/gitx"
	"myworktree/internal/store"
	"myworktree/internal/tag"
	"myworktree/internal/version"
	"myworktree/internal/worktree"
)

// Run executes the CLI. args should be os.Args.
// It returns an exit code suitable for os.Exit.
func Run(args []string, logger *log.Logger) int {
	if len(args) >= 2 {
		switch args[1] {
		case "version", "--version", "-version":
			fmt.Println(version.Info(filepath.Base(strings.TrimSpace(args[0]))))
			return 0
		case "worktree":
			if err := worktreeCmd(logger, args[2:]); err != nil {
				logger.Print(err)
				return 1
			}
			return 0
		case "tag":
			if err := tagCmd(logger, args[2:]); err != nil {
				logger.Print(err)
				return 1
			}
			return 0
		case "instance":
			if err := instanceCmd(logger, args[2:]); err != nil {
				logger.Print(err)
				return 1
			}
			return 0
		case "config":
			if err := configCmd(logger, args[2:]); err != nil {
				logger.Print(err)
				return 1
			}
			return 0
		case "start":
			// T15 (PLAN §2.3 第 7 条, §8 第 3 项): `mw start <flags>` is the
			// SAME command as bare `mw <flags>`. Only the exact lowercase
			// `start` token is stripped here, so the startup parser receives
			// byte-identical input for both spellings. `startfoo` is not a
			// subcommand: it reaches the parser as a positional argument and
			// is a usage error instead of launching anything.
			if err := startCmdFn(logger, args[0], args[2:]); err != nil {
				logger.Print(err)
				return 1
			}
			return 0
		}
	}

	// Bare `mw <flags>` keeps working (compat promise). Everything after the
	// program name is startup flag material; parseStartConfig rejects stray
	// positional arguments instead of starting a daemon with flags silently
	// ignored past the first positional (issue #139).
	if err := startCmdFn(logger, args[0], args[1:]); err != nil {
		logger.Print(err)
		return 1
	}
	return 0
}

// startCmdFn is the launch path Run dispatches to. It is a package-level
// variable purely so the T15 dispatch tests can observe the prog/args Run
// passes and force a parse failure without ever starting a daemon; nothing in
// production ever reassigns it, so the default stays startCmd.
var startCmdFn = startCmd

// startUsageText is the static usage line for the startup flags (T15). Like
// the config grammar errors above and below, it deliberately quotes nothing
// the user typed: a rejected argument can itself be a token or a local path,
// so the flag package's own messages — which echo the offending flag name or
// value — are never surfaced.
const startUsageText = "usage: mw [start] [--listen addr] [--auth token] [--opencode-auth credential] [--tls-cert path] [--tls-key path] [--open] [--worktrees-dir dir] [--portal-port port]"

// startPositionalError reports extra positional arguments without echoing
// them: `mw start --listen 127.0.0.1:0 <value>` is a usage error, never a
// daemon started with a silently ignored trailing flag.
func startPositionalError() error {
	return errors.New("unexpected positional argument(s); " + startUsageText)
}

// startFlagError reports an unknown flag, a missing flag value or an invalid
// flag value, again with static text only.
func startFlagError() error {
	return errors.New("invalid start flags; " + startUsageText)
}

// errStartHelp is the sentinel parseStartConfig returns for flag.ErrHelp. It
// is deliberately NOT folded into startFlagError: `-h`/`--help` keeps the
// baseline contract of static flag help plus exit code 0, while every real
// grammar failure stays an error with exit code 1.
var errStartHelp = errors.New("startup flag help requested")

// startHelpTextTemplate is the static startup help. Every default shown here
// is the literal the parser uses (pinned by the T15 help tests against a
// no-flag parse), and the text never quotes anything the operator typed.
const startHelpTextTemplate = `Usage: mw [start] [flags]

"mw <flags>" and "mw start <flags>" are equivalent. An unknown first
argument and any extra positional argument are usage errors (exit 1); they are
never swallowed into a daemon started with silently ignored flags.

Flags:
  -auth string
        this process's initial client auth token; when omitted a per-process token is generated, an explicit empty value means an empty token
  -listen string
        listen address (default "0.0.0.0:0")
  -open
        open browser (%s)
  -opencode-auth string
        opencode upstream credential only; when omitted an independent in-memory random value is generated
  -portal-port int
        portal port (0=disabled) (default 12345)
  -tls-cert string
        path to TLS certificate PEM
  -tls-key string
        path to TLS private key PEM
  -worktrees-dir string
        worktrees root dir (default: sibling <repo>-myworktree; set to 'data' for legacy DataDir/worktrees)
`

// startHelpText renders the startup help for one program name. Only the --open
// default depends on the program (the basename rule predates T15); nothing else
// reflects user input, so the help line cannot echo a token or a local path.
func startHelpText(prog string) string {
	openNote := `default false here; it is true only when the program basename is "mw"`
	if filepath.Base(strings.TrimSpace(prog)) == "mw" {
		openNote = `default true here, because the program basename is "mw"`
	}
	return fmt.Sprintf(startHelpTextTemplate, openNote)
}

// parseStartConfig is the pure startup-flag parser shared by startCmd and the
// T15 tests. args is the vector AFTER Run has stripped an optional exact
// `start` token, so `mw start --listen a` and `mw --listen a` arrive here
// identically and must produce an identical app.Config. The flags and their
// defaults are exactly the historical startup flags: listen 0.0.0.0:0, Portal
// 12345, and --open defaulted from the program basename (`mw` → true).
// ClientAuthTokenSet is true only when --auth was actually provided, the
// explicit `--auth ""` spelling included.
//
// Parsing never exits and never writes a usage dump anywhere: the FlagSet runs
// with flag.ContinueOnError and its output discarded, and every grammar
// failure (unknown flag, missing value, invalid value, extra positional)
// becomes one of the static errors above, so no user value is echoed.
func parseStartConfig(prog string, args []string) (app.Config, error) {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var listen string
	var auth string
	var opencodeAuth string
	var tlsCert string
	var tlsKey string
	var open bool
	var worktreesDir string
	var portalPort int

	defaultOpen := filepath.Base(strings.TrimSpace(prog)) == "mw"

	// NOTE: Default listen changed from 127.0.0.1:0 to 0.0.0.0:0 (breaking change).
	// This binds to all network interfaces to support remote access.
	fs.StringVar(&listen, "listen", "0.0.0.0:0", "listen address")
	// T12a (PLAN §2.1 第 3 条, §2.3 第 1 条): --auth is THIS process's
	// initial client token. Whether it was provided at all is recorded via
	// fs.Visit below, so an explicit --auth "" means an explicit EMPTY token
	// while an absent flag means "generate this process's own token". The
	// value only ever initializes this daemon's per-process token file; the
	// legacy global auth.json is not read or written here any more.
	fs.StringVar(&auth, "auth", "", "this process's initial client auth token; when omitted a per-process token is generated, an explicit empty value means an empty token")
	// T12a (§2.3 第 1 条): the opencode UPSTREAM credential only. Omitted or
	// empty → app.New generates an independent in-memory random value; this
	// never touches any client token file and gates nothing.
	fs.StringVar(&opencodeAuth, "opencode-auth", "", "opencode upstream credential only; when omitted an independent in-memory random value is generated")
	fs.StringVar(&tlsCert, "tls-cert", "", "path to TLS certificate PEM")
	fs.StringVar(&tlsKey, "tls-key", "", "path to TLS private key PEM")
	fs.BoolVar(&open, "open", defaultOpen, "open browser")
	fs.StringVar(&worktreesDir, "worktrees-dir", "", "worktrees root dir (default: sibling <repo>-myworktree; set to 'data' for legacy DataDir/worktrees)")
	fs.IntVar(&portalPort, "portal-port", 12345, "portal port (0=disabled)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			// `-h`/`--help` (either spelling, with or without trailing args) is
			// a request, not a failure: startCmd prints the static help and
			// returns before app.New, so Run exits 0 without a daemon.
			return app.Config{}, errStartHelp
		}
		// ContinueOnError: no os.Exit, and the FlagSet output is discarded so
		// the flag package cannot echo the offending name or value.
		return app.Config{}, startFlagError()
	}
	if rest := fs.Args(); len(rest) > 0 {
		// Go's flag package stops at the first positional argument, which is
		// precisely how `mw start --listen a b` used to start a daemon while
		// quietly ignoring b and everything after it (issue #139).
		return app.Config{}, startPositionalError()
	}

	// fs.Visit reports only the flags the user actually set: the one bit the
	// app layer needs to separate "not provided" from "explicitly empty".
	authSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "auth" {
			authSet = true
		}
	})

	cfg := app.Config{
		ListenAddr:         listen,
		ClientAuthToken:    auth,
		ClientAuthTokenSet: authSet,
		OpencodeAuthToken:  opencodeAuth,
		TLSCert:            tlsCert,
		TLSKey:             tlsKey,
		Open:               open,
		WorktreesDir:       worktreesDir,
		PortalPort:         portalPort,
	}
	return cfg, nil
}

// startCmd launches the daemon from the configuration parsed by
// parseStartConfig. The banner, the interactive 'o' browser shortcut and the
// signal shutdown path are untouched by T15 — the fix only decides which
// arguments are allowed to reach this point.
func startCmd(logger *log.Logger, prog string, args []string) error {
	cfg, err := parseStartConfig(prog, args)
	if err != nil {
		if errors.Is(err, errStartHelp) {
			// Help goes to stdout and returns nil BEFORE app.New: no listener
			// is opened, no token file is touched, and Run reports 0 — the same
			// exit code `mw --help` had before the flag parsing was tightened.
			fmt.Fprint(os.Stdout, startHelpText(prog))
			return nil
		}
		return err
	}
	portalPort := cfg.PortalPort

	srv, err := app.New(cfg, logger)
	if err != nil {
		return err
	}

	url, err := srv.Start()
	if err != nil {
		return err
	}
	// Print a friendly message with the server URL
	fmt.Println("Server running at:")
	fmt.Printf("  %s\n", url)
	// Never echo any token value: stdout may be captured in terminals,
	// scrollback or logs. The banner names the per-process daemon ID (not a
	// secret) and the LOCAL query command only (PLAN §2.3 第 1 条).
	if authLine := startupAuthTokenBanner(srv.DaemonInstanceID()); authLine != "" {
		fmt.Print(authLine)
	}
	fmt.Println("\nPress 'o' + Enter to open browser")

	go func() {
		br := bufio.NewReader(os.Stdin)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				logger.Printf("stdin closed, browser shortcut disabled")
				return
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "o" || trimmed == "O" {
				if portalPort > 0 {
					_ = app.OpenURL(fmt.Sprintf("http://127.0.0.1:%d/", portalPort))
					fmt.Println("Opening browser...")
				} else {
					fmt.Println("Portal is disabled, browser not available")
				}
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	fmt.Println("\nShutting down...")
	srv.Shutdown()
	return nil
}

func worktreeCmd(logger *log.Logger, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: myworktree worktree <new|list|delete> ...")
	}
	root, err := gitx.GitRoot(".")
	if err != nil {
		return err
	}
	dataDir, err := projectDataDir(root)
	if err != nil {
		return err
	}

	mgr := worktree.Manager{
		GitRoot: root,
		DataDir: dataDir,
		Store:   store.FileStore{Path: filepath.Join(dataDir, "state.json")},
	}

	switch args[0] {
	case "list":
		wts, err := mgr.List()
		if err != nil {
			return err
		}
		for _, wt := range wts {
			fmt.Printf("%s\t%s\t%s\t%s\n", wt.ID, wt.Name, wt.Branch, wt.Path)
		}
		return nil

	case "new":
		fs := flag.NewFlagSet("worktree new", flag.ContinueOnError)
		var base string
		var worktreesDir string
		fs.StringVar(&base, "base", "", "base ref (default: current HEAD)")
		fs.StringVar(&worktreesDir, "worktrees-dir", "", "worktrees root dir (default: sibling <repo>-myworktree; set to 'data' for legacy DataDir/worktrees)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		desc := strings.TrimSpace(strings.Join(fs.Args(), " "))
		mgr.WorktreesDir = worktreesDir
		wt, err := mgr.Create(desc, base)
		if err != nil {
			return err
		}
		fmt.Printf("created\t%s\t%s\t%s\n", wt.ID, wt.Branch, wt.Path)
		return nil

	case "import":
		if len(args) < 2 {
			return fmt.Errorf("usage: myworktree worktree import <name>")
		}
		wt, err := mgr.Import(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("imported\t%s\t%s\t%s\n", wt.ID, wt.Branch, wt.Path)
		return nil

	case "delete":
		// Scan for --force manually: Go's flag package stops parsing at
		// the first positional arg, so `worktree delete <id> --force`
		// would silently drop the flag and the user would hit the same
		// refusal the message just told them to retry with force
		// (issue #102 review). The --force=<bool> spelling and the --
		// terminator keep this consistent with the flag-based
		// subcommands (second review round).
		var force bool
		var positional []string
		literal := false
		for _, a := range args[1:] {
			if literal {
				positional = append(positional, a)
				continue
			}
			switch {
			case a == "--":
				literal = true
			case a == "--force" || a == "-force":
				force = true
			case strings.HasPrefix(a, "--force=") || strings.HasPrefix(a, "-force="):
				v := a[strings.Index(a, "=")+1:]
				b, err := strconv.ParseBool(v)
				if err != nil {
					return fmt.Errorf("invalid --force value %q (want true/false); usage: myworktree worktree delete [--force] <id>", v)
				}
				force = b
			default:
				positional = append(positional, a)
			}
		}
		if len(positional) != 1 {
			return fmt.Errorf("usage: myworktree worktree delete [--force] <id>")
		}
		ignoredDestroyed, err := mgr.Delete(positional[0], force)
		if err != nil {
			return err
		}
		if ignoredDestroyed > 0 {
			word := "entries"
			if ignoredDestroyed == 1 {
				word = "entry"
			}
			fmt.Fprintf(os.Stderr, "note: the delete destroyed %d gitignored %s with the directory (build caches, logs, backups that existed only in this worktree)\n",
				ignoredDestroyed, word)
		}
		return nil

	default:
		return fmt.Errorf("unknown worktree subcommand: %s", args[0])
	}
}

func tagCmd(logger *log.Logger, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: myworktree tag <list>")
	}
	root, err := gitx.GitRoot(".")
	if err != nil {
		return err
	}
	dataDir, err := projectDataDir(root)
	if err != nil {
		return err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	mgr := tag.Manager{
		GlobalPath:  filepath.Join(base, "myworktree", "tags.json"),
		ProjectPath: filepath.Join(dataDir, "tags.json"),
	}

	switch args[0] {
	case "list":
		m, err := mgr.LoadMerged()
		if err != nil {
			return err
		}
		for id, t := range m {
			fmt.Printf("%s\t%s\n", id, t.Command)
		}
		return nil
	default:
		return fmt.Errorf("unknown tag subcommand: %s", args[0])
	}
}

func instanceCmd(logger *log.Logger, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: myworktree instance <start|list|stop>")
	}
	root, err := gitx.GitRoot(".")
	if err != nil {
		return err
	}
	dataDir, err := projectDataDir(root)
	if err != nil {
		return err
	}
	cfg, _ := config.Load()
	mgr := framework.NewManager(framework.Default, store.FileStore{Path: filepath.Join(dataDir, "state.json")}, logger)
	mgr.DataDir = dataDir
	mgr.Root = root
	mgr.LogBufferBytes = cfg.LogBufferBytes
	// Restored tag semantics: tag.Env / preStart / Command / Cwd resolve
	// from the global defaults + per-project tags.json (same as the daemon).
	if base, err := os.UserConfigDir(); err == nil {
		mgr.Tags = tag.Manager{
			GlobalPath:  filepath.Join(base, "myworktree", "tags.json"),
			ProjectPath: filepath.Join(dataDir, "tags.json"),
		}
	}

	switch args[0] {
	case "list":
		items, err := mgr.List()
		if err != nil {
			return err
		}
		for _, it := range items {
			fmt.Printf("%s\t%s\t%s\t%d\t%s\n", it.ID, it.WorktreeID, it.TagID, it.PID, it.Status)
		}
		return nil

	case "start":
		fs := flag.NewFlagSet("instance start", flag.ContinueOnError)
		var worktreeID string
		var tagID string
		var command string
		var name string
		fs.StringVar(&worktreeID, "worktree", "", "managed worktree id")
		fs.StringVar(&tagID, "tag", "", "tag id (optional if --cmd is set)")
		fs.StringVar(&command, "cmd", "", "ad-hoc command (optional if --tag is set)")
		fs.StringVar(&name, "name", "", "instance display name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		item, err := mgr.Start(context.Background(), framework.StartParams{
			WorktreeID: worktreeID,
			TagID:      tagID,
			Command:    command,
			Name:       name,
		})
		if err != nil {
			return err
		}
		fmt.Printf("started\t%s\t%d\t%s\n", item.ID, item.PID, item.Status)
		return nil

	case "stop":
		if len(args) < 2 {
			return fmt.Errorf("usage: myworktree instance stop <id>")
		}
		return mgr.Stop(args[1])
	default:
		return fmt.Errorf("unknown instance subcommand: %s", args[0])
	}
}

func projectDataDir(gitRoot string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	repoHash := gitx.HashPath(gitRoot)
	return filepath.Join(base, "myworktree", repoHash), nil
}

// configCmd implements the instance-addressed auth commands of PLAN §2.3
// 第 2/3 条 and §6.C: every non-interactive form requires exactly one valid
// --instance <daemonID> and only ever touches that process's token file.
// Nothing here (or in parseConfigAuthArgs) ever defaults to the current repo
// or a "sole" daemon, and no usage error echoes a user-supplied value.
func configCmd(logger *log.Logger, args []string) error {
	if len(args) == 0 {
		return configInteractive(logger)
	}
	sub := args[0]
	switch sub {
	case "get-auth", "set-auth", "clear-auth", "regen":
	default:
		// Static text (review P2-A3/F-02): the unknown subcommand itself
		// may be a path or contain an account name, so it is never echoed.
		return errors.New("unknown config subcommand; usage: mw config <get-auth|set-auth|regen|clear-auth> --instance <daemonID>")
	}
	instance, reveal, err := parseConfigAuthArgs(sub, args[1:], sub == "get-auth")
	if err != nil {
		return err
	}
	switch sub {
	case "get-auth":
		return configGetAuth(instance, reveal)
	case "set-auth":
		return configSetAuth(instance)
	case "clear-auth":
		return configClearAuth(instance)
	case "regen":
		return configRegenAuth(instance)
	}
	return nil
}

// configAuthUsage is the static usage text for one config auth subcommand.
// It deliberately never quotes the offending argument: a rejected value can
// itself be a local path or contain an account name (PLAN §6.C 3).
func configAuthUsage(sub string) error {
	if sub == "get-auth" {
		return errors.New("usage: mw config get-auth --instance <daemonID> [--reveal] (exactly one 64-lowercase-hex daemon ID is required)")
	}
	return fmt.Errorf("usage: mw config %s --instance <daemonID> (exactly one 64-lowercase-hex daemon ID is required)", sub)
}

// parseConfigAuthArgs enforces the strict flag grammar shared by the four
// config auth subcommands: exactly one --instance (either spelling or
// = form), whose value must pass config.ValidateDaemonID, and --reveal only
// for get-auth. Missing, repeated, empty, path-like or otherwise illegal
// values, unknown flags (including --reveal elsewhere) and stray positional
// arguments are usage errors. The parse is order-independent and touches no
// filesystem.
func parseConfigAuthArgs(sub string, args []string, allowReveal bool) (string, bool, error) {
	fail := func() (string, bool, error) {
		return "", false, configAuthUsage(sub)
	}
	seen := 0
	value := ""
	reveal := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--instance" || a == "-instance":
			if i+1 >= len(args) {
				return fail()
			}
			i++
			seen++
			value = args[i]
		case strings.HasPrefix(a, "--instance=") || strings.HasPrefix(a, "-instance="):
			seen++
			value = a[strings.Index(a, "=")+1:]
		case (a == "--reveal" || a == "-reveal") && allowReveal:
			reveal = true
		default:
			// Unknown flag (--reveal on other subcommands included) or a
			// positional argument: strict, no silent tolerance.
			return fail()
		}
		if seen > 1 {
			return fail()
		}
	}
	if seen != 1 {
		return fail()
	}
	if err := config.ValidateDaemonID(value); err != nil {
		// Static sentinel; the rejected value is never echoed back.
		return "", false, errors.New("usage: mw config " + sub + " --instance <daemonID> (daemon ID must be exactly 64 lowercase hex characters)")
	}
	return value, reveal, nil
}

// configInteractive guides the operator to an EXPLICIT target (PLAN §2.3 第 2
// 条, §6.C): it never guesses or defaults a daemon. A blank or invalid ID
// aborts without touching any file.
func configInteractive(logger *log.Logger) error {
	fmt.Println("Per-process auth configuration")
	fmt.Println("Each daemon keeps its own client token file; every change targets one explicit process.")
	fmt.Println("The daemonID is shown in that daemon's startup output. Nothing here selects a target for you.")
	fmt.Print("Target daemon ID (empty to abort): ")

	br := bufio.NewReader(os.Stdin)
	line, _, err := br.ReadLine()
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(line))
	if id == "" {
		fmt.Println("No target daemon ID given. Nothing changed.")
		return nil
	}
	if err := config.ValidateDaemonID(id); err != nil {
		fmt.Println("Invalid daemon ID (want exactly 64 lowercase hex characters). Nothing changed.")
		return nil
	}

	// daemonID is an opaque random audience, not a credential (PLAN §2.1 第 1
	// 条): echoing the chosen target back is safe and prevents mix-ups.
	fmt.Println("Target: " + id)
	fmt.Println("  [1] Set auth token (hidden input + confirmation)")
	fmt.Println("  [2] View auth token (masked)")
	fmt.Println("  [3] Clear auth token")
	fmt.Println("  [4] Regenerate auth token")
	fmt.Println("  [q] Quit")
	fmt.Print("Choose an option: ")
	line, _, err = br.ReadLine()
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(line)) {
	case "1":
		return configSetAuth(id)
	case "2":
		return configGetAuth(id, false)
	case "3":
		return configClearAuth(id)
	case "4":
		return configRegenAuth(id)
	case "q", "Q":
		return nil
	default:
		fmt.Println("Invalid option.")
		return nil
	}
}

// readSecretInput reads one hidden line from the terminal. Production always
// routes to term.ReadPassword (characters never echoed); tests swap the
// variable because a pipe has no TTY. Production code must never weaken it
// to a plain line read (PLAN §2.3 第 3 条).
var readSecretInput = readPassword

func configSetAuth(instance string) error {
	fmt.Print("Enter auth token: ")
	token, err := readSecretInput()
	if err != nil {
		return fmt.Errorf("failed to read token: %w", err)
	}
	fmt.Print("Confirm auth token: ")
	token2, err := readSecretInput()
	if err != nil {
		return fmt.Errorf("failed to read token: %w", err)
	}
	if token != token2 {
		// Loud error (automation can see it) and NO file is written.
		fmt.Println("Tokens do not match. Nothing was written.")
		return errors.New("confirmation mismatch: tokens do not match, no changes written")
	}
	// Only the target process file is written; the value is never echoed.
	if err := config.SaveProcessAuth(instance, token); err != nil {
		return fmt.Errorf("failed to save target token: %w", err)
	}
	fmt.Println("Auth token saved successfully.")
	return nil
}

// configGetAuth is strictly read-only: a missing, damaged, symlinked or
// over-permissive target file is an error and is never created or repaired.
// Masked by default: prefix4****suffix4 only at length >= 12, so at least
// the middle 4 characters are always hidden (review P1-A1: an 8-char token
// would otherwise be shown in full, and 9-11-char tokens leave at most 1-3
// hidden characters). Anything shorter prints **** only. The complete token
// is printed only for an explicit --reveal (PLAN §2.3 第 3 条).
func configGetAuth(instance string, reveal bool) error {
	token, err := config.LoadProcessAuth(instance)
	if err != nil {
		if errors.Is(err, config.ErrProcessAuthFileMissing) {
			return errors.New("no token file for the target instance (config reads never create or repair files)")
		}
		return fmt.Errorf("failed to read target token: %w", err)
	}
	if token == "" {
		// A legitimately empty token is stated as unconfigured; --reveal
		// must not fabricate or create a value.
		fmt.Println("No auth token configured.")
		return nil
	}
	if reveal {
		fmt.Printf("Auth token: %s\n", token)
		return nil
	}
	if len(token) >= 12 {
		fmt.Printf("Auth token: %s****%s\n", token[:4], token[len(token)-4:])
	} else {
		// Review P1-A1: below 12 chars a prefix+suffix mask would expose
		// (nearly) the whole token, so mask completely.
		fmt.Println("Auth token: ****")
	}
	return nil
}

// configClearAuth atomically keeps the target file with valid
// {"auth_token":""} JSON and never deletes it (PLAN §2.3 第 4 条). A missing
// target file is created by the atomic Save: an explicit operator-authorized
// write of the empty token is the same write class as set/clear always do,
// and it yields the empty-token behavior instead of a missing-file 503.
// Only the target is touched; DeleteProcessAuth stays reserved for a
// daemon's own lifecycle.
func configClearAuth(instance string) error {
	if err := config.SaveProcessAuth(instance, ""); err != nil {
		return fmt.Errorf("failed to clear target token: %w", err)
	}
	fmt.Println("Auth token cleared.")
	return nil
}

// configRegenAuth rotates ONLY the target process. The initial read follows
// the conservative runtime semantics: a missing or damaged target file is
// refused and nothing is created or repaired — regen rotates an existing
// target only. A non-empty token requires [y/N] confirmation (only y/Y
// proceeds); an empty target regenerates without asking. The generated
// 32-char hex value is printed explicitly: regen output is one of the two
// sanctioned complete-token outputs (PLAN §2.3 第 3 条, §4.1 第 5 项).
func configRegenAuth(instance string) error {
	current, err := config.LoadProcessAuth(instance)
	if err != nil {
		if errors.Is(err, config.ErrProcessAuthFileMissing) {
			return errors.New("no token file for the target instance; regen only rotates an existing target and creates nothing")
		}
		return fmt.Errorf("failed to read target token: %w", err)
	}
	if current != "" {
		fmt.Print("This will replace the existing auth token. Continue? [y/N] ")
		br := bufio.NewReader(os.Stdin)
		line, _, err := br.ReadLine()
		if err != nil {
			return fmt.Errorf("failed to read input: %w", err)
		}
		if !strings.EqualFold(strings.TrimSpace(string(line)), "y") {
			fmt.Println("Aborted.")
			return nil
		}
	}

	token, err := generateAuthToken()
	if err != nil {
		return fmt.Errorf("failed to generate token: %w", err)
	}
	if err := config.SaveProcessAuth(instance, token); err != nil {
		return fmt.Errorf("failed to save target token: %w", err)
	}
	fmt.Printf("New auth token: %s\n", token)
	fmt.Println("Auth token regenerated successfully.")
	return nil
}

func readPassword() (string, error) {
	data, err := term.ReadPassword(int(os.Stdin.Fd()))
	if err != nil {
		return "", err
	}
	fmt.Println()
	return string(data), nil
}

// startupAuthTokenBanner renders the daemon startup line that tells the
// operator this process runs on its own per-process client token (T12a,
// PLAN §2.3 第 1 条). It takes the daemon instance ID — explicitly NOT a
// token — and deliberately never contains any client or opencode token
// value, not even a prefix/suffix fragment: the banner goes to stdout, which
// easily ends up in scrollback, terminal capture or logs. The daemonID is
// printed (it is an opaque random audience, not a credential) together with
// the LOCAL query command for the operator, including --reveal: get-auth
// masks by default and a masked value cannot be used for the first browser
// login, so the banner names the directly usable full-token query (the
// operator still chooses to run it; the banner itself never prints the
// token). An empty daemonID (a Server not built by New()) yields an empty
// string so the line is omitted.
func startupAuthTokenBanner(daemonID string) string {
	if daemonID == "" {
		return ""
	}
	return "\nPer-process client auth token in effect (value never printed). Query it locally: mw config get-auth --instance " + daemonID + " --reveal\n"
}

// generateAuthToken returns a 32-char hex token from crypto/rand. It is the
// generator behind `mw config regen --instance` (T14); the startup path no
// longer writes or reads the legacy global auth.json — app.New owns
// per-process initialization (T12a).
func generateAuthToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

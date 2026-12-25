# Copilot instructions for myworktree

## Build, test, lint
- Build (primary binary): `go build -o myworktree ./cmd/myworktree`
- Build (alias command): `go build -o mw ./cmd/mw`
- Run server (inside the target repo): `go run ./cmd/myworktree -listen 127.0.0.1:0`
- Run full test suite: `go test ./...`
- Run one package: `go test ./internal/worktree -v`
- Run one test: `go test ./internal/app -run TestClientIP -v`
- Lint/format check used by CI: `test -z "$(gofmt -l .)"`

## High-level architecture
myworktree is a lightweight single-user manager for **git worktrees** and **long-running CLI instances**, with a minimal Web UI and HTTP API.

Key flows:
- **Target repo detection**: the server and CLI commands use the current working directory to find the target git repo root via `gitx.GitRoot(".")`.
- **Per-project state**: state is stored outside the repo under the user config dir, partitioned by a hash of the git root.
  - Data dir (conceptually): `$(os.UserConfigDir())/myworktree/<repoHash>/`
  - Contains: `state.json`, `tags.json`, `logs/<instanceId>.log`, and per-project metadata.
- **Transport model**: UI prefers WebSocket TTY (`/api/instances/tty/ws`) with SSE/HTTP fallback for output replay/input.

Core packages:
- `internal/app/`: HTTP server + routing + auth/security checks; wires managers and serves the embedded UI.
- `internal/worktree/`: worktree lifecycle (create/list/import/delete) by calling the `git` CLI.
- `internal/instance/`: starts/stops managed processes and captures stdout/stderr into rolling log files for replay.
- `internal/store/`: `state.json` persistence with file locking + atomic write.
- `internal/tag/`: Tag config loader (MVP uses **JSON** to stay dependency-free).
- `internal/redact/`: redaction for stored logs and sanitized env.
- `internal/ui/`: embedded static UI (`embed static/*`).
- `internal/mcp/`: MCP adapter stub (tool listing; keep boundaries clean for future MCP server work).

Important behavior notes:
- Instances are launched via `script -q /dev/null zsh -f -i`; startup commands are fed to stdin. Output is redacted and appended to log files for replay.
- On server startup, stale persisted instances with status `running` are reconciled to `stopped`.

## Key conventions
- **Run location matters**: the server is started by the default command (e.g. `myworktree -listen ...`) and should be executed *inside the target git repo* you want to manage, because repo detection and the per-project data dir derive from CWD.
- **`mw start` parsing**: `mw start <flags>` and bare `mw <flags>` are equivalent; strip `start` before flag parsing and reject additional positional arguments rather than silently ignoring flags.
- **Branch naming**:
  - Branch name is whatever the user provides in the form (manually entered or LLM-generated).
  - LLM mode: calls LLM to convert task description into a branch name (e.g. `fix/auth-bug`).
  - Custom input: when user directly enters a branch name, it is used as-is.
  - No automatic prefix is added (previously `mwt/`).
- **Strict deletion**: `worktree delete` refuses to delete if `git status --porcelain` is non-empty (includes untracked files).
- **State storage discipline**:
  - Persisted state lives in `state.json` via `store.FileStore` and is protected with `flock` + atomic rename.
  - Avoid writing state directly; go through the store to preserve locking/atomicity.
- **Worktree placement**:
  - Default path is next to the main repo: `<repo-parent>/<repo-name>-myworktree/<worktree-name>/`.
  - `-worktrees-dir=data` switches to legacy data-dir placement.
- **Tag configuration**:
  - Tag schema (JSON): `id`, `command`, `env`, `preStart`, `cwd`.
  - Tags are merged from:
    - Global: `$(os.UserConfigDir())/myworktree/tags.json`
    - Project: `.../<repoHash>/tags.json`
- **Security defaults**:
  - The server defaults to `0.0.0.0:0`; non-loopback startup requires a readable, non-empty token for this daemon. Loopback retains its existing trust model, but all new non-loopback sessions fail closed for empty/unknown token state.
  - Each process mints a 64-lowercase-hex daemonID and uses `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json` (`auth/` 0700, file 0600). Omitted `--auth` inherits the legacy global `auth.json` token, generating and persisting that global value first when empty; default initialization serializes on `auth.json.lock` and reloads inside the lock. Explicit `--auth` is preserved verbatim without changing the global file. Runtime loads are read-only, use only the process file, and never repair missing/damaged/over-permissive/symlinked files.
  - `--opencode-auth` is upstream-only and has an independent in-memory random default; `OPENCODE_SERVER_PASSWORD` is not the client master token. Main/dsh/Portal gates share only the current process authn center.
  - Use `mw config get-auth --instance <daemonID> [--reveal]`, `set-auth --instance <daemonID>`, `regen --instance <daemonID>` and `clear-auth --instance <daemonID>`; missing/repeated/invalid IDs are errors. Clear retains valid empty-token JSON. Explicit credential flags expose argv; prefer hidden-input set-auth. Daemon and Portal startup banners intentionally print the current process client token; never print tokens in other logs.
  - Empty main API requests return 401, browser navigation redirects to `/login`, and main `/login` returns 400 for empty, 401 for mismatch and 503 for read failure. dsh/Portal retain their documented 401/400/503 gates. Browser Cookies are per-daemon leases (`mw_main_`, `mw_dsh_`, `mw_portal_` with daemonID audience); legacy `mw_token` is cleanup-only.
  - Portal external rows expose only `scope`, `repo_name`, `open_port`; never serialize other-daemon details. Open is a plain current-page protocol/hostname + `open_port` fixed-`/` link without token/lease/handoff/SSO. Same-host Cookies must not authenticate across daemons, and logout must not clear another daemon's main/dsh/Portal Cookies.
  - Login pages may show only the serving holder's/daemon's own masked project label (`This Portal belongs to <masked>.` / `Currently signing in to project <masked>.`), HTML-escaped and `no-store`; never the full project name, path, daemonID, token, copy/get-auth helper, or another daemon. The old `Enter your auth token to continue` subtitle is removed from both pages.
  - Optional TLS is supported via `--tls-cert/--tls-key`.
- **Redaction**:
  - Stored output is redacted for common secret patterns (e.g. `sk-...`).
  - Env values are sanitized based on key names (TOKEN/SECRET/KEY/PASSWORD, etc.).

## Sandbox authentication rules

- Runtime probes require an independent worktree, binary, configuration root, fixed non-production ports and log directory. Never read, generate, rotate, clear or delete real user process-token files or run instance-targeted config commands against production; legacy global `auth.json` is not a sandbox client-token fallback.
- Keep fixed fake tokens only in the temporary configuration root. Never place them in argv (including `--auth`/`--opencode-auth`), logs, screenshots, failure output, commits or evidence. Record only metadata baselines for real auth files, never token values.
- Default to one sandbox daemon. A two-daemon authentication matrix requires an explicit registered exception listing its owner, both binaries/configuration roots/ports, logs and cleanup commands before launch; browser concurrency remains one.
- Stop only task-owned process trees, verify ports are released, then remove only the temporary fake-token/configuration resources created by the task. Shutdown timeout/error residue from other or real instances is off-limits.

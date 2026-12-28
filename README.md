# myworktree

> **An ORCA-like lightweight agents team orchestrator** — spin up multiple AI coding CLIs side-by-side, each in its own isolated git worktree with a persistent re-attachable terminal, and steer them all from a minimal Web UI.

- 中文说明: [README.zh-CN.md](./README.zh-CN.md)
- Docs: [PRD](./docs/PRD.md) · [Architecture](./docs/ARCHITECTURE.md) · [API](./docs/API.md) · [Contributing](./CONTRIBUTING.md)

![](docs/codecliteams.png)

![](docs/webui.png)

## Quick start

```bash
curl -fsSL https://raw.githubusercontent.com/linletian/myworktree/main/scripts/install.sh | bash
```

macOS and Linux · `~/.local/bin` · no `sudo` · see [Install (full reference)](#install-full-reference) for the full options.

## Features

- **Isolated workspaces, kept apart by git** — every worktree is its own git checkout (typically one per branch or working context), so half-finished changes, dependency installs, and experiments never collide. A worktree can run multiple managed instances side-by-side (PTY + opencode-web + dsh-web); you decide the granularity.
- **Persistent, re-attachable terminals** — every agent runs in a managed instance that survives page reloads and browser closes; reopen anytime, scroll back the full output, and keep going.
- **Output replay without disk writes** — every keystroke lands in a bounded in-memory ring buffer, so you can scrub back through what an agent did while you were away.
- **Bring your own agents** — OpenCode runs out of the box with its native web UI embedded in the sidebar; for everything else, drop a Tag template (`command/env/preStart/cwd`) and bring up Claude Code, Codex, GLM, Qwen, or any other CLI (a user-installed Reasonix CLI/TUI included — Tag instances run whatever command you give them).
- **One place to see what's running** — worktrees, instances, output, and PTY state in a single minimal Web UI — no IDE, no editor, no context switch.

## What makes myworktree different

- **Single Go binary, zero runtime deps** — no desktop app, no bundled editor; just `mw` and a browser tab.
- **Headless-friendly by design** — drop it on a server, a VM, or a CI box; everything is reachable over Tailscale.
- **Portal Dashboard** — a single shared entry port auto-discovers running instances across every repo on the host.
- **Per-process auth & CSRF out of the box** — each daemon gets its own 0600 token file and signed lease Cookies, with double-submit CSRF at Portal and an auto-generated 32-char hex client token when `--auth` is omitted.
- **Scoped hot config reload** — `mw config regen --instance <daemonID>` rotates only that daemon's token and reapplies settings without restarting it; that daemon's active remote pages disconnect and require re-login, while instance processes and other daemons keep running.
- **File preview & diff in the Changes panel** — click any changed or untracked file for a line-numbered, diff-aware preview.
- **dsh web instances** — embed the DeepSeek Harness browser UI as a managed instance (per-worktree workspace registry, shared session pool, out-of-scope warning; see `docs/plans/dsh-native-ui/`). Requires **dsh 0.2.x** (`[0.2.0, 0.3.0)`; 0.1.x is no longer supported — 0.2 replaced the dotted RPC method names with `<namespace>/<method>` endpoints and nested every verb's arguments at `payload.args.request`). Remote access (LAN/Tailnet) works via a WS↔SSE bridge on the per-instance proxy (`/api/remote.mux`) plus an injected connection shim; loopback access works across the supported 0.2.x range.
- **Branch divergence badge** — see at a glance when a branch is ahead of or behind its upstream, with scheduled refresh.

## Background & pain points
When you’re juggling multiple coding tasks in the same repo (often with multiple AI coding CLIs working in parallel on different tasks), it’s easy to end up with:
- One working directory polluted by half-finished changes, dependency installs, and temporary scripts
- Too many terminals to track (build/test/search/review), with no single place to see what’s still running
- Long-running CLI processes that die when you close a window, or that you can’t easily reattach to later

A common workflow looks like: GPT/GLM drafts docs, Claude/MiniMax implements changes, and Qwen does review — each tool runs in its own worktree with its own persistent, re-attachable terminal; you switch between them from the Web UI. (myworktree does not orchestrate the agents — it isolates and runs them; you stay in the driver’s seat.)

## What myworktree does
myworktree is a thin management layer that:
- Uses **git worktrees** to give you an isolated working directory (typically one per branch or work context, so half-finished changes, dependency installs, and temporary experiments never collide)
- Runs multiple managed **instances** per worktree (PTY / opencode-web / dsh-web can run side-by-side) and keeps them alive on the backend
- Provides a minimal Web UI to list worktrees/instances and **replay/follow output**
- Supports **Tag** templates (`command/env/preStart/cwd`) to start instances with the right setup, without baking project-specific logic into the manager

## Features (MVP)
- Create/list/import/delete managed worktrees (strict delete: refuses if dirty)
- Start/list/stop managed instances per worktree via **Tag** templates
- Instance restart support (keeps worktree/tag-or-command and links old/new instance records)
- Web UI can be closed/reopened; instances keep running; WebSocket Web TTY is default (with SSE/HTTP fallback)
- UI shows transport status (`websocket/sse/polling`) and provides WS reconnect action
- Startup reconcile: stale persisted `running` instances are auto-marked `stopped` after mw restart
- Optional built-in HTTPS (`--tls-cert/--tls-key`) and token auth for non-loopback
- Stored backlog redaction for common secrets (e.g. `sk-...`)
- MCP tool endpoints (`/api/mcp/tools`, `/api/mcp/call`)
- Portal Dashboard with shared entry port, auto-discovery of running instances across repos
- Per-process client token auth for non-loopback access, with per-daemon lease Cookies and Portal CSRF protection (automatic Tailscale Serve remains disabled)
- Sidebar main workspace shows a GitHub icon next to the project name when the repo's git remote points at `github.com`; clicking opens the canonical `https://github.com/<owner>/<repo>` URL in a new tab. GitHub Enterprise and non-GitHub remotes are intentionally not surfaced.
- **In-memory PTY log ring buffer** — per-instance PTY logs live in a bounded in-memory ring buffer (default 32 MB per instance, hard ceiling 256 MB, total budget capped at 25% of system RAM) instead of on-disk log files, eliminating disk write amplification on long-running PTY-heavy sessions. `LogBufferBytes` overrides the per-instance cap; a start that would exceed the global budget returns `503` with a structured `log_buffer_budget_exceeded` body.
- **File preview in the Changes panel** — click any changed or untracked file to preview it with line numbers, a formatted view, and a diff view (synthetic diff for untracked files, `quotePath` handled).
- **Branch divergence badge** — the sidebar shows a diverge badge when a branch is ahead of / behind its upstream, backed by scheduled refresh.
- **`mw config regen --instance <daemonID>` & scoped hot auth reload** — regenerate one daemon's token from the CLI; changes take effect without restarting that daemon. Rotation or Cookie expiry disconnects its active remote pages for re-login without stopping instances or affecting other daemons.
- **Tags config directory** — open the tags config directory straight from the UI, with sensible default tags out of the box.
- **Daemon resource monitoring** — the resource stats API now includes the mw daemon process itself in global totals, shown as a dedicated row in the UI.

## Requirements
- macOS 12+ or Linux (amd64 / arm64; arm64 covers Raspberry Pi 4/5, AWS Graviton, Apple Silicon under Rosetta 2)
- `git`
- `zsh`
- `script` (used to host managed interactive shells)
- Go toolchain to build (Go modules are statically linked at compile time; zero runtime dependencies)

## Install (full reference)

### One-line install (macOS / Linux)

```bash
curl -fsSL https://raw.githubusercontent.com/linletian/myworktree/main/scripts/install.sh | bash
```

Installs `myworktree` (and an `mw` alias) to `~/.local/bin` — no `sudo` required.
PATH is auto-appended to `~/.zshrc` / `~/.bashrc` (open a new shell to pick it up).
Pin a version, change the install location, or skip PATH modification:

```bash
curl -fsSL .../install.sh | bash -s -- -v v0.5.2         # pin a version
INSTALL_ALIAS=mwt bash install.sh                          # avoid the Debian/Ubuntu `mw` clash
INSTALL_DIR=~/bin bash install.sh                          # install elsewhere
curl -fsSL .../install.sh | bash -s -- --no-modify-path    # do not touch rc files
```

The script verifies the SHA256 of the downloaded archive against
`checksums.txt` from the GitHub release. See
[`scripts/install.sh`](scripts/install.sh) for the full implementation.

**Beta (prerelease):** betas are cut from `develop` and published as GitHub
prereleases — the default install above always serves the latest **stable**.
To install a beta:

```bash
# latest beta:
curl -fsSL https://raw.githubusercontent.com/linletian/myworktree/main/scripts/install.sh | bash -s -- --beta
# or pin a specific beta tag:
curl -fsSL .../install.sh | bash -s -- -v vX.Y.Z-beta.N
```

(Beta tags are removed once the corresponding stable ships, so prefer
`--beta` over pinning an old one.)

### Release binaries

If you just want to use `myworktree`, download the latest release assets from GitHub Releases:

- **macOS** (Apple Silicon): `myworktree_vX.Y.Z_macOS_arm64.tar.gz`
- **macOS** (Intel): `myworktree_vX.Y.Z_macOS_amd64.tar.gz`
- **Linux** (amd64): `myworktree_vX.Y.Z_Linux_amd64.tar.gz`
- **Linux** (arm64, e.g. Raspberry Pi 4/5, AWS Graviton): `myworktree_vX.Y.Z_Linux_arm64.tar.gz`
- Integrity file: `checksums.txt`

Example:

```bash
# Pick the archive that matches your platform, then verify and unpack it.
# macOS Apple Silicon:
curl -LO https://github.com/linletian/myworktree/releases/download/v0.5.2/myworktree_v0.5.2_macOS_arm64.tar.gz
# macOS Intel (replace arch in the filename):
#   curl -LO .../myworktree_v0.5.2_macOS_amd64.tar.gz
# Linux amd64:
#   curl -LO .../myworktree_v0.5.2_Linux_amd64.tar.gz
# Linux arm64:
#   curl -LO .../myworktree_v0.5.2_Linux_arm64.tar.gz

curl -LO https://github.com/linletian/myworktree/releases/download/v0.5.2/checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing
tar -xzf myworktree_v0.5.2_macOS_arm64.tar.gz

# Optional: install into PATH
sudo install -m 755 ./mw /usr/local/bin/mw
sudo install -m 755 ./myworktree /usr/local/bin/myworktree

# Verify the downloaded binary
mw --version
```

> **macOS Gatekeeper troubleshooting (Apple Silicon & Intel):** macOS may quarantine
> downloaded binaries and silently prevent execution. If the binary does not respond
> or shows "cannot be opened":
> ```bash
> xattr -d com.apple.quarantine ./mw ./myworktree
> ```
> Or open **System Settings → Privacy & Security** and click "Allow Anyway" for the
> blocked binaries.

Start from `v0.5.2` or newer for public release binaries. The earlier `v0.1.0` GitHub Release assets were withdrawn after post-release validation uncovered severe terminal interaction issues, and `v0.5.2` is the current recommended public release.

Each release archive contains `mw`, `myworktree`, `README.md`, `LICENSE`, and `CHANGELOG.md`.
If you need a platform we do not publish, follow the source build steps below.

### Build & install

```bash
# Build (in the myworktree source repo)
cd /path/to/myworktree
go build -o myworktree ./cmd/myworktree

# Optional: build alias command `mw` (equivalent to `myworktree`)
# (`mw` auto-opens browser by default; disable with `-open=false`)
go build -o mw ./cmd/mw
```

Strongly recommended: install built binary into your user/system PATH (example for macOS):

```bash
# Optional: install into PATH (pick ONE approach)
# A) user-local bin
# mkdir -p ~/bin
# mv /path/to/myworktree/myworktree ~/bin/myworktree
# mv /path/to/myworktree/mw ~/bin/mw
# B) system-wide (usually already in PATH)
# NOTE: install expects a *built binary*, not the Go source directory (so NOT cmd/mw).
# cd /path/to/myworktree && go build -o mw ./cmd/mw && go build -o myworktree ./cmd/myworktree
# sudo install -m 755 ./myworktree /usr/local/bin/myworktree
sudo install -m 755 ./mw /usr/local/bin/mw

# Alternative: go install (installs into GOBIN/GOPATH/bin)
# go install ./cmd/mw
# go install ./cmd/myworktree
```

Check the build metadata:

```bash
myworktree --version
mw version
```

### Run

```bash
# Run (inside target git repository)
cd /path/to/target/git/repo

# Run via absolute path if PATH is not configured
# /path/to/myworktree/mw -listen 127.0.0.1:0

# `-listen` is optional; using port `0` means auto-select and persist a repo-bound port.
# For the same repo, future runs will reuse that port when available.
# myworktree prints the full URL with actual port.
# /path/to/myworktree/myworktree -listen 127.0.0.1:0
# /path/to/myworktree/mw -listen 127.0.0.1:0
mw

# Optional: use a fixed port
# /path/to/myworktree/myworktree -listen 127.0.0.1:50053
# /path/to/myworktree/myworktree -open=true
```

When startup succeeds, `mw` opens the web page automatically at the serving URL by default.
`myworktree` prints the URL without opening a browser unless you pass `-open=true`.

When Portal is enabled, the startup output includes:
```
[portal] Portal dashboard at: http://0.0.0.0:12345/
[portal] Tailscale URL: https://my-machine.tail-scale.ts.net/
```

myworktree uses the **current working directory** to detect the target repo (git root) and derives an isolated per-project data dir from it, so you can manage other projects by running the same binary in a different repo directory.

By default, newly created worktrees are placed next to your repo:
`<repo-parent>/<repo-name>-myworktree/<worktree-name>/`.
Use `-worktrees-dir=data` to use the legacy location under the per-project data dir, or set `-worktrees-dir` to a custom path.

## CLI examples
```bash
# version
myworktree --version
mw version

# worktrees
myworktree worktree new "fix login 401 and add tests"
myworktree worktree list
myworktree worktree delete <worktreeId>

# tags
myworktree tag list

# instances
myworktree instance start --worktree <worktreeId> --tag <tagId>
myworktree instance start --worktree <worktreeId> --cmd "echo hello && ls"
myworktree instance start --worktree <worktreeId>  # starts an interactive shell instance
myworktree instance list
myworktree instance stop <instanceId>  # terminal records only; stopping a live instance goes through the daemon (HTTP/MCP)

# config (per-process client token; daemonID is shown by startup output)
mw config                                             # interactive guide; choose an explicit daemon target
mw config get-auth --instance <daemonID>              # view token (masked)
mw config get-auth --instance <daemonID> --reveal     # explicitly reveal the complete token
mw config set-auth --instance <daemonID>              # hidden input + confirmation
mw config clear-auth --instance <daemonID>            # retain valid empty-token JSON
mw config regen --instance <daemonID>                 # regenerate and print the new token
```

### `mw start` flag parsing

`mw start <flags>` is equivalent to bare `mw <flags>`: the CLI removes `start` before parsing the same listen, Portal, open, opencode and TLS flags. Extra positional arguments are rejected instead of causing flags to be silently ignored. For example, `mw --listen 127.0.0.1:0` and `mw start --listen 127.0.0.1:0` select the same listener, while `mw start --listen 127.0.0.1:0 unexpected` is a usage error.

```bash
# start with remote access & Portal (IPv6 is explicitly disabled)
mw start --listen 0.0.0.0:0                     # LAN access with this process's own token
mw start --listen 0.0.0.0:0 --portal-port 12346 # custom Portal port
mw start --listen 0.0.0.0:0 --portal-port 0     # disable Portal only
```

Note: command starts are executed inside the instance shell, and you can continue sending input to the same running instance from the UI.

## Tag config

Tags are loaded from:
- Global: `$(os.UserConfigDir())/myworktree/tags.json`
- Project: `$(os.UserConfigDir())/myworktree/<repoHash>/tags.json`

Example:

```json
{
  "tags": [
    {
      "id": "backend-dev",
      "command": "npm run dev",
      "preStart": "npm install",
      "cwd": "apps/backend",
      "env": {
        "NODE_ENV": "development"
      }
    }
  ]
}
```

Built-in defaults (`dev`, `docs`, `review`, plus the web-kind reference tags `opencode-web` and `dsh-web`) are merged at load time as the base layer: global `tags.json` overlays the defaults and project `tags.json` overlays global, overriding per `id`. `GET /api/tags` returns the merged set sorted by `id` ascending.

In **Start Instance → Terminal**, each PTY tag renders as a side-by-side button whose primary label is its template id (`opencode-web` and `dsh-web` are excluded here and started from their own tabs). On hover-capable desktops, hovering a button shows its full command plus `cwd` / `preStart` / env key summary in `title`. On touch / non-hover devices (`@media (hover: none)`, e.g. iPadOS Safari without a trackpad), where `title` tooltips are not shown on tap, each button also displays a secondary command line below the name (single-line ellipsis when long) so you can see what a template runs before selecting it. Screen readers receive the full untruncated command via `aria-label` (`<id> — <command>`, or just `<id>` for a command-less template):

- Clicking a button fills **Custom Command** with the tag's `command` and **Name** with its `id`, and selects that template as the submitted `tag_id`. Clicking the already-selected button again deselects it back to no template (`tag_id: ""`, input text kept, same as the old `-- select --` option).
- Opening the dialog defaults to **no template selected** (empty Custom Command and Name). With Custom Command also left empty, Start submits `tag_id: ""` and opens a plain interactive shell.
- When `tag_id` is non-empty, the server resolves and runs the tag's own `command` (plus `cwd`/`preStart`/`env`) and ignores any manually edited `command` in the request. To run an ad-hoc Custom Command, deselect the template button first (so `tag_id` is `""`).
- **OpenCode-Web** and **DSH-Web** tabs are unaffected by Terminal template selection and always submit their own fixed `kind` and `tag_id`.

## Local testing & CI

Run local checks before opening a PR:

```bash
test -z "$(gofmt -l .)"
go test ./...
go build -o myworktree ./cmd/myworktree
go build -o mw ./cmd/mw
```

GitHub Actions (`.github/workflows/go-ci.yml`) runs on:
- pushes to `develop` and `main`
- pull requests targeting `develop` and `main` (`opened`, `synchronize`, `reopened`, `ready_for_review`)
- manual runs (`workflow_dispatch`, e.g. `gh workflow run go-ci.yml --ref <branch>`); dispatch requires `workflow_dispatch` to exist on the default branch (`main`) version of the workflow

On both Ubuntu and macOS the workflow verifies `gofmt`, runs `go test ./...`, browser-layer Node tests, and scoped `-race` tests, runs tag-focused `ttymetrics` / `viewportdebug` tests, and builds both binaries plus tagged variants. A new run for a PR cancels its superseded in-progress `go-ci` runs; push and manual runs are never cancelled. A failing `go-ci` push on `develop` opens or updates one tracking issue (`develop go-ci CI failure tracking`), and the next passing `develop` push closes it.

Tagged releases (`v*`) run `.github/workflows/release.yml`, which produces darwin `amd64` / `arm64` archives plus SHA256 checksums.

## Remote access

### Per-process token

Every daemon startup mints a new 64-lowercase-hex `daemonID` and initializes its own `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json` (`auth/` `0700`, file `0600`). If `--auth` is omitted, startup inherits the global token from `<os.UserConfigDir()>/myworktree/auth.json`, generating and persisting that global token first when it is empty; explicit `--auth` uses the supplied value verbatim, including an explicitly empty value, without changing the global file. The resolved token initializes the current daemon's process file. The daemon and Portal startup banners print it as `Remote access token: <token>`.

```bash
mw config get-auth --instance <daemonID>              # masked by default
mw config get-auth --instance <daemonID> --reveal     # explicit full-token output
mw config set-auth --instance <daemonID>              # recommended: hidden input + confirmation
mw config regen --instance <daemonID>                 # explicit full-token output
mw config clear-auth --instance <daemonID>            # keeps {"auth_token":""}; does not delete the file
```

Each command requires exactly one valid `--instance`; missing, repeated or malformed IDs are usage errors. Operations affect only that daemon's file and remote sessions, never another daemon or legacy global `auth.json`. `get-auth` and `regen` require an existing valid target file (missing or corrupt target is an error and creates nothing); `set-auth` and `clear-auth` write only the named target, creating its file when absent. Runtime loading is read-only: a missing, damaged, over-permissive, symlinked or non-regular file produces an unavailable auth state (`503` for new sessions) and is not automatically generated or repaired.

`--auth` initializes only the client token. `--opencode-auth` configures only the opencode upstream password; when omitted or empty, an independent in-memory random credential is generated and never written to a client token file. `OPENCODE_SERVER_PASSWORD` therefore no longer equals the client master token, and dsh/Portal client gates read only the current daemon authn center snapshot rather than an upstream credential or startup snapshot. Both explicit flags expose their values in argv to same-host observers; prefer automatic client-token initialization followed by hidden-input `set-auth --instance`, and never put tokens in sandbox argv, logs, screenshots or evidence. Use high-entropy custom tokens because a captured signed lease permits offline HMAC guesses of a weak master token.

### Hot reload and browser sessions

- The daemon notices changes to its own process token file without a daemon restart and never rewrites it on the read path. Rotation revokes only that daemon's old remote connections, and a main/dsh Cookie reaching its fixed 24-hour expiry likewise disconnects its active remote pages. Log in again and reload the page/iframe to reconnect to the **original instance**; its process, per-instance listener and server-side history are retained, with no second instance spawned and no other daemon affected.
- A confirmed empty token fails closed for every new non-loopback session: main API `401` and browser `302` to `/login`, main `POST /login` `400`, dsh `401`, Portal protected routes `401` and Portal `/api/auth` `400`. A wrong token against a non-empty master remains `401`; a process-file read failure returns `503` at each gate. Non-loopback startup refuses an empty/unreadable token, while loopback retains its existing trust model. No empty/unknown state mints a lease, and no `WWW-Authenticate` challenge is added.
- Browsers store only per-daemon lease Cookies: `mw_main_<daemonID>_lease`, `mw_dsh_<daemonID>_lease` and `mw_portal_<daemonID>_lease`. Main/dsh leases are fixed for 24 hours; the current Portal holder's lease slides for 24 hours after successful Cookie-authenticated requests. Legacy `mw_token` is only cleared, never migrated or accepted, so an upgraded browser or a restarted daemon (new audience) requires re-login.
- After the first successful main-site token bootstrap, the address-bar token is removed and same-origin API/WS/SSE traffic uses the lease Cookie. An explicit saved `?token=` bookmark can still request a new lease while that master token is valid. Multiple tabs on one daemon share and replace its same-purpose Cookie; existing connections keep their original expiry, while separate daemons use distinct Cookie names and do not overwrite one another.
- Cookies are sent by **host, not port**. A malicious same-host service on another port can receive an `mw_*` lease and replay it to the original daemon; per-daemon names and purpose/audience prevent overwrites and cross-daemon authentication, not cross-port disclosure. Use separate hostnames or an equivalent deployment boundary when that residual risk matters.
- Portal login accepts the current holder daemon's token and, on success, plants both the holder's Portal lease and the same daemon's main lease so **self** Open needs no second token prompt. The portal-purpose lease alone still cannot access main/dsh, the main lease never slides with Portal requests, and no dsh or external-daemon lease is minted at Portal login. External daemons remain independently authenticated: Portal never reads, validates or signs leases with another daemon's token. Portal logout clears only its own Portal lease and legacy `mw_token` — it does not clear main/dsh Cookies (including the self main lease, which lives until its own expiry/revocation) or another daemon's Portal Cookie.

### Upgrade, shutdown, and residual files

Stop old daemons and old Portal holders before starting the new version; mixed old/new authentication domains are not guaranteed compatible. Startup inherits the existing legacy global `auth.json` token by default, generating and persisting one when empty; explicit `--auth` and instance-targeted config writes leave the global file unchanged. The global token is not cleared or deleted automatically, and existing non-auth settings such as `log_buffer_bytes` still use that file. Per-process token overrides do not isolate a malicious process running as the same OS user.

Graceful shutdown stops new requests, joins token-loader consumers, waits at most 5 seconds for ordinary HTTP requests, and closes long connections without waiting for their natural end. Only a successful shutdown deletes the daemon's own token file. A timeout/error or crash leaves the 0600 file in place with a token-free warning on the graceful-error path; after confirming that the owning process has exited, the operator may clean up that residual file. Other daemons never delete it automatically. `--portal-port 0` disables Portal registration/listening only, not process-token lifecycle behavior.

### Portal Dashboard

`mw start --listen 0.0.0.0:0` starts a **Portal Dashboard** on port `12345` (configurable via `--portal-port`). The dashboard:

- Auto-discovers registered daemons across repos. The current holder's **self** row keeps its existing details; every other process is **external** and shows only its name, a fixed details-not-shared note, independent-login guidance and, when reachable, Open. External PID/path/hash/instance ID/start time/alive and other details are omitted by the server, not merely hidden by CSS.
- The Portal and daemon login pages each show one English project hint — `This Portal belongs to <masked project>.` and `Currently signing in to project <masked project>.` — using only a masked project/worktree label (no full name, path, daemonID, token, copy button or get-auth command). The old `Enter your auth token to continue` subtitle is removed. The hint helps recognise a long-running daemon after a restart or remote login; it is not an authentication input.
- Open uses the current page's protocol/hostname plus `open_port`, opens a fixed `/` URL in a new window with `noopener noreferrer` and no-referrer, and carries no query, fragment, token, lease, handoff, postMessage or automatic SSO. **Self** Open enters the holder's main site directly through the main lease planted at Portal login while that lease is valid; if it is missing, expired or revoked, the main site shows its own login. **External** Open still asks for the target daemon's own login unless that target already has its own valid main lease in the browser. The `/s/<repo-hash>/` reverse proxy is still not implemented.
- Dashboard API authentication uses only the current holder's **HttpOnly lease Cookie** (`mw_portal_<daemonID>_lease`); legacy `mw_token` is cleared and not accepted, and a main/dsh lease does not authenticate the dashboard. `/api/*?token=` remains a stateless master-token API call and does not create a browser session; use the explicit dashboard login.
- Explicit dashboard login plants both `mw_portal_<daemonID>_lease` and `mw_main_<daemonID>_lease` for the current holder daemon only. It never signs a lease for an external row's daemon: Portal does not read or verify external tokens, and the self main audience is fixed by server wiring rather than by a registry row.
- After holder migration, the old holder's Portal lease is invalid at the new holder; log in with the new holder daemon's token so its unique self row can be computed and only the new holder's own portal/main leases are planted.
- **CSRF protection** via double-submit cookie pattern on login/logout endpoints. The Portal lease has 24-hour **sliding expiration**, refreshed after successful Cookie-authenticated requests; those requests do not refresh the self main lease, and Bearer/query master-token API calls refresh nothing.
- Logout clears only the current Portal lease and legacy `mw_token`, never any daemon's main/dsh Cookie or another daemon's Portal Cookie. Logging out of Portal therefore leaves self main (and external main/dsh) sessions valid until their own expiry or token revocation.

Set `--portal-port 0` to disable Portal registration/listening only; the daemon does not appear in other Portal lists, and its own token lifecycle is unchanged.

### Tailscale HTTPS

> **Note**: Automatic `tailscale serve` configuration is **currently disabled** due to a Tailscale 1.98 CLI bug on macOS where `tailscale serve --bg` reports success but does not actually configure the proxy. The relevant code exists in `internal/portal/portal.go` but is not wired into the production code paths. Users can still securely access Portal via Tailscale IP (`http://100.x.x.x:12345`) over the WireGuard tunnel. Automatic `tailscale serve` management will be re-enabled once Tailscale fixes the upstream bug.

### Network Security

| Access Path | Protocol | Encryption Layer |
|-------------|----------|-----------------|
| Instance direct (local/LAN IP) | `http://203.0.113.10:PORT` → instance (documentation example) | None (LAN only) |
| Instance direct (Tailscale IP) | `http://100.x.x.x:PORT` → instance | WireGuard tunnel |
| Dashboard + direct instance (local/LAN) | `http://host:12345` → direct link to `http://host:PORT` | None (LAN only) |
| Dashboard + direct instance (Tailscale IP) | `http://100.x.x.x:12345` → direct link to `http://100.x.x.x:PORT` | WireGuard tunnel |
| `tailscale serve` domain (disabled) | Planned HTTPS domain access | Let's Encrypt TLS + WireGuard when enabled |

> **Note**: Tailscale's WireGuard tunnel provides network-layer encryption. Application-layer HTTPS is only used when accessing via `tailscale serve` domain (Let's Encrypt certificate).

## Known Limitations

### Reasonix web instances removed (issue #160)

The dedicated `kind: "reasonix"` web instance is **removed**: no Reasonix tab in the Start Instance dialog, `POST /api/instances` with `kind: "reasonix"` is refused by the existing unknown-kind path (`400`), `GET /rx/<id>/…` returns `404`, and instance responses carry no reasonix `web_url`. Persisted `kind: "reasonix"` records from before the removal are retired once on the next daemon start, after a local `state.json.reasonix-removal.backup` copy; `~/.reasonix` and any custom Reasonix home are never touched (`docs/ARCHITECTURE.md` §4.2).

To run a Reasonix CLI/TUI you installed yourself, start a normal terminal instance (a Tag template with the command you want) — that path is unchanged; only the dedicated web integration is gone.

### dsh-web remote access

Remote (LAN/Tailnet) access to dsh-web instances is no longer blocked for remote-capable dsh: the per-instance reverse proxy serves a WS↔SSE bridge at `/api/remote.mux` (SSE downlink + POST uplink, frame-level), and a small shim (one `<script>` tag injected into the upstream `index.html` when remote mode + remote-capable) replaces `window.WebSocket` for the mux URLs only — native WebSocket first, transparent fallback to the bridge after a 1000 ms probe timeout. On network paths that silently drop WebSocket upgrades this probe adds up to ~1 s to the initial connection before the bridge takes over. The Start Instance dialog probes `GET /api/dsh/capability` and disables remote Start with a version-too-low message when dsh is below `minRemoteVersion` (0.2.0); loopback access keeps working across the supported 0.2.x range. Separately, dsh's browser-session auth (launch token → `dsh-auth-*` cookie, ≥ 0.1.2 and unchanged on 0.2.0, where `GET /?token=` still answers 303 + `Set-Cookie`) is relayed by the per-instance proxy, so the browser never sees dsh credentials.

### dsh-web requires dsh 0.2.x

The embedded integration targets **dsh 0.2.x only** (`minVersion = 0.2.0`, advisory range `[0.2.0, 0.3.0)`, npx pin `0.2.0-rc.2`). dsh 0.2.0 changed the RPC wire in two breaking ways, and the driver speaks the new shape exclusively:

- **Endpoint segments are `<namespace>/<method>`** — `POST /api/workspace/create`, `POST /api/session/create`, `POST /api/subagents/prompt` (note the plural namespace). The envelope's `method` field must still equal the URL-path endpoint; the 0.1.x dotted names (`workspace.create`) now 404.
- **Every verb's single object argument nests at `payload.args.request`** — `{type:'client-request', rpcId, method:'workspace/create', payload:{args:{request:{path:…}}}}`. The envelope and the `{ok, value}` answer shape are unchanged.

The launcher also passes **`--no-open`** (issue #84): dsh 0.2.x opens the host's default browser on every boot, which spawned a stray tab per instance Start because the SPA is embedded in an iframe. It rides after `--port 0`, grouped with the other web-app options — launcher flags (`--patch`) must stay first (see `docs/plans/dsh-native-ui/PLAN.md` §踩坑 11).

### dsh-web sessions are snapshot-only across processes (upstream dsh issue)

dsh-web instances share the real `~/.dsh/sessions` pool with terminal-run `dsh` processes, so sessions from your terminal **are visible and openable** in the embedded UI — but only as a **snapshot at open time**. Live updates are broadcast only inside the process that is writing the session (the terminal `dsh` running the agent); the embedded UI never refreshes it, because dsh has no cross-process sync (no file watching, no polling). This is dsh's single-writer session model, not a myworktree bug.

Worse, **opening an actively-written session from a second dsh process corrupts its log** (upstream dsh bug, present without myworktree too): the session constructor appends an unguarded `session/end-seed` event with `seq = log length`, which collides with the writer's next append and permanently breaks the log for every other reader (`corrupt session log: seq gap in committed region`). Avoid opening a session that another dsh process is actively working on. Full source evidence, disk-level proof, and reproduction steps: `docs/plans/dsh-native-ui/CROSS-PROCESS-SESSION.md`.

## License
MIT. See [LICENSE](./LICENSE).

# myworktree — HTTP API

> **Note**: This document covers the HTTP API. Terminal-related client-side settings (e.g., scrollback buffer size, font size, theme) are handled by the Web UI and are not part of the backend API.

Base URL: printed when starting `myworktree` or `mw`, e.g. `http://127.0.0.1:50053/`.
`mw` opens the browser automatically by default; `myworktree` prints the URL unless you pass `-open=true`.

Auth:
- Each daemon process owns its client master token at `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json` (64-lowercase-hex daemonID; the token file must be exactly `0600` — no group/other bits and no execute bit; `auth/` `0700`). Main/dsh/Portal gates share only that process's authn center. Initialization/Save targets `auth/` `0700`; runtime Load also accepts an owner-only directory such as `0500`, but rejects group/other permission bits. Runtime Load is read-only; missing, damaged, over-permissive, symlinked or non-regular files are errors and are never auto-created/repaired. Startup inherits the legacy global `auth.json` token by default and generates/persists it when empty; after initialization, runtime gates read only the process file. Explicit `--auth` and instance-targeted config writes do not change the global file. Non-auth settings such as `log_buffer_bytes` also live in the global file.
- Startup initializes the current process file: omitted `--auth` inherits the legacy global `auth.json` token, generating and persisting that global value first when empty. Default global initialization serializes on `auth.json.lock` and reloads after acquiring the lock, so concurrent startups cannot initialize competing values or share the temporary write file. Explicit `--auth` is used verbatim, including explicit empty, without changing the global file. `--opencode-auth` is exclusively the opencode upstream credential, with an independent in-memory random default; it is never written to a client token file and never passes a client gate.
- Main and Portal API clients may send `Authorization: Bearer <token>` or `?token=<token>` (explicit-credential priority: header, then query); dsh retains only the direct-API `?token=` form and adds no Bearer support. Prefer the header where supported so tokens do not enter browser or shell history. Explicit `--auth`/`--opencode-auth` values are visible in argv; prefer automatic initialization followed by hidden-input `mw config set-auth --instance <daemonID>`.
- Browser sessions use per-daemon signed lease Cookies, never the master-token `mw_token` Cookie: `mw_main_<daemonID>_lease`, `mw_dsh_<daemonID>_lease`, or `mw_portal_<daemonID>_lease`. Main/dsh leases are fixed for 24 hours; the current Portal holder lease slides for 24 hours. A successful explicit Portal login plants both the holder's portal lease and the holder daemon's fixed-24h main lease for self Open; ordinary Portal requests renew only the portal lease. Cookies are sent by host rather than port, so same-host malicious services can still receive and replay a lease to its original daemon; purpose/audience prevents cross-daemon authentication, not cross-port disclosure.
- Custom tokens must be high-entropy: a captured signed lease allows offline HMAC guesses of a weak master token. Daemon and Portal startup banners print the current process client token.

### Daemon startup and token-management CLI

```sh
mw config get-auth   --instance <daemonID>
mw config get-auth   --instance <daemonID> --reveal
mw config set-auth   --instance <daemonID>
mw config regen      --instance <daemonID>
mw config clear-auth --instance <daemonID>
```

Exactly one valid 64-lowercase-hex `--instance` is required; missing, repeated or malformed IDs are usage errors and never default to the current repo or a sole daemon. `get-auth` masks by default; `--reveal` and `regen` print a complete token. `set-auth` uses hidden input and confirmation. Writes atomically affect only the named process file and revoke only that daemon's old remote generation; other daemon files and legacy global configuration remain unchanged. `clear-auth` retains the file with valid `{"auth_token":""}` JSON, producing the empty-token behavior below rather than a missing-file `503`. `get-auth` and `regen` read the target first: a missing or corrupt target is an error, creates/repairs nothing, and `regen` only rotates an existing target file. `set-auth` and `clear-auth` write only the named target (creating its file when absent).

A daemon restart creates a new daemonID and, unless `--auth` is explicit, inherits the global token again. Old leases fail on the new audience even when the master token is reused. Before upgrading, stop old daemons and old Portal holders; mixed old/new authentication domains are not guaranteed compatible. The legacy global token is inherited by default and is never cleared or deleted automatically.

### `mw start` argument dispatch

`mw start <flags>` and bare `mw <flags>` parse the same startup flags and are equivalent. The `start` token is removed before flag parsing; any additional positional argument is an error rather than silently ignoring subsequent flags.

Common response header:
- `X-Myworktree-Server-Rev: <rev>` is returned by API and UI responses.
- Clients can treat this value as a backend revision fingerprint; if it changes after reconnect, reload the page to align frontend assets/runtime with the upgraded backend.

Version commands:
- `myworktree --version`
- `myworktree version`
- `mw --version`
- `mw version`

### Authentication state, browser bootstrap, and lease lifetime

- A successful target-process token change revokes only that daemon's old generation, including transitions to/from an empty token. Old explicit credentials and leases signed by the old token fail with `401`; other daemons' tokens, generations, Cookies and connections are unchanged. A process-file read/parse/type/permission failure does **not** revoke existing connections, but new gated main/dsh/Portal sessions return `503` rather than treating an unknown token as invalid or silently recreating the file.
- Empty-token behavior is fail-closed for every new non-loopback session: main API requests return `401`, browser navigation returns the existing `302` to `/login`, and no path mints a lease or serves protected content. Main `POST /login` returns `400 auth token not configured on server` for a confirmed empty master token, `401` for a wrong token against a non-empty master, and `503` for a read failure. A dsh gate with `RequireToken=true` returns `401` for empty and `503` for unknown. Portal protected routes return `401` for empty and `503` for unknown; Portal `POST /api/auth` returns `400 auth token not configured on server` for empty and `503` for unknown. Loopback retains its existing trust model. Existing `401`/`429`/`403`/`400`/`503` distinctions remain and no `WWW-Authenticate` header is added.
- `validateSecurity` refuses a non-loopback listener when the initial process token is empty or unreadable. A loopback listener may start with an empty token, but this does not relax any non-loopback gate. `--portal-port 0` disables Portal registration/listening only; process-token initialization and reload semantics are unchanged.
- Main and dsh browser leases have a fixed 24-hour expiry and are never renewed by ordinary requests. Portal's current-holder lease slides to 24 hours after each successful Cookie-authenticated request; that renewal never extends or re-plants the holder's main lease. Explicit Portal login also plants the holder daemon's main lease with a fixed 24-hour expiry. Cookie expiry disconnects that lease's established remote transports without incrementing the token generation; explicit master-token API requests have no Cookie expiry and remain valid until token revocation.
- A successful main-site `POST /login` or qualifying page-navigation `?token=` bootstrap plants only the current daemon's main lease and best-effort clears legacy `mw_token`. Non-navigation API query authentication and Bearer authentication never emit those session `Set-Cookie` headers. A browser holding only legacy `mw_token`, an expired lease, or a lease for another purpose/audience receives `401` for API requests or the existing login redirect for browser navigation.
- Navigation bootstrap is deliberately narrower than token authentication: `GET`/`HEAD`, a path not beginning `/api/`, `Sec-Fetch-Mode: navigate` when that header is present, or `Accept` containing `text/html` only when the header is absent. The literal `/api` path does not begin `/api/` and therefore qualifies when the other navigation conditions hold; this is only the Cookie-bootstrap classifier, not a new `/api` endpoint or a change to normal routing. `/api/...` never bootstraps a Cookie.
- An explicit saved `?token=` bookmark or history entry can exchange a still-valid master token for a lease at its **target daemon**, including on a cross-site top-level GET that satisfies the navigation rule and the existing `Origin` gate (such navigations ordinarily carry no `Origin`). `Sec-Fetch-Site` is not an allowlist for this explicit exchange. This retains the master-token/API boundary; it does not relax the main site's `SameSite=Lax` or same-origin-host `Origin` check, under which a cross-site Cookie-authenticated POST returns `403` before mutation.
- After a successful main-site bootstrap, the UI removes the address-bar token with `history.replaceState` and same-origin API/WS/SSE traffic uses the lease Cookie rather than repeatedly presenting the master token. Re-login is required after lease expiry or rotation; an old URL is not an automatic renewal channel.
- Multiple tabs on one daemon share that purpose's Cookie, so a new login replaces it for all tabs while existing connections keep their original expiry. Distinct daemons use distinct audience-bearing Cookie names and do not overwrite one another's same-purpose lease. Restarting a daemon creates a new audience, so its old main/dsh/Portal leases require re-login without affecting other daemons.
- For the dsh remote iframe, a valid main lease is mandatory for non-loopback peers: without one (or with an empty/unknown token), `iframe_src` is empty. A loopback peer request (`isLoopbackRequest` on `RemoteAddr` — IPv4 `127/8` for real TCP peers, never `X-Forwarded-For`) receives the credential-free proxy `iframe_src` without a main lease even when `RequireToken=true`, matching main `withAuth`'s loopback predicate and staying narrower than the proxy's `loopbackClient` (which also accepts IPv6 loopback; IPv6 loopback peers therefore remain on the main-lease bootstrap). With one, the response carries a one-shot dsh-purpose `mw_lease` with the same daemon audience and exact main-lease expiry; the dsh gate plants its fixed, non-sliding Cookie and redirects to a credential-free URL. Direct-API query master tokens do not plant Cookies or bootstrap the iframe, and token-bearing `GET`/`HEAD` requests still redirect to a credential-free address, which can then require login.
- Portal login is independent of main/dsh **purpose** checks: `purpose=portal` alone never opens main/dsh, and Portal login plants no dsh lease. However, after holder token and CSRF verification, Portal login also plants the current holder daemon's own `main` lease (fixed 24h, non-sliding, bound to the serving `app.Server`'s `daemonID` through `IssueSelfMainLease`) so **self** Open needs no second login while that main lease remains valid. Main expiry or token revocation still requires normal main re-login (or a fresh Portal login, which mints a fresh self main lease), and Portal logout leaves main/dsh sessions intact. Dashboard Open links remain plain target-daemon URLs without token/lease/handoff or automatic SSO. **external** targets remain independently authenticated: a target with its own valid main lease opens directly; otherwise it asks for its own login, and A's portal/main Cookies never create a session at B. Portal Bearer/query master-token API calls are stateless until revocation, emit no session Cookie, and do not renew a lease. Portal holder migration requires a new Portal login.
- The browser handles TTY `4401`, log-SSE `auth_expired` and API `401` through the same sticky reauthentication path and does not automatically reconnect revoked/expired transports. Re-login and a page/iframe reload establish new connections to the original instance; its process and per-instance listener are not stopped by authentication teardown.

## 1) Main Workspace
### Get main repo info
`GET /api/main`

Returns the main (host) git repository name and its currently checked-out branch. Useful for quickly identifying which project a myworktree tab belongs to.

Response:
```json
{
  "name": "myproject",
  "branch": "feature/ui-update",
  "github_url": "https://github.com/owner/myproject"
}
```

- `name`: basename of the git root directory.
- `branch`: currently checked-out branch (via `git rev-parse --abbrev-ref HEAD`). Returns empty string on detached HEAD (e.g., CI shallow clones).
- `github_url`: when the main repo has a git remote pointing at `github.com`, returns the canonical `https://github.com/<owner>/<repo>` URL; otherwise returns an empty string. Resolution order:
  1. `git remote get-url origin` (preferred).
  2. If `origin` is missing or not parseable, fall back to iterating `git remote` and trying each remote in declared order.
  3. Supported URL formats: `<user>@github.com:owner/repo.git` (SCP-style; the user segment is arbitrary — `git` is the conventional default, but `~/.ssh/config` aliases and CI bots commonly use other usernames), `https://github.com/owner/repo.git`, `ssh://[user@]github.com/owner/repo.git` (no explicit port — `ssh://git@github.com:22/...` is **not** recognized). The `.git` suffix and a trailing `/` are stripped.
  4. Only host `github.com` (case-insensitive) is recognized. GitHub Enterprise (`*.ghe.com`, self-hosted) and any non-GitHub host (GitLab, Bitbucket, local paths, `file://`) yield an empty string.
  5. The field is always present in the JSON response (an empty string means "no GitHub link to show").

## 2) Worktrees
### List
`GET /api/worktrees`

Response:
```json
{ "worktrees": [ {"id":"...","name":"...","path":"...","branch":"..."} ] }
```

- `branch`: **live** — queried on every call via `git rev-parse --abbrev-ref HEAD` from the worktree path. Reflects the currently checked-out branch, not the branch name used at creation time.

### Create
`POST /api/worktrees`

Body:
```json
{ "task_description": "fix login", "base_ref": "", "adopt_if_exists": false, "branch_name": "" }
```

- `branch_name`: optional. If provided, it is used directly as the branch name (no automatic prefix added). If omitted, LLM is used to generate a branch name if configured, otherwise slugified task description is used.
- If `adopt_if_exists` is true and the target branch already exists, the server will attempt to **import/adopt** an existing git worktree for that branch; if no existing worktree is found, it falls back to creating a new worktree with a numeric suffix.

Response (201):
```json
{ "id":"...","name":"fix-login","path":"...","branch":"fix-login","created_at":"..." }
```

### Import (adopt existing git worktree)
`POST /api/worktrees/import`

Body:
```json
{ "name": "foo" }
```

- `name: "foo"` maps to branch `foo`.
- You can also pass a full spec like `"feature/foo"`.
- For backward compatibility, `"foo"` also matches existing branches with `mwt/foo` prefix.

Response (201): same as create.

### Delete (strict: refuses if dirty, unless forced)
`POST /api/worktrees/delete`

Body:
```json
{ "id": "<worktreeId>", "force": false }
```

- `force` (optional, default `false`, issue #102): delete even with
  uncommitted or untracked changes. The refusal response lists everything
  force would destroy — including gitignored files the dirty check never
  blocks on — so a client that resends with `force: true` has seen the cost.
  Force delete is unrecoverable: tracked changes AND every gitignored file
  vanish with the directory.

Response:
```json
{ "status": "ok", "ignored_destroyed": 0 }
```
`ignored_destroyed` counts the gitignored entries the delete destroyed with
the directory (issue #102 review): a worktree whose ONLY at-risk contents are
gitignored files deletes without a refusal — the blocking check never sees
them — so the success response carries the count and the dashboard surfaces
it after the delete. **The field is present only when counted**: the force
path skips the status probe (a damaged worktree can fail `git status` while
`git worktree remove --force` still succeeds — force must not gate on the
probe), so a forced success OMITS the field rather than answering a 0 that
would read as "none destroyed" while really meaning "not counted" (second
review round). Counting itself is best-effort: a probe failure (e.g. the
10 s timeout on a pathologically large ignored tree) never blocks a clean
delete and leaves the count at 0.

Refusal (409, dirty worktree and no force): the `error` code
`"worktree_dirty"` is part of the API contract — the dashboard matches on it
to open the dirty-details dialog instead of a generic alert. `message`
carries the one-line summary for text-only clients; `dirty` carries the full
breakdown (issue #102: the old flat "delete is refused" message made a
beforehand-damaged workspace indistinguishable from a leftover scratch file):
```json
{
  "error": "worktree_dirty",
  "message": "worktree has uncommitted or untracked changes; delete is refused: 3 entries (1 deleted, 0 modified, 2 untracked); first paths: .gitignore, README.md, scratch.txt; additionally 1 gitignored entry present, which a force delete would destroy unrecoverably; retry with force to delete anyway",
  "dirty": {
    "entries": 3,
    "deleted": 1,
    "modified": 0,
    "added": 0,
    "renamed": 0,
    "untracked": 2,
    "ignored": 1,
    "first_paths": [".gitignore", "README.md", "scratch.txt"],
    "porcelain": "?? .gitignore\n D README.md\n?? scratch.txt"
  }
}
```
`ignored` counts `git status --porcelain --ignored` "!!" entries — gitignored
files/dirs that do NOT block the delete (the blocking check runs without
`--ignored`) but a force delete destroys unrecoverably. Both status probes
run with `-uall` (untracked/ignored directories count file-by-file instead of
collapsing to one entry) and `-c core.quotePath=false` (non-ASCII paths stay
literal); the carried `porcelain` is capped at 200 lines with a truncation
marker, while counts always reflect the full output. The MCP
`worktree_delete` verb takes the same `force` flag and answers a dirty
refusal with the SAME 409 + `worktree_dirty` + `dirty` breakdown shape
(issue #102 review — it previously returned a flat 400 MCP clients could not
recognize programmatically); its success result carries `ignored_destroyed`
under the same present-only-when-counted rule (omitted on force). The CLI
spelling is `myworktree worktree delete [--force] <id>` — `--force` may
appear before or after the id (issue #102 review: Go's flag parsing would
otherwise silently drop a trailing flag), the `--force=<bool>` spelling and
the `--` terminator work as in the flag-based subcommands, and a clean
delete prints the destroyed gitignored count to stderr.

### Rename
`PATCH /api/worktrees`

Body:
```json
{ "id": "<worktreeId>", "name": "<new display name>" }
```

- Renames the worktree's display `name` (issue #122 — the dashboard's
  sidebar double-click rename). `id` and `name` are trimmed; a blank name
  (or blank id) is rejected. Only the human-facing name changes — `branch`
  and `path` are untouched, so `git worktree list` is unaffected.
- The request body is decoded strictly: unknown fields are rejected.

Response (200): the updated worktree object, same shape as a `GET
/api/worktrees` list element:
```json
{ "id":"...","name":"renamed-worktree","path":"...","branch":"...","base_ref":"...","created_at":"..." }
```

Errors:
- 400 — blank `name` (after trim), blank `id`, malformed JSON, or unknown fields.
- 404 — unknown worktree `id`.
- 409 — the state version still conflicted after the 3 save retries (a
  concurrent writer bumped `state.json` underneath the rename; the client can
  refresh and retry — the response carries the current `version`, same shape
  as the instance-reorder conflict).

### Open Terminal (host macOS)
`POST /api/worktrees/open-terminal`

Opens the selected worktree path in the host machine's Terminal app. The UI should only expose this action for local browser sessions (`localhost` / `127.0.0.1`), because it affects the machine running `myworktree`, not the client device.

Body:
```json
{ "id": "<worktreeId>" }
```

- `id` can be a managed worktree ID, or `"__main__"` to target the main repo root.
- Uses `open -a Terminal <path>` on macOS.
- The backend enforces a loopback-only boundary using the request remote address; non-loopback callers receive HTTP 403 even if they know the endpoint.

Response:
```json
{ "status": "ok" }
```

- Returns HTTP 404 if the worktree ID is unknown or the resolved path no longer exists.
- Returns HTTP 403 if the request does not originate from a loopback client.
- Returns HTTP 500 if launching Terminal fails.

### Open Finder (host macOS)
`POST /api/worktrees/open-finder`

Opens the selected worktree path in the host machine's Finder. As with `open-terminal`, this is a host-local side effect and should only be presented in the UI for local browser sessions.

Body:
```json
{ "id": "<worktreeId>" }
```

- `id` can be a managed worktree ID, or `"__main__"` to target the main repo root.
- Uses AppleScript (`osascript`) to tell Finder to open the path and activate the app, so the Finder window is brought to the foreground more reliably than plain `open <path>`.
- The backend enforces a loopback-only boundary using the request remote address; non-loopback callers receive HTTP 403 even if they know the endpoint.

Response:
```json
{ "status": "ok" }
```

- Returns HTTP 404 if the worktree ID is unknown or the resolved path no longer exists.
- Returns HTTP 403 if the request does not originate from a loopback client.
- Returns HTTP 500 if launching Finder fails.

### Get worktree git status
`GET /api/worktree/status?id=<worktreeId>`

Returns the list of changed files, split into staged and unstaged changes, for the specified worktree.

- `id`: worktree ID (`"__main__"` for the main repo) or a managed worktree ID from `GET /api/worktrees`.
- Uses two concurrent git commands, each with a 2-second timeout:
  - `git diff --cached --numstat` — staged changes (index vs HEAD)
  - `git diff --numstat` — unstaged changes (working tree vs index)
- Returns empty lists if there are no changes.
- Returns HTTP 500 if both git commands fail.
- On partial failure (one command fails), the failing section includes an `error` field describing the failure, while the successful section returns its results normally. HTTP 200 is returned in this case.

Response:
```json
{
  "staged": {
    "changes": [
      { "path": "foo.go", "additions": 10, "deletions": 3 }
    ],
    "total": { "additions": 10, "deletions": 3 }
  },
  "unstaged": {
    "changes": [
      { "path": "bar.go", "additions": 5, "deletions": 2 }
    ],
    "total": { "additions": 5, "deletions": 2 }
  }
}
```

Partial failure example (staged succeeded, unstaged failed):
```json
{
  "staged": {
    "changes": [
      { "path": "foo.go", "additions": 10, "deletions": 3 }
    ],
    "total": { "additions": 10, "deletions": 3 }
  },
  "unstaged": {
    "changes": [],
    "total": { "additions": 0, "deletions": 0 },
    "error": "git diff failed: context deadline exceeded"
  }
}
```
- Returns HTTP 400 if `id` is missing or unknown.

### Get single file diff
`GET /api/worktree/file/diff?id=<worktreeId>&path=<filePath>&staged=true|false`

Returns the unified diff (`git diff [--cached] -- <path>`) for a single file in a worktree.

- `id`: worktree ID (`"__main__"` for the main repo) or a managed worktree ID.
- `path`: file path relative to the worktree root.
- `staged`: optional, defaults to `false`. Set to `true` for staged (index) diff.
- Uses a 2-second timeout.
- Returns plain text (`Content-Type: text/plain; charset=utf-8`).
- Returns HTTP 400 if `id` or `path` is missing.
- Returns HTTP 403 if the path escapes the worktree root or targets a sensitive file.
- Returns HTTP 413 if the diff output exceeds 500 KB.
- Returns HTTP 500 on git failure.

**Synthetic diff for untracked files**: when a file is untracked (not in git's index), `git diff` produces no output. In this case the endpoint synthesizes a standard unified diff header with the full file content as an all-addition hunk, mimicking `git diff /dev/null <path>`. The synthetic diff includes `\ No newline at end of file` when the source file lacks a trailing newline, matching native git behaviour.
Clients that parse this output should be prepared for both real and synthetic diffs.

### Get single file content
`GET /api/worktree/file/content?id=<worktreeId>&path=<filePath>`

Returns the raw content of a single file in a worktree.

- `id`: worktree ID (`"__main__"` for the main repo) or a managed worktree ID.
- `path`: file path relative to the worktree root.
- Returns plain text (`Content-Type: text/plain; charset=utf-8`).
- Response headers:
  - `X-File-Type`: hint — `text/markdown`, `text/x-code`, or `text/plain`.
  - `X-File-FullPath`: absolute filesystem path of the requested file.
- 1 MB file size limit.
- Returns HTTP 400 if `id` or `path` is missing.
- Returns HTTP 403 if the path escapes the worktree root or targets a sensitive file.
- Returns HTTP 404 if the file does not exist.
- Returns HTTP 413 if the file exceeds 1 MB.
- Returns HTTP 415 if the file is binary (detected via null bytes).

### Get all worktrees divergence
`GET /api/worktrees/diverged`

Returns divergence information for all worktrees: whether each worktree branch is behind the main branch or develop branch.

- Called on page load and every 60 seconds.
- For each worktree whose branch is the main branch itself, returns an empty object `{}` (no divergence check needed).
- For each worktree whose branch is develop, checks only main.
- For all other worktrees, checks both main and develop (if develop exists locally).
- Uses the local vs remote effective head that is more ahead (`git rev-list --left-right --count`).
- If the worktree's current branch cannot be determined (e.g., detached HEAD), the worktree entry contains only an `error` field.

Response:
```json
{
  "items": {
    "wt_abc123": {
       "mainBranch":    {"diverged": true,  "ahead": 3},
       "develop": {"diverged": false}
     },
     "wt_def456": {
       "mainBranch":    {"diverged": true,  "ahead": 1},
      "develop": {"diverged": true,  "ahead": 2}
    },
    "wt_detached": {
       "mainBranch": {"error": "cannot determine branch: git HEAD is detached or malformed"}
    },
    "__main__": {}
  }
}
```

- `diverged`: `true` means the upstream branch has commits not yet contained in the worktree branch HEAD.
- `ahead`: number of commits the upstream effective head is ahead of the worktree HEAD. Only present when `diverged` is `true`.
- `error`: optional string describing why the check failed (e.g., git command timeout). When present, `diverged` is `false` and `ahead` is absent.
- `mainBranch` / `develop`: each key may be absent if the check is not applicable (e.g., develop does not exist locally).

### Get single worktree divergence
`GET /api/worktree/diverged?id=<worktreeId>`

Returns divergence information for a single worktree. Same response structure as above, but only contains the requested worktree entry.

- Called immediately when the user selects a worktree in the sidebar to refresh divergence labels.
- `id` can be a managed worktree ID, or `"__main__"` for the main repo.

Response:
```json
{
  "items": {
    "wt_abc123": {
       "mainBranch":    {"diverged": true,  "ahead": 3}
    }
  }
}
```

## 3) Branches
### List (default + top 10)
`GET /api/branches`

Returns local branches with default branch always first, then branches sorted by last commit time (newest → oldest), max 10.

Response:
```json
{ "default": "main", "branches": [ {"name":"main","commit_unix":1700000000} ] }
```

## 4) Tags
### List (merged: global + project)
`GET /api/tags`

Returns the effective tag map merged from built-in defaults → global `tags.json` → project `tags.json` (later layers override per `id`), sorted by `id` ascending. Each item carries `id`, `command`, `env`, `preStart`, and `cwd`.

Response:
```json
{ "tags": [ {"id":"...","command":"...","env":{},"preStart":"","cwd":""} ] }
```

In the Start Instance dialog's **Terminal** tab, this list (excluding `opencode-web` and `dsh-web`) is rendered as side-by-side template buttons rather than a dropdown; see *Start* below for the field mapping.

## 5) Instances
### List
`GET /api/instances`

Response:
```json
{ "instances": [ {"id":"current-id","worktree_id":"...","worktree_name":"...","tag_id":"...","name":"build-server","pid":123,"status":"running"} ], "replacements": {"historical-id":"current-id"}, "version": 7 }
```

Common lifecycle fields on instance objects returned by List, Start, Restart, and Rename:

- `status`: `starting`, `running`, `unhealthy`, `stopping`, `stopped`, `failed`, or `exited`. `stopping` is a real state, not an alias for `stopped`; only `stopped`/`failed`/`exited` are Start-able through Restart.
- `termination_intent` (optional): the persisted final intent `user_stop`, `start_cancel`, or `failure_teardown`. It is written before a stop signal, decides whether a stopping exit becomes `stopped` or `failed`, and may remain on the resulting record. Clients must not infer it from `last_error`.
- `stop_attempt_failed` (optional): present only as `true` while `status` is `stopping` and a stop attempt failed explicitly (or a valid-intent `stopping` teardown is unconfirmed); it drives Retry Stop and is never inferred from `last_error`. It is never `true` for an empty-`termination_intent` exit-persist park after a spontaneous exit — that park is completed by the unique background persistence-retry owner rather than a process signal.
- `recovery_unconfirmed` (optional): present only as `true` when daemon startup reconcile converged a stale record without observing the pre-restart final result. `last_error` carries the fixed diagnostic. This flag describes record recovery only; it is not proof of OS-process reclamation.
- `exit_code`: always present when `status` is `exited`, **including `0`**. Other statuses retain the existing omission rule: a zero value is omitted, while a nonzero recorded value may be present.
- `last_error` and `stopped_at` retain their optional-field behavior. Recovery diagnostics do not turn `last_error` into a lifecycle control field.
- `restarted_from` (optional) records the **immediate** old ID from which this current row was restarted; it is display/provenance metadata, not the historical-alias index. `restarted_to` remains optional legacy metadata and is not maintained as an old-ID continuation mechanism. The top-level `replacements` object is the sole continuation authority.

`replacements` is always present as an object (`{}` when empty). Each entry maps a historical instance ID directly to its current visible ID; consecutive Restarts rewrite earlier values to the newest ID, so resolution takes one hop. Aliases never appear as rows in `instances`, have no independent status, and do not occupy tabs or stats. Deleting the current instance reclaims its whole alias set, after which those old IDs are not-found.

`version` is the monotonically increasing state version. Incrementing `SaveWithVersion` calls cause this to grow; clients track it for optimistic-locking operations such as reorder. The handler calls `Manager.Snapshot()` exactly once, so `instances`, `replacements`, and `version` all come from the **same `Store.Load()` generation**. It no longer stitches `Manager.List()` to a second Load. A snapshot read failure returns HTTP 500 and is never converted into a successful list with empty replacements.

### Start
`POST /api/instances`

Body:
```json
{ "worktree_id": "<worktreeId>", "tag_id": "optional", "command": "optional", "name": "optional", "kind": "optional" }
```

- `worktree_id` can be a regular worktree ID, or `"__main__"` to run an instance in the main (host) git repository. For `"__main__"`, the instance starts in the main repo root directory.
- `kind`: `""`/`"pty"` (default) starts a PTY terminal instance; `"opencode-web"` starts an `opencode serve` subprocess embedded via `/__opencode/<id>/` (see section 5.11); `"dsh-web"` starts a `dsh web` subprocess embedded through its per-instance proxy (see section 5.14 and `docs/ARCHITECTURE.md` §9). Any other value — including the retired `"reasonix"` (issue #160) — is refused by the existing unknown-kind path with `400`; no record is created and no process starts.
- `tag_id` vs `command` precedence (`internal/framework/manager.go`): a non-empty trimmed `tag_id` (except legacy sentinels `"adhoc"` / `"idle"`) loads that tag (unknown id → error) and uses **`tag.Command`** — the request's `command` is **ignored** when `tag_id` is set — together with `tag.Cwd`, `tag.PreStart` and `tag.Env`. An empty `tag_id` runs the trimmed request `command` and records effective `tag_id` as `"adhoc"` (or `"idle"` when the command is also empty). An empty `name` defaults to the effective `tag_id`.

If both `tag_id` and `command` are empty, the server starts an **interactive shell** instance in the worktree.
If `command` is provided without a `tag_id`, it is sent to the shell as the initial command and the shell remains available for further input.

Start Instance dialog (web UI, issue #191) mapping to this body:

- **Terminal** tab (`kind: ""`): Template is a row of side-by-side buttons in `#tagButtons` (one per PTY tag, labeled by template `id`). Clicking a button fills `#cmd` from `tag.command` and `#instName` from `tag.id` and sets `tag_id` to the clicked template's id; clicking it again deselects (`tag_id: ""`, `#cmd`/`#instName` left as-is). Opening the dialog resets to no selection (`tag_id: ""`, empty `#cmd`/`#instName`).
- **OpenCode-Web** tab: sends `kind: "opencode-web"`, `tag_id: "opencode-web"`, `command: ""` and `#instNameOc` (fallback name `"opencode-web"`).
- **DSH-Web** tab: sends `kind: "dsh-web"`, `tag_id: "dsh-web"`, `command: ""` and `#instNameDsh` (fallback name `"dsh-web"`).

Example (ad-hoc command without tags):
```json
{ "worktree_id": "<worktreeId>", "command": "echo hello && ls" }
```

Response (201):
```json
{ "id":"...","pid":123,"status":"starting","created_at":"...","kind":"pty" }
```

**`status` is `starting`, not `running`.** The server registers a start operation and persists the `starting` record before driver Spawn; readiness is committed separately through the generation-bound lifecycle arbiter. The `201` body — and any `GET /api/instances` issued immediately afterwards — can therefore legitimately report `starting`. This state covers preStart/version checks and post-Spawn readiness work, so it does **not** promise that a process already exists or accepts I/O. Clients MUST NOT treat "not `running`" as "stopped": poll for the backend state, and use Stop to cancel an in-flight start rather than issuing another create. The full status vocabulary is `starting` / `running` / `unhealthy` / `stopping` / `stopped` / `failed` / `exited` (`internal/framework/status.go`); see `docs/ARCHITECTURE.md` §5.3 for the existing terminal-transport buckets.

**Error: log buffer budget exceeded (`503 Service Unavailable`)**

Returned when starting the new instance would push the per-process log-buffer total past the global budget (default: 25% of system RAM — see `docs/ARCHITECTURE.md` §4.1 *Instance log buffer*). The error code `log_buffer_budget_exceeded` is part of the stable API contract; the UI matches on it to surface a dedicated modal.

Headers:
- `Content-Type: application/json`
- `Retry-After: 0` (will not auto-resolve; user must close other instances or raise `log_buffer_bytes` in `auth.json`)

Body:
```json
{
  "error": "log_buffer_budget_exceeded",
  "message": "Insufficient memory to start new instance: used 100.00 MB, limit 64.00 MB.",
  "used_bytes": 104857600,
  "limit_bytes": 67108864,
  "system_bytes": 268435456,
  "hint": "Close other instances, raise LogBufferBytes in auth.json, or reduce concurrent tabs."
}
```

The same shape is returned by the MCP `instance_start` tool when the budget is exceeded.

### Rename
`PATCH /api/instances`

Updates mutable metadata of an existing instance. Currently only `name` is supported.

Body:
```json
{ "id": "<instanceId>", "name": "build-server" }
```

- `name`: new display name (required). Empty/whitespace-only names are rejected.
- Returns the full updated instance as JSON.
- Returns HTTP 404 if instance not found, HTTP 400 if name is empty.

Response (200):
```json
{ "id":"...","worktree_id":"...","worktree_name":"...","tag_id":"...","name":"build-server","pid":123,"status":"running","created_at":"..." }
```

### Reorder tabs
`PATCH /api/instances/reorder`

Sets the tab display order for a specific worktree. The order persists across page reloads and server restarts.

Body:
```json
{ "worktree_id": "<worktreeId>", "order": ["id1", "id2", "id3"], "version": 7 }
```

- `worktree_id`: the worktree whose tab order is being set (can be `"__main__"` for the main repo)
- `order`: ordered list of ALL instance IDs belonging to that worktree. All instances must be included.
- `version`: the state version observed by the client (from `GET /api/instances`). Used for optimistic locking — if the state has changed since the client fetched it, the server returns HTTP 409 Conflict.

Response (200):
```json
{ "status": "ok" }
```

- Returns HTTP 400 if the order list is missing an instance or contains an ID that does not belong to the worktree.
- Returns HTTP 409 Conflict if the state version has changed (concurrent modification). The response body includes the current version so the client can refresh and retry:

```json
{ "error": "state changed, please refresh", "version": 8 }
```

- The instance order is also stored as the array order in `state.json`, so `GET /api/instances` reflects the new order immediately.

### Stop
`POST /api/instances/stop`

Body:
```json
{ "id": "<instanceId>" }
```

Operation preconditions and state semantics:

- `starting`, `running`, and `unhealthy` accept Stop. For `starting`, this cancels the in-flight start; the visible record first becomes `stopping` with `termination_intent=start_cancel`. Running/unhealthy user stops use `user_stop`.
- `stopping` accepts a retry/join of the existing operation; it is not Start-able. A visible `starting` record without its operation owner is rejected with structured 409 `invalid_instance_state`, not a no-op success.
- A live (`running`/`unhealthy`) record with no in-memory handle in this daemon (or with an unparseable status) is rejected with structured 409 `instance_not_running` (`{ "error": "instance_not_running", "id": "<instanceId>", "status": "<currentStatus>" }`): nothing was signalled and scope state is kept. This is the `ErrInstanceNotRunning` branch of `Manager.Stop`; it is not a no-op success and not a driver 400.
- At the **HTTP and MCP gate**, `stopped`, `failed`, and `exited` are rejected with `409 invalid_instance_state` before `Manager.Stop`, `Kind.Stop`, or scope cleanup. This public gate intentionally differs from the lower-level `Manager.Stop` method, which remains idempotent and returns `nil` for terminal records used by internal callers and the cross-process CLI.
- The initial `stopping + termination_intent` save happens before any signal. If it fails, the request returns an error and no signal is sent. On the normal managed path, `200 OK` with `{ "status": "ok" }` means the attempt reached its trusted terminal outcome. A replacement alias returns 410; a truly unknown ID retains the legacy Stop mapping to HTTP 400 with a not-found error string.

Stop waits are bounded independently of driver teardown. The default public wait is **one second**. If the operation is still running when that wait expires, the response is `409 Conflict`; the record remains `stopping` and the single background owner continues after the HTTP request returns:

```json
{ "error": "stop_in_progress", "id": "<instanceId>", "status": "stopping" }
```

This response neither asserts failure nor grants completion. Poll the instance for the final state. Concurrent Stop calls join the current attempt; after a failed attempt, calling Stop again explicitly starts the next sequenced attempt on the same still-live handle. A driver `Kind.Stop` error is propagated (currently as HTTP `400`), leaves `stopping + termination_intent + last_error` visible, and is never converted into a false `stopped` success. The same bounded-409 contract applies to MCP `instance_stop`.

Additional convergence guarantees:

- **Cancelling `starting` with a late live Spawn handle**: if `Kind.Stop` in that first reclaim attempt fails, the cancelling Stop returns that failure (`400`, record `stopping` + `stop_attempt_failed=true`) instead of silently signalling a second attempt. Only a subsequent explicit Stop starts the next attempt.
- **Concurrent `user_stop`/`start_cancel` vs `failure_teardown`**: the first persisted `termination_intent` wins and is never overwritten. A Stop that loses the intent race joins the current in-flight attempt (`waitFirstAttemptBounded`, never forcing an automatic retry) or returns bounded `409 stop_in_progress` when the winning owner has not registered its `stopOperation` yet. Any residual `ErrInvalidLifecycleTransition` from `Manager.Stop` is mapped by `writeStopError` to structured `409 invalid_instance_state` (with current `status`), never a bare 400 `invalid lifecycle transition`.
- **Parked `stopping` with empty `termination_intent` (exit-persist failure)**: convergence is handle-aware, and the park's own persist failure never sets `stop_attempt_failed`:
  - **No handle and no in-flight `startOperation`** (no `stopOperation`, no `startOperation`, nothing in `m.running`): pure persistence convergence via `convergeParkedStoppingExit` — it never calls `Kind.Stop` or Spawn again, ensures the unique persistence-retry owner is active and bounded-waits until `exited` lands (`200 OK`), or returns `409 stop_in_progress` at the bound while the store write is still unconfirmed (the background retry continues).
  - **Handle registered or `startOperation` still in flight**: handle ownership is never bypassed. A registered handle goes through the unique `stopOperation`, which checks `k.Status(handle)` before any signal — an already-exited handle gets **zero `Kind.Stop` calls** and lands `exited` via `writeExitDirect` (persist errors propagate as non-transition errors without setting `stop_attempt_failed`, while background retry continues); a still-live handle is stopped/reclaimed by `Kind.Stop` (a real `Kind.Stop` failure then sets `stop_attempt_failed=true` for explicit Retry). While `startOperation`/`Spawn` is still in flight, `stopStartOperation` cancels and bounded-waits `<-op.done` and returns `409 stop_in_progress` on timeout rather than writing terminal `exited` ahead of handover. A late handle arriving after the row already reached terminal (or after a park persisted `exited` in the background) is likewise passed through `stopOperation` (live process reclaimed, exited process untouched) instead of being dropped on `ErrLifecycleAlreadyTerminal`.

A terminal or otherwise invalid current state instead uses the structured lifecycle conflict documented below, for example:

```json
{ "error": "invalid_instance_state", "id": "<instanceId>", "status": "stopped" }
```

**PTY driver Stop (driver mechanics under the framework contract):** `Kind.Stop` on PTY sends SIGTERM to the process group, waits up to the grace period (`graceSeconds`, default 5s, `stopGraceDefault` fallback) for the child to be reaped (`Handle.exited` closed), escalates to SIGKILL on grace expiry and waits up to `stopReapTimeout` (2s) for the reap. Delivery/reap-timeout errors are returned as the `Kind.Stop` error above (never converted into a false `stopped`), and re-entrant Stops after the process already exited return promptly without another signal. Observing `stopping` on a particular 2-second UI poll still requires overlapping the teardown window, though for PTY it now spans the real exit/reap wait rather than a single signal.

**Kind Stop contract (driver/framework boundary):** Stop is called once per stop attempt. After success, the framework does not call it again; after an error, an explicit retry may call Stop again on the same still-alive handle. Drivers must be re-entrant and duplicate-signal-safe, and must return signal/reap/resource-cleanup errors. An already-exited handle receives cleanup/final persistence without another signal.

### Restart
`POST /api/instances/restart`

Body:
```json
{ "id": "<instanceId>" }
```

- Restart is the Start capability for an existing record and accepts only a **current** `stopped`, `failed`, or `exited` ID. `starting`, `running`, `unhealthy`, and `stopping` return structured 409 `invalid_instance_state`; a replacement alias returns 410 and is never restarted again through the old ID; a truly unknown ID returns 404.
- On success, response `201` contains a **new instance ID** initialized from the old record's worktree/tag/name/kind inputs and full startup configuration. Clients must select and use the returned new ID. The new record starts with `restarted_from=<immediateOldID>`; `restarted_to` is not used for lookup.
- The implemented sequence is **atomic commit before Spawn**: one `SaveWithVersion` removes the old row, adds the new `starting` row, rewrites the old ID and every earlier alias directly to the new ID, and replaces the ID in its original `tab_order` slot. The old record is not kept as an instance/tombstone, and the old Start-then-delete/best-effort-link sequence no longer applies.
- A commit failure performs no Spawn, leaves the old record and tab order usable, aborts the new start operation, and returns the underlying error. After a successful commit, a Spawn failure is returned through the legacy HTTP 400 error mapping, but the replacement is **not rolled back**: the old ID remains an alias and exactly one new `failed`/`stopped` record is visible. On that uncertain/error response, refresh `GET /api/instances` and follow the same-snapshot `replacements` entry to discover the new ID rather than blindly creating or restarting again. The shipped browser `restartOperation` follows this rule: on HTTP 400 it runs `refresh()` and, if `state.replacements[requestedID]` resolves to a current row, continues onto that new instance's card (which displays `last_error`) without a redundant generic `alert`; a pre-commit 400 with no `replacements` entry still refreshes and surfaces the error.

### Replacement aliases, lifecycle conflicts, and entry matrix

A lifecycle operation refused by the current state returns HTTP **409** with exactly these fields:

```json
{ "error": "invalid_instance_state", "id": "<id>", "status": "running" }
```

(`stop_in_progress` is the separate bounded-wait 409 documented under Stop.) A historical replacement alias returns HTTP **410 Gone** with exactly:

```json
{ "error": "instance_replaced", "id": "<oldID>", "new_id": "<currentID>" }
```

A 410 is an identity/continuation response, not permission to execute the requested mutation against `new_id`. Clients may continue explicitly to that current ID; the server does not automatically turn the old request into Start/Restart/Stop/Delete or a dependency install.

The routes below are the actual `registerAPIs` routes and their implemented identity behavior:

| Entry | Current ID | Replacement alias | Truly unknown ID |
|---|---|---|---|
| `GET /api/instances` | Returns current rows plus same-snapshot `replacements` and `version` | Appears only in the map, never as an instance row | No row |
| `POST /api/instances` (ordinary Start) | Creates a new current ID; no existing-ID input | Not applicable; never follows an alias implicitly | Not applicable |
| `POST /api/instances/stop` | Runs/joins/retries Stop, or returns 409 for terminal/orphaned-starting state; bounded wait has its own `stop_in_progress` 409 | 410; no signal or scope cleanup | Legacy 400 with a not-found error string |
| `POST /api/instances/restart` | Terminal-only atomic replacement, otherwise 409 | 410; no Spawn | 404 |
| `POST /api/instances/delete` | Terminal-only delete; nonterminal state returns 409 | 410; current row and aliases are untouched | **404** (changed in Phase B from historical idempotent 200) |
| `GET /api/instances/opencode?id=<id>` and `GET /api/instances/dsh?id=<id>` | Returns kind-checked info subject to the readiness gate below | 410; no `iframe_src` or other address metadata | 404; no address |
| `GET /api/instances/opencode/scope?id=<id>` and `GET /api/instances/dsh/scope?id=<id>` | Returns that current kind's scope state | 410 | 404 |
| `POST /api/instances/dsh/launch` and `POST /api/instances/dsh/install` | Acts only after current-ID dsh-kind validation | 410; no launch-mode/install side effect | 404; non-dsh kind is also 404 |
| `PATCH /api/instances` (rename) | Renames the current row | 404 not-found; no rename or implicit continuation | 404 |
| `PATCH /api/instances/reorder` | Accepts only the complete current-ID set for the worktree | Rejected with legacy 400; aliases never enter `tab_order` | Rejected with legacy 400 |
| `GET /api/instances/stats` | Includes only current running rows | No stats/resource row | No row |
| MCP `instance_list` / `instance_start` | Lists/creates current IDs only | No alias rows; Start has no old-ID input | No list row |
| MCP `instance_stop` / `instance_delete` | Same lifecycle gate as the corresponding HTTP operation, including structured 409 `instance_not_running` for a live record with no in-memory handle | 410; no automatic continuation or side effect | Stop keeps legacy 400; Delete returns 404 |
| MCP `instance_input` / `instance_log_tail` | Existing PTY behavior only | Existing unknown-ID behavior; no new 410 or redirect (`input` errors, log tail is empty) | Same existing behavior |
| CLI `myworktree instance list/start/stop` | Uses current Manager records/IDs; there is no CLI restart verb. `instance stop` runs against a fresh Manager whose in-memory handle table is empty, so stopping a live (`running`/`unhealthy`) record fails with `instance has no live handle: <id>` instead of silently succeeding — stopping a live process requires the daemon (HTTP/MCP), not the CLI | `Manager.Stop` returns a typed replaced error to the CLI; no automatic Restart, Stop of the new ID, or other side effect | Explicit not-found error |
| PTY `POST /api/instances/input`, `GET /api/instances/log`, `GET /api/instances/log/stream`, `GET /api/instances/tty/ws` | Existing input/log/SSE/WS protocol | **Unchanged unknown-ID behavior**, not 410; no alias subscription, replay, or input delivery | Same existing behavior |

Web UI clients must consume the List snapshot's `replacements` and complete old-to-current continuation **before** issuing info, scope, launch/install, or PTY stream calls for an old ID. The backend contract is present in Phase B; the refresh-first browser continuation and stale-response guards are implemented in Phase C (refresh resolves the alias before auto-select, and 410 responses are followed through the same continuation helper). CLI and MCP callers likewise receive errors/results only; neither surface automatically follows an alias into a mutating operation.

### Send input
`POST /api/instances/input`

Body:
```json
{ "id": "<instanceId>", "input": "ls -la\n" }
```

### Web TTY stream (WebSocket)
`GET /api/instances/tty/ws?id=<instanceId>[&since=<offset>][&caps=<list>]`

Bi-directional stream for terminal output/input with PTY support.

`since` is an optional byte cursor (issue #87), with three states (issue #86):
- **omitted / not a valid integer** → the client has painted NOTHING, so the
  server replays its newest 64KB tail, as before (the first-connect path).
  This is the browser's `CURSOR_UNKNOWN` (-1).
- **`since=-2`** → **follow from the live end**: the client's screen already
  holds the tail and only its end offset is unknown (a reverse proxy stripped
  `X-Log-Offset` off `GET /api/instances/log`). The handshake replays
  NOTHING — no binary frame at all — and answers with
  `{"type":"sync","offset":<currentHead>}` (`since=-2` is itself an explicit
  `since`, so any client in this mode receives the echo) and
  then live output only. Sending
  the tail here would paint it a second time under the screen that already
  shows it, which was the bug. This is the browser's
  `CURSOR_FOLLOW_LIVE_END` (-2), mirrored by `sinceFollowLiveEnd` in
  `internal/app/app.go`; it is branched on explicitly, ahead of the negative
  tail branch, so it is never confused with an omitted `since`.
- **`since=0`** → accepted, but it is NOT a "tail" mode. On
  `GET /api/instances/log` a single read starting at 0 starts at the
  OLDEST live byte (the #81 symptom); on this WS endpoint the catch-up
  loop reads forward from 0 and streams every chunk it reads straight to
  the socket, so the effect there is a replay of everything still live in
  the ring — up to the 8 MB handshake budget — with the closing `sync` at
  the end of the last chunk actually written (the replay is bracketed by
  the start/closing sync pair described below). The shipped UI never sends
  `0`;
  it omits `since` entirely when its cursor is unknown (`CURSOR_UNKNOWN`)
  and sends `-2` when the screen is painted but the offset is not.
- **`since>0`** → the server replays the bytes at or after that offset, in
  full, so a reconnecting client that still holds its rendered screen does
  not receive the tail a second time.

`caps` is an optional, comma-separated capability list (issue #98), and the
parameter may be **repeated** (`?caps=pong&caps=ping` — every value is
scanned, not just the first). Matching is by whole, case-sensitive token:
`caps=pinger` and `caps=PING` do NOT opt in. Seven capabilities are defined.
One of them, `replay-window`, carries a value (`replay-window=<bytes>`), so
it is matched by key up to the first `=` rather than as a whole token —
whitespace around the key and the value is trimmed, an empty value
(`replay-window=`) names nothing and is ignored, and a malformed value
(`replay-window=abc`) is ignored rather than a reason to refuse the
connection; where a list declares the same key more than once the first
**parseable** value wins (issue #114 review R15):
- **`ping`** — the client whitelists the TEXT `{"type":"ping"}` heartbeat
  (stamps its liveness clock, never renders it), so the server may send that
  frame. A client that does NOT opt in — a page loaded before the whitelist
  shipped, any non-browser client that did not ask — is never sent the TEXT
  heartbeat, because it would render it as terminal output every 10 s. The
  RFC 6455 ping on the same tick is unaffected: control frames never reach
  page JavaScript, so it is sent to every client.
- **`sync`** — the client whitelists the `{"type":"sync"}` offset echo and
  drives its reconnect cursor off it (issue #87), so the handshake sends it.
  The echo is also sent to any client that presents an explicit `since`
  parameter — the **inferred opt-in**: the cursor parameter and the sync
  whitelist shipped in the same fix (#87, v0.5.1), and v0.5.0 never sends
  `since` on this endpoint at all, so a client presenting one provably
  parses the other. This keeps pre-caps v0.5.1 pages on the cursor contract:
  without the echo their per-connection cursor latch never sets, the cursor
  freezes, and every reconnect would re-replay from it. A client with
  NEITHER — v0.5.0, a fresh non-browser probe — is never sent the frame,
  because it would paint it into the terminal once per connect. Residual: a
  pre-caps page whose cursor is still the unknown/zero sentinel sends no
  `since` either, so it gets no echo and its reconnects re-replay the ≤64KB
  tail until a loadLog re-pin or a refresh lands a cursor — the pre-#87
  behaviour that page shipped with. In `since=-2` mode the echo is the ONLY
  cursor handoff (the replay is empty by design) — which is exactly why the
  explicit-`since` inference matters: a pre-caps page in that mode still
  receives it.
- **`overflow-notice`** (issue #114) — the client whitelists the TEXT
  `{"type":"overflow","droppedBytes":<int64>,"droppedChunks":<int64>}`
  control frame and RESETS + repaints from a cursorless (tail) reconnect when
  it sees one. Declaring it opts the connection into the kind's
  `OverflowDropOldest` output subscription: a full live queue then discards the
  OLDEST queued chunks and COUNTS them, instead of closing the subscription —
  so a slow viewer degrades to one redraw rather than issue #82's
  close-on-every-overflow `1013` reconnect storm. A client that does NOT opt
  in is never sent the frame (the same #98 leak class as the TEXT ping: an
  unwhitelisted page paints it into the terminal as output) and keeps the #82
  contract verbatim — overflow closes the subscription and the socket answers
  `1013 / subscriber overflow: slow consumer`. That same #82 contract is what
  a cap client gets on a kind with no policy subscription at all: there is
  nothing to count there, so the server never fabricates a notice, and it logs
  the degradation (`tty overflow-notice cap degraded for <id>…`) rather than
  silently downgrading the subscription the client asked for.
- **`slow-link`** (issue #114) — a whole-token cap, no value: the client says
  it is on a link where the heartbeat's cost matters (cross-border, high RTT,
  packet loss). The server then sends its heartbeat — the RFC 6455 ping and
  the observable TEXT `{"type":"ping"}`, one ticker, so they cannot drift —
  every **15 s** instead of every 10 s, and the 45 s read deadline stays
  exactly where it is (three unanswered rounds still means peer-dead, not
  peer-busy). A client that does NOT declare it keeps 10 s / 45 s **verbatim**,
  which is the point of making it opt-in: the widening must never cost an
  ordinary connection five seconds of liveness detection it did not ask for.
  The client's matching staleness threshold (60 s, against the 30 s it uses
  today) is the client half of this pair and is NOT part of this server
  change — a client that declares `slow-link` and keeps a 30 s threshold will
  simply reconnect on its own schedule, which is safe, not wrong.
- **`compress`** (issue #114, decision 5a) — the client can consume
  app-layer-compressed BINARY frames: the server feeds every binary frame
  through ONE persistent per-connection raw-deflate stream
  (`compress/flate`, level BestSpeed, RFC 1951 — no zlib wrapper), sync
  flushing after each frame, so each WS binary frame carries one flushed
  segment of that single stream and the client inflates the binary frames
  through one persistent `DecompressionStream('deflate-raw')` pipe, in
  order, for the life of the connection. The negotiation is echoed in the
  ready frame: a compressed connection gets
  `{"type":"ready","compress":true}`, every other connection gets the
  legacy `{"type":"ready"}` byte-for-byte — the echo is the switch the
  client wires its decoder on, and its absence (an old server) means the
  plaintext path. **TEXT frames are never compressed** (ready, sync, ping,
  overflow notice, resize, pong ride the wire as plaintext JSON), and so
  are RFC 6455 ping/pong and close frames — the inflate stream only ever
  consumes binary frames. The stream is **never closed mid-connection**
  (a Close would end the shared context and desync every later frame; the
  context dies with the socket). A deflate failure closes the connection
  with **1011** — never 1013, whose "retry" semantics belong to the
  overflow contract alone. **Cursor arithmetic is untouched:** every
  offset, sync, and dropped-bytes figure stays a LOGICAL (uncompressed,
  ring) byte count — compression lives only in the delivery layer, so the
  client advances its cursor by the INFLATED length of each frame, never
  by the frame's wire length; dropped chunks never entered the deflate
  stream (a chunk is compressed exactly once, when it is written, in
  write order), so the two ends' contexts cannot diverge across a drop. A
  client that does NOT declare `compress` — every non-web client, and the
  shipped web client on a platform without
  `DecompressionStream('deflate-raw')` (decision 5a pin 2) — keeps the
  plaintext wire verbatim: no flate object is even constructed on that
  path. (The shipped web client declares `compress` whenever its browser
  can inflate deflate-raw; see the client consumption contract below.) Wire-vs-logical observability rides the
  `[tty-metrics]` lines: `wireBytes` (compressed delivery) and
  `logicalBytes` (pre-compression) on slow-write/conn-closed rows (equal
  on plaintext connections, so the columns stay historically comparable),
  and `compress=true` appended to the handshake row of compressed
  connections only. The replay/drain columns carry the same two families
  (issue #114 review R1): `replayBytes` stays the WIRE replay and
  `replayLogicalBytes` is its LOGICAL pair on the handshake row;
  `liveBytes` stays the WIRE drain and `liveLogicalBytes` its LOGICAL
  pair on the overflow row. What is frozen — so the collector's grep/awk
  never breaks — is the column NAMES and POSITIONS, not any single column's
  unit across connection types: on a compressed connection `replayBytes` /
  `liveBytes` are WIRE counts, so any comparison that must hold across
  compressed and plaintext connections has to read the LOGICAL family
  (`replayLogicalBytes` / `liveLogicalBytes`), which is the one unit the
  client's cursor speaks.
- **`preamble`** (issue #117 follow-up) — the client whitelists an optional
  `preamble` string in the `ready` frame. It is sent ONLY on a cursorless
  (tail) attach: `since` omitted, or a negative `since` other than `-2`.
  A catch-up replay (`since>=0`) and the follow-from-live-end mode (`-2`)
  never carry it. The value is a synthetic DEC mode sequence that the
  client must write BEFORE the first binary replay frame; it is not ring
  output, so it MUST NOT advance the cursor or count as painted bytes. A
  client that does not declare the cap keeps the byte-identical legacy
  `{"type":"ready"}` frame. The token is whole and case-sensitive; unlike
  `replay-window`, it carries no value.
- **`replay-window=<bytes>`** (issue #114) — the client asks for a **smaller**
  handshake replay window than the operator's default. The window bounds a
  catch-up replay at both ends: the replay starts no earlier than
  `head − W`, and it stops once `W` bytes have been written. The claim may
  only **shrink** the window — a value at or above the operator's default is
  ignored, because the default (`MYWORKTREE_TTY_REPLAY_WINDOW_BYTES`, 1 MiB)
  is the operator's ceiling and a client asking for 512 MiB would be buying
  the multi-minute frozen screen the window exists to prevent. `0` is honoured
  and means "no replay bytes, go straight to live" — scoped to the **catch-up
  replay only**: a cursorless first connect still replays its 64KB tail (the
  pre-existing #86 behavior; the window does not govern that path).
  Malformed values are ignored, never refused. See the replay section below
  for the cursor semantics, which need no new frame type.

The four streaming capabilities compose independently; the resulting wire
contract per combination (issue #114 review R12), each cell pinned by its own
test. `preamble` is orthogonal to this table: it changes only the ready frame's
optional field on a cursorless tail, never the overflow, binary-wire or cursor
column.

| caps | overflow behaviour | binary wire | cursor unit |
| --- | --- | --- | --- |
| (none, legacy) | 1013 close | plaintext | wire = logical |
| `overflow-notice` | notice + drop, connection kept | plaintext | wire = logical |
| `compress` | 1013 close | deflate-raw | logical (inflated) |
| both | notice + drop, connection kept | deflate-raw | logical (inflated) |

The rule is deliberately opt-IN rather than version-gated: the server can
never again leak a future visible control frame to a client that did not
declare it. Older servers ignore unknown query parameters, so a new client
against an old daemon behaves exactly as before (the old daemon sends the
TEXT ping unconditionally, and the new client whitelists it).

**The client consumption contract (issue #114 Phase B).** The shipped web
client (`internal/ui/static/index.html`) now declares
`caps=ping,sync,overflow-notice,preamble` always, and appends `compress` only when
`new DecompressionStream('deflate-raw')` constructs successfully — a platform
without the format (pre-Chrome 103 / pre-Safari 16.4, decision 5a pin 2)
declares no `compress` cap and stays on the plaintext wire, console-noted. It
deliberately declares NEITHER `replay-window` NOR `slow-link` (arbitration:
operator knobs with no client-side scenario data), so it keeps the operator's
default window and heartbeat cadence.

- **Ready-frame gate.** The client wires its inflate path on the ready echo:
  `{"type":"ready","compress":true}` switches it to the compressed state
  (one persistent `DecompressionStream('deflate-raw')`, one sequential
  reader; original inflated chunks are decoded and sanitized individually,
  then bounded batches feed one serial, awaited `term.write` chain for parse
  backpressure); an
  absent or false field — every server before Phase A-3, and every connection
  that did not declare the cap — keeps the plaintext consumption path
  byte-for-byte (the R16 rollback). The cursor advances by the **inflated**
  length in the compressed state and by the **wire** length in the plaintext
  state. In the compressed state the pump attributes its opaque byte stream to
  the HEAD token of a feed-time FIFO (`pipe.frameLedger`), each token's
  replay/live identity captured at feed and consumed strictly IN STREAM ORDER.
  The advance is evaluated at PAINT time: once a sync base is known (a start or
  closing sync has adopted an absolute offset, latched on the pipe), the cursor
  advances by a head that was LIVE at feed time OR while the closing sync has
  not yet landed (`ttyClosingSyncAt === 0`). So replay bytes painted DURING
  replay advance from the start-sync base — a mid-replay drop reconnects with
  `since` at the painted position, isomorphic to the plaintext #94 path — while
  the closing sync's absolute assignment stays the SOLE terminal authority: a
  replay frame painted AFTER the closing sync sees `ttyClosingSyncAt > 0` with
  `head.live === false` and cannot re-open the cursor it pinned, so the W1
  burst-exactness (cursor lands exactly on `sync.offset`) holds. With NO sync
  base (a cursorless first connect) it never advances. The residual of this
  frame-boundary-blind attribution — a lagged head popping while the head frame's
  tail is still queued misattributes <= one frame tail (in practice <= one read
  chunk) onto the NEXT token — is a DELIBERATE trade-off: in the dominant
  replay-then-live shape the error is UNDER-CEILING (the tail lands on a live
  token whose own paint also advances, so the cursor runs a little SHORT), so
  the next `since` merely re-asks bytes already painted -> a bounded duplicate
  the closing sync then self-heals. The opposite direction (over-ceiling ->
  silent loss) is the one we refuse, and the server's beyond-head branch
  (`cursor > head` -> first-connect tail replay, app.go:3577) clamps even a
  rare overshoot back to the tail (rework W8/W9). In the plaintext state the
  cursor advances by wire length only after the `sync` latch, unchanged.
- **Bounded output batching (issue #154 Track A).** Batching happens BEFORE
  the awaited `term.write`, never as an await around an already-issued write.
  The single reader has at most one `reader.read()` in flight: the pump neither
  starts a parallel read nor cancels the pending one. Each batch retains an
  ordered record for every original inflate-read chunk, including its inflated
  byte length and feed-time replay/live/sync-boundary identity. UTF-8 decoding
  with `TextDecoder(stream:true)` and `sanitizeTerminalOutput()` still run PER
  ORIGINAL CHUNK; only the resulting non-empty text is concatenated. After the
  batch's write callback and a generation re-check, backlog, `frameLedger`,
  `syncBaseKnown`, replay/live handling and `ttyClosingSyncAt` are applied
  record by record in the original order. Thus any cursor advance permitted by
  the replay/live rules above still uses each original logical chunk's inflated
  byte length, NOT one aggregate increment per merged write or a write count. A
  chunk sanitized to empty text issues no xterm write but still completes the
  same record accounting.

  A zero-delay macrotask stall checkpoint is armed with each read. It quiet-
  flushes a non-empty batch only when that same read is still unsettled; a read
  that settles first appends immediately and the next read starts without a
  fixed per-chunk wait. Sustained output is also cut at 65,536 inflated bytes
  or when the batch age reaches 50 ms from its first chunk. The size threshold
  is checked between reads, so the last appended chunk can carry a batch above
  the threshold; it is not a promise that every xterm write is at most 65,536
  characters. These steady-state cuts enqueue only while the serial write chain
  is idle and do not make the read loop await the xterm callback. While a
  callback is pending, reads keep accumulating into the current batch; once
  that batch reaches a cut threshold with the chain still busy, further reads
  pause until the chain drains, then the batch flushes and reading resumes.
  This gate avoids piling unbounded steady-state batches behind one callback.

  Start/closing sync remains a HARD batch boundary: a not-yet-submitted
  pre-sync batch is flushed at the identity boundary. A pre-sync chain that
  has already been submitted but still has a callback in flight does not
  prevent post-sync records from forming a separate batch. The two batches
  never merge, and the actual post-sync write remains strictly ordered after
  the pre-sync chain on the serial write chain; no additional sync wait for
  the in-flight callback is introduced. The sync frame's absolute-offset
  event ordering is unchanged. `r.done` flushes
  the tail and awaits the whole write chain. On the first inflate read/write
  failure, the healthy current-generation prefix is flushed and accounted on
  that same chain before the visible reset; a later failure joins the same
  drain instead of resetting early. Overflow, explicit reset, reconnect and
  teardown instead FENCE FIRST: pending old-generation batches are discarded,
  and late timers or callbacks can neither paint nor move the cursor. This is
  browser-only consumption batching: the network frame schema, raw-deflate
  format, replay window, sync semantics and LOGICAL dropped-byte units are all
  unchanged.
- **Overflow notice.** A `{"type":"overflow",...}` frame (whitelisted in
  `parseTTYControlMessage`) drives the consumption-degradation shape: log
  the dropped counters, show ONE visible status line, bump the session
  generation (fence), reset the screen, abandon the socket, and tail-reconnect
  WITHOUT `since` — a notice therefore **clears the client scrollback** by
  design. The visible status line shows ONLY on the active (foreground) session
  — a background session's notice is handled silently (the console log, the
  fence bump, the reset and the tail reconnect still run; only the status line
  is gated on `state.activeInst === session.id`). Late artifacts of the fenced
  generation (WS-buffer residue, in-flight inflate output, a pending
  `term.write` callback) are dropped, not best-effort skipped.
- **Exponential reconnect backoff (decision 2).** Every delayed reconnect
  schedules at `min(1000ms * 2**attempts, cap) * (0.75 + rand*0.5)` — base
  1 s, ±25 % jitter, capped at **8 s while the tab is visible** and **30 s
  while hidden** (a user watching a black screen must not wait 30 s). The
  attempt counter is session-level and its ONLY reset anchor is a closing
  `sync` followed by that same connection staying the live socket for
  **≥ 60 s**; a mid-replay drop or a notice→tail reconnect under 60 s never
  clears it, so the notice loop's fast closing sync cannot self-erase the
  backoff (MED-1).
- **Client-side bounds.** One memory guard and one failure path bound the
  compressed path. A per-WS-frame decompressed-output ceiling is
  UNIMPLEMENTABLE under the server's shared deflate context (flushed per
  frame into ONE stream, app.go:2656/:2919): the pump cannot see frame
  boundaries, so any head-stuck per-frame counter false-trips a healthy
  multi-frame burst (probes 8-14, review probe12). Its v7 successor - a
  sliding-window inflation-ratio guard - was RETIRED by the v8
  re-arbitration (PR #129 review R1-P1/R2-P1, PR129-ADJUDICATION): legit
  BestSpeed terminal output measures 118-209x at 64KB frames (a `yes`-style
  stream), so NO fixed ratio threshold separates legit output from a
  degenerate stream, and the windowed denominator collapses to <=0 whenever
  one frame inflates past the trailing window, fail-closing on healthy
  streams. Painting legit high-inflation output is the correct behavior.
  What remains: the **2 MB backlog** of pending-decode (wire bytes queued
  into the inflate stream) plus pending-write (inflated bytes in EVERY
  not-yet-accounted batch, whether awaiting submission to `term.write` or its
  callback) bounds resident memory - the merged batches do not escape the
  ledger. Over the line it resets
  the screen, abandons the socket and tail-reconnects with its OWN VISIBLE
  status line (`"stream reset: backlog exceeded, data dropped"`) at BOTH
  its trip points (pump-side and feed-side). Corruption is not counted, it
  is CAUGHT: a `DecompressionStream` construction failure or an inflate
  read/write error (the normal surfacing of a corrupt or out-of-sync
  deflate stream) resets + tail-reconnects with the visible status line
  `"stream reset: stream error, data dropped"` and NEVER falls back to
  painting deflate bytes as plaintext (v8 P2). All these lines sit beside
  the overflow notice's `"stream reset: slow link, data dropped"`, are
  gated on the active session, and none is ever silent (rework D2 / review
  A round4 gap).

Each replay read is capped at 64KB. When the delta since `since` exceeds
64KB, the server loops reads until it is caught up and **streams each chunk
to the socket as it reads it** instead of retaining one, so the whole delta
is delivered and peak memory stays ~64KB (one chunk) regardless of the ring
cap. The closing `sync`'s offset is the end of the **last chunk actually
written** to
this socket — never an offset over bytes the client did not receive **and can
still receive**, because a client cursor only moves forward and would never ask
for them again. The two deliberate exceptions both publish the ring's real
head, and neither re-delivers anything a healthy client still had coming: a
path that writes nothing has no last chunk to name, and a ring whose process
has exited and whose buffer has been dropped publishes head precisely because
the bytes behind it are permanently undeliverable — publishing 0 there would
instead throw the client into a full tail replay.

**The replay window (issue #114).** A catch-up replay is bounded by a window
`W`, applied at BOTH ends:

- **front — the start clamp:** a `since` older than `head − W` does not buy a
  replay of everything missed. The replay begins at `head − W`, and the client
  learns that start from the `{"type":"sync","offset":<S>,"start":true}` frame
  it already implements (issue #94) — `S` is simply the clamped offset, never
  the refused request. No new frame type, no client change.
- **back — the total cap:** the loop stops once `W` bytes have been **written**.
  Clamping the front does not bound the duration, because each read runs to
  whatever the ring's head is *at that instant*: under sustained output the
  replay follows a head that keeps moving, and only a count of the bytes
  actually written stops it. Measured in production before this cap existed,
  one replay ran 84.6 s with the client's screen frozen throughout. **`W` and
  this byte count are LOGICAL (ring) bytes, never compressed wire bytes:** the
  replay window and the `compress` cap are orthogonal — a compressed
  connection's replay is still capped at `W` logical bytes out of the ring,
  whatever those bytes shrink to on the wire (issue #114, decision 4 ∩ 5a).

`W` resolves once per handshake as `min(MYWORKTREE_TTY_REPLAY_WINDOW_BYTES,
the client's caps replay-window=<bytes>)`, default **1 MiB**
(`MYWORKTREE_TTY_REPLAY_WINDOW_BYTES=1048576`; missing, unparsable, zero or
negative falls back to the default). The client's claim may only shrink it;
`0` is honoured and means pure tail — scoped to the catch-up replay, while a
cursorless first connect still replays its 64KB tail (#86 behavior, outside
the window's scope). The result is clamped to
`ttyHandshakeReplayBudget` on the way in, so `W ≤ 8 MB` holds by construction
and the 8 MB budget (`ttyHandshakeReplayBudget` in `internal/app/app.go`)
remains the hard backstop above the window rather than a second opinion.

`W` is a **line-loss budget, not a scrollback line count**. Bytes↔lines is
non-linear under ANSI escape traffic — a 1 MiB window is roughly 10,000 rows
× ~100 B, which is an engineering estimate of xterm.js's `scrollback: 10000`,
never a provable equivalence, and a client that needs more history than the
window delivers needs it from a log endpoint, not from a live reconnect.

What each bound costs, and what it does not:

- a replay stopped by the **total cap** publishes the end offset of the last
  chunk it actually wrote — the **truncation point**, strictly behind head —
  so the undelivered remainder sits **ahead** of the client's cursor and the
  next reconnect re-requests exactly those bytes. Truncation is **deferred,
  never skipped**, and the deferral is recoverable *while those bytes are
  still in the ring buffer*: ring caps are 16–256 MB, so a badly lagged
  client can need up to 32 reconnects to converge, and a client that waits
  longer than the ring takes to roll past them loses them for good, which is
  the same boundary every other replay path already lives by. Until it
  reconnects the deferred bytes stay off a screen whose socket still looks
  healthy (the replay lands in xterm.js `scrollback: 10000`, so it is the
  older replayed content that scrolls out, never the live output that follows
  it).
- bytes refused by the **start clamp** are the opposite case: they are
  **behind** the cursor the client adopts from the start sync, so for that
  client they are not deferred but skipped — a window is chosen precisely
  because the client's scrollback cannot render them anyway. A client that
  needs them asks for a bigger window (or reads the log endpoint).
  Instrumentation note: the clamp term of `droppedFromWindow` is the
  window's own arithmetic (`clampedStart − since`); when `since` is ALSO
  stale (behind the ring's oldest live byte) it **overlaps** the region
  the issue #94 start-sync already re-based the client onto — the two
  figures describe the same skipped bytes, **not two independent losses**.

Every liveness knob on this endpoint is now explicit: the server pings every
10 s (15 s for a `slow-link` client), arms a 45 s read deadline before every
read, and — since issue #114 — arms a per-write deadline of **15 s**
(`MYWORKTREE_TTY_WRITE_TIMEOUT_MS`, milliseconds; missing, unparsable, zero or
negative falls back to 15 s) directly after the `ready` frame, so the
handshake replay is inside the bound and not the hole in it. The deadline is
re-armed at the start of every write, so it measures one blocked write and
never the gap between frames: a slow-but-progressing consumer re-arms it with
its own bytes and is never mistaken for a stall, while a consumer that stops
taking bytes at all releases the handler, `ws.Conn`'s mutex and every frame
queued behind it. 15 s is a default, not a verdict: on a 50 KB/s link with 2%
loss a single 64 KB write can legitimately block longer, and an operator on
such a link raises the bound rather than watching a reconnect loop that the
deadline itself causes. The only other bounded write on this socket is the
5 s deadline on #82's overflow close-frame, which disarms the per-write
deadline first and keeps its own tighter bound. Output produced between the
last chunk written and the live subscription sits behind
the published cursor and is re-requested by the next reconnect (self-healing
contiguity, not absolute coverage). A `since` older than the oldest byte
still in the ring buffer is silently clamped to the oldest live byte; a
`since` at or beyond head replays nothing (at head) or falls back to the
tail (beyond head, defensive) — the client's own number is never echoed back
as authoritative.

On that streaming catch-up path the replay is bracketed by TWO sync frames
(issue #94). Ahead of the FIRST binary chunk the server sends
`{"type":"sync","offset":<S>,"start":true}`, where S is the replay's real
start offset: the first chunk's end offset minus its length, so S and the
first chunk come from the same read — the requested `since` when no clamp
happened, the clamped oldest live byte when it did, never the raw request
value. The closing sync after the last chunk is unchanged. A client that
adopts S on arrival may advance its cursor by every replay frame's wire
length from chunk 1 on, so a connection that dies mid-replay resumes from
the bytes it already rendered instead of re-pulling the whole (up to 8 MB)
replay from its old cursor — under sustained network degradation the pre-#94
behaviour does not converge. The frame REUSES the `"sync"` type rather than
inventing a new one: every client that receives it already provably parses
`"sync"` (the caps token, or the inferred explicit-`since` opt-in above —
any catch-up request presents `since` by definition), its existing handler —
adopt the absolute offset, lift the per-connection latch — is exactly the
wanted semantics, and a new frame type would have to fight the stale-page
leak class (issue #98) with a new capability gate. The `"start":true` field
exists for consumers that must know WHEN the replay ends (test harnesses,
third-party clients); the shipped UI deliberately ignores it and treats both
sync frames alike. S + Σ(replay frame bytes) equals the closing offset
UNLESS the ring rolls a full cycle mid-replay and evicts past the loop's
cursor between two reads — a later chunk then clamps to the new oldest live
byte, the sum lands short, and the closing sync jumps the gap (truthfully:
those bytes are undeliverable anyway, the same rule the read→subscribe
window already lives by). The beyond-head tail degrade (`since` past head —
defensive, unreachable through normal flows) announces its tail's start the
same way, S = head − len(tail): the client presented a cursor, so EVERY
replay addressed to one carries a start frame. The closing sync arrives
ALONE only where there is no cursor to advance: the cursor-less
first-connect tail replay (a single ≤64KB frame whose death window is the
pre-#87 one — and a cursor-less client may not parse `sync` at all, which is
why THAT path's `syncCap` is a genuine gate, not an inference), the
`since=-2` handshake (zero binary frames by design) and the caught-up-at-head
exit (nothing to announce).

In `since=-2` mode the published offset comes from `Manager.EndOffset` —
the head read with a zero-length body, because there is no replay to attach
it to. Two windows surround that read and they behave differently, so do not
conflate them:

- **After it** (head → `SubscribeOutput`): bytes produced in that gap are not
  delivered live, but the client's cursor still points at the published head,
  so its next reconnect asks for `[head, …)` and takes them out of the ring.
  Self-healing, exactly like the read→subscribe window of every other mode.
- **Before it** (the client's painted tail → this read): the client reached
  `-2` by painting `GET /api/instances/log`'s tail, which ended at some head
  `H1`. This read reports `H2 >= H1` and the client adopts `H2`, so its cursor
  runs AHEAD of its own screen. `[H1, H2)` is in no replay (there is none), no
  painted body and no live frame — and because the cursor is already past it,
  **no reconnect ever re-requests it: those bytes are permanently gone from
  that client's screen.** Normally the hole is the `loadLog()` → `connectTTY`
  hop plus the upgrade (milliseconds); if the WS handshake times out and the
  client falls back to SSE it is 5s + 500ms of output, i.e. real lost lines.
  That is the accepted price of a proxy stripping `X-Log-Offset`: duplicate the
  tail, or lose a window. Closing it would need the client to know `H1`, which
  is precisely the number the stripped header took away.

**Handshake Protocol:**
1. Server sends `{"type":"ready"}` immediately after connection
   (`{"type":"ready","compress":true}` for a connection that declared
   `caps=compress` — the echo is the client's decoder switch; the legacy
   frame is unchanged byte-for-byte for every other connection)
2. Client should wait for this message before sending resize
3. Client sends `{"type":"resize","cols":80,"rows":24}` to start data flow
4. Server sends `{"type":"sync","offset":<S>,"start":true}` (text frame,
   issue #94) announcing the replay's real start offset S — the requested
   `since`, or the clamped oldest live byte when `since` predated it —
   ahead of the FIRST binary frame. Sent on every replay addressed to a
   cursor-bearing client (the streamed catch-up AND the beyond-head tail
   degrade); skipped only by the cursor-less first-connect tail and by
   empty replays. Same opt-in as the closing sync in step 6 — every client
   that receives it provably parses `"sync"`, and a client that ignores
   the `start` marker is merely back to the pre-#94 behaviour of waiting
   for the closing sync
5. Server sends the initial log (the tail, or only the bytes after
   `since`) as binary frames — and in `since=-2` mode sends NO binary
   frame at all
6. Server sends `{"type":"sync","offset":<int64>}` (text frame, **only to
   clients that opted in via `caps=sync` or presented an explicit `since`**
   — issue #98) — the CLOSING sync: the end
   offset of that replay (in `since=-2` mode, the live head it refused to
   replay); the client stores it and sends it back as `since`
   on its next reconnect. On the streaming catch-up path this is the
   second sync frame — the start announcement of step 4 preceded the
   replay; everywhere else it is the only one
7. Real-time output continues as binary frames
8. Client receives first data and triggers second resize (50ms delay) for TUI redraw
9. If the client stops draining the live stream, the server's behaviour
   depends on the handshake (issue #114): a client that declared
   `caps=overflow-notice` has its queue's OLDEST chunks dropped and counted,
   the connection stays up, and the counted `{"type":"overflow",…}` notice
   arrives ahead of the next chunk — first increment immediately, later ones
   aggregated at ≤4 frames/s. A client that did NOT declare it gets issue #82
   verbatim: the server closes the connection with **`1013` / reason
   `subscriber overflow: slow consumer`** rather than silently dropping output
   — see Close codes below; the client reconnects with the `since` cursor it
   already holds, exactly as after any abnormal close

**Frontend session model:**
- The current UI keeps transport state per running instance rather than sharing a single terminal across tabs.
- Switching tabs may leave other running instances connected in the background; hidden instances are not rendered, but their PTY attachment can remain alive.
- Stopped instances still use the log replay endpoints as their primary display source.

**Message Types:**

*Client → Server:*
- Input: text/binary frames (raw bytes)
- Resize: `{"type":"resize","cols":<number>,"rows":<number>}`
- Liveness probe: `{"type":"ping"}` (text frame, issue #83) — answered with `{"type":"pong"}` and **not** treated as input: the server consumes it before the input fallthrough, so the probe JSON is never typed into the instance's PTY. (A user literally typing that exact JSON is swallowed the same way `{"type":"resize",...}` already is.)

*Server → Client:*
- Ready: `{"type":"ready"}` (text frame; `{"type":"ready","compress":true}` for a client that declared `caps=compress` — see the capability list above)
- Output: binary frames (terminal output chunks; for a `caps=compress` client these are flushed segments of ONE persistent raw-deflate stream — inflate through a single `DecompressionStream('deflate-raw')` for the life of the connection, advance the cursor by the INFLATED length; TEXT frames and this stream never mix)
- Sync: `{"type":"sync","offset":<int64>}` (text frame, **opt-in via `caps=sync` — or inferred from an explicit `since` parameter — since issue #98**), the cursor handoff of the handshake, sent even when the replay was empty. Since issue #94 a replay addressed to a cursor-bearing client is bracketed by TWO of these: `{"type":"sync","offset":<S>,"start":true}` ahead of the FIRST replay chunk carries the replay's real (possibly clamped) start offset, and the closing sync after the last chunk carries its end offset — every other path (the cursor-less tail, `since=-2`, an empty replay) sends the closing sync alone. The client latches per connection: a replay frame advances the cursor by its wire byte count only once SOME sync has arrived — against a post-#94 server that is the start sync, so frames count from chunk 1 on (S and chunk 1 come from the same server-side read, so the base is truthful); against a pre-#94 server the latch lifts only at the closing sync, which publishes the end of the whole replay in one step. Either way the closing sync is the absolute authority — whenever the summed frames and it drift (a ring rollover mid-replay can evict unsent bytes, landing the sum short), it wins. Counting binary frames is sound at all because every one of them is ring-buffer output: the server closes the connection rather than writing diagnostics as binary. The `"start":true` marker exists for consumers that must know WHEN the replay ends; a client that ignores it and treats both syncs as absolute offsets to adopt implements the full contract)
- Heartbeat: `{"type":"ping"}` (text frame, every 10 s, issue #83; **opt-in via `caps=ping` since issue #98**) — the application-level mirror of the RFC 6455 ping the server sends on the same tick. Browsers answer the protocol ping automatically from their network stack (which refreshes the server's 45 s read deadline); this text frame is the heartbeat browser JavaScript can observe, since `onmessage` never fires for control frames. Clients MUST whitelist `ping` (and `pong`) as control types and MUST NOT render them as terminal output — and the server only sends this frame to clients that declared `ping` in the handshake `caps` list, so a client without the whitelist never receives it.
- Overflow notice: `{"type":"overflow","droppedBytes":<int64>,"droppedChunks":<int64>}` (text frame, issue #114; **opt-in via `caps=overflow-notice`**) — the counted proof that this client's live queue overflowed and the server kept it streaming anyway: `droppedChunks` chunks totalling `droppedBytes` were discarded from the OLDEST end of its queue to make room for the newest. The counts are **INCREMENTAL** (everything dropped since the previous notice on this connection), never a cumulative total — a client needs no baseline to act on one, and a total it had to diff itself would silently under-report if it ever missed a frame. **The frame is rate-aggregated on the wire at 250 ms** (`ttyOverflowNoticeInterval`, issue #114 decision 1 补 1 / review R5): the **first** drop increment of a connection notices **immediately**, and after that at most **one frame per 250 ms (≤4/s)** carrying the **Σ** of every increment since the previous notice. That ceiling exists because a notice per increment is ~150 TEXT frames/s in a storm, each one taking `ws.Conn`'s write mutex away from the binary chunk it precedes — the notice was amplifying the congestion it reported. Aggregation never costs a count: the server advances its drop baseline on every sample whether or not a frame goes out, so a deferred increment is grouped into the next notice, not lost; and since issue #114 review round one the flush contract closes the one remaining gap: a pending pair stranded by the gate is flushed by the **heartbeat branch**, so it reaches the wire **within one heartbeat cycle** — the 10 s/15 s interval normally leaves the 250 ms gate long since open on the tick that sees the debt, and the one exception (a chunk-path notice written <250 ms before the tick) defers the flush by at most one further 250 ms gate window onto the following tick — even when output has stopped entirely and the connection stays alive with no further chunks, the pending notice still arrives within ≤1 heartbeat period. Whatever frame does go out is still written **ahead of the binary chunk of its own iteration**, because the client's cursor advances by binary frame length: a notice that trailed the bytes it describes could be processed after those bytes were already painted under a torn screen — and every byte it reports is older than that chunk, since they were evicted to make room for chunks up to and including it. A client therefore MUST NOT assume a notice arrives within 250 ms of every drop: the correct reading is "the first one is immediate, and later ones are the running total, at ≤4/s". On receiving one, the client MUST reset its screen and repaint from a cursorless (tail) reconnect: the bytes it is missing are gone from its side of the cursor, and a cursor advanced past a gap would skip them forever. Sent ONLY to clients that declared `overflow-notice` — an unwhitelisted page paints it into the terminal (issue #98) — and never for a subscriber whose drops nobody counted, so a legacy (#82) client sees only the close. The server's own log line for this path is throttled separately, at 500 ms (`ttyDropLogInterval`), and a sampled line carries its own increment rather than the suppressed sum: the log is a sample, the notices are the complete record.

**Liveness (issue #83):** half-open TCP sockets (laptop sleep, NAT/proxy idle timeout) keep `readyState === OPEN` without ever firing `onclose`, so liveness rides on heartbeat traffic in both directions. Server: pings every 10 s (**15 s for a client that declared `caps=slow-link`**, issue #114 decision 3(c) — the RFC ping and the TEXT heartbeat ride one ticker, so both widen together and the 45 s read deadline does not move); arms a 45 s read deadline before every read and reaps a peer that has sent nothing for that long (the browser's automatic Pong refreshes it). **Non-browser clients get no automatic Pong** — `internal/ws`'s own client returns `opPing` as an ordinary message and installs no responder — so any Go or embedded client of this endpoint MUST answer protocol pings with Pong and/or send `{"type":"ping"}` periodically, or it will be reaped at the 45 s deadline. Client: stamps the arrival of every frame, probes `{"type":"ping"}` every 5 s once READY, and reconnects after 30 s without heartbeat traffic (3 × the ping interval, under the server's 45 s backstop). The web UI's **primary detector is the 2 s poll** — `ensureTerminalLiveTransport()` notices the stale stamp on the active session at ~30 s and queues the reconnect (returning `false`: a queued reconnect is not yet a live transport); the 5 s watchdog is the fallback that also covers sessions the poll does not promote. Liveness is never inferred from the absence of program output — a prompt, `vim` or `top` emit zero bytes for hours and stay connected. A write deadline was deliberately **not** part of issue #83, and issue #114 landed it: every write on this socket from the `ready` frame onward is armed with a **15 s** per-write deadline (`MYWORKTREE_TTY_WRITE_TIMEOUT_MS`, re-armed at the start of each write, so it bounds one blocked write and not the interval between frames). That closes the amplification #83 left open — a handler blocked mid-write used to pin the goroutine, the instance's subscriber registry entry and every frame queued behind it, heartbeats included, for as long as the OS let the write block; now it errors and unwinds through the handler's own teardown. The bound is a default rather than a verdict on link health: on a genuinely slow link an operator raises it, because killing a connection that is still making progress only replays the same stall. The 5 s deadline on #82's overflow close-frame is unchanged and disarms the per-write deadline first.

*Server → Client close codes:*
- `1013` with reason `subscriber overflow: slow consumer` (issue #82) — the live
  output subscription was torn down server-side because this client stopped draining:
  its 64-slot output queue filled (the PTY pump reads in 1024-byte chunks, so ≈64 KB
  of unread output) and the server disconnected the subscriber rather than dropping
  chunks forever. Any queued chunks still in flight are **discarded at the source** —
  the drain runs once the subscriber registry's lock is released, never inside it —
  so that backlog never reaches the socket writer. That **bounds** what this handler
  can write: the queue is empty by the time `broadcast` returns, so a full backlog
  (~64 KB) cannot be pushed onto a socket that has already stalled. It does **not**
  order the teardown: `close()` readies any receiver already parked on the channel,
  and a readied receiver races the drain loop for the values still buffered, so a
  few chunks may legitimately still reach the socket before the handler sees `!ok`.
  Each of those chunks was already written to the ring
  buffer before being broadcast, so they come back on the reconnect's replay from the
  client's `since` cursor: nothing is lost **that is still in the ring buffer**. The
  one exception is an instance whose ring buffer the framework has already closed and
  dropped (`Manager.dropBuffer` → `RingBuffer.Close`, which nils the data and refuses
  further writes): a chunk broadcast after that point was never stored, so no replay
  can bring it back, and a still-connected client would have received it on the wire
  pre-drain — the same post-swap loss ARCHITECTURE §4.1 already declares intentional
  for the buffer swap itself. The close frame itself is BEST-EFFORT (the stalled
  socket may never drain it; its write carries a bounded 5 s deadline set on this
  teardown path only — every other write on this socket carries the 15 s
  per-write deadline issue #114 armed after the `ready` frame
  (`MYWORKTREE_TTY_WRITE_TIMEOUT_MS` to move it), which replaces the
  "no write deadline at all" boundary issue #83 deliberately shipped), so the
  client must treat **any** abnormal close as "reconnect with your stored `since`
  cursor", not only this one. The shipped UI's `ws.onclose` logs the code and reason
  and reconnects after 5 s; the server logs the overflow at the disconnect too
  (`tty output subscriber overflow for <id>…`), which is its only server-side trace.
  For a client that declared `caps=overflow-notice` this close does not happen at
  all: its queue drops and counts its oldest chunks, and the overflow notice above
  is the event that client sees instead (issue #114).
- `1013` with a dynamic error reason — handshake/setup failures on this endpoint
  (upgrade, replay-read or subscribe errors); the connection is closed rather than
  served half-configured, and the client retries like any other abnormal close.
- `4401` with reason `authentication revoked` — the token generation was revoked — or `authentication expired` — the connection's Cookie lease reached its server-side expiry. The close frame is **best-effort on a healthy writable connection**. At most one already-in-flight ordinary write can precede it; a stalled peer may instead see the per-write timeout or an abnormal disconnect. The shipped UI treats `4401` as terminal for that transport, enters the sticky reauthentication path and does not run ordinary reconnect backoff.

**Timeout & Fallback:**
- Client should implement handshake timeout (recommended: 5s)
- On timeout, close WebSocket and fallback to SSE: `GET /api/instances/log/stream?id=<instanceId>`

**Example Flow:**
```
Client                    Server
   |                         |
   |--- Connect ----------->|  (optionally ?since=<cursor> on reconnect)
   |<-- {"type":"ready"} ----|  Handshake
   |                         |
   |-- {"type":"resize", --->|  Notify terminal size
   |    "cols":80,"rows":24} |
   |                         |
   |<-- {"type":"sync", ----|  Start offset of the replay (issue #94):
   |    "offset":1024,      |  only on a replay addressed to a cursor-
   |    "start":true}       |  bearing client (streamed catch-up and the
   |                         |  beyond-head tail degrade); S is the
   |                         |  requested `since` or the clamped oldest
   |                         |  live byte, never the raw request
   |<-- binary output -------|  Replay: tail, or bytes after `since`
   |<-- {"type":"sync", ----|  CLOSING sync: end offset of that replay —
   |    "offset":4096}      |    only when the client opted in via
   |                         |    ?caps=sync or presented ?since
   |                         |    (issue #98)
   |                         |
   |--- (50ms delay) -------|
   |                         |
   |-- {"type":"resize", --->|  Trigger TUI redraw
   |    "cols":80,"rows":24} |
   |                         |
   |--- input bytes -------->|  User input
   |<-- binary output -------|  Process output
   |                         |
   |<-- {"type":"ping"} -----|  Heartbeat every 10s (issue #83; only when
   |                         |    the client opted in via ?caps=ping — issue
   |                         |    #98. The same tick also writes an RFC 6455
   |                         |    ping, which the browser answers invisibly
   |                         |    to JS, caps or not)
   |-- {"type":"ping"} ------->|  Client probe every 5s once READY
   |<-- {"type":"pong"} ------|  Answered - never typed into the PTY
```

### Delete
`POST /api/instances/delete`

Body:
```json
{ "id": "<instanceId>" }
```

Delete accepts only a current terminal (`stopped` / `failed` / `exited`) record after Stop has completed; do not use it to cancel startup or interrupt `stopping`. `starting`, `running`, `unhealthy`, and `stopping` return structured **409 `invalid_instance_state`**. A replacement alias returns **410** without deleting the current instance. A truly unknown ID returns **404 not-found**; this is a Phase B change from the historical idempotent **200**, not behavior that was already 404.

On success (`200 {"status":"ok"}`), Delete removes the current record and its entire replacement-alias set, releases the in-memory log buffer and decrements global log-buffer accounting, then performs kind/scope cleanup. Old aliases become ordinary unknown IDs after deletion. Failed or rejected deletion performs no scope cleanup.

The shipped browser `deleteInstance` runs through `deleteOperation` after `confirm("Delete instance?")`: it holds an `action: "delete"` pending (disabling Delete and deduplicating concurrent calls), converges HTTP **409** and **404** via `refresh()` without `alert`, and on **410 `instance_replaced`** only follows UI selection to `new_id` via `followReplacedInstance` (it never re-issues Delete against `new_id`); other errors run one best-effort bounded `refresh()` before being surfaced via `alert`. Browser-local busy lifetime is bounded: Delete busy (`deleteBusyIds` plus the `action: "delete"` pending entry) releases as soon as the operation settles, with each in-operation `refresh()` wait capped at **5000 ms** (so a slow or single-flight-blocked snapshot refresh cannot hold the Delete button busy indefinitely; background polling continues convergence afterwards), and if the delete POST itself stays hung past the **30s** `PENDING_CONFIRM_TIMEOUT_MS`, the pending timeout releases both the pending entry and `deleteBusyIds` and shows the existing `Result unconfirmed…` notice. The 30s client bound and 5s refresh wait are browser-side lock budgets only; the POST is not auto-aborted or re-sent by the client. After projecting the four header buttons, `projectInstanceActions` also runs a narrow Safari/WebKit pseudo-element guard: each visible button with `aria-busy !== "true"` is checked via `getAnimations({ subtree: true })` (only when supported), and if a stale `spin` animation is still attached it performs one synchronous `hidden` reflow (`hidden = true`, `offsetHeight`, `hidden = false`, `offsetHeight`) to destroy the stale pseudo-element and restores button focus via `focus({ preventScroll: true })` if focus had been on it — fixing a Safari-only case where DOM `aria-busy` was already `"false"` yet a static spinner ring remained on screen.

### Log replay (tail / incremental)
`GET /api/instances/log?id=<instanceId>[&since=<byteOffset>][&preamble=1]`

- Without `since`: returns the recent tail (newest bytes) as `text/plain`; the response also includes `X-Log-Offset: <endOffset>` — the cursor at the end of the tail, usable as `since` on a follow-up incremental read.
- With `since`: returns incremental content from byte offset and includes response header `X-Log-Offset: <nextByteOffset>`.
- With `preamble=1` on a tail read (no `since`, or a negative `since` other than `-2`), the response also includes `X-Terminal-Preamble: <base64>`. It is a synthetic terminal-mode restore sequence to write BEFORE the response body; it is not part of the log body and does not change `X-Log-Offset`. The query opts in only when its value is exactly `1`; other values are ignored. The response carries `Cache-Control: no-store` because both the tail and the terminal state are time-varying.
- This endpoint has no follow-from-the-live-end mode, and it does not pretend to have one: `since=-2` returns **400** (issue #86). The sentinel means "I already painted the tail, do not send it", while this endpoint's answer to any negative `since` is the tail — the exact inversion that caused the duplication in the first place, so serving it silently would resurrect the bug invisibly. Follow-from-the-live-end is a property of a long-lived stream, so it exists only on `/api/instances/log/stream` and `/api/instances/tty/ws`. Every other negative `since` (and an omitted one) keeps its tail semantics untouched; the shipped UI never sends `since` here at all, because `loadLog` deliberately omits it so the response is always the tail plus its `X-Log-Offset` — that header being present is what lets the client keep a real cursor, and its being stripped is what makes the client fall back to `since=-2` on the streams.
- Logs live in an in-memory ring buffer attached to the **running** instance (see `docs/ARCHITECTURE.md` §4.1 *Instance log buffer*). After the instance stops, exits, or fails — or after the daemon restarts — the buffer is released and this endpoint returns `200 OK` with an empty body (tail reads carry `X-Log-Offset: 0`; incremental reads echo the requested `since`). Unknown / never-started instance IDs behave the same.
- The `byteOffset` cursor is the running total of bytes the instance has produced (monotonic; never decreases). When `since` points to data that has already been evicted from the ring (oldest-byte > since), the response silently clamps to the oldest live byte and `X-Log-Offset` advances accordingly.

Response: `text/plain`

### Live log stream (SSE)
`GET /api/instances/log/stream?id=<instanceId>[&since=<byteOffset>][&preamble=1]`

- Server-Sent Events stream.
- Emits `event: log` with JSON payload:
```json
{"chunk":"...","next":12345,"preamble":"..."}
```
- `preamble` is optional. With `preamble=1` on a tail start (no `since`, or a negative `since` other than `-2`), the first `log` event carries it; write it BEFORE the chunk. It is not a ring-buffer chunk, so it does not advance `next`. It is omitted for `-2`, incremental streams, and clients that did not opt in.
- Same in-memory backing as the tail endpoint above. Without `since` (or with any negative `since` other than the `-2` sentinel below), the stream starts from the tail (newest bytes), same as the log endpoint. The cursor `next` is the same monotonic byte counter; clients should echo it as `since` on the next request to receive only new chunks.
- **`since=-2` — follow from the live end (issue #86).** For a client whose screen ALREADY holds the tail but which never learned its end offset (a reverse proxy stripped `X-Log-Offset` off the tail response): the server sends NO body, opens the stream with one EMPTY `log` event carrying the current head — `{"chunk":"","next":<head>}` — and then delivers only bytes produced after that instant. A tail here would be painted a second time under the screen that already shows it, which was the bug. The sentinel is branched on explicitly, ahead of the `since < 0` tail branch (`parseInt64Default` passes any negative value through untouched), so it can never be mistaken for an omitted `since`. Client side: `CURSOR_FOLLOW_LIVE_END` in `index.html`; its only assignment site is `loadLog`, and it is taken only after tail content actually reached the screen — `writeSanitizedTerminalOutput` returns the number of characters it wrote (`.length`, not bytes) and is consumed only as a `> 0` gate, and an empty tail (or one that sanitizing emptied) keeps `CURSOR_UNKNOWN` and keeps asking for the tail, because there is nothing on screen to duplicate and suppressing the replay would hide output instead. Server side: `sinceFollowLiveEnd` in `internal/app/app.go`, with the head read by `Manager.EndOffset` (a zero-length tail read, not a 64KB copy that gets thrown away). Because this endpoint polls from the published cursor rather than subscribing, nothing produced AFTER that read is lost — it arrives as an ordinary frame. What is lost is the window BEFORE it: `[H1, <head>)`, where `H1` is the end of the tail the client actually painted. That range is in no replay, no painted body and no frame, and the client's cursor now sits past it, so no reconnect asks for it again — it is gone from that client's screen for good. See the TTY WebSocket section above for the same asymmetry, its size, and why it is accepted. A cursor of exactly `0` is still treated as "no cursor" by the client's `> 0` guards, so a proxy that REWROTE the header to `0` instead of stripping it gets the tail again; that is harmless only if the `0` is truthful (a genuine head of 0 means the ring is empty), and a fabricated `0` over a non-empty ring does restore the duplicate — no client-side rule can distinguish them without a second, independently sourced length, which is the very datum the proxy is already lying about.
- Polling cadence: 1 s. When no new data is available, the server emits an SSE comment line (`: ping`) as a keep-alive — no `log` event, no cursor update. Clients should treat the absence of a `log` event as "no progress" and keep using the last `next` they saw.
- On token revocation or Cookie-lease expiry, a healthy writable stream makes a best-effort final write of `event: auth_expired` with fixed non-sensitive data `data: authentication revoked`, flushes and returns without advancing the cursor or sending further logs. The event name and data do not distinguish revoked from expired. Each initial/ping/log/authentication write has a fixed 15 s deadline, so a stalled peer can instead terminate by timeout or abnormal close; the notification is not a guaranteed delivery. The shipped UI closes `EventSource`, enters the sticky reauthentication path and does not use the ordinary SSE retry.
- Stopped / unknown / never-started instance IDs return `200 OK` and emit one empty `log` event followed by `: ping` keep-alives — the stream stays open; clients decide when to give up. The cursor in that first event is `0` for a tail read (omitted / negative `since`), echoes the requested `since` for an incremental read, and is `0` for `since=-2` as well (`Manager.EndOffset` reports `0` for a non-running instance, exactly as `Manager.Tail` returns an empty body and `0`).

### Instance resource stats
`GET /api/instances/stats`

Returns per-instance resource consumption and connection status, grouped by worktree, plus the alert block and system-level section (issue #111 P2).

**Note**: This endpoint performs real-time process stat collection (via `gopsutil`). It only yields meaningful CPU% values after at least 1-2 seconds of server runtime, as CPU% requires a delta calculation from the previous measurement.

Response:
```json
{
  "instances": [
    {
      "id": "inst-abc123",
      "name": "build-server",
      "worktree_id": "wt-xyz",
      "worktree_name": "feature-ui",
      "pid": 12345,
      "status": "running",
      "cpu_percent": 3.5,
      "memory_rss_bytes": 52428800,
      "memory_buffer_bytes": 5242880,
      "memory_buffer_cap_bytes": 33554432,
      "connection_type": "websocket",
      "child_count": 2,
      "subtree_rss_bytes": 71303168,
      "children": [
        {"pid": 12346, "ppid": 12345, "name": "node", "rss_bytes": 16777216, "cpu_percent": 1.2, "created_at_ms": 1760000000000},
        {"pid": 12347, "ppid": 12346, "name": "fake-serve.py", "rss_bytes": 2097152, "cpu_percent": 0.0, "created_at_ms": 1760000001000}
      ],
      "children_truncated": false,
      "tree_unavailable": false
    }
   ],
  "worktrees": [
    {
      "worktree_id": "wt-xyz",
      "name": "feature-ui",
      "total_cpu": 5.2,
      "total_memory": 104857600,
      "instance_count": 2
    }
  ],
  "global": {
    "total_cpu": 8.7,
    "total_memory": 209715200,
    "instance_count": 3,
    "daemon_cpu_percent": 1.2,
    "daemon_memory_bytes": 67108864
  },
  "alerts": [
    {
      "id": "psi-memory",
      "severity": "amber",
      "signal": "PSI memory some avg10",
      "threshold": "≥ 30.0%",
      "current": "47.4%",
      "advice": "memory reclaim is stalling tasks — see docs/PLAYBOOK-memory-alerts.md#psi-memory"
    },
    {
      "id": "available-ram",
      "severity": "amber",
      "signal": "system available RAM",
      "threshold": "< 15.0%",
      "current": "9.5% (2.20 GB of 23.19 GB)",
      "advice": "free memory before the reclaim wall — see docs/PLAYBOOK-memory-alerts.md#available-ram"
    }
  ],
  "system": {
    "psi_memory_some_avg10": 47.4,
    "psi_available": true,
    "available_bytes": 2361393152,
    "total_bytes": 24901148672
  }
}
```

Fields:
- `cpu_percent`: CPU utilization as a percentage of a single core. 0% on the first measurement (no prior baseline).
- `memory_rss_bytes`: Resident Set Size — actual physical memory used by the process.
- `memory_buffer_bytes`: Actual bytes currently held in the instance's in-memory ring buffer (0 if the instance is stopped or has no buffer).
- `memory_buffer_cap_bytes`: Pre-allocated capacity of the instance's in-memory ring buffer (0 if the instance is stopped or has no buffer). When both `memory_buffer_bytes` and `memory_buffer_cap_bytes` are non-zero, the buffer is active with `used / cap` semantics.
- `connection_type`: `"websocket"` if the instance has an active WebSocket TTY connection, `"sse"` if using the SSE fallback, `"none"` otherwise.
- Worktree subtotals aggregate only `running` instances (instance RSS only, not buffer memory).
- Global totals include both all running instances and the daemon process itself (`daemon_cpu_percent`, `daemon_memory_bytes`).
- **issue #111 P2 (additive — no existing field changed semantics):**
  - `child_count`: number of DESCENDANT processes of the instance main PID (main PID excluded; walk bounded by depth 8 / 512 descendants per instance, `visited`-deduped against pid-reuse cycles). READ-ONLY aggregation — the monitor never signals, waits, or reaps anything it walks. **Churn floor**: a process that exits between the enumeration and the per-process read drops its branch silently (churn is normal, never an error), so `child_count` and `subtree_rss_bytes` may be a FLOOR even when `children_truncated` is `false` — the flag means "no walk cap was hit", not "every living descendant was counted".
  - `subtree_rss_bytes`: main PID RSS + all collected descendants' RSS. (On a `tree_unavailable` row the descendants are enumerated nowhere, so this is the measured main-PID value alone — a lower bound, see `tree_unavailable` below. On a `children_truncated` row it is a lower bound for the other reason: descendants past the cap were dropped.)
     - `children`: top-10 descendants by RSS (may be fewer). `cpu_percent` on these rows is the LIFETIME average (total CPU time / uptime), not a windowed delta like the instance row. `created_at_ms` is the process start time in Unix milliseconds. (omitted from the payload when the instance collected no descendants)
  - `children_truncated`: `true` ONLY when the walk hit a depth/count cap — so both numbers on the row are FLOORS (lower bounds), not censuses: `child_count` counts only the descendants the walk reached, and `subtree_rss_bytes` sums only the RSS it measured. The top-N display cut (fewer `children` than `child_count`) is NOT truncation: the undisplayed tail reaches the UI as "and M more" (`child_count - len(children)`) and `child_count` stays the exact census. It also stays `false` for a branch lost to mid-walk churn, so `false` is not a promise of a complete census (see the churn floor on `child_count`).
  - `tree_unavailable`: `true` when the instance's tree could not be read at all — the /proc enumeration failed or the main PID was absent from it. On such a row `child_count` and `children` are UNKNOWN, not measured zeros (a `child_count` of 0 on an unreadable tree does NOT mean "no children") and the UI renders "unavailable" instead of digits. `subtree_rss_bytes` on that row is NOT unknown: it is the MEASURED main-PID RSS (`memory_rss_bytes`, which is sampled independently of the enumeration) and is therefore a LOWER BOUND on the real subtree — the true subtree is main PID + descendants, so it can only be larger. A `subtree-rss:<instance-id>` alert fired from such a row is rendered as `≥ <pct>% (≥ <bytes>; main PID measured, children unenumerated — actual is higher)`: crossing the 40% line on the measured main PID alone PROVES the real subtree crosses it, so the bound is reported rather than the row being silenced (F-A2m1). Unreadable ≠ measured zero. Because such a row renders no children at all, its advice names the /proc walk (check permissions / `hidepid`) instead of pointing at a children list (F-N5).
  - **Lower bounds are uniform across both partial states (F-N6)**: the `≥` treatment is not an unreadable-row special case, it is the "floor ≠ census" rule. A `children_truncated` row renders the same way — `subtree-rss:<instance-id>` becomes `≥ <pct>% (≥ <bytes>; walk capped, descendants not fully counted — actual is higher)`, and `child-count:<instance-id>` renders its `current` as `≥ <count>` (only a capped walk can put a floor past the 50 line; an unreadable row's `child_count` stays 0 and the signal never fires, so there is no `≥ 0`). The capped row's advice stays the "inspect this instance's children" one — the top-N list IS rendered for it. A readable, uncapped row renders every value exactly as before.
  - Stopped instances carry zeros (not-running ≠ no-children).
  - `alerts`: the FRESH (computed-per-request) full alert set — system signals AND per-instance subtree signals. Thresholds (issue #111 comment #4; detection only, disposal is the user's — `docs/PLAYBOOK-memory-alerts.md`): PSI memory some avg10 ≥30% amber / ≥50% red (red mirrors systemd-oomd's own kill line, same source, so the warning is always first); system available RAM <15% amber; one instance's subtree RSS >40% of total RAM amber; one instance's descendant count >50 amber; daemon RSS >1 GiB amber. One entry per signal at the highest severity crossed; reds ordered first. Per-instance alerts carry the instance id in the alert `id`: the subtree-RSS signal is `subtree-rss:<instance-id>` and the child-count signal is `child-count:<instance-id>` (e.g. `subtree-rss:inst-abc123`); the system signals use the bare ids `psi-memory` / `available-ram` / `daemon-rss`.
  - `system`: this request's system-level sample. `psi_available=false` (non-Linux / PSI unreadable) means `psi_memory_some_avg10` must be ignored — the available-RAM signal stands on its own (issue #111: a kernel global OOM happened WITHOUT oomd acting).

### Lightweight alerts (status-bar channel)
`GET /api/monitor/alerts`

The cached, system-level alert channel the status bar polls every ~10 s (issue #111 P2 layered polling). Zero-intervention: this loop reads PSI + available RAM + daemon RSS only — it never walks instance trees, and it never acts on what it sees.

Response:
```json
{
  "alerts": [
    {"id": "available-ram", "severity": "amber", "signal": "system available RAM", "threshold": "< 15.0%", "current": "9.5% (2.20 GB of 23.19 GB)", "advice": "free memory before the reclaim wall — see docs/PLAYBOOK-memory-alerts.md#available-ram"}
  ],
  "system": {"psi_memory_some_avg10": 12.3, "psi_available": true, "available_bytes": 2361393152, "total_bytes": 24901148672},
  "sampled_at_ms": 1760000000000
}
```

Cache-coherence rule between the two endpoints (stated once, honored by both):
- **Everything in `GET /api/instances/stats` is live** — PSI, available RAM, daemon RSS, every subtree, computed per request. Its system numbers are also published into the sampler cache, so the status bar never contradicts a fresher modal.
- **Everything in `GET /api/monitor/alerts` is cached** — refreshed by the background loop at most every ~10 s, and no older than the last full stats poll.
- Scope: system-level signals only (PSI / available RAM / daemon RSS). Subtree and child-count alerts need a tree walk this loop deliberately never does — they appear in the full response while the Resource Monitor is open. The status bar showing fewer lights than the modal is by design, not by oversight.
- `sampled_at_ms=0` means "never sampled yet" (daemon just started, or the pre-first-tick window); the UI reads zero as no-data and shows no alerts rather than dressing up silence as an all-clear.
- `alerts` is always an array, never `null`.

### Viewport geometry diagnostics (issue #116 A0, opt-in)

**Build gate:** the diagnostic script, asset and report endpoint are compiled only with `-tags viewportdebug`. Untagged stable builds return 404 for `/static/viewport_debug.js` and `/api/viewport-debug/report`, do not inject the script, and retain no report sessions. Beta builds use `-tags ttymetrics,viewportdebug`.

Open the main UI with `?viewport-debug=1` to enable the in-page diagnostic panel. The browser generates a `debug-session` and uploads geometry-only reports; Safari Web Inspector is not required. **Capture starts automatically every second (`periodic`)** and can be toggled with Start/Stop continuous, so state transitions do not depend on a visible Capture button. Buttons use `pointerdown + preventDefault` to avoid moving terminal focus or dismissing the IME floating bar. The panel can also mark the Magic Keyboard floating bar (`magic-hint`) or software keyboard (`keyboard-hint`), pause captures, and copy the latest JSON offline. **When an existing `debug-session` is reused, the client first reads `latestSeq` and resumes numbering from it, so refreshing the page does not reset the report.**

`POST /api/viewport-debug/report` uploads one report. `GET /api/viewport-debug/report?session=<id>&after=<seq>` returns only newer events. Authentication and same-origin checks are the same as the other main APIs, and responses carry `Cache-Control: no-store`.

Upload shape (the static client builds this automatically):

```json
{
  "session": "0123456789abcdef0123456789abcdef",
  "seq": 4,
  "snapshot": {
    "capturedAt": "2026-10-27T12:00:00.000Z",
    "reason": "magic-hint",
    "innerWidth": 820,
    "innerHeight": 1180,
    "clientWidth": 820,
    "clientHeight": 1180,
    "dpr": 2,
    "device": {"userAgent": "…", "platform": "iPad", "touchPoints": 5, "orientation": "portrait-primary", "screenWidth": 820, "screenHeight": 1180, "coarse": true},
    "document": {"bodyBackground": "rgba(0, 0, 0, 0)", "htmlBackground": "rgba(0, 0, 0, 0)"},
    "vv": {"width": 820, "height": 1164, "offsetTop": 0, "offsetLeft": 0, "scale": 1},
    "app": {"top": 0, "bottom": 1164, "width": 820, "height": 1164, "computedHeight": "1164px", "inlineHeight": "1164px", "paddingTop": "0px", "paddingRight": "0px", "paddingBottom": "16px", "paddingLeft": "0px", "background": "rgba(0, 0, 0, 0)"},
    "main": {"top": 0, "bottom": 1164, "width": 620, "height": 1164},
    "workspace": {"top": 40, "bottom": 1148, "width": 620, "height": 1108, "background": "rgb(11, 16, 32)"},
    "terminal": {"top": 40, "bottom": 1148, "width": 620, "height": 1108, "background": "rgb(11, 16, 32)"},
    "webPanel": null,
    "xtermScreen": {"top": 40, "bottom": 1147, "width": 620, "height": 1107},
    "xtermRows": {"top": 40, "bottom": 1138, "width": 620, "height": 1098},
    "ui": {"collapsed": false, "quickKeysOpen": true, "kind": "pty", "status": "running", "activeElementTag": "TEXTAREA"}
  }
}
```

Privacy and bounds:

- Only the fields above are accepted. Unknown fields, terminal text, tokens, worktree names/paths, and instance IDs are rejected; `vv`, `terminal`, `webPanel`, `xtermScreen`, and `xtermRows` may be `null` when unavailable.
- Body limit: 64 KiB. At most 8 sessions, 600 events per session, and a 30-minute idle TTL. The oldest session is evicted at capacity; expired sessions return 404. Reports are in-memory only and disappear on daemon restart.
- `seq` is per-session and must be positive. Duplicate/older retries are idempotent no-ops and never overwrite newer observations; gaps are allowed after offline coalescing.
- Response to upload: `{"accepted": true, "latestSeq": 4}`. A duplicate/older sequence returns `accepted: false` with the current latest sequence.
- Download response: `{"session": "…", "updatedAt": "…", "latestSeq": 4, "events": [{"seq": 4, "receivedAt": "…", "snapshot": {…}}]}`. Omitting `after` (or `after=0`) returns the retained history.

This is a temporary A0 measurement channel. It does not change viewport sizing, terminal input, instance lifecycle, or any existing API behavior.

### 5.9 Instance lifecycle (frontend)

All page close/refresh/navigation events trigger a browser-native confirmation dialog. This is a purely client-side UX feature:

- **Trigger**: `beforeunload` event on `window`
- **Behavior**: Calls `event.preventDefault()` and sets `event.returnValue = ''` to force the browser to show its native confirmation dialog
- **No backend involvement**: Instances continue running regardless of the user's choice
- **Condition**: Always triggered on any close action — no dependency on instance state

#### Header lifecycle buttons client UX (button-busy-ux PR1)

The top-right header action bar (`#instance-actions`) renders four fixed buttons (`Start` on `restart-btn`, `Stop` on `stop-btn`, `Retry Stop` on `retry-stop-btn`, `Delete` on `delete-btn`) with no adjacent `Starting…`/`Stopping…` status text label (`#instance-state-text` was removed). Everything in this subsection is browser-local presentation and de-duplication state, not a protocol contract change:

- **Client busy is not server state**: `disabled`, `aria-busy` and the CSS spinner only describe what the current browser tab's pure action model is displaying. Server lifecycle state, `GET /api/instances` fields, HTTP methods, payloads and status codes are unchanged; there are no new endpoints, error codes or persisted states.
- **Stop S1 / S2a / S2b timing vs 1s `stop_in_progress`**: clicking Stop enters S1 for `STOP_RETRY_UNLOCK_MS` (5000 ms, aligned with the default 5s backend SIGKILL grace), showing only a busy, `disabled` `Stop`. The backend `POST /api/instances/stop` bounded wait (`stopWaitBound`, 1s — see `### Stop` above) still returns `409 stop_in_progress` when the stop has not finished within that bound while the record stays `stopping`. That 409 releases the browser's HTTP `pendingActionsByKey` entry as before, but S1 intentionally keeps the button busy and non-clickable until its own 5s timer fires, unless an earlier exit applies: the instance disappears or reaches a terminal status (`stopped`/`failed`/`exited`), or a `stopping` row reports `stop_attempt_failed === true` with `priorFailureCleared !== false` (immediate S2b `Retry Stop`), or `status` leaves `starting`/`stopping` with this click's HTTP request no longer open (`pendingHttp` falsy — the entry is deleted back to the steady model). While `status` is still `running`/`unhealthy` in the post-click pre-transition window and this click's HTTP request is still in flight (`pendingHttp === true`), S1 also holds busy, bounded by the same 5s timer (`startedAt + STOP_RETRY_UNLOCK_MS`), after which `entry.phase` becomes `'ready'` and the model still projects an enabled, non-busy `Stop` (`model({ stop: true }, null)`) even if HTTP is still pending; once `pendingHttp` clears while still `running`/`unhealthy`, the `stopIntent` entry is deleted back to the steady model. At 5s an unfinished, non-failed stop in `starting`/`stopping` enters S2a: `stop-btn` (`Stop`) becomes enabled and non-busy; clicking it returns to S1 for another 5s window. Both local S1 timeout timer callbacks fire one non-blocking background `refresh()` after `renderHeader()` when (and only when) the timer actually transitions `entry.phase` from `'active'` to `'ready'`, syncing the latest status once on timeout without resending the Stop POST or touching `pendingNotice` early. An early failed attempt (`stop_attempt_failed === true`) immediately enters S2b showing enabled `Retry Stop` (no timer wait). `START_STOP_REVEAL_MS` for Start's two stages remains 2000 ms (unchanged).
- **Terminal grey feedback while stopping**: for terminal-kind (PTY) instances only, `renderWorkspace` applies the existing terminal grey style (`opacity: 0.6` and `filter: grayscale(100%)`) whenever the instance is in a terminal status **or** `status === "stopping"` **or** has a local `stopIntentById` entry — so the terminal greys immediately on the Stop click frame (before server status flips) and stays grey throughout the stopping wait, then returns to `opacity: 1` / `filter: none` if it returns to `running` with the stop intent cleared. Starting-only instances remain un-greyed (issue #80). Web instances' main-panel status cards/banners and iframe presentation contracts are unchanged.
- **S2a re-click joining vs HTTP merge**: once the earlier 1s 409 has released the local pending entry, an S2a click sends a fresh `POST /api/instances/stop`. For `stopping`, the backend `Manager.Stop` joins the active stop attempt (`lookupStop`/`joinStopOperation`, no duplicate signal to the process) or starts a new sequenced attempt when none is active; for `starting` it runs the existing start-cancel/join path. `instanceActionAllowedForId` in the page now permits Stop in S2a/S2b (and Stage 2 `starting`), superseding the old #167 T02 frontend-only ban on clicking Stop during an attempt; the backend `CanStart`/`CanStop`/HTTP gate rules above are untouched. If an earlier Stop HTTP POST is still hung past 2s when S2a is clicked, `acquirePending` merges the same `inst:<id>:stop` key into the existing in-flight promise instead of issuing a concurrent second POST; the UI still enters S1 locally, and the late settlement of that old request never flips the newer intent's `phase` early.
- **Start two-stage display**: while a Start/Restart click is committed locally (`startIntent`) or its restart POST is in flight, the old terminal card shows only busy `Start` (P4, no `Stop` pointing at the old ID). Once the target row is `starting`, `Start` spins disabled alone (Stage 1) until `pid > 0` (process spawned; `SetPID` precedes `ready`), or the Start/Restart POST succeeds (`localSpawnDone` — `spawnCommitted` returns after handle registration/`SetPublishers` and before HTTP `ready` completion), or `START_STOP_REVEAL_MS` (2000 ms) elapses; Stage 2 then shows busy `Start` plus enabled `Stop` (which cancels the start via `POST /api/instances/stop`). `Start` stops spinning and disappears as soon as `status` leaves `starting` (backend `ready` -> `running`/`unhealthy`, or a terminal outcome); subsequent web-iframe loading is shown by the main panel's existing loading UI, not by header text. External `starting` rows observed from another tab follow the same model using snapshot `created_at` (or local first-observed time if `created_at` is absent/invalid).
- **Scope of de-duplication**: both `instanceActionAllowedForId` model checks and `acquirePending` keys apply only inside the current page. Two browser tabs (or two browsers) never share `startIntentById`/`stopIntentById`/`pendingActionsByKey` and may issue independent requests; backend per-ID locks, `lookupStop` joining and structured `409`/`410` convergence remain the authoritative cross-client guards.

#### Worktree and tag-directory client timeout notes (button-busy-ux PR3)

The notes below describe browser-side timeout and lock behavior only. Endpoint methods, paths, request/response bodies and status codes documented under `## 2) Worktrees` (`### Create`, `### Import (adopt existing git worktree)`, Delete and the existing tag-directory open route) are unchanged; nothing here adds a server-side timeout, a new status code, or a server-side cancellation guarantee:

- **Worktree write timeouts are client-side fetch aborts**: for `POST /api/worktrees` (Create), `POST /api/worktrees/import` (Import), and `POST /api/worktrees/delete` (both `{ id }` row Delete and `{ id, force: true }` Force delete), the page passes an `AbortSignal` to `api`/`fetch` that aborts after **30s** (`timeoutMs: 30000`). Aborting `fetch` only stops the browser from waiting on the HTTP response; the daemon and `git`/filesystem work on the server may still be running or may have already committed. Therefore, when a write rejects with an abort (`AbortError`) or a network/unknown error carrying no HTTP `status`, the client **never automatically resends the POST**. It instead runs one best-effort list refresh (`refresh()`, which issues its usual `GET` snapshot requests) and then prompts the user in English that the result is unclear and the data has been refreshed, so the user can check whether the operation already took effect before clicking again.
- **Explicit HTTP errors keep existing meaning**: any response with an HTTP status (`e.status` set by `newAPIError`, e.g. 400 validation errors, 409 dirty-worktree refusal or invalid state, 404) follows the pre-existing UI path — original `alert(e)` or the Dirty dialog reading `body.message` (`worktree_dirty` breakdown and `dirty` fields unchanged) and structured `force` body `{ id, force: true }` unchanged.
- **Read-only Import candidate scan**: opening Import via `↓` shows the existing dialog and `Scanning...` immediately and then issues the existing `GET /api/worktrees/unmanaged` scan with a **15s** client timeout (`AbortSignal`). Closing the dialog while scanning is allowed and aborts the browser's scan request (and invalidates its sequence number so a late response never writes into a closed or reopened dialog). This is purely client-side abort of a read-only `GET`; it neither locks dialog close nor alters what the endpoint returns.
- **Dialog close boundary**: `closeModal(id)` itself stays ungated (plain `.close()`). User-initiated close of the L1 write dialogs (`modal-create-wt`, `modal-import-wt`, `modal-wt-dirty`) is blocked during their write locks only by disabling their Cancel/✕ controls and `preventDefault()` on Esc `cancel`; task success paths still call `closeModal` (or `closeWorktreeDirtyDialog`) from inside the lock before `finally` unlocks. L2 dialogs (`modal-start-instance`, `modal-budget-error`) and read-only Import scans are never close-locked by these helpers.
- **Bounded post-write snapshot refresh inside L1 write locks**: all four worktree write tasks on `runWithButtonBusy` (`doCreateWorktree`, `doImportWorktree`, row `deleteWorktree`, `forceDeleteDirtyWorktree`) now destructure `refreshBounded` from the task context and await `refreshBounded()` (default cap **5000 ms**) instead of an unbounded `await refresh()` after the write POST succeeds. `refreshBounded` caps how long task settlement waits on that snapshot refresh (`Promise.race` with a timer, `clearTimeout` in `finally`), swallows refresh rejections, and leaves the underlying background `refresh()` running for later convergence. `runWithButtonBusy` still releases the lock only when the task promise settles — never early on abort or timer alone — and the **30s** `timeoutMs` still aborts only the write POST's `signal`. This prevents a stalled snapshot GET (which carries no `signal` or fetch timeout) or an already-hung single-flight `refreshInFlight` from keeping `wt-create`/`wt-import`/`wt-delete:<id>`/`wt-force-delete`, their submit buttons and dialog Cancel/`✕` disabled forever, and prevents a failed/stalled post-write refresh after a committed POST from being misreported by the outer catch as a failed write. The lock-free reconciliation in the four outer timeout/network-error catch branches (after lock release) also uses the same shared module helper `refreshBoundedSnapshot()` (5s cap, invoking `refresh()` synchronously to match `await refresh()` call timing, swallowing errors, clearing its timer): the three `alert(buttonBusyUncertainMessage())` branches keep reconcile-before-alert order (so the check-before-retry prompt is guaranteed to appear within at most 5s instead of starving forever behind a hung GET), while Force delete keeps writing its `errorEl` message before its bounded reconcile.
- **Template directory open**: the `Edit templates` pencil (`POST /api/tags/open-dir` via `openTagsDir`) keeps its pre-existing **10s** client timeout and original error `alert` copy, adding only a client `tags-open` lock, `disabled`-equivalent `pointer-events:none` `.loading` styling and spinner/`aria-busy` indication. `openTerminal` and `openFinder` keep their existing 10s manual locks. All of these client locks exist only within the current page; they are not cross-browser idempotency keys.

#### LLM and replacement Retry client notes (button-busy-ux PR4)

These are browser-only lock, timeout and rendering notes for endpoints documented under `## 8) LLM 配置` and the existing instance list `GET` route. No endpoint path, method, request/response body, upstream timeout or HTTP status code changes:

- **`AI Generate` single 30s client budget**: `generateBranchName` takes one browser `AbortController` for up to **30s total** spanning `GET /api/llm/config` (availability preflight, with `signal` now passed) and `POST /api/llm/generate` (same `signal`, body still `{ "task_description": "..." }`). On 30s timeout the browser aborts whichever stage is in flight, shows the existing `AI generation failed: ...` alert and restores the button; it never auto-resends either request. The daemon's own LLM upstream timeout (**10s** in `internal/llm`) and error mapping are unchanged; a normal upstream timeout therefore still returns its existing HTTP response before 30s and is handled by the original error path.
- **LLM Settings `llm-config` client mutex**: `Test Connection` (which internally sends `PATCH /api/llm/config` then `POST /api/llm/test`) and `Save` (`PATCH /api/llm/config`) share one page-local `llm-config` lock with a **30s** client timeout (`signal` passed to the `PATCH` and to `POST /api/llm/test`, whose body remains empty). This prevents two concurrent `PATCH` writes from interleaving config state while a test runs; it is purely browser-side and two separate browser tabs can still send independent requests (server last-write-wins semantics unchanged). On timeout or network failure the browser aborts its fetch and shows the original `Failed: ...` (`llm-test-result`) or `Save failed: ...` (`llm-settings-error`) message after unlocking buttons — it does not auto-resend or infer server-side rollback. `Save`'s follow-up `loadLLMSettingsVisibility(signal)` also issues its `GET /api/llm/config` with that same lock `signal`, so the 30s abort cancels a hung visibility GET and releases the `llm-config` lock rather than holding it until that GET returns; on an aborted refresh it rethrows to the Save catch (surfacing `Save failed: ...`, keeping the dialog open and leaving the previous LLM button visibility/AI Generate visual untouched instead of applying failure fallbacks or closing as a false success). Standalone no-arg `loadLLMSettingsVisibility()` (initial page load) keeps its original signal-less GET and fallback button visual updates. Opening the dialog (`openLLMSettingsDialog`) uses a **15s** client timeout on its `GET /api/llm/config` and still opens the dialog showing `Failed to load config: ...` on error.
- **replacement `Retry`**: the manual `Retry` button in the missing-replacement placeholder (`#replacement-retry-btn`) calls the unchanged `refresh()` function (issuing its normal existing `GET` snapshot requests, including `GET /api/instances`), holding a page-local busy lock while awaiting that single `refresh()` promise via `refreshBounded()` (5s cap on task wait, `timeoutMs: 0` kept so no lock-level abort timer is added and `refresh()`'s signature and return behavior are unchanged — a hung refresh cannot pin `replacement-retry` or disable Retry forever; on cap expiry or refresh failure the lock releases normally so Retry can be clicked again). Reentrant clicks while locked never start another `refresh()`. If `#replacement-retry-btn` had focus when clicked, `onChange` restores focus to the re-rendered button via `focus({ preventScroll: true })` once it is re-enabled after the lock releases, but only if the button is still present and focus has not been moved to another element (never stealing focus from other controls or after the button disappears).

### 5.10 Reasonix web UI proxy (removed — issue #160)

The dedicated Reasonix web instance is **removed**; there is no `/rx/` route any more.

```
GET /rx/<instanceId>/...   → 404
```

- **No handler, no listener, no cookie**: `/rx/` is not registered on any mux, so every path under it returns `404`. There is no dedicated loopback listener, no `reasonix_token` cookie injection, no URL-prefix / layout script injection, no SSE passthrough, and no upstream `http://127.0.0.1:<port>` forward — the `503` / `502` responses this section used to document no longer occur, because nothing is proxied.
- **Creating one fails**: `POST /api/instances` with `kind: "reasonix"` goes through the existing registry lookup, which answers with its unknown-kind error, and the endpoint returns `400`. No record is written and no process is started; `POST /api/instances/restart` resolves the kind through the same registry, so a retired kind cannot be brought back.
- **No `web_url`**: instance responses (`GET/POST/PATCH /api/instances`, `POST /api/instances/restart`) no longer carry a reasonix `web_url`; that field existed only for the retired kind, and the remaining web kinds report their iframe source through their own info endpoints (sections 5.11 and 5.14).
- **Frontend asset**: `GET /static/kinds/reasonix.js` returns `404` and the main page no longer references it.
- **Legacy records**: `kind: "reasonix"` entries persisted before the removal are retired once on the next daemon start (local `state.json.reasonix-removal.backup` first, bounded stop of a serve whose own pid + port both validate, only the known management files deleted); `~/.reasonix` and any custom Reasonix home are never touched. The contract and its failure semantics are in `docs/ARCHITECTURE.md` §4.2.
- **What still works**: a Reasonix CLI/TUI you installed yourself runs as an ordinary PTY instance (a Tag with the command you want). Only the dedicated web integration is gone.

### 5.11 opencode-web info (instance proxy metadata)

`GET /api/instances/opencode?id=<id>`

Returns iframe source and metadata for an opencode-web instance. Only valid for instances with `kind: "opencode-web"`; returns `404` for other kinds or truly unknown IDs, and structured `410 instance_replaced` for a replacement alias. It does **not** return the former not-ready 503: a current instance with incomplete/not-yet-navigable metadata returns `200` with the empty readiness fields described below.

Response (200):
```json
{
  "iframe_src": "/__opencode/<id>/",
  "api_base": "/__opencode/<id>",
  "worktree_path": "/abs/path/to/worktree",
  "host": "127.0.0.1",
  "port": "51234",
  "version": "1.18.16",
  "version_supported": true
}
```

`host` and `port` are the opencode server's bound address (both strings on the wire). `iframe_src` is the full-page SPA root to load in the iframe (the deep `/session/` link was replaced by the full page — see `docs/plans/opencode-native-ui/WORKTREE-ISOLATION.md` §0.4). `version` is the installed `opencode --version` probed at spawn; `version_supported` is `false` when it is outside the `1.18.x` range the injected hide script targets (advisory only — the instance still starts). The upstream `OPENCODE_SERVER_PASSWORD` is the daemon's resolved opencode-only credential from `--opencode-auth` or its independent in-memory random default. It is shared by this daemon's opencode-web instances and injected by their proxy as Basic Auth, but it is not the client master token, is not persisted to a client token file, and does not pass main/dsh/Portal gates; see `docs/ARCHITECTURE.md` §8 for the threat model and review checklist.

**Readiness gate (shared with dsh info):**

| Instance status / identity | `iframe_src`, `api_base`, `host`, `port` |
|---|---|
| `running` with complete current host+port | Populated as in the example |
| `running` with incomplete address | All empty strings; HTTP 200, no fabricated `/__opencode/<id>/` URL |
| `unhealthy` | Available current address is retained for the existing iframe |
| `starting`, `stopping`, `stopped`, `failed`, `exited` | All empty strings, even if the persisted blob contains an older address |
| replacement alias | No info object: HTTP 410 with only `error`/`id`/`new_id` |
| unknown ID or wrong kind | HTTP 404; no address |

`worktree_path`, `version`, and `version_supported` are not navigable fields and remain available independently of readiness. The dsh endpoint applies the same status rules to its own field set in §5.14.

### 5.12 opencode reverse proxy

`/__opencode/<id>/*`

Reverse proxy to the opencode HTTP server backing the given instance. Protected by the current daemon's process-token/lease authentication (same as all instance routes). Go-side proxy injects `Authorization: Basic base64("opencode:"+password)` using the separate opencode upstream credential and, for directory-less GET/HEAD API calls without an explicit directory source, sets the `x-opencode-directory=<worktree>` request header. Explicit directory sources are preserved. HTML navigation responses are rewritten (assets re-routed through the proxy, `<base>` + injected script for URL rewriting, localStorage server-list normalization, and cross-worktree switch-entry hiding) with a matching CSP hash.

- Returns `404` if the instance does not exist or `kind` is not `"opencode-web"`
- Returns `503` if the opencode server is not yet listening
- Returns `502` if the opencode server is unreachable during proxying
- The myworktree `token` and `mw_lease` query credentials are stripped before forwarding upstream (`authq.StripToken`), and `authq.StripMyworktreeCookies` removes every `mw_` Cookie while preserving unrelated Cookies. Remote-access iframe navigations authenticate with the current daemon's `mw_main_<daemonID>_lease`; no master token is needed in the iframe URL. On revocation or lease expiry, the proxy closes both downstream and upstream data paths while retaining the opencode process and instance.

### 5.13 opencode-web scope (out-of-scope state)

`GET /api/instances/opencode/scope?id=<id>`

Returns the last observed out-of-scope state for an opencode-web instance, recorded in-memory by the reverse proxy from directory-bearing requests. The frontend polls it (~1.5s) to render the persistent warning bar. See `docs/plans/opencode-native-ui/WORKTREE-ISOLATION.md` §4.4.

Response (200):
```json
{
  "scope": "out-of-scope",
  "directory": "/abs/path/to/other/worktree",
  "cross_project": false,
  "at": 1753500000,
  "csp_anchor_missing": false
}
```

`scope` is `in-scope` / `out-of-scope` / `cross-project`; `csp_anchor_missing` marks structural drift (the homepage CSP lost the `'wasm-unsafe-eval'` anchor the injected script's hash is appended after), which the frontend surfaces as the "hiding not effective" warning.

### 5.14 dsh-web info (instance proxy metadata)

`GET /api/instances/dsh?id=<id>`

Returns the iframe source URL and metadata for a dsh-web instance. Only valid for instances with `kind: "dsh-web"`; returns `404` for other kinds or truly unknown IDs and structured `410 instance_replaced` for a replacement alias.

Response (200):
```json
{
  "iframe_src": "http://127.0.0.1:35422/",
  "proxy_host": "127.0.0.1",
  "proxy_port": "35422",
  "host": "127.0.0.1",
  "port": "35421",
  "worktree_path": "/abs/path/to/worktree",
  "version": "0.2.0",
  "version_supported": true,
  "remote_capable": true,
  "min_remote_version": "0.2.0",
  "overlay_verified": true
}
```

Failed instance — `missing_dsh` is present **only** when spawn failed because the `dsh` executable could not be resolved (instance `failed`); there is then no live upstream, so `host` / `port` / `version` come back empty and never sit next to a live `version`:
```json
{
  "iframe_src": "",
  "proxy_host": "",
  "proxy_port": "",
  "host": "",
  "port": "",
  "worktree_path": "/abs/path/to/worktree",
  "version": "",
  "version_supported": false,
  "remote_capable": false,
  "min_remote_version": "0.2.0",
  "overlay_verified": false,
  "missing_dsh": {"npm_available": true, "suggested_pin": "0.2.0-rc.2"}
}
```

- `host`/`port` are the upstream `dsh web` server's bound address; `proxy_host`/`proxy_port` are the per-instance myworktree reverse-proxy listener (a **dedicated loopback origin** — the dsh SPA hardcodes its API base to `location.origin + '/api'`, so same-origin subpath mounting is not possible). All four are strings on the wire. `iframe_src` is what the iframe loads (plain `http://127.0.0.1:<proxyPort>/` locally).
- **Lifecycle readiness**: `running` exposes these fields only when current `proxy_host` and `proxy_port` are both present; an incomplete running address produces HTTP 200 with `iframe_src`, `proxy_host`, `proxy_port`, `host`, and `port` all empty. `unhealthy` retains the available current address for its existing iframe. `starting`, `stopping`, `stopped`, `failed`, and `exited` always blank those five fields even if stale values remain in the blob. Version/diagnostic metadata and `worktree_path` remain; failed `missing_dsh` recovery information is retained. An alias returns 410 rather than this object.
- **Remote access**: when `RequireToken=true`, every non-loopback request, including WebSocket upgrades, must pass the current dynamic gate; loopback bypass remains. The browser credential is `mw_dsh_<daemonID>_lease`, verified for dsh purpose and this daemon audience. Same-host Cookies do cross ports, so a main/portal/other-daemon lease can be sent here but is rejected with `401` rather than being "unreachable". A non-loopback response without a valid main lease, or with empty/unknown token state, returns an **empty `iframe_src`** and never substitutes a master-token URL; a loopback peer (`isLoopbackRequest`, `RemoteAddr` only) gets the credential-free proxy URL with no query credential even when `RequireToken=true`. Otherwise the server appends a one-shot `?mw_lease=` carrying the same audience and exact main-lease expiry. The proxy validates it, plants the dsh lease Cookie with only the remaining lifetime, best-effort clears legacy `mw_token`, and 302-redirects to a URL without `mw_lease` or `token`. Ordinary Cookie-authenticated requests do not Set-Cookie or extend expiry.
- **Direct master-token API boundary**: dsh accepts legacy `?token=` for direct API clients until token revocation, with no Cookie expiry and no `Set-Cookie`; it does not add Bearer support. Such a token cannot bootstrap an iframe session. Token-bearing `GET`/`HEAD` still receives a 302 to a credential-free address, after which the absence of a lease can yield `401`. Stale/expired/wrong-purpose/wrong-audience leases and legacy `mw_token` Cookies return `401`; an unreadable token configuration returns `503`; a confirmed empty token keeps the remote gate `401`. Both query credentials and all `mw_` Cookies are stripped before upstream forwarding (see `docs/ARCHITECTURE.md` §9). Revocation/expiry closes ordinary and bridge downstream/upstream connections without stopping the dsh process or its per-instance proxy listener; re-login reloads the iframe against the original instance.
- `version` is the installed `dsh --version` probed at spawn — the **parsed core** (`x.y.z`; npx mode records the raw pinned version instead); `version_supported` is `false` when it is outside the `[0.2.0, 0.3.0)` range the restrict overlay and the slash-style RPC wire target (advisory — the instance still starts; the hard gate below `0.2.0` blocks startup — 0.1.x is out of support). `overlay_verified` (L2 check) is `false` when a spawn-time `dsh web --dump-config --patch <restrict.yml>` run did not confirm the four overlay rows (`storage-json` root redirect, `directory-picker` composer disabled, `directory-picker-browse` host backend inserted and not disabled, `client-hmr` disabled) — the frontend then shows the "裁剪失效" (restriction not effective) warning. `missing_dsh` belongs to the **failed instance only** (second example above): it is present only when the `dsh` executable was not found at spawn (instance `failed`, `host`/`port`/`version` empty — never alongside a live `version`); `npm_available` tells the frontend whether the install option is offered, `suggested_pin` is the pinned npx version.
- Design: `docs/plans/dsh-native-ui/FEASIBILITY.md`; threat model: `docs/ARCHITECTURE.md` §9.

### 5.15 dsh-web scope (out-of-scope state)

`GET /api/instances/dsh/scope?id=<id>`

Returns the last observed out-of-scope state for a dsh-web instance, recorded in-memory by the per-instance reverse proxy from **RPC request bodies** (dsh 0.2.x slash-style endpoints — `session/create` with `payload.args.request.{cwd|workspaceId}`, `workspace/create` with `payload.args.request.path`). The frontend polls it (~1.5s) to render the persistent warning bar.

Response (200):
```json
{
  "scope": "out-of-scope",
  "directory": "/abs/path/to/other/worktree",
  "at": 1753500000,
  "foreign_active_sessions": ["session-6f1a…"]
}
```

`scope` is `in-scope` / `out-of-scope`. Observation is record-only — the request is forwarded unchanged; out-of-scope sessions still succeed (their sandbox root is the out-of-scope directory; OS-level write limits still apply) and the warning stays until the user navigates back to the worktree.

`foreign_active_sessions` (omitempty) lists the sessions in the shared `$DSH_HOME/sessions` pool that the daemon's session watch classified as **actively written by another dsh process** (mtime within 90s, excluding sessions this daemon itself drives — own traffic is attributed from `session/*`-family RPC bodies through the proxy (`session/prompt`, `session/cancel`, `session/fork`, `session/rename`, `session/selectModel`, `session/attachment`, `session/updateQueue`, plus the plural-namespaced `subagents/prompt` — ids read from `payload.args.request`), `session/create` responses, and the workspace-bootstrap preseed). dsh is a single-writer-per-process system: opening such a session from the embed appends an unguarded `session/end-seed` and can permanently corrupt the log, so the frontend renders a warning bar telling the user to wait until the session is idle (record-only — nothing is blocked; see `docs/plans/dsh-native-ui/CROSS-PROCESS-SESSION.md`).

### 5.16 dsh-web launch mode

`POST /api/instances/dsh/launch`

Selects how a dsh-web instance resolves the `dsh` executable. Persisted **per worktree** at `<DataDir>/dsh/<worktreeHash>/launch.json` (survives myworktree restarts; keyed by worktree — not instance — because every Start/Restart allocates a fresh instance id and wipes the old per-instance state dir, which would lose the choice exactly when the user needs it: failed instance → choose npx → restart). Body:

```json
{ "id": "<instance-id>", "mode": "npx" }
```

`mode` is one of:

- `"path"` (default) — resolve `dsh` via `exec.LookPath` at every Start
- `"npx"` — spawn `npx --yes @deepseek-ai/dsh@<pin> web --port 0 ...` (pinned version, no interactive prompt; the process is started with `Setpgid` and stopped by killing the whole process group — npx is the parent of dsh, killing only the npx PID would orphan the server)
- `"install"` — run `npm install -g @deepseek-ai/dsh` (see §5.17), then resolve the global bin via `npm prefix -g` and spawn that **absolute path**

Returns `404` for unknown / non-dsh-web instances; `400` for an invalid mode. Used by the missing-dependency dialog (three options: npx launch / install now / cancel) when an instance is `failed` with `missing_dsh` reported by §5.14.

### 5.17 dsh-web install (npm install -g)

`POST /api/instances/dsh/install`

Runs `npm install -g @deepseek-ai/dsh` on behalf of the user (bounded timeout, serialized server-side — concurrent requests queue behind one install). Body: `{ "id": "<instance-id>" }`. On success the driver resolves the global bin directory via `npm prefix -g` and records the absolute executable path in the worktree's `launch.json` (`mode: "install"`), so the next Start spawns it directly — **no daemon restart needed** (kinds re-read `os.Environ()` at every Start; no PATH cache). Response includes the resolved bin path. Returns `404` for unknown / non-dsh-web instances, `502` when `npm` is not available or the install fails (failure output is redacted and truncated). The frontend requires a two-step confirm before calling it (the install rewrites the global npm prefix).

## 6) MCP
### Tool names
`GET /api/mcp/tools`

Response:
```json
{ "tools": ["worktree_list", "worktree_create", "..."] }
```

### Tool call
`POST /api/mcp/call`

Body:
```json
{ "tool": "instance_list", "args": {} }
```

Response:
```json
{ "result": { "instances": [] } }
```

Supported tool names:
- `worktree_list`, `worktree_create`, `worktree_delete`
- `branch_list`, `tag_list`
- `instance_list`, `instance_start`, `instance_stop`, `instance_input`, `instance_delete`, `instance_log_tail`

### `instance_log_tail`
Args: `{ "id": "<instanceId>", "n": 65536 }` — `n` is the max bytes to return (defaults to `4096` when absent or non-positive).

Returns the **newest** `n` bytes of the instance's ring buffer (tail semantics, same bytes as `GET /api/instances/log` without `since`), not the oldest. Instances that are stopped, exited, or unknown return an empty string, since the buffer is released with the running instance. Instances whose kind does not capture logs (`opencode-web`, `dsh-web`) also return an empty string.

## 7) Portal Dashboard

The Portal dashboard provides a shared entry point for discovering and accessing all running instances across repos.

Base URL: `http://<host>:<portal-port>/` (default portal port: 12345).

**Auth model**: a successful CSRF-protected `/api/auth` login authenticates against the current holder daemon's process token and plants two independent HttpOnly lease Cookies for that holder daemon: `mw_portal_<daemonID>_lease` (purpose `portal`) and `mw_main_<daemonID>_lease` (purpose `main`), with best-effort cleanup of legacy `mw_token`. The portal lease is valid only for portal purpose and that holder audience (it never authenticates main/dsh by itself) and slides to 24 hours after each successful Cookie-authenticated request; those renewals touch only the portal lease. The main lease has a fixed 24-hour expiry from its mint, is never slid by Portal requests, and is what lets **self** Open pass the target main gate without a second token prompt. Portal login plants no dsh lease (for non-loopback peers, dsh keeps its main lease → one-shot dsh lease bootstrap) and never signs a lease for any other daemon. Bearer/query master-token API calls are stateless until revocation and neither plant nor renew a Cookie; in particular `/api/*?token=` does not establish a browser dashboard session. Legacy `mw_token` is not accepted or migrated. The startup banner prints the current holder daemon's process token. `mw config get-auth --instance <daemonID> --reveal` remains available as an explicit local query (the default `get-auth` output is masked).

**CSRF protection**: `/api/auth` and `/api/logout` endpoints use double-submit cookie pattern. Client must fetch a CSRF token from `/api/csrf-token`, then include it in the request body. CSRF tokens are single-use with a 5-minute TTL.

### Dashboard page
`GET /`

Returns the embedded Portal dashboard HTML page (no authentication required). The login card shows one English hint, `This Portal belongs to <masked repo_name>.`, derived from the current holder's own project/worktree label via `redact.ProjectLabel` (≥9 runes: first/last 3; 5–8: first/last 1; ≤4 or empty: `***`; Unicode counted in runes) and HTML-escaped. It never shows the full project name, daemonID, path, token, copy button, `get-auth` command or another daemon's details; `Enter your auth token to continue` is no longer rendered. The hint is for human recognition only and is not an authentication input.

Response headers:
- `Cache-Control: no-store` (the login page carries the current holder's masked project hint and must not be cached across a holder migration)
- `Content-Security-Policy: default-src 'self'; script-src 'sha256-<hash>' ...; style-src 'self' 'sha256-<hash>' ...`
- `X-Content-Type-Options: nosniff`

### Get CSRF token
`GET /api/csrf-token`

Returns a new single-use CSRF token and sets `mw_csrf` Cookie.

Rate limit: 1 request per second per IP.

Response:
```json
{ "csrf_token": "<64-char-hex>" }
```

Sets Cookie: `mw_csrf=<token>; Path=/; SameSite=Strict` (non-HttpOnly — JS must read it for CSRF double-submit).

### Authenticate (login)
`POST /api/auth`

Authenticates with the current holder daemon's process token. Requires valid CSRF token.

Body:
```json
{ "token": "<auth-token>", "csrf_token": "<csrf-token>" }
```

Rate limit: 20 attempts per minute per IP.

Success (200): Sets BOTH holder lease Cookies — `mw_portal_<daemonID>_lease` (`purpose=portal`, sliding 24h) and `mw_main_<daemonID>_lease` (`purpose=main`, fixed 24h, minted via the server's `authIssueMainLease` callback bound to this holder `daemonID`), each HttpOnly (`Max-Age=86400, SameSite=Lax, Path=/`, `Secure` on HTTPS) — and best-effort clears legacy `mw_token` on `Path=/` (each issuer emits the idempotent clear, so two identical `mw_token` deletion headers may be sent). No dsh lease or other-daemon lease is set, the master token never enters a cookie, and the response is unchanged:
```json
{ "status": "ok" }
```

Errors:
- `400`: Auth token not configured on server (`{"error":"auth token not configured on server"}`); malformed JSON body also returns `400`
- `401`: Invalid token
- `403`: CSRF token invalid/expired/used or missing CSRF cookie
- `405`: Non-POST method
- `429`: Rate limit exceeded
- `503`: Current auth-token state is unavailable (including a configuration read failure); Portal does not fall back to a startup/last-success token to issue a session.

Failed `/api/auth` responses emit **no `Set-Cookie` headers** (no portal, main or dsh lease). If the self main issuer itself fails to mint on an otherwise successful login, the `200 {"status":"ok"}` response and portal lease are still returned without the new main lease. When the callback returns `false` (including an implementation that logs nothing itself), `handleAuth` also emits one static token-free warning (`[portal] warning: self main lease not issued`); callback implementations must never log, persist, echo or otherwise expose `masterToken` or the minted lease.

### List instances
`GET /api/list`

**Authentication required**: the current holder's `mw_portal_<daemonID>_lease`, or an explicit Bearer/query master token for a stateless API call. Empty token state returns `401`, stale/invalid credentials return `401`, and unavailable token configuration returns `503`. Unauthenticated responses contain no registered names or details.

`Cache-Control: no-store` is set by `listHandler` **before** `withAuth`, any authentication decision or early return. It therefore covers a successful `200`, authentication `401`, the token-unavailable `503` from `withAuth`, and the duplicate-holder `503`. Error bodies are static and contain no registration name, instance detail, token or lease.

Each successful **lease-Cookie** request refreshes only that Portal lease to a new 24-hour expiry — it never refreshes, extends or re-plants the holder's self main lease; a Bearer/query request emits no session `Set-Cookie`. The response uses server-side typed DTOs, not serialized registry maps:

```json
{
  "is_portal": true,
  "portal_port": 12345,
  "processes": [
    {
      "scope": "self",
      "repo_name": "holder-project",
      "open_port": 50053,
      "instance_id": "<daemonID>",
      "pid": 12345,
      "repo_hash": "<repo-hash>",
      "started_at": "2024-03-10T12:00:00Z",
      "path": "/abs/path/to/repo",
      "alive": true
    },
    {
      "scope": "external",
      "repo_name": "other-project",
      "open_port": 0
    }
  ]
}
```

- `is_portal` and `portal_port` retain their envelope meanings. `processes` is always an array, including when empty.
- A **self** row has exactly nine keys: `scope`, `repo_name`, `open_port`, `instance_id`, `pid`, `repo_hash`, `started_at`, `path`, `alive`. It is the unique row whose **content** `instance_id` equals the current holder's daemonID, and it keeps these details even when stale.
- An **external** row has exactly three keys: `scope`, `repo_name`, `open_port`. `instance_id`, `pid`, `repo_hash`, `started_at`, `path`, `alive`, raw `port`, `host`, token, lease and authentication state are omitted as whole fields, never replaced by null, empty strings or masks. Other processes from the same repo remain external. A dead external row is retained with `open_port: 0`.
- `open_port` equals the registered port only when it is in `1..65535`, its PID is alive **and** a TCP connection succeeds; otherwise it is `0`. Each accepted row costs at most one probe. Self `alive` is the independent PID-liveness result: PID alive with failed TCP gives `alive: true, open_port: 0`; a stale self row keeps `alive: false, open_port: 0` and all nine fields. External has no `alive` field. Missing/out-of-range ports and dead PIDs cost no probe.
- Probing is serial with the existing **1 second** timeout per dialed row. For N parsed, unique, filename-valid rows, the worst-case list latency is **N × 1 second**; no second probe or timeout system is added, and this display judgment does not change registry-cleanup semantics.

Malformed and duplicate registrations are handled before projection:

- Bad JSON, missing/invalid `instance_id`, blank `repo_name`, a present non-integer `port` (including null, string, float, bool, object or array), or a non-integer `pid` skips the row. A present integer literal that Go's `json.Unmarshal` cannot decode into `int` — outside the Go `int` range, or written with an exponent/fraction (`1e3`, `40001.0`) — is likewise a type error and skips the row. A missing `port`, or an integer within the `int` range but `0`, negative or `>65535`, keeps the row but forces `open_port: 0`. Missing/null `pid` is PID 0 and therefore dead.
- Content IDs are deduplicated across all parsed rows **before** filename validation, including rows whose filename disagrees with their content. Every duplicate external ID is skipped in full; any duplicate current-holder ID returns one static `503` with no list or names. Malformed rows do not create duplicates.
- After deduplication, a unique content ID whose filename is not exactly `<instance_id>.json` is skipped. No alternate self is selected.

Portal login and list scope belong to the **current holder**. After holder A→B migration, A's old Portal lease fails B's audience check, B requires B's own process token and a fresh login (which plants only B's own `mw_portal_<B>_lease` and `mw_main_<B>_lease` cookies), and the unique self row is recomputed from B's daemonID. Portal never validates other daemons' tokens or signs leases for them. The self main lease minted at login is always bound to the serving holder `app.Server`'s own `daemonID` through its injected `authIssueMainLease` callback — never derived from a registry row or browser-supplied port, and never used as authorization evidence by itself (the main gate still verifies the signed `main` lease). Token rotation or daemon restart invalidates old holder portal/main leases under the existing generation/audience rules without affecting other daemons. `--portal-port 0` disables registration and listening, so that daemon does not appear in another Portal's list.

Dashboard Open is an ordinary target-daemon URL built from the current page's `window.location.protocol` and `window.location.hostname` plus numeric `open_port`, with fixed path `/`: no query, fragment, token, lease, handoff, postMessage or automatic SSO. Links use `target="_blank"`, `rel="noopener noreferrer"` and `referrerPolicy="no-referrer"`; names are rendered with `textContent`. The target daemon is the final authorizer. **Self** Open is the exception to on-demand target login: while the holder main lease planted at Portal login is valid and unrevoked, the self main gate accepts it through the same-host cookie jar and the main page opens directly; once missing/expired/revoked, self Open follows the main site's ordinary login redirect. **External** Open is unchanged: the target presents its own login unless its own valid main lease already exists in the browser (in which case it opens directly); A's portal/main cookies never authenticate B. External rows use fixed “Details not shared” and independent-authentication text; the page does not claim a token mismatch. The `/s/<repo-hash>/` reverse proxy remains unimplemented.

### Portal status
`GET /api/portal-status`

No authentication required. Returns whether the current instance holds the Portal port.

Response:
```json
{ "is_portal": true }
```

### Logout
`POST /api/logout`

**CSRF required**. Clears legacy `mw_token` and the current holder's `mw_portal_<daemonID>_lease` only. It does not clear main/dsh Cookies or any other daemon's main/dsh/Portal Cookies, and does not trigger token-generation revocation. Portal has no long-connection registry and logout does not actively disconnect main/dsh transports; an already-issued stateless Portal lease can still authenticate until it expires or the token rotates.

Body:
```json
{ "csrf_token": "<csrf-token>" }
```

Response (200):
```json
{ "status": "ok" }
```

Always returns 200 (idempotent — successful even if not logged in).

Errors:
- `403`: CSRF token invalid/expired/used or missing

### Reverse proxy (access instance) — planned, not yet implemented
`ANY /s/<repo-hash>/*`

> **Status: Planned but not yet implemented.** Currently the Portal dashboard links directly to instance ports (`http://<host>:<port>/`) instead of using the reverse proxy path. The `/s/<repo-hash>/*` route handler is not registered in the Portal HTTP server.

**Authentication required** (the current holder's Portal lease Cookie, or an explicit Bearer/query master token). Only successful lease-Cookie authentication refreshes the Portal lease's sliding expiration.

Proxies the request to the corresponding instance at `http://127.0.0.1:<port>`. Since the proxy connects via loopback, the instance's auth middleware automatically bypasses token validation.

Security:
- `repo-hash` format validation: only `[a-f0-9]+` (lowercase hex) accepted; path traversal characters (`..`, `/`, `\`) rejected with 400
- WebSocket upgrade is automatically handled by the reverse proxy (Go's `httputil.ReverseProxy` natively supports WebSocket hijacking)

Errors:
- `400`: Invalid `repo-hash` format
- `401`: Not authenticated
- `502`: Target instance offline

### Instance login page (instance-level, HTML)
`GET /login`, `POST /login`

**No authentication required** — this is the login page itself.

The instance server serves an HTML login form at `/login` for browser-based authentication (separate from the Portal JSON API). Non-loopback browser requests that lack valid auth are redirected to this page.

- `GET /login` — Returns an HTML login page with password input and form. The card shows one English hint, `Currently signing in to project <masked project>.`, derived from this daemon's own project/worktree basename via `redact.ProjectLabel` (≥9 runes: first/last 3; 5–8: first/last 1; ≤4 or empty: `***`; Unicode counted in runes) and HTML-escaped; it never shows the full project name, path, daemonID, token, copy button, `get-auth` command or another daemon's details, and `Enter your auth token to continue` is no longer rendered. The response sets `Cache-Control: no-store` so a daemon restart cannot leave a cached identity. If the user already has a valid current-daemon `mw_main_<daemonID>_lease`, they are redirected to `/` immediately; a legacy `mw_token`, an expired lease, or a lease for another purpose/audience does not count as logged in.
- `POST /login` — Accepts `token` and optional `next` form fields. On successful auth, sets only `mw_main_<daemonID>_lease` (fixed 24-hour expiry, Max-Age=86400, SameSite=Lax, Secure on HTTPS), best-effort clears legacy `mw_token`, and redirects to the `next` path (or `/` if not provided). Ordinary subsequent requests do not renew the main lease. **Note**: `/login` is explicitly exempt from `withAuth` middleware rate limiting; no per-IP rate limits apply to this endpoint.

Errors:
- `400`: The current process master token is confirmed empty (auth token not configured); no token is accepted and no lease is issued.
- `401`: Invalid token against a non-empty current process master token.
- `503`: Current process auth-token state is unavailable (including a configuration read/parse/type/permission failure); this is deliberately distinct from an invalid token and does not reuse a last-success token.

## 8) LLM 配置
### 获取当前配置
`GET /api/llm/config`

返回当前 LLM 配置（不包含明文 API Key）：
```json
{
  "protocol": "openai",
  "api_address": "<provider_api_address>",
  "api_key_masked": "<masked_api_key>",
  "model": "<model_name>",
  "reasoning_split": false,
  "is_secure": true,
  "available": true
}
```
- `protocol`: `"openai"` | `"anthropic"`
- `api_address`: API 地址（需要包含完整路径如 `/v1/chat/completions`）
- `api_key_masked`: API Key 脱敏显示（仅显示前 3 字符 + `***` + 后 3 字符）
- `model`: 当前使用的模型名称
- `reasoning_split`: 是否启用思考分离（部分 provider 支持）
- `is_secure`: 当前是否为 localhost 或 HTTPS 环境（影响 LLM Settings 按钮可见性）
- `available`: LLM 是否可用（protocol、API Key、API Address、Model 四项全部已配置）

### 更新配置
`PATCH /api/llm/config`

Body:
```json
{ "protocol": "openai", "api_address": "<provider_api_address>", "api_key": "<api_key>", "model": "<model_name>", "reasoning_split": false }
```

环境变量 `OPENAI_API_KEY` / `ANTHROPIC_API_KEY` 优先级更高。

Response (200):
```json
{ "status": "ok", "protocol": "openai" }
```

### 测试 LLM 连接
`POST /api/llm/test`

测试当前 LLM 配置是否有效（发送一个简单的 test 分支名请求）。
用于用户在配置后验证 API Key 是否正确。

Response (200):
```json
{ "status": "ok", "branch_name": "<branch_name>" }
```

Response (400):
```json
{ "error": "no LLM configured" }
```

```json
{ "error": "invalid API key or network error" }
```

### 生成分支名
`POST /api/llm/generate`

根据任务描述调用 LLM 生成分支名。

Body:
```json
{ "task_description": "fix the login timeout issue" }
```

Response (200):
```json
{ "branch_name": "fix/login-timeout" }
```

Response (400):
```json
{ "error": "no LLM protocol configured" }
```

Response (500):
```json
{ "error": "generation failed: HTTP error: status 401" }
```

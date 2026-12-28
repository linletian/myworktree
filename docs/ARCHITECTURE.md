# myworktree — Architecture

## 1. Overview
myworktree is a lightweight single-user manager for:
- **git worktrees** (isolated working directories)
- **instances** (long-running shell/CLI processes started by myworktree)
- **web UI + HTTP API** to manage them and replay recent output
- **Portal dashboard** (shared entry port with auto-discovery of running instances across repos and direct links to each daemon; the `/s/` reverse proxy and automatic Tailscale Serve remain unimplemented/disabled)

It does **not** analyze project code or prevent concurrent write conflicts inside a worktree.

## 2. High-level components
- `cmd/myworktree/` — CLI entry.
- `internal/app/` — HTTP server, auth middleware, API routing.
- `internal/worktree/` — worktree lifecycle via `git` CLI.
- `internal/instance/` — instance lifecycle (spawn/stop/list) + in-memory PTY log ring buffer (see §4). `kind` distinguishes a PTY terminal instance (`pty`) from the embedded web kinds (`opencode-web`, `dsh-web`); the former dedicated Reasonix web-chat kind is removed (issue #160, see §4.2).
- `internal/tag/` — Tag config loader (MVP: JSON).
- `internal/store/` — persistent state store (`state.json`) with file locking + atomic writes.
- `internal/redact/` — secret redaction applied to PTY chunks before they enter the ring buffer / live broadcast (e.g. `sk-...`).
- `internal/mcp/` — MCP adapter surface (tool names + app-level tool dispatch), keeping core decoupled.
- `internal/monitor/` — resource stats collector (CPU delta via gopsutil/process.Times, memory via RSS)
- `internal/llm/` — LLM API client（OpenAI / Anthropic / OpenAI Compatible），可选，LLM Settings 通过 Web UI 对话框配置
- `internal/config/` — per-process auth token store plus legacy global startup/default and non-auth configuration (`auth.json`, including `log_buffer_bytes`)
- `internal/authn/` — daemon-bound read-only process loader, dynamic token generation/refresh, revocation ledger, poller and signed lease verification
- `internal/portal/` — Portal dashboard (port claiming, instance registry, CSRF state management, HTTP endpoints; **reverse proxy `/s/<repo-hash>/` planned but not yet implemented** — current dashboard links point to instance ports directly; tailscale serve automation code is defined but **currently unused** due to tailscale CLI bug)
- `internal/gitx/` — git CLI wrappers (branch listing, default branch detection, branch divergence detection)
- `internal/ui/` — embedded static UI.

## 3. Data & persistence
### 3.1 Project-scoped user data directory
- Stored under user-level config dir (no repo pollution), partitioned by `repoHash`.
- Contains:

### 3.1.1 Worktree directory layout
- Default: worktrees are created next to the repo under `<repo-name>-myworktree/<worktree-name>/`.
- Override: `-worktrees-dir=data` uses the legacy location under the per-project data dir; you can also set a custom path.
  - `state.json` — managed worktrees + current managed instances + replacement aliases + tab order + version
  - `tags.json` — project-level tags
  - `logs/` — **no longer used** for live instance output. The directory may still exist on upgraded installs containing dead `.log` artifacts from older versions; the daemon purges them once on startup (see §4). Live PTY output is captured into a per-instance in-memory ring buffer instead.

### 3.1.2 全局配置
- 存储于用户级配置目录：`~/.config/myworktree/config.json`（按 OpenCode 方式，0o600 权限）
- 包含 LLM 配置（protocol、api_key、api_address、model 等）
- 不存于项目目录下，避免污染 git 仓库

### 3.1.3 Per-process auth, legacy global config & Portal registry
- `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json` — this daemon's client master token (`auth_token` only, 0600), inside a real `auth/` directory with mode 0700. `daemonID` is the 64-lowercase-hex identity minted for each `app.Server` process (`^[0-9a-f]{64}$`), not the stable repo ID in `server.json` or a managed instance ID.
- Startup initialization writes the current process's file: explicit `--auth` is preserved verbatim (including explicit empty); otherwise startup inherits the legacy global `auth.json` token, generating and persisting that global value first when empty. `LoadProcessAuth` is read-only and treats a missing/damaged file, over-permissive directory/file, symlink or non-regular target as an error; it never creates, chmods, repairs or falls back to another file. An owner-only directory mode such as `0500` is readable because it has no group/other bits; initialization/Save still establishes or tightens `auth/` to `0700`, and the token file itself must be exactly `0600`.
- Startup initialization and explicit `SaveProcessAuth` use `Lstat`, tighten an existing over-permissive `auth/` directory to 0700 (or refuse), and write a unique same-directory `O_CREATE|O_EXCL` temporary file at 0600 before atomic rename, final type/mode verification and failure cleanup. `DeleteProcessAuth` targets only the current daemon's file and is reserved for successful lifecycle shutdown; `clear-auth` instead saves valid `{"auth_token":""}` JSON.
- `~/.config/myworktree/auth.json` — **legacy global startup/default configuration**. New daemons inherit its token when `--auth` is omitted, generating and persisting a 32-character hex global token first when empty. Default initialization takes an exclusive `auth.json.lock` across processes and reloads after acquisition before deciding whether generation is needed; the same critical section covers the temporary-file write and rename. Explicit `--auth` and instance-targeted writes leave it unchanged. Its token is not cleared or deleted automatically; existing non-auth settings such as `log_buffer_bytes` continue to load from it. Runtime process loaders never fall back to this file.
- `~/.config/myworktree/<repo-hash>/server.json` — per-project listener config (`listen_port`, legacy persistent `instance_id`); this stable ID is deliberately not the token filename or lease audience.
- `~/.config/myworktree/portal/` — shared Portal registry directory:
  - `<daemonID>.json` — local per-daemon registration input. The server parses it but never serializes the registry wholesale: self uses the detail DTO, while every other process is reduced to `scope`, `repo_name`, `open_port` (no token, lease or external details).
  - `portal.json` — current Portal holder (`instance_id`, `port`, `updated_at`).

### 3.2 State model
- Worktree: id, name, path, branch, baseRef, createdAt
- Instance: id, worktreeId, tagId, command, cwd, env (sanitized), kind (`pty` / `opencode-web` / `dsh-web`; empty means `pty`), pid, status, timestamps
  - **Lifecycle fields (Issue #167 Phase A)**: `status` uses the seven wire values `starting / running / unhealthy / stopping / stopped / failed / exited`. Optional `termination_intent` persists the final intent of a stop (`user_stop`, `start_cancel`, or `failure_teardown`); optional `recovery_unconfirmed` marks startup-reconciled records whose pre-restart outcome was not observed. Both are omitted when empty/false. `exit_code` retains the process exit fact; although its persisted field is `omitempty`, the HTTP representation always includes it for `exited`, including zero.
  - **Schema note (v0.4.0)**: the legacy `log_path` field was removed when PTY logs moved to memory. `state.json` files written by older versions still load cleanly — the field is silently ignored by JSON decoding. External tools reading `state.json` should drop their dependency on `log_path`.
  - **Schema note (kind)**: the `kind` field is `omitempty`, so pre-existing instances serialize without it; missing `kind` decodes as `pty`, so no migration is needed. A persisted `kind: "reasonix"` is **legacy data only**: that kind is no longer registered, and `store.KindReasonix` survives solely so startup can recognise and retire those records (issue #160, §4.2).
- **Replacements** (at State level): `map[historical_instance_id]current_visible_instance_id`, persisted as `replacements,omitempty`. It is independent of `instances`; aliases carry only the two IDs and never become manageable instance rows. See the Phase B replacement contract below.
- TabOrder (at State level): map of worktree_id to ordered list of current instance IDs
- **Version** (at State level): monotonically increasing int64, incremented on every write via `SaveWithVersion`. Used for optimistic locking on concurrent modification detection.
- Main Repo: not persisted; served via `GET /api/main` with live git branch

### 3.3 Main workspace (sidebar)

> **Layout hierarchy（UI 设计原则，不可变）**：`#app` 之下的顶层划分是两个**同级**区域——全高的 `#sidebar`（主仓库 + worktree 列表 + git 变更面板）与 `#main` 主工作区；`#header`（实例 tab 栏 + 实例操作按钮）位于 `#main` **之内**，实例 tab 跟随 worktree 列表的选择切换。产品层级是 worktree 在上、实例 tab 在下。任何 UI 变更（新增按钮、侧栏折叠、响应式 drawer 等）都**不得**把 tab 栏提升为压住侧栏的全宽顶栏，也不得让侧栏在视觉上从属于 tab 栏——那会把 worktree 列表降级为实例 tab 的子内容。本条已两次在评审中踩坑（最近一次：v0.6.0 侧栏折叠设计稿初版把开关按钮画进全宽顶栏）；正确做法以该例为鉴：开关按钮放 `#header` 左侧（即 `#main` 顶栏左侧），侧栏保持全高。窄屏 drawer 不违反本条——drawer 是侧栏的覆盖式渲染形态，保留自己的全高顶栏。窄屏 drawer 打开态下开关按钮移至 drawer 右缘外侧 tab（v0.6.0 PR #110 设计变更）同样不违反本条——那是对同一按钮的展示层重定位（fixed 定位、DOM 与状态机不变），按钮的逻辑归属仍是 `#header` 左侧。

The sidebar shows a pinned **Main Workspace** item at the top (purple accent), followed by a "Worktrees" divider and the managed worktree list.

- **Main repo**: `GET /api/main` returns `{name, branch, github_url}`. The branch is live — queried via `git rev-parse --abbrev-ref HEAD` (via `gitx.CurrentBranch`). Returns empty string for `branch` on detached HEAD (e.g., CI shallow clones), otherwise returns the current branch name.
- **GitHub link on the main repo row**: When `state.mainRepo.github_url` is non-empty, the sidebar main-workspace row renders a small GitHub Mark icon to the right of the project name. The icon is an `<a target="_blank" rel="noopener noreferrer">` (so middle-click / right-click "Open in new tab" still work), with `event.stopPropagation()` so clicking the icon does not trigger the row's `selectWorktree` handler. The URL is resolved on every `/api/main` request via `gitx.GitHubURL(root)`: it inspects `origin` first, then falls back to iterating `git remote`, normalizes SCP / HTTPS / `ssh://` forms, and returns `""` for any host other than `github.com` (case-insensitive) — GitHub Enterprise and non-Git remotes intentionally do not surface a link. When the field is empty, the icon is omitted entirely (the project name occupies the full row width).
- **Worktrees**: `GET /api/worktrees` also returns live branches — `worktree.Manager.List()` queries `git rev-parse --abbrev-ref HEAD` per worktree path on each call. The `branch` field reflects the currently checked-out branch, not the creation-time branch.
- **Quick actions**: The main repo item and each managed worktree row render two SVG shortcut buttons when the UI is accessed via `localhost` or `127.0.0.1`: one opens Terminal at the target path, the other opens Finder. These buttons are intentionally hidden for remote/browser sessions because the action targets the host machine running `myworktree`, not the remote client device.
- **Server-side boundary**: The backend does not trust the frontend visibility check. `POST /api/worktrees/open-terminal` and `POST /api/worktrees/open-finder` reject non-loopback clients based on the request's remote address, so remote callers cannot trigger host GUI actions by directly invoking the API.
- **Host-side execution**: Clicking a quick action calls backend endpoints that resolve the target path (`"__main__"` maps to the repo root; managed IDs map to the persisted worktree path) and execute macOS host commands. Terminal uses `open -a Terminal <path>`. Finder uses `osascript` to ask Finder to open the POSIX path and activate the app, which is more reliable for visibly bringing a Finder window forward.
- **Instance routing**: Use `worktree_id: "__main__"` (constant: `instance.MainWorktreeID`) in `POST /api/instances` to start an instance in the main repo root. The instance's `worktree_id` will be `"__main__"` and `worktree_name` will be the directory basename.
- **Auto-select**: On first load, the UI auto-selects the first worktree; if no worktrees exist, it selects the main repo.
- **Refresh**: All branch info (main repo + worktrees) updates via the existing 2-second polling.
- **Divergence labels**: Each non-main worktree item in the sidebar displays compact red labels (e.g. `m↑3`, `d↑1`) next to its branch name, indicating how many commits the upstream branch (main or develop) is ahead. Labels are refreshed every 60 seconds and immediately when the user selects a different worktree. This helps users verify whether their worktree base is up-to-date before starting new work. See `docs/plans/git-commit-history-graph/DESIGN.md` for details.
- **Git Changes panel**: Below the worktree list, a read-only panel shows changed files for the currently selected worktree, split into two mutually exclusive accordion sections: **Staged** (changes in the index via `git diff --cached --numstat`) and **Unstaged** (working tree changes via `git diff --numstat`). The panel auto-refreshes every 10 seconds and on worktree selection change. The main repo's changes also refresh when its branch changes. Both git commands run concurrently on the server with a 2-second timeout each. The accordion defaults to showing Unstaged; clicking either header expands that section and collapses the other. Empty sections still show their header with a "No staged changes" / "No unstaged changes" message.

**Modal and dependency-dialog busy contract (button-busy-ux PR2).** For non-header L1/modal buttons that are about to share `aria-busy`, CSS merges selectors into the single `::before` spinner rule family (`#instance-actions button[aria-busy="true"]::before, .form-actions button[aria-busy="true"]::before` in PR2, extended further in PR4) and the matching `prefers-reduced-motion: reduce` `animation: none` list. `.form-actions button:disabled[aria-busy="true"] { opacity: 0.85; cursor: progress; }` sits after and overrides non-busy `.form-actions button:disabled { opacity: 0.55; cursor: not-allowed; }` via higher specificity; non-busy modal Cancel/tab buttons are never marked `aria-busy`.

- **Start Instance modal Start (`#start-instance-btn`, L2)**: `doStartInstance()` still calls `acquirePending({createPending:true, worktreeID: state.activeWT, action:"create"})` synchronously before its first `await` (30s `PENDING_CONFIRM_TIMEOUT_MS`, promise merge on key `create:<worktreeID>`, `isCurrentPending` generation guards, ambiguous create bounded confirm without auto-resend all unchanged). `isCreatePendingActive()` is the shared predicate iterating `pendingActionsByKey.values()` directly for `p.createPending && !p.timedOut` (no array spread). `syncPendingButtons()` handles the modal first — setting `disabled` and `aria-busy` (`String(createPendingActive)`) only on modal buttons whose `onclick` contains `doStartInstance` — then calls `renderInstanceActions()` behind a `typeof` guard for the header. Cancel, `✕` and `.modal-tab` buttons stay enabled during `createPending` (preserving the #167 L2 close contract and existing generation/selection guards). `updateDshStartAvailability()` routes its non-capability-blocked `btn.disabled` exits (the non-remote/non-dsh-tab branch and the final capability-pass branch) through `isCreatePendingActive()`, while probe-in-flight and probe-error/missing/version-incapable branches keep `btn.disabled = true`. Consequently a `fetchDshCapability()` response arriving during an active `createPending` can no longer clear Start's disabled state; capability-only blocking is not marked `aria-busy` (no spinner on `Checking dsh version…` gate).
- **DSH missing dialog (`DshWebRenderer` in `internal/ui/static/kinds/dsh_web.js`)**: constructor fields `_missingActionInFlight = false` and `_missingOpToken = 0`. `_chooseMissingAction(id, action)` starts with `if (this._missingActionInFlight) return;` before any `await` or branch. Its closure `setBusy(busy, text, busyButtonId)` synchronously sets `this._missingActionInFlight = busy`, loops `dlg.querySelectorAll('button')` writing `b.disabled = busy` and `b.setAttribute('aria-busy', String(!!(busy && busyButtonId && b.id === busyButtonId)))` (so the triggering button inside `.form-actions` spins while sibling npx/install/Cancel/✕ buttons are merely disabled, and `✕` never spins because `.modal-close-btn` is outside `.form-actions` and outside the spinner selector whitelist), sets `progress.hidden = !busy` and `progress.textContent = text` when `text` is non-empty, hides `errorEl` **only when `busy === true`**, and on `!busy` restores `#dsh-missing-install.textContent = 'Install now (npm install -g)'` without touching `errorEl`.
  - `npx` path: `setBusy(true, 'Launching with npx…', 'dsh-missing-npx')` -> `POST /api/instances/dsh/launch` `{id, mode:'npx'}` -> `setBusy(true, 'Restarting the instance…', 'dsh-missing-npx')` -> shared `restartOperation(id)`.
  - `install` path: first click (`this._installConfirmFor !== id`) only sets `_installConfirmFor = id` and swaps the long confirm text, returning with zero busy and zero requests; second click clears `_installConfirmFor`/`_dismissedMissingFor`, calls `setBusy(true, 'Running npm install -g @deepseek-ai/dsh …', 'dsh-missing-install')`, POSTs `/api/instances/dsh/install`, optionally updates progress to `'Installed: ' + res.resolved_bin + ' — restarting the instance…'` when `res.resolved_bin` is present, then calls `restartOperation(id)`.
  - Settle/error convergence: both paths set `failed`/`failureText` on `!result.ok` (`(result.error && (result.error.message || result.error)) || 'Operation failed'`) or `catch` (`(e && (e.message || e)) || 'Operation failed'`) instead of unlocking inside the branches. `finally` runs cleanup **only when `this._missingOpToken === opToken`** (each started op increments `_missingOpToken` first, preventing a late older settle from clearing a newer op's busy projection): it calls `setBusy(false)` first, then for `failed` writes `errorEl.textContent = failureText` and sets `errorEl.hidden = !!(dlg && !dlg.open)` (visible when dialog is open, kept hidden if externally closed), so `setBusy(false)` can never hide the error afterwards. On `result.ok` the path calls `_closeMissingDialog()` and returns into the same `finally`, leaving closed-dialog buttons, `aria-busy`, `progress` and install idle label clean for the next `_showMissingDialog`. Cancel (non-busy branch) still sets `_dismissedMissingFor = id` and `_closeMissingDialog()` with zero busy and zero API calls; user-triggered close via `dshWebCloseMissingDialog` is unchanged (buttons carry native `disabled` while busy). No client `AbortController` timeout is added to npm launch/install or the shared restart (busy lasts until the requests settle), and `restartOperation`/`acquirePending` are unchanged.

**Worktree, import-scan and template-directory busy model (button-busy-ux PR3).** Non-instance L1 operations share `loadingActions` (existing Set, still holding `term:<id>`/`finder:<id>` for `openTerminal`/`openFinder` which keep their own manual 10s paths untouched) plus `buttonBusyRuns` (`Map<key, {token, controller, timer, promise}>`) and `runWithButtonBusy(key, options, task)`:
- Reentry with the same `key` returns `existing.promise` without executing `task` (or resolving immediately if only a bare `loadingActions` flag exists). First run synchronously creates `{token, controller, timer:null, promise:null}`, stores it in `buttonBusyRuns` and adds `key` to `loadingActions`, then runs `opts.onChange(...)` before invoking `task({signal, key, token, refreshBounded})` (so DOM lock projection is in place before the first `await`; `refreshBounded` is the shared module helper `refreshBoundedSnapshot(maxMs = 5000)`, which calls `refresh()` synchronously (same call timing as `await refresh()`) and races the resulting promise against a `maxMs` (default 5s) `setTimeout` with `clearTimeout` in `finally` and `.catch(() => {})` on the refresh promise, so it bounds only how long task settlement waits on a snapshot refresh without cancelling `refresh()` itself). `task` is invoked synchronously inside a `try` (sync throws converted to rejected promise) and wrapped in `Promise.prototype.finally`: it clears `run.timer`, deletes the map entry and `loadingActions.delete(key)` **only if `buttonBusyRuns.get(key)` is still the identical `run` object and `run.token === token`** (stale settle can never delete a newer run's lock), then calls `onChange` again (all handlers recompute `disabled`/`aria-busy` from `loadingActions` rather than hardcoding `false`). `timeoutMs > 0` schedules one `setTimeout` that verifies run identity and calls `controller.abort()`; `api`/`fetchAPI` already spread `opts` into `fetch`, so `signal` reaches the browser fetch. A detached `finish.catch(() => {})` side branch avoids `unhandledrejection` noise for fire-and-forget callers while `await runWithButtonBusy(...)` still rejects normally into each caller's `try/catch`. Because lock release stays strictly inside `task`'s `finally`, the four worktree write tasks (`doCreateWorktree`, `doImportWorktree`, row `deleteWorktree`, `forceDeleteDirtyWorktree`) pass `refreshBounded` into their task callback and `await refreshBounded()` for their in-lock post-write snapshot refresh — a hung `refresh()` (no `signal`, no fetch timeout, single-flight shared via `refreshInFlight`) can no longer wedge the lock past the 5s refresh bound, and a post-success refresh failure never throws into the write failure catch.
- Budgets and error classification: Worktree Create/Import/Delete/Force delete `timeoutMs: 30000`, `openTagsDir` `10000` (`IMPORT_SCAN_TIMEOUT_MS = 15000` for scan). `isButtonBusyTimeoutOrNetwork(e)` is true for falsy `e`, `e.name === 'AbortError'`, or missing `e.status` (`newAPIError` sets numeric `err.status` on any HTTP non-OK response). For non-idempotent writes (`doCreateWorktree`, `doImportWorktree`, `deleteWorktree`, `forceDeleteDirtyWorktree`), ambiguous timeout/network errors never auto-resend: they reconcile via bounded `refreshBoundedSnapshot()` (shared 5s cap helper, swallowing errors) and then show the shared English reconcile message via `buttonBusyUncertainMessage()` (`alert` for Create/Import/row Delete after reconcile, so the prompt is guaranteed to fire within at most 5s instead of starving behind a hung GET; Force delete writes the message to `errorEl` **before** `await refreshBoundedSnapshot()`, keeping prompt-before-reconcile order with a bounded trailing reconcile). Errors with `e.status` follow the original explicit-HTTP paths (`alert(e)` or `body.message`; Dirty `worktree_dirty` structured refusal checked before ambiguous branch and routed via `showWorktreeDirtyDialog(id, e.body)` after the row lock has already released in `finally`). `openTagsDir` is a local GUI directory open (no worktree data mutation) and keeps its original `console.error` + `alert("Failed to open tags directory: " + e.message)` catch without `refresh()`.
- L1 close-exit lock (`syncL1DialogCloseBusy(dialogId, busy, isBusyNow)`): matches only dialog close controls via `isL1DialogCloseButton` (`.modal-close-btn` class, or `onclick` containing that dialog's `closeModal('<id>')` or `closeWorktreeDirtyDialog()`), never form submit buttons or independent buttons such as `#btnAIGenerate` / `#btnLLMSettings`. It disables/enables those close buttons and binds at most one `cancel` listener per dialog element (flag `_l1BusyCancelBound`) that calls `ev.preventDefault()` only while `isBusyNow()` returns true. For `modal-wt-dirty`, the pre-existing `addEventListener('cancel', () => { ... })` line keeps its literal test anchor and adds `if (loadingActions.has("wt-force-delete")) return;` so Esc during force busy neither closes the dialog (preventDefault) nor nulls `dirtyDeleteID`. Read-only Import scanning never calls this helper with `busy=true`. `closeModal(id)` itself intentionally performs no busy check (a plain `document.getElementById(id).close()`): L2 dialogs (`modal-start-instance`, `modal-budget-error`) keep user Cancel/close usable per their L2 contract, and L1 write tasks invoke `closeModal` on success while still inside the busy lock before `finally` releases it. User-initiated closes during L1 write busy are prevented exclusively by disabling the L1 close controls and the `cancel` `preventDefault` listener above.
- Per-surface wiring: `syncCreateBusy` projects `#wt-create-submit` (`disabled`, `aria-busy`) and `modal-create-wt` close controls from `"wt-create"`; `doCreateWorktree` snapshots the form body before locking and keeps `closeModal -> refreshBounded -> selectWorktreeByID` on success. `openModal` only touches the `modal-import-wt` branch (generic `openModal` has no top-level `el.open` guard): if `el.open` returns early; otherwise sets `#import-candidates` `display:'block'` and `'Scanning...'`, binds the one-time `close` listener (`importCloseBound`) which increments `importScanSeq` and aborts/nulls `importScanController`, calls `el.showModal()` synchronously, then starts `GET /api/worktrees/unmanaged` with a 15s `AbortController`; both success and `catch` re-check `seq === importScanSeq && el.open` before writing DOM (catch writes `'Error: ' + escapeHtml(msg)` so HTML is escaped). Candidate buttons get `className = "import-row-submit"` and `dataset.importKey = c.path`; bottom button `#wt-import-submit` has `data-import-key="manual"`. `doImportWorktreePath(path)` writes the input then awaits `doImportWorktree(path)`; `doImportWorktree(sourceKey = 'manual')` captures `name` at entry, sets `importBusySource`, and under `"wt-import"` `syncImportButtonsBusy` sets all matched buttons `disabled = busy` and `aria-busy` true only for `btn.dataset.importKey === importBusySource` without rebuilding candidate rows; success clears `input.value` only when `input.value === name` before closing/bounded-refresh/select. `deleteWorktree` keeps `ev.stopPropagation()` and per-id `"wt-delete:" + id` lock, confirm before lock, `{ id }` body, `state.activeWT` clear, `refreshBounded()`, `ignored_destroyed > 0` alert, and repaints through `safeRenderSidebarForBusy` (`if (!state.renamingWT) renderSidebar()`); `renderSidebar` keeps `✕` active-row-only and swaps busy rows to an 18×18 flex box containing the 12×12 `.spinner` SVG with `aria-busy="true"` (no `onclick` on busy box). `forceDeleteDirtyWorktree` keeps all `TestWorktreeDirtyDeleteDialog` anchors and two-step flow; busy leaves `textContent` as the long confirm copy while `aria-busy="true"` renders the `.form-actions` spinner and `disabled` locks it; failure (guarded by `id !== dirtyDeleteID` — note `TestSidebarWorktreeRenameAnchors` pins the literal `!== id) return;` count at 3) resets `dataset.confirm=""`, `'Force delete'`, unlocks button and writes `errorEl`, while success checks `dirtyDeleteID === id` before `closeWorktreeDirtyDialog()`. `openTagsDir` uses `"tags-open"` with 10s budget and swaps `#template-edit-btn` `.loading`, `aria-busy` and cached `innerHTML` pencil ↔ `.spinner`. `renderSidebar`'s Open Terminal/Finder `shortcuts` spans gain `aria-busy` in PR4 (see the PR4 paragraph below; their `openTerminal`/`openFinder` functions stay unchanged).

**LLM, Open Terminal/Finder `aria-busy` and replacement Retry busy model (button-busy-ux PR4).** PR4 completes the single merged `::before` spinner rule block with all five whitelisted selectors (`#instance-actions button[aria-busy="true"]::before`, `.form-actions button[aria-busy="true"]::before`, `#btnAIGenerate[aria-busy="true"]::before`, `#btnLLMSettings[aria-busy="true"]::before`, `#instance-status-panel button[aria-busy="true"]::before`), all sharing `content: ""`, 12×12 box, `margin-right: 6px`, `border: 2px solid currentColor`, `border-right-color: transparent`, `animation: spin 0.8s linear infinite`. The single `@media (prefers-reduced-motion: reduce)` block's `animation: none` selector list includes `.spinner` (existing inline SVG spinner class) and all five button `::before` selectors (so Open Terminal/Finder inline `.spinner` arcs also stop rotating under reduced motion). `.icon-btn`, `.term-ctrl-btn`, `.modal-close-btn` and bare global `button[aria-busy]` remain excluded.

- **`generateBranchName` (`AI Generate`)**: trims `wtTask`; empty task alerts `'Please enter a task description first.'` before touching any lock. Non-empty task guards `llm-generate` in `loadingActions`/`buttonBusyRuns` and returns `runWithButtonBusy("llm-generate", { timeoutMs: 30000, onChange: syncGenBusy }, task)` — one `runWithButtonBusy` run, one `AbortController`/`signal` and one 30s timer covering config preflight `GET /api/llm/config` (`api("/api/llm/config", { signal })`) and `POST /api/llm/generate` (`{ task_description: task }`, `{ signal }`) serially. `syncGenBusy` sets `disabled = busyNow`, `aria-busy` (`String(busyNow)`) and `textContent` (`'Generating...'` while busy, `'AI Generate'` after) synchronously before `task` runs. If `!cfg.available`, task calls `openLLMSettingsDialog()` (unawaited, independent `llm-open-settings` lock) and returns. Both config GET and generate POST sit inside one `try` whose `catch` calls `alert("AI generation failed: " + e.message)`. Release happens via `runWithButtonBusy`'s token-checked `finally` (`onChange` restores button), never calling `updateAIGenerateButtonState()` (so no extra config GET) and never touching `.muted`. `updateAIGenerateButtonState` and `updateAIGenerateButtonVisual` are unchanged (`openModal('modal-create-wt')` still calls `updateAIGenerateButtonState`). CSS rule `#btnAIGenerate:disabled, #btnAIGenerate[aria-busy="true"] { opacity: 0.85; cursor: progress; }` sits after `#btnAIGenerate.muted` and `#btnAIGenerate[aria-busy="true"]` has specificity `(1,1,1)` > `.muted`'s `(1,1,0)`.
- **LLM Settings Test/Save mutex (`llm-config`)**: HTML ids `llm-test-btn` (`type="button"`, label `'Test Connection'`), `llm-save-btn` (`class="primary"`, label `'Save'`), `llm-cancel-btn` (`'Cancel'`); `✕` keeps `class="modal-close-btn"` and `onclick="closeLLMSettingsDialog()"` selected via `document.querySelector("#dialog-llm-settings .modal-close-btn")`. Module `let llmConfigBusyAction = null` plus `refreshLlmConfigButtons()` computes `busy = loadingActions.has("llm-config")` and sets `disabled = busy` on all four; `aria-busy` is `'true'` only for Test when `busy && llmConfigBusyAction === 'test'` and for Save when `busy && llmConfigBusyAction === 'save'`, else `'false'` (all four sit in `.form-actions` or dialog titlebar — Cancel/✕ never get `aria-busy=true` and `.modal-close-btn` never matches any `::before` rule). `runLlmConfigBusy(source, task)` early-returns without side effects when `llm-config` is already locked (so a blocked Test/Save neither overwrites `#llm-test-result` to `'Testing...'` nor hides `#llm-settings-error`); otherwise sets `llmConfigBusyAction = source` and runs `runWithButtonBusy("llm-config", { timeoutMs: 30000, onChange: refreshLlmConfigButtons }, ...)` wrapping `task(ctx)` in `try/finally` that clears `llmConfigBusyAction = null` only if `loadingActions.has("llm-config")` is still true (then outer lock `finally` releases lock and `refreshLlmConfigButtons` restores `disabled=false`/`aria-busy=false` on all four, including closed-dialog buttons after Save). Esc `cancel` listener is bound once on `dialog-llm-settings` (`_llmBusyCancelBound`) and calls `ev.preventDefault()` while `llm-config` is locked; `closeLLMSettingsDialog()` itself has no lock guard so Save's successful `closeLLMSettingsDialog()` inside `task` works, while user Cancel/✕ clicks are blocked by native `disabled`.
  - `testLLMConnection()` inside `task` sets `resultEl` `'Testing...'`/`var(--text-muted)`, reads fields, `PATCH /api/llm/config` with exact original body `{ protocol, api_key, api_address, model, reasoning_split }` + `signal`, then `POST /api/llm/test` `{ method: "POST", signal }` (no body as before); success writes `'OK! Generated: ' + res.branch_name` (`var(--additions)`), catch writes `'Failed: ' + e.message` (`var(--danger-text)`). Timeout/failure leaves all buttons unlocked and never auto-resends.
  - `saveLLMSettings()` inside `task` reads fields, hides `errorDiv`, `PATCH /api/llm/config` with original body + `signal`, then runs `await loadLLMSettingsVisibility(signal); closeLLMSettingsDialog();` inside `task` (so outer lock `finally` restores buttons on the now-hidden dialog for next open); catch writes `'Save failed: ' + e.message` with `errorDiv.style.display = "block"`. `loadLLMSettingsVisibility(signal)` forwards an optional `signal` to its `GET /api/llm/config` (no-arg calls still omit `{ signal }`) and rethrows instead of applying fallback button visuals when `signal.aborted` is true (so a 30s abort cancels a hung visibility GET, releases the `llm-config` lock and keeps the dialog open via the Save catch instead of closing as a false success); non-abort errors still run the original fallback visuals. `updateLLMSettingsButtonVisibility` and `updateAIGenerateButtonVisual` are unchanged.
- **`openLLMSettingsDialog` (`#btnLLMSettings` entry)**: returns immediately when `dialog.open` or `llm-open-settings` already locked. Otherwise runs `runWithButtonBusy("llm-open-settings", { timeoutMs: 15000, onChange: syncEntryBusy }, task)` where `syncEntryBusy` writes `entryBtn.disabled`/`aria-busy` (`#btnLLMSettings` sits in `.form-actions` so it gets the `.form-actions` busy spinner). `task` hides `errorDiv` and keeps original config fill + `onLLMProtocolChange()` in `try` and `catch` (`errorDiv.textContent = "Failed to load config: " + e.message; errorDiv.style.display = "block";`), then calls `dialog.showModal()` inside `task` (fallback dialog still opens on error); outer lock `finally` then releases lock and `syncEntryBusy` resets `#btnLLMSettings` (`disabled=false`, `aria-busy="false"`).
- **Open Terminal / Open Finder `aria-busy` and reduced-motion**: `renderSidebar`'s `shortcuts` `<span class="wt-action-btn ${...}" title="Open Terminal|Open Finder" aria-busy="${String(isTermLoading)}"|... onclick="...">` templates add only `aria-busy` (`"true"` iff corresponding `term:<id>`/`finder:<id>` key in `loadingActions`, else `"false"`). `openTerminal`/`openFinder` code and their manual 10s `AbortController` and `!state.renamingWT` finally repaint are byte-identical to before. `.spinner` added to reduced-motion `animation: none` list affects only animation, not layout or `.term-ctrl-btn` styles.
- **replacement `Retry`**: in `renderInstanceStatusPanel`'s `pendingReplacementFor(state.activeInst)` branch, the button HTML becomes `'<button id="replacement-retry-btn" onclick="retryReplacementContinuation()" title="Retry" ' + (loadingActions.has("replacement-retry") ? 'disabled aria-busy="true"' : 'aria-busy="false"') + '>Retry</button>'` (text `Retry` unchanged, spinner via `#instance-status-panel button[aria-busy="true"]::before`). `retryReplacementContinuation()` returns early when `loadingActions.has("replacement-retry")` (returning `buttonBusyRuns.get("replacement-retry")?.promise` if present so callers awaiting get the same settle), else runs original `replacementCheckFired = null; cancelReplacementRetry();` and returns `runWithButtonBusy("replacement-retry", { timeoutMs: 0, onChange }, ({ refreshBounded }) => refreshBounded())` with `onChange` calling guarded `renderInstanceStatusPanel()`. When focus was on `#replacement-retry-btn` at invocation, `onChange` restores focus via `focus({ preventScroll: true })` after repaint only while the button is still rendered and enabled and `document.activeElement` is still `document.body`/null (never stealing focus moved elsewhere; clearing the flag once the button disappears). `timeoutMs: 0` skips lock-level timer creation (`run.timer` stays `null`), while task settlement awaits the single existing `refresh()` promise via `refreshBounded()` (5s cap — on cap expiry or refresh rejection the task settles and `finally` releases the lock so Retry cannot stay disabled/spinning forever; no new `AbortController` signal passed to `refresh`, `refresh()` signature and body unchanged, `loadLog`/`connectTTY`/`disconnectTTY` untouched).

- An instance is a server-managed process; UI windows are merely views.
- Default interactive path is WebSocket TTY: `GET /api/instances/tty/ws?id=...` (bi-directional terminal stream).
  - **Handshake Protocol**: Server sends `{"type":"ready"}` on connect; client must wait for this before sending resize to start data flow.
  - **Timeout Handling**: Client implements 5s handshake timeout with SSE fallback.
  - **Resize Support**: Client sends `{"type":"resize","cols":80,"rows":24}` to update PTY size, triggering TUI programs to redraw.
  - **Dual Resize**: First resize starts data flow, second resize (50ms after first data) ensures complete TUI redraw.
  - **Client-side Config**: Frontend uses xterm.js for terminal rendering. Terminal buffer size (`scrollback`) is configurable on the client side to control how much history is retained in memory for scrolling. This is a client-side setting and does not affect server-side log persistence.
- The frontend keeps a **per-instance terminal session** for running instances. Each running instance owns its own xterm.js instance, transport state, timers, and reconnect logic.
- Switching between running instances hides inactive terminal containers instead of tearing down their PTY attachment. This avoids detaching long-lived TUI programs such as Copilot CLI while they remain running.
- Fallback path remains available: HTTP input `POST /api/instances/input` + replay/SSE logs (`GET /api/instances/log`, `GET /api/instances/log/stream`).
- UI shows transport state (`websocket/sse/polling`) and supports manual WS reconnect.
- PTY output is captured into a per-instance **in-memory ring buffer**; no disk I/O is involved on the steady state. The buffer feeds the HTTP/SSE/WS replay endpoints and the MCP `instance_log_tail` tool. See §4.1 for sizing, eviction, and budget rules.
- On server startup, stale persisted `starting`, `running`, `unhealthy`, and `stopping` records are reconciled to terminal management states because ordinary in-memory handles cannot be resumed after a daemon restart. Converged records carry `recovery_unconfirmed=true` and a fixed diagnostic; `stopping` resolves by its persisted `termination_intent`. This pass also calls `Manager.PurgeOrphanLogFiles()` to remove dead `.log` files left behind by pre-buffer versions; missing or empty `logs/` directories are not an error. The recovery boundary and its uncovered crash window are specified below.
  - **`RestartSurvivor` re-attach (no kind uses it today)**: for stale live states (`starting` / `running` / `unhealthy`), `ReconcileRunningOnStartup` keeps the record alive only when its kind implements the optional `RestartSurvivor` interface and re-attach succeeds (`kind.go`; the reconcile branch is in `methods.go`). Reasonix was the only implementor and it is removed (issue #160, §4.2), so no shipped kind re-attaches. A persisted `stopping` record never takes this branch: it converges by intent. The interface and live-state reconcile branch remain framework machinery for a future kind.
- **Tag semantics (restored for all kinds)**: starting an instance with a `tag_id` resolves the tag exactly like the pre-kind-refactor Manager — `tag.Env` is merged into the spawned process environment, `tag.preStart` runs right before spawn with the same environment the process will get (aborting Start on failure), `tag.Command` is sent as the PTY initial input (an ad-hoc `command` without a tag likewise), and `tag.Cwd` is joined onto the worktree path. `tag.Command` is ignored by the web kinds (`opencode-web`, `dsh-web`), which run their own fixed command. The resolved values are persisted on the instance record (`command` / `cwd` / `env`), and the record's `tag_id` stores the effective id (`<tag>` / `adhoc` / `idle`). Because `tag.Command` wins whenever `tag_id` is non-empty, a manually edited `command` in the same request is ignored while a tag is selected.
- **Start Instance Template buttons (issue #191)**: in `internal/ui/static/index.html`, the Terminal tab's Template field is `#tagButtons` (`role="group"`, `aria-labelledby="template-label"`) holding `<button type="button" class="template-btn">` elements instead of the retired `#tagSelect` `<select>`; the Template edit-dir icon (`#template-edit-btn`, loopback-only) and `#modal-start-instance` width rules are unchanged. `renderTemplateButtons()` filters `state.tags` to exclude `opencode-web`/`dsh-web` (in `/api/tags` order, sorted by `id`), sets the primary `.template-btn-name` span text to `t.id`, and keeps `tag.command` plus `cwd`/`preStart`/env-key summary in `title` with single-pass `escapeHtml` and `data-tag-id` (inline `onclick` reads `this.dataset.tagId`, never interpolating the id into JS source). Because iPadOS touch Safari does not show `title` tooltips on tap (PR #193 review), a secondary `.template-btn-cmd` span (rendered only when `t.command` is non-blank, `aria-hidden="true"`) stays `display: none` on hover desktops but becomes visible in `@media (hover: none)` as a single-line ellipsized caption (`max-width: min(220px, 64vw)`), preserving pre-selection command visibility on touch while keeping the desktop button face name-only. Every button sets `aria-label` to the full untruncated `${t.id} — ${t.command}` (or `t.id` when command-less) with `aria-pressed` conveying selection, so assistive technology gets one clean label independent of `title` or CSS truncation. Selection state is module-level `selectedTagId` (default `""`): `onTemplateButtonClick(tagId)` fills `#cmd` and `#instName` exactly like the old `onTagChange` and updates `.active` / `aria-pressed` in place via `syncTemplateButtonSelection()`; re-clicking the active button toggles `selectedTagId` to `""` without clearing input text (parity with the old `-- select --` option). `promptStartInstance()` resets `selectedTagId` to `""` on open, and `doStartInstance()` reads `selectedTagId` for `tag_id` on the Terminal tab only (OpenCode-Web / DSH-Web hardcode their own `tag_id`/`kind`). Because `renderModals()` runs on every `render()` and on the 2s `refresh()` poll, `renderTemplateButtons()` rebuilds `innerHTML` only when a JSON signature of button ids and tooltips changes — unchanged polls never rebuild nodes or drop focus — and clears `selectedTagId` if the selected tag is removed from the merged tag list.
- **Rename**: `PATCH /api/instances` updates an instance's display name (`name` field). The rename takes effect immediately in the UI and persists to `state.json`.
- **Tab ordering**: `PATCH /api/instances/reorder` persists per-worktree tab order to `state.json` (`tab_order` map + array order in `State.Instances`). Uses **optimistic locking** — the client sends the `version` observed from `GET /api/instances`. If the state has been modified since (e.g., another user started an instance), the server returns HTTP 409 Conflict and the client refreshes and retries.
- **Resource monitoring**: A clickable transport status bar in the bottom-right of the workspace opens a resource monitor modal. The modal shows per-instance CPU%, memory RSS, ring buffer usage (actual / capacity), and connection type (WebSocket/SSE) grouped by worktree, with subtotals and a global summary. The global totals include the mw daemon process itself (`daemon_cpu_percent`, `daemon_memory_bytes`). Data is fetched via `GET /api/instances/stats` (1-second polling when open, stops when closed). CPU% uses delta calculation from `process.Times()` with a per-PID baseline stored in the `Collector` struct. The UI includes a disclaimer that grandchild processes spawned inside instances are not individually tracked.
- **Browser close protection**: The frontend registers a `beforeunload` event handler that unconditionally triggers a browser-native confirmation dialog on any page close/refresh/navigation attempt. This is purely a client-side UX safeguard — backend instances are unaffected and continue running.

### Managed lifecycle arbitration and teardown (Issue #167 Phase A)

This is the implemented backend contract for operations managed by one daemon. The process owner is `internal/framework.Manager`; browser requests and kind callbacks do not independently decide lifecycle outcomes.

**Seven states and operation gates.**

```text
stopped / failed / exited -- Start (Restart capability) --> starting
starting --> running <--> unhealthy
starting / running / unhealthy -- Stop --> stopping
starting -- failure provably before process creation --> failed
starting / running / unhealthy -- spontaneous process exit --> exited
stopping -- user_stop / start_cancel --> stopped
stopping -- failure_teardown --> failed
```

- Only `stopped`, `failed`, and `exited` are Start-able. `starting`, `running`, and `unhealthy` accept Stop; Stop of `starting` means cancel startup. `stopping` is a real, pollable state from which Stop may be retried, not a fresh Start/Delete state.
- `unhealthy` retains the process, handle, and Stop capability; a later healthy observation returns it to `running`.
- Entering `stopping` persists `termination_intent` **before any process signal**. `user_stop` and `start_cancel` finish as `stopped`; automatic `failure_teardown` finishes as `failed`. A process-exit callback while stopping follows that intent and never exposes an intermediate, misleading `exited`. The intent is control data and is never inferred from `last_error`.
- A failure in which a process may exist must first complete bounded teardown before becoming Start-able `failed`. Only a failure provably before process creation may write `failed` directly. On the normal same-daemon path, `stopped` means requested stop/cancel completed, while `exited` means an exit without a stop intent and retains its exit code, including zero.

**Generation-bound arbitration.**

- Every Start allocates an in-memory lifecycle generation. The `runningInstance`, `startOperation`, and `kindPublisher` all carry `{id, generation}`. Ready/MarkRunning, Publisher callbacks, health polls, process exit, ready timeout, Stop finalization, and PID/kind-blob writes pass through generation- and source-state-aware arbitration; daemon reconcile revalidates the current persisted record inside its own mutation.
- `MarkRunning` accepts only the current generation's `starting → running`. A late ready, health, exit, or auxiliary write from a stale generation cannot clear a newer error, remove a newer handle, or revive a terminal record. Terminal facts close the generation's `done` signal so its ready wait and lifecycle watcher end instead of waiting for the ready timer.
- Exit facts are single-flight per generation. The Web and PTY drivers record `cmd.Wait` and the exit code before publishing the fact, and a fact observed before Publisher binding is replayed from cached driver state/status rather than assumed to have been delivered exactly once.

**Startup cancellation window, short locks, and ownership.**

- A `startOperation` is registered before the `starting` record becomes visible and owns a context independent of the HTTP request. The same generation covers record commit, driver preStart/version/overlay work, Spawn, and post-Spawn handle registration. Pre-commit failure has one idempotent abort path that cancels the context, closes `done`, wakes waiters, and removes the registration before any Spawn. A post-commit failure cannot discard the visible record or leave it ownerless.
- After Spawn returns, cancellation is checked again before Publisher/proxy publication. A cancelled or late handle goes only to the unique reclaim path. If Spawn remains blocked after cancellation, Stop waits only within its public bound; the original Start owner remains responsible for the eventual late handle rather than Stop creating a second reaper.
- Manager locks protect claims, generation checks, and registry changes only. They are not held across cancel, Spawn, HTTP, signals, `Kind.Stop`, process waits, startup completion, or `wg.Wait()`. Consequently a Publisher or process-wait callback may re-enter arbitration while a driver Stop is in flight without self-deadlock.

**Bounded Stop and `stopAttempt` retry.**

- A visible Start/Stop claim first persists `stopping + termination_intent`; if that initial save fails, no signal is sent and the failed claim may be resubmitted. Once a handle is registered, one `stopOperation` is the sole background teardown owner for that generation.
- The owner executes sequential `stopAttempt{sequence, done, error}` values. Concurrent Stop calls during an attempt join that attempt and do not add signals. An error retains `stopping`, the handle, `termination_intent`, and visible `last_error`; a later explicit Stop notifies the same owner to run the next sequence on the same still-live handle. A successful Kind Stop is never called again. An already-exited handle needs cleanup/final persistence only, not another signal.
- **Start-handover and exit-park handle ownership**: `stopStartOperation` never calls pure persist convergence before `<-op.done` when `startOperation` is still in flight (it cancels and bound-waits `<-op.done`, returning `ErrStopInProgress` on timeout). `spawnCommitted`'s post-publisher branch hands handles on BOTH `stopping` and already-`terminal` rows (early exit facts before registration) to `stopOperation` instead of spawning a watcher on a leaving/terminal row or removing `m.running` early; it waits on the first attempt, returns the fresh `m.Get` record status (not stale `starting`) and propagates `attemptErr` to `Start`/`Restart` instead of `_ =`-swallowing it. `reclaimLateHandle` never drops a non-zero handle on `ErrLifecycleAlreadyTerminal` (or on an empty-intent park's `ErrInvalidLifecycleTransition`): it routes the handle through `stopOperation` so a live late process is killed and reaped and an already-exited one receives zero signals.
- **Start-cancel and concurrent-intent convergence**: after `<startOperation>.done` closes, the Start owner has already awaited the first reclaim attempt for a late handle; the cancelling Stop reports that first attempt's outcome via `waitFirstAttemptBounded` (never `retryCh`), so a failed first `Kind.Stop` returns its error with `stopping + stop_attempt_failed=true` and only a later explicit user `Stop` starts the next sequence. When `user_stop`/`start_cancel` races `failure_teardown`, the first persisted intent wins (`enterStoppingOnce` never overwrites a different valid intent); the losing `Manager.Stop` joins the in-flight attempt (`waitFirstAttemptBounded`) or returns bounded `ErrStopInProgress`, and `reclaimLateHandle` adopts an already-persisted different valid intent with `needsPersist=false` instead of retrying an impossible mismatched persist. `writeStopError` (shared by HTTP Stop and MCP `instance_stop`) maps any residual `ErrInvalidLifecycleTransition` to structured `409 invalid_instance_state` rather than bare `400`, and `ErrInstanceNotRunning` (a live `running`/`unhealthy` record with no in-memory handle, or a status that fails to parse) to structured `409 instance_not_running` (while `Kind.Stop` errors and legacy Stop not-found remain `400`).
- The public Stop wait is bounded to one second by default. Expiry does not mean success or failure and does not cancel the background owner. Driver teardown itself has a grace period followed by a bounded post-SIGKILL reap wait; signal, reap, and proxy-close errors are returned rather than converted into a false terminal success. Final resource cleanup and owner completion are exactly-once. Daemon shutdown (`Manager.StopAllKind`) is the exception: it issues stops concurrently under one shared bound — `shutdownStopBound` = 2 × driver grace + 5 s (15 s at the default 5 s grace), shared across all instances of a kind — and awaits each attempt to `done` with at most one explicit retry, so a slow teardown is never abandoned when the daemon exits. The dsh-web and opencode-web sweeps run sequentially in `shutdownSequence`, so worst-case shutdown latency is up to two bounds (~30 s).
- HTTP and MCP gates reject a Stop addressed to an already-terminal `stopped`/`failed`/`exited` record with structured 409 `invalid_instance_state`, before entering `Manager.Stop` or dropping scope state. The framework method deliberately remains idempotent (`nil`) for terminal records used by internal callers and the cross-process CLI; the public 409 is a gate policy, not a change to that lower-level contract.
- The shared Kind contract is therefore: **Stop is called once per attempt; after success it is not called again, but after an error the framework may retry the same still-alive handle.** The dsh-web, opencode-web, and PTY drivers implement re-entrant, duplicate-signal-safe Stop under this contract.

**Independent failure teardown and final persistence retry.**

- The backend's 60-second ready timeout and driver/proxy failure facts enter `stopping + failure_teardown` whenever the process may be alive. An independent teardown owner performs the Stop protocol; `runLifecycle` only publishes/watches facts and never waits on itself. `failed` becomes visible only after that owner has reclaimed the process (or established the exit fact). Late ready/status events remain generation-bound.
- If final-state persistence fails after the process fact is known, the record is kept out of the Start-able terminal set (`stopping` plus a visible persistence error) and the exit/finalization evidence is retained. One persistence retry owner per generation merges final write jobs and retries with bounded exponential backoff from 100 ms to 2 s. It completes cleanup/persistence without spawning another process or repeating an already-successful signal; other callbacks supplement facts rather than creating competing retry loops. `stop_attempt_failed` is `true` only for a failed stop attempt under a valid `stopping` intent — an exit-persist park from a live state keeps an empty `termination_intent` and `stop_attempt_failed=false` (never offering Retry Stop for an already-exited process). Park convergence is handle-aware. Only when there is **no handle and no in-flight `startOperation`** does `Manager.Stop` use pure `convergeParkedStoppingExit` (no signal, no Spawn; single `persistRetryOwner` plus bounded wait returning `ErrStopInProgress` → HTTP `409 stop_in_progress` at the bound). When a handle is registered in `m.running` it is handed to `stopOperation` via `ensureReclaimOnCurrentRecord` (`needsPersist=false`, persisted intent — empty stays empty on parks — and `waitFirstAttemptBounded`): `runStopAttempt` checks `k.Status(handle)` before signalling, so an already-exited handle gets zero `Kind.Stop` calls while a still-live handle is reclaimed by `Kind.Stop`. `finalizeStopAttempt` routes an empty-intent `stopping` park to `finalizeParkedExitPersist` (`writeExitDirect` → `exited` with parked `exit_code`), never `arbitrateStatus`/`ResolveStoppingExit` which would error-loop on empty intent; its persist failure merges into the single `persistRetryOwner` (which finishes the `stopOperation` via `finishOnce`) without setting `StopAttemptFailed=true`.

**Daemon recovery and the uncovered crash window.**

- Startup reconcile treats `starting`, `running`, `unhealthy`, and `stopping` as stale. Successful `RestartSurvivor` re-attach is available only to live states; no shipped kind implements it. Other live states conservatively become `stopped`. A stale `stopping` record becomes `stopped` for `user_stop`/`start_cancel`, or `failed` for `failure_teardown`; a missing or damaged intent conservatively becomes `stopped` with an explicit diagnostic and is never guessed from `last_error`.
- Every record converged by this recovery receives `recovery_unconfirmed=true`, a `stopped_at` timestamp, and the fixed diagnostic `daemon 重启前最终结果未确认` appended to any existing error. Normal same-daemon outcomes clear the recovery flag. Recovery changes management records only: it is not evidence that an OS process was reaped.
- **Uncovered risk:** if the daemon crashes after `cmd.Start` succeeds but before Manager registers the handle, an unrecognized child process may remain. There is no PID/process-tree scan, cross-platform recovery, or reattach for that window. A recovery-produced `stopped`/`failed` record must not be presented as proof that such a residual process is gone, and a later Start is not guaranteed to be the only surviving OS process from that crash window.

**Atomic Restart and replacement aliases (Issue #167 Phase B).**

- Restart accepts only a current `stopped`/`failed`/`exited` record. Under the old current ID's short operation lock it resolves the old configuration and allocates a new ID/start operation, then uses **one `SaveWithVersion` before any Spawn** to remove the old row, add the new `starting` row, rewrite aliases, and replace the old ID with the new ID at the same `tab_order` position. The new row's `restarted_from` is the immediate old ID. `restarted_to` remains optional legacy metadata; it is not a continuation index. The independent `replacements` map is the sole old-ID continuation authority.
- `instances` contains only current manageable records. An alias has no independent state and produces no List row, stats row, tab, Spawn, Stop, or Delete target. `ApplyReplacement(oldID,newID)` rewrites every existing alias whose value was `oldID`, plus `oldID` itself, directly to `newID`; lookup therefore takes one hop even across consecutive Restarts. Aliases contain no Env, KindBlob, filesystem path, or historical error.
- Alias storage grows linearly with the number of historical IDs accumulated by a surviving current instance; there is deliberately no fixed entry cap. Deleting that current instance removes both entries keyed by its ID and every entry pointing to it, after which all of those old IDs are ordinary not-found IDs. Reorder accepts only current IDs and never consumes an alias as a tab.
- Older binaries ignore the unknown `replacements` JSON field. On downgrade they see only the current instance rows and lose old-ID continuation, but do not list alias pseudo-instances or spawn old records a second time. This compatibility does not provide forward alias support to the old binary.
- If the atomic commit fails, nothing is Spawned, the old record and `tab_order` remain usable, and the new start operation takes its idempotent pre-commit abort path. After a successful commit, Spawn failure leaves exactly one visible new `failed`/`stopped` outcome; the old row is not resurrected as a second Start-able tab and the aliases still identify the new ID. Old kind resources and old scope state are cleaned once, outside the state commit. A daemon crash before commit is equivalent to no replacement; a crash after commit but before Spawn leaves the new stale-starting record and valid aliases for startup reconcile. Neither case extends the crash-after-`cmd.Start` OS-process boundary documented above.

**Single-snapshot reads and entry boundaries.**

- `Manager.Snapshot()` performs exactly one `Store.Load()` and returns `Instances`, `Replacements`, and `Version` from that same persisted generation. It normalizes empty instances/replacements to non-nil values and propagates Load errors. `GET /api/instances` uses only this result; it no longer combines `Manager.List()` with a second Load, and a read failure cannot be disguised as an empty alias map.
- `Manager.Resolve(id)` distinguishes a current row, a replacement alias (`InstanceReplacedError`), and a truly unknown ID (`ErrInstanceNotFound`). Stop/Restart/Delete apply the equivalent alias/not-found separation in their operation paths, while the dsh/opencode info, scope, launch, and install handlers call `Resolve`; aliases therefore return 410 without acting on the current instance or returning its old address. Rename, reorder, stats, and ordinary List/MCP-list consumers continue to operate only on current rows.
- PTY input, log replay, SSE, WebSocket/subscription, and their Manager streaming helpers deliberately keep their pre-existing unknown-ID behavior for aliases; no alias-redirect protocol was added to those streams. A Web UI client must resolve `replacements` to the current ID before invoking stream endpoints. CLI and MCP surfaces report replaced/not-found errors where their existing operation contracts provide them, but never auto-follow an alias into Restart or another side effect.

**Web-info readiness and exit-code representation.**

- `webNavigable` permits address metadata only for `running` and `unhealthy`. For `running`, opencode requires both current upstream `host` and `port`, while dsh requires both current `proxy_host` and `proxy_port`; an incomplete running address yields HTTP 200 with blank navigable fields rather than a fabricated proxy URL or the old not-ready 503. `unhealthy` retains the available current address so an existing iframe can remain in place.
- For `starting`, `stopping`, `stopped`, `failed`, and `exited`, opencode info blanks `iframe_src`, `api_base`, `host`, and `port`; dsh info blanks `iframe_src`, `proxy_host`, `proxy_port`, `host`, and `port`. Version and other diagnostic metadata remain available, including structured `missing_dsh` recovery information when a failed dsh record's missing-executable condition still holds. The existing remote-main-lease rule can independently withhold dsh `iframe_src`. Alias info returns 410 rather than any of these fields; unknown IDs return 404.
- `instanceView` always includes numeric `exit_code` when `status=exited`, including `0`; other statuses retain the existing `omitempty` behavior (zero omitted, a recorded nonzero value may remain). This API rule is independent of the persisted field's `omitempty` tag.

**Shared Web lifecycle presentation and continuation (Issue #167 Phase C).**

The shipped page now implements the three orthogonal frontend dimensions for `dsh-web` and `opencode-web`; none may be inferred from another:

| Dimension | Owner and identity | Contract |
|---|---|---|
| `status` | Backend seven-state instance record | Sole process-lifecycle fact source; it is not set by iframe events. |
| `pendingAction` | Browser-local operation identity: `{id, action, generation}` for an existing instance, or `{createPending:true, worktreeID, action:"create", generation}` before Create has a server ID. Live entries are stored per operation key in `pendingActionsByKey` (`inst:<id>:<action>` or `create:<worktreeID>`); `pendingAction` mirrors the newest live entry | Deduplicates only the matching operation key in this page and guards late completions per entry; concurrent pendings on different instances keep independent timers and button locks. Neither is a persisted process state nor a cross-browser idempotency key. |
| `frameState` | Renderer-local per-instance `{id, navigationGeneration, state}`, mirrored to `iframe.dataset.frameState` | `idle/loading/ready/error` describes only the current iframe document and never rewrites process health. |

`lifecyclePresentation()` in `internal/ui/static/index.html` is the shared seven-state mapping for tab state-dot class, `title`/`aria-label`, and the main status surface (its `actions` field remains for Web status-surface capability reference and lifecycle contracts; since button-busy-ux PR1 the **header** action bar no longer consumes `lifecyclePresentation().actions` and instead uses `getInstanceActionModel` — see below). Per the owner-approved design revision (2026-12-24/25), Web tabs render the classic 8 px status dot (with `starting`/`stopping`/`unhealthy` background tokens all defined) plus kind badge and instance name — no visible status text label on tabs, with English state text in `title`/`aria-label`. Full repaints render one status surface: centered full-screen status cards (`starting`, `running` document loading, `stopped`, `failed`, `exited`, and `stopping` with no retained iframe) share one flat ring-family icon slot locked to a fixed grid row (`minmax(0, 22%) 36px ...`) so icon height never shifts with text line count; `unhealthy` or `stopping` with a retained iframe instead render a compact top banner with a 22px left icon and left-aligned title/description (`last_error` on a second row only when present). Reloads on cross-origin embeds catch `SecurityError` from `contentWindow.location` access and fall back to assigning the iframe's own `src`; the 5-second long-loading Reload hint is latched per navigation generation so periodic repaints do not erase it. Web `unknown`, not-found and replaced presentation branches stay distinct from the PTY terminal-status classification — `unknown` offers neither Start nor Delete in `actions` or buttons (matching `CanStart` and `Manager.Delete`); the existing PTY transport buckets in §5.3 (including `instanceStatusLabel` mapping terminal-bucket `failed`/`exited` to the transport label `stopped`) are unchanged.

**Unified pending operations.** `acquirePending()` is the only creator of active pendings and runs synchronously before the caller's first `await`. It keys entries in `pendingActionsByKey` by `inst:<id>:<action>` or `create:<worktreeID>` and returns the in-flight promise on a matching key instead of issuing another POST; each entry owns its `timerID` and currency is checked by exact object identity (`isCurrentPending`), so an operation on instance B never clears A's slot, re-enables A's buttons early, cancels A's 30s timer, or suppresses A's post-refresh continuation. `pendingAction` is a read mirror of the newest live entry. Start/Restart/Stop/Delete and the missing-dsh recovery Restart all use this helper (`stopOperation`, `restartOperation`, `deleteOperation`; `deleteOperation` keeps its `acquirePending` dedup, with header Delete busy driven by `deleteBusyIds` and `findPendingFor` in `buildInstancePhaseContext`). Successful Restart selects the response's new server ID, never the old ID; on HTTP 400 `restartOperation` refreshes and follows `state.replacements[requestedID]` to the new card when present (no redundant generic alert), and otherwise surfaces pre-commit errors. `deleteOperation` converges `409`/`404` via `refresh()` without `alert` and handles `410` via `followReplacedInstance` (UI selection continuation only, never re-deleting `new_id`). Stale or timed-out pending failures run one best-effort `refresh()` without alerting or changing selection. `#instance-actions` uses four fixed stable-ID buttons (`restart-btn` with fixed text `Start` and class `instance-action-start`, `stop-btn` `Stop`, `retry-stop-btn` `Retry Stop`, `delete-btn` `Delete` class `danger`) and never rebuilds them via `innerHTML` (see the v2 pure header button state machine below for how they are projected and gated). `acquirePending`'s 30s timeout callback deletes the timed-out entry from `pendingActionsByKey`, sets `pendingNotice` (`Result unconfirmed…`) and calls `syncPendingButtons()` plus guarded status-panel/header renders; it no longer references the deleted per-ID lock `instanceActionInFlight`.

**Pure header button state machine (button-busy-ux PR1, replaces the #176 header visibility/disabled matrix and #167 T02 frontend Retry-ban).** `getInstanceActionModel(inst, ctx)` is a pure function returning `{show: {restart, stop, retry, delete}, busy: {restart, stop, retry, delete}}`: it reads no module Map, never calls `Date.now()` or timers, guarantees `busy[k] => show[k]`, `busy.retry === false`, and at most one `busy=true` button across all outputs (strict single spinner). Priority order (first match wins): **P0** fail-closed (`!inst` or status outside the seven-state set -> all false); **P1** `deleteBusy` on terminal (`stopped`/`failed`/`exited`) -> only busy `Delete`; **P2a (S2b)** `status==='stopping'` with effective `stopFailed` -> only enabled `Retry Stop` (`busy` all false); **P2b (S2a)** `!stopFailed` with `stopIntent.phase==='ready'` on `starting`/`stopping`, or external `stopping` with `observedStoppingElapsedMs >= STOP_RETRY_UNLOCK_MS` -> only enabled `Stop` (`stop-btn`); **P2c (S1)** `!stopFailed` with `stopIntent.phase==='active'` on `starting`/`stopping` (or pre-transition `running`/`unhealthy`), or external `stopping` observed `< STOP_RETRY_UNLOCK_MS`, or `!stopIntent && stopPending` on `running`/`unhealthy` -> only busy `Stop`; **P3** `starting` -> busy `Start`, plus enabled `Stop` when `stage2` (`pid>0` or `localSpawnDone` or (`startIntent` elapsed `>= START_STOP_REVEAL_MS`) or (`!startIntent && observedStartElapsedMs >= START_STOP_REVEAL_MS`)); **P4** (`startIntent` or `startPending`) on terminal -> busy `Start` only (never `Stop` on the stale terminal ID); **P5** `running`/`unhealthy` -> enabled `Stop`; **P6** terminal -> `Start` + `Delete`. Here `stopFailed` is an effective flag (`inst.stop_attempt_failed`, masked only when `stopIntent.phase==='active'` and `priorFailureCleared===false` so a fresh `Retry Stop` click immediately enters S1 even while the previous failure flag is still on the row; reconcile sets `priorFailureCleared=true` once snapshot `stop_attempt_failed` is falsy).

Constants: `START_STOP_REVEAL_MS = 2000`, `STOP_RETRY_UNLOCK_MS = 5000`, `START_INTENT_MAX_MS = PENDING_CONFIRM_TIMEOUT_MS` (30000). Browser-only intent state lives in module Maps/Sets (`startIntentById`, `stopIntentById`, `deleteBusyIds`, `observedStartingSince`, `observedStoppingSince`, plus timer-id Maps `obsStartTimerIds`/`obsStopTimerIds`); a page reload rebuilds purely from snapshots. `buildInstancePhaseContext(inst)` reads Maps and `Date.now()` into `ctx` (`now`, `startIntent`, `stopIntent`, `localSpawnDone`, `deleteBusy`, `stopPending`, `startPending`, `observedStartElapsedMs`, `observedStoppingElapsedMs`) and associates `startIntent` to a row via `originID`, `state.replacements[originID] === inst.id` or `inst.restarted_from === originID`. `reconcileInstanceActionPhases()` performs the idempotent side effects (cleanup, one-shot `setTimeout` timers only — never `setInterval`): `startIntent` entries are deleted on 30s expiry (then re-rendered via header projection without issuing an extra `refresh()`, since `acquirePending`'s own 30s timer already owns `pendingNotice`), when their replacement/successor target leaves `starting`, or when the origin leaves terminal without a starting target; each `startIntent` keeps at most one timer (2s reveal timer until `revealTimerDone`, then the remaining max-age timer). `stopIntent` entries are deleted immediately on missing/terminal status or when status is `running`/`unhealthy` after the entry's own HTTP call finished (`pendingHttp` set true at click, cleared in `stopInstance` `finally` only if `stopIntentById.get(id)` is still the identical entry); `stop_attempt_failed=true` with `priorFailureCleared !== false` sets `phase='ready'` and clears its timer early (and P2a emits S2b directly from `stopFailed`); an active entry's timer sets `phase='ready'` at `startedAt + STOP_RETRY_UNLOCK_MS` (5000 ms, matching the default backend SIGKILL grace), and only when that callback actually transitions `entry.phase` from `'active'` to `'ready'` (`unlocked`) also fires one non-blocking background `refresh()` via `Promise.resolve().then(() => refresh()).catch(() => {})` after `renderHeader()` to sync latest status once on timeout without resending Stop POSTs. External `stopping`/`starting` without local intents maintain `observedStoppingSince`/`observedStartingSince` and one-shot timers so cross-tab operations transition S1->S2a / Stage1->Stage2 without waiting for the 2s poll. `reconcileInstanceActionPhases` is called in `refresh()` after snapshot assignment and `checkPendingConfirmed()` and before `render()` (wrapped in a `typeof` guard for partial source-slice harnesses), synchronously in entry handlers after intent mutations, and in timer callbacks (which then call guarded `renderInstanceActions()` via local `renderHeader`); neither `getInstanceActionModel` nor `projectInstanceActions` nor `buildInstancePhaseContext` calls reconcile.

`projectInstanceActions(inst, presetModel)` is the **single writer** of the four buttons' `hidden`, `disabled` (`!!(show && busy)`) and `aria-busy` (`String(!!(show && busy))`, `"false"` on hidden buttons) and of `#instance-pending-notice` (`hidden`/`textContent`/`title`; original visibility condition, plus `!pendingRepl`); it sets `restartBtn.textContent = "Start"` (and matching `title` attributes) but never writes `textContent` of `stop`/`retry`/`delete`. It handles `pendingReplacementFor(inst.id)` via an all-hidden model branch (hiding notice too), otherwise calls `getInstanceActionModel(inst, buildInstancePhaseContext(inst))` unless a test injects `presetModel`. `renderInstanceActions()` looks up active `inst` and calls `projectInstanceActions(inst)`; `syncPendingButtons()` now only updates the modal Start `disabled` from `createPending` and delegates the header via `if (typeof renderInstanceActions === "function") renderInstanceActions()` (it never writes header `btn.disabled` itself, so the legacy slice harnesses that omit `renderInstanceActions` remain unaffected). `instanceActionAllowedForId(action, id)` rejects missing id/row and `pendingReplacementFor(id)` and checks the same model (`Restart` iff `show.restart && !busy.restart`; `Delete` iff `show.delete && !busy.delete`; `Stop` iff `(show.stop && !busy.stop) || (show.retry && !busy.retry)`); `instanceActionInFlight` and its declaration, entry `add`/`delete`, and timeout references are deleted entirely. Entry handlers (`restartInstance`/`stopInstance`/`deleteInstance`) create their intent synchronously (`startIntent` `{originID, startedAt, localSpawnDone:false, timerID:null, revealTimerDone:false}`; `stopIntent` `{id, phase:"active", startedAt, timerID:null, pendingHttp:true, priorFailureCleared}`; `deleteBusyIds.add` after native `confirm` so cancel is zero-lock zero-request), reconcile and `renderWorkspace()` before awaiting `restartOperation`/`stopOperation`/`deleteOperation` (internals unchanged except `restartOperation` inserting `markStartSpawnDone(requestedID)` immediately after the `isCurrentPending`/`timedOut` early-return guard and before `await refresh()` — `markStartSpawnDone` only sets `localSpawnDone=true` on an existing `startIntent` for that `requestedID` and never creates one, so dsh missing's direct `restartOperation` does not fabricate click intent). `restartInstance` `finally` runs `clearStartIntentIfSettled` (drops `startIntent` only when neither replacement/successor target nor origin row is `starting`) plus reconcile and `renderWorkspace()`; `stopInstance`/`deleteInstance` `finally` clear `pendingHttp` (by entry identity) or `deleteBusyIds` and reconcile + `renderWorkspace()` without forcing `stopIntent.phase`.

CSS and accessibility: `#instance-actions button[aria-busy="true"]::before` draws a 12×12 `border: 2px solid currentColor; border-right-color: transparent; border-radius: 50%; margin-right: 6px` arc with `animation: spin 0.8s linear infinite` (non-busy buttons have no pseudo-element box; global `button` `display` and `padding: 6px 12px` unchanged); selectors are strictly whitelisted (`#instance-actions` in PR1; PR2/PR4 append `.form-actions` and specific IDs to the same rule family — no bare global `button[aria-busy]` and never `.icon-btn`, `.term-ctrl-btn`, `.modal-close-btn`). `#instance-actions button:disabled` is `opacity: 0.6; cursor: not-allowed`, with `:disabled[aria-busy="true"]` at `opacity: 0.85; cursor: progress`; global `@media (hover: hover)` `button:hover` became `button:hover:not(:disabled)` keeping the `:hover` count at 26; the single `@media (prefers-reduced-motion: reduce)` block adds the button `::before` selectors with `animation: none` (S1 disabled static ring vs S2a enabled no-ring stays distinguishable without motion). `#instance-actions #instance-pending-notice` overrides `.instance-status-detail` wrapping with `max-width: min(360px, 26vw); overflow: hidden; text-overflow: ellipsis; white-space: nowrap`. Focus fallback runs only when `focusedAction.hidden` becomes true (never merely on `disabled`/`busy` changes while visible): `.tab.active` in `#tabs-container` (`tabIndex = -1`, `focus({preventScroll:true})`) else `focusedAction.blur()`; the former `#instance-state-text` fallback target and its DOM/CSS/JS are gone. `lifecyclePresentation()` itself and its consumers (`renderTabs` status metadata, Web renderers' `_presentationFor` cards/banners, bottom Transport) are unchanged. `projectInstanceActions` also carries a Safari/WebKit stale-pseudo-element guard after the button projection loop: each visible button with `aria-busy !== "true"` and `typeof btn.getAnimations === "function"` is checked with `getAnimations({ subtree: true })` for an attached `animationName === "spin"` animation; only when found does it run one synchronous `btn.hidden = true; void btn.offsetHeight; btn.hidden = false; void btn.offsetHeight` reflow to destroy the stale `::before` pseudo-element, restoring button focus via `focus({ preventScroll: true })` when focus was on that button (live Safari 80-round repro: baseline 5/80 and 6/80 residuals, attribute de-dup/order variants 5–6/80, this guard 0/80). `renderWorkspace` greys terminal-kind (`!isWeb`) terminal containers with `opacity: 0.6` and `grayscale(100%)` when terminal status, `inst.status === "stopping"`, or a local `stopIntentById` entry exists (guarded with `typeof stopIntentById !== "undefined"` for source-slice harnesses), restoring `opacity: 1`/`filter: none` on return to `running` without stop intent; starting-only instances are never greyed and Web panel contracts are untouched.

An explicit result, a refresh proving the target condition, or the bounded confirmation timeout releases pending. A timeout displays only an unconfirmed result, not inferred success or failure. A network-ambiguous Create retains pending while bounded refreshes try to discover the server row, then releases with an unconfirmed notice; it never auto-resends Create. Two browser pages have independent `createPending` state and therefore independent ordinary Create intents.

**Refresh-first replacement continuation.** `refresh()` applies `instances`, `replacements`, and `version` from the same List response in this order:

1. Before replacing `state.instances`, absorb the previous rows into `lastKnownByID[id] = {kind, worktree_id}`, then absorb the new rows. This preserves the old renderer kind even when its row disappears in the replacement snapshot.
2. Run `handleReplacementContinuation()` before `render()` and hence before `renderTabs()` performs ordinary invalid-selection/auto-select correction. If the direct replacement target exists, deactivate/destroy the old renderer and frame using last-known metadata, then select the target. A residual old row cannot override the alias. Server aliases already point directly to the current ID, including consecutive Restarts.
3. If the target is absent, retain the old-ID placeholder instead of selecting an unrelated instance. `pendingReplacementCheck` carries that refresh's sequence, and `replacementRetry` records `oldID/targetID/seq`; its one-shot timer is armed only from `finally` after `refreshInFlight` is cleared, so refresh never awaits itself or overlaps the recheck. Firing rechecks the active old ID, current target mapping and `refreshInFlight`; `replacementCheckFired` suppresses an automatic retry storm. Manual selection cancels the timer, and a later consistent snapshot or explicit Retry completes continuation. Late 410 continuation separately checks operation generation and current selection.
4. Reconcile tracked Web frames, then prune last-known entries that are neither present nor the retained pending-replacement placeholder. Completed replacements, confirmed not-found/delete and their renderer/frame destruction therefore do not leave historical metadata that can reactivate an old ID. A failed snapshot request does not enter this cleanup and preserves the previous state.

**All tracked Web cleanup without background polling fan-out.** On every successful refresh, `reconcileTrackedWebFrames()` destroys non-active `dsh-web`/`opencode-web` frames in `stopped`, `failed` or `exited`, and removes disappeared IDs through their last-known kind (except the pending-replacement placeholder). The active terminal instance is painted and torn down by `syncActiveWebStatus()` after render. `stopping` is not terminal: its retained active frame is made non-interactive. This reconciliation issues no per-ID info/scope requests; renderer info/scope polling remains active-instance-only. Network failure is not treated as a terminal state.

**Iframe navigation generation and loading boundary.** Both Web renderers use `_beginNavigation()` for a first navigation, changed src and manual Reload. It increments `navigationGeneration` and synchronously sets `loading` before navigation, then accepts load/error only when the generation, navigation-session identity, exact iframe element and connected-frame registration still match. The initial empty document and stale callbacks cannot ready a newer navigation. `destroyFrame()` removes handlers, the loading timer and the navigation session together with the frame.

A current navigation's load produces `ready`; it says nothing about the upstream application's own WebSocket. A long loading interval only adds a Reload affordance, and Reload starts a new generation. `error` comes from an observed iframe error, not a claim that every browser HTTP failure is detectable. Process startup failure has exactly one timeout owner: the backend's generation-bound 60-second ready timeout and teardown path. The renderers no longer invent an independent 60-second startup failure while the backend remains `starting`; once `running`, document loading time belongs only to `frameState`.

The source harness contracts in `internal/ui/testdata/web_lifecycle.test.mjs` cover these mappings, ordering and stale-event guards. They are not real-browser proof and do not supply OS PID/port/process-tree evidence; those remain Phase D acceptance items, including the normal same-daemon no-old-process assertion. The crash-after-`cmd.Start` boundary above remains uncovered.

### 4.1 Instance log buffer (in-memory)

Each running instance owns a bounded, **in-memory** ring buffer (`internal/framework/ringbuffer.go`, `RingBuffer`) that captures the PTY output stream emitted by the pty driver's `pumpLogs`. This buffer is the **only** backing store for the log replay endpoints, the SSE live-stream endpoint, and the MCP `instance_log_tail` tool. There is no persistent on-disk log file.

**Why in-memory.** The previous design wrote every 1024-byte PTY chunk to a per-instance `<id>.log` file and called `enforceMaxLogSize` after each write; once a file reached the 10 MB cap, every subsequent chunk triggered a full `read 10 MB + truncate + write 10 MB` pass — write amplification on the order of 100,000× under TUI redraw workloads. Removing disk persistence eliminates the bug at the source and is consistent with the existing reconcile-on-startup semantics, which already declare that logs cannot be replayed across daemon restarts (running instances are marked `stopped`, their PTY channels are not resumed).

**Sizing (per-instance cap).**
- Floor: 16 MB (`MinBufferCap`)
- Default: 32 MB (`DefaultBufferCap`)
- Ceiling: 256 MB (`MaxBufferCap`) — never exceeded
- Adaptive: when no user override is set, the cap is `clamp(available_memory / 16, 16 MB, 256 MB)`, sampled via `gopsutil/v4/mem.VirtualMemory()` at instance start.
- User override: `log_buffer_bytes` in `~/.config/myworktree/auth.json` (`GlobalConfig.LogBufferBytes`). When set, the value is clamped to `[16 MB, 256 MB]`.
- The backing slice is allocated eagerly inside `NewRingBuffer` so the first `Write` does not stall the producer on a 32 MB malloc.

**Global budget.** The sum of all live buffer caps is bounded by `MaxTotalFraction × system_RAM` (default 25%). When `Manager.Start` would push the sum over this limit, it returns `*framework.LogBufferBudgetError` (which wraps the sentinel `ErrLogBufferBudgetExceeded`). The HTTP layer translates this into `503 Service Unavailable` with the structured `log_buffer_budget_exceeded` body documented in `docs/API.md` (Start endpoint). The MCP path returns the same shape. The budget check runs **before** `exec.Command` / `pty.Start`, so a rejected request leaves no orphan processes or PTYs to clean up.

**Cursor semantics (`since` / `next`).** `head` is a monotonic total-bytes-written counter for the instance. Clients pass it as `since` to read incrementally; the server returns the bytes plus an advanced cursor. When no new data is available, the cursor is returned unchanged (preserves the SSE 1 s poll-loop contract). When `since` points to data already evicted from the ring (oldest live byte > since), the read silently clamps to the oldest live byte. A negative or omitted `since` requests **tail semantics**: the newest `maxBytes` are returned with the cursor set to the current end offset (the bare `GET /api/instances/log` response and the MCP `instance_log_tail` tool drive this path; kinds without log capture return an empty body and the manager clamps the cursor to `0`).
 **`since=-2` is the one negative value that is NOT tail semantics** (issue #86): the *follow-from-the-live-end* sentinel, for a client whose screen already holds the tail but whose `X-Log-Offset` was stripped by a proxy. Both stream endpoints branch on it explicitly, ahead of their `since < 0` tail branch — `parseInt64Default` passes any negative value through untouched, so an unbranched `-2` would be indistinguishable from the omitted `since` that caused the duplication. It means **send nothing, publish the current end offset, then stream only new data**: the SSE stream emits one empty `log` frame carrying the head, the WS handshake emits no binary frame at all and puts the head in `sync`. The head comes from `Manager.EndOffset` — `Tail(id, 0)`, the same lookup, kind delegation and cursor clamps, but a zero-length read, because copying 64 KB to throw it away on every stripped-header connect is pure waste (and it reports `0` for a non-running instance exactly as `Tail` returns `("", 0, nil)`). The browser names the two unknown states: `CURSOR_UNKNOWN` (-1: nothing painted, so `since` is omitted and the tail arrives) and `CURSOR_FOLLOW_LIVE_END` (-2: painted but unoffset, so no replay) — and the -2 claim is gated on content actually reaching the screen, since `writeSanitizedTerminalOutput` returns the number of characters it wrote (`.length`, not bytes) and sanitizing can empty a non-empty tail, so an empty paint keeps -1 and the replay stays available instead of hiding output. `TestFollowLiveEndSentinelAgreesAcrossTheWire` pins the `-2` against `sinceFollowLiveEnd` because no compiler sits between `internal/app/app.go` and the page. `kinds/pty.js` owns its own **prefixed** `PTY_CURSOR_UNKNOWN` and deliberately does not declare the other: every script in the page is a classic script sharing ONE global lexical environment, so a second top-level `const CURSOR_UNKNOWN` would throw `SyntaxError` in the second script and take the entire inline application down with it. That hazard is guarded, not remembered — `testdata/terminal_status.test.mjs` collects the top-level declarations of every non-vendor classic script plus the inline block and fails on any name two of them declare. The sentinel also has a scope: the non-streaming `GET /api/instances/log` answers any negative `since` with the tail, which is the sentinel's opposite, so that endpoint returns **400** for `-2` rather than silently inverting it. What `-2` costs is a window, and it is the window BEFORE the head read, not after it: the client painted the tail up to some head `H1`, the sentinel publishes `H2 >= H1`, the client adopts `H2`, so `[H1, H2)` is in no replay, no painted body and no live frame while the cursor already sits past it — permanently unrecoverable for that client, milliseconds normally and seconds if the WS handshake times out first.
The WS handshake (`completeHandshake`, issue #87) drives **tail only for a cursor-less first connect**; a reconnect with `since >= 0` loops `Manager.ReadSince` until caught up, **streaming every 64KB chunk straight to the socket as it reads it** instead of retaining one, so the whole delta is delivered and peak memory stays ~64KB (one chunk) regardless of the ring cap, and the `sync` offset it publishes equals the end of the **last chunk actually written** to that socket — never an offset over bytes the client never received **and could still receive**, because a client cursor only moves forward and would never ask for them again; on a caught-up exit that offset is the final read's own `next` (the ring's head), which is the one deliberate exception and is truthful precisely because an exhausted or closed ring can no longer deliver what sits behind it — the alternative, publishing a zero, would force a full tail replay of bytes the client already has. The streamed replay is bracketed by TWO sync frames (issue #94): `{"type":"sync","offset":S,"start":true}` ahead of the FIRST chunk — S = first chunk's `next` − length, the clamped oldest-live value whenever the request's `since` predated it, never the raw request — lifts the client's per-connection cursor latch at chunk 1 so a mid-replay drop resumes from the bytes already painted instead of re-pulling the whole replay (the death window #87 widened from one ≤64KB frame to up to 8MB), and the closing sync after the last chunk re-pins the end absolutely — the beyond-head tail degrade (`since` past head) announces its tail's start (head − len) the same way, so EVERY replay addressed to a cursor-bearing client carries the frame; only the cursor-less first-connect tail goes without; reusing the `"sync"` type means every recipient provably parses it (the caps token or the inferred `since` opt-in, issue #98) and needs no client change, while `"start":true` lets consumers that must know when the replay ends tell the two apart. One handshake replays at most 8 MB (`ttyHandshakeReplayBudget`), counted in bytes already written and checked before the next read; once it is spent the loop stops, leaving the undelivered remainder **ahead** of the published cursor so the next reconnect re-requests exactly those bytes — deferred, never skipped. Bytes produced between the last chunk written and the live subscription sit behind the published cursor and are re-requested on the next reconnect (self-healing contiguity, not absolute coverage). A zero-progress first read consults `Tail` for the real head: cursor exactly at head is the normal caught-up exit (empty replay, sync == cursor == head), while a cursor past head — unreachable through normal flows since Restart mints a new id — degrades to the first-connect tail rather than echoing a bogus cursor.

**Lifecycle.**
- `Start` resolves the cap with budget enforcement, creates the buffer, adds it to `Manager.buffers[id]` (an `*atomic.Pointer[RingBuffer]`), and atomically increments `Manager.totalBufBytes`.
- `pumpLogs` reads PTY chunks, redacts them, and writes to the buffer via the pre-fetched pointer using a single `atomic.Pointer.Load` per chunk — no `stateMu` acquisition on the hot path. The redacted chunk is also broadcast to live subscribers (WS/SSE).
- **Live broadcast backpressure (issue #82).** `broadcast` fans each chunk out to the per-instance subscriber set in `internal/instance/pty/driver.go`. A subscriber whose 64-slot channel is full is **removed and closed**, never skipped: the WS handler's `<-outputChan` then reads closed, it answers with a `1013 subscriber overflow: slow consumer` close frame and returns, the browser's `ws.onclose` logs the reason and reconnects, and the #87 offset contract resumes it from its own cursor instead of re-appending the tail. The pre-fix empty `default:` dropped that chunk and every later one — unboundedly, with no counter, no signal and no disconnect — so a single missed clear-screen or cursor move corrupted everything the client rendered afterwards. The capacity is deliberately unchanged: a longer queue only postpones the disconnect of a consumer that cannot keep up. The threshold is concrete — `pumpLogs` reads in 1024-byte chunks and each queue holds 64, so a consumer is dropped after roughly **64 KB** of unread output — and recovery costs the client the browser's hard-coded 5 s reconnect plus an incremental resume from its own cursor. Both closers (that overflow and the caller's `cancel`) go through one `closeLocked` on a subscriber value carrying the `closed` flag, always under `subsMu` — the channel has two closers, and a second `close` panics, which is why the registry holds a subscriber rather than a bare channel. The teardown close frame is best-effort and its write is **bounded** by a 5 s `SetWriteDeadline` set on that failure path only: the socket stalled in the first place, so an unbounded close would have moved the stall from `WriteBinary` to `WriteClose` and parked the handler, and resync never depends on the frame arriving (the client reconnects on any socket close, reasoned or not). No write deadline is set for normal traffic, before or after issue #83: #83 shipped read-deadline liveness and deliberately scoped a write deadline out, so turning TCP backpressure into a bounded stall there remains unimplemented by design.
- `Stop` / `wait` / `Restart` / `Delete` all funnel into `dropBufferLocked`, which `Swap(nil)` on the pointer, closes the buffer, decrements `totalBufBytes`, and removes the map entry. In-flight `pumpLogs` chunks dropped after the swap are intentional: the same lifecycle event closes the PTY, so `Read` returns EOF and the goroutine exits naturally.

**Startup purge.** `Manager.PurgeOrphanLogFiles()` is invoked once during `Server.Start` (after `ReconcileRunningOnStartup`). It removes every `*.log` file under `DataDir/logs/` — these are now dead artifacts left by the pre-buffer code path. A missing `logs/` directory is not an error; the count of removed files is logged.

**Failure modes & user-facing knobs.**
- Budget exceeded → 503 with `log_buffer_budget_exceeded`. The dashboard surfaces a modal showing `used_bytes` / `limit_bytes` and a hint to raise `LogBufferBytes` or close other tabs.
- Memory sampler fails (e.g. unusual cgroup) → cap falls back to `DefaultBufferCap`; the budget check is skipped for that call.
- Daemon restart → all buffers are gone. The next `GET /api/instances/log` for a stopped/never-started instance returns empty (documented behaviour).

### 4.2 Reasonix web-chat instances (removed — issue #160)

The dedicated `kind: "reasonix"` web instance is **removed**: `reasonix serve` spawning (`internal/instance/reasonix/`), the `/rx/<id>/` reverse proxy (`internal/app/reasonix_proxy.go`), the dedicated loopback listener and its `web_url`, the iframe renderer (`internal/ui/static/kinds/reasonix.js`), the upstream contract script (`scripts/verify-reasonix-contract.sh`) and its CI step are all gone from the product, as are the version gate, the `reasonix_token` cookie injection and the HTML URL-prefix shim they relied on. Current behavior:

- `POST /api/instances` with `kind: "reasonix"` reaches the existing registry lookup, which answers `ErrUnknownKind` and the endpoint returns `400`; no record is written and no process starts. No parallel rejection path was added.
- `GET /rx/<id>/…` is not registered on any mux, so it returns `404`; `GET /static/kinds/reasonix.js` returns `404` as well, and `GET /` no longer references that script.
- Instance responses carry no reasonix `web_url`. `internal/app` imports nothing from the retired package and registers no reasonix kind, so no Start / Reattach / StopAllKind dispatch and no `reasonix --version` probe ever runs.
- `~/.reasonix`, a custom Reasonix home, an instance's leftover `home/`, and any Reasonix CLI/Studio install are untouched; a user-installed Reasonix CLI/TUI still runs as an ordinary PTY/Tag instance.

**Legacy retirement contract** (`internal/app/reasonix_retirement.go`, called once from `Server.Start` **before** `ReconcileRunningOnStartup`, so it depends on neither a registered kind nor Reattach). Fixed order: identify → backup → stop + clean → commit once.

- **Identify**: only records whose `Kind == store.KindReasonix` are legacy (that constant is kept purely as a legacy-data marker). Zero legacy records means zero effect: no state write, no backup, no directory scan, no signal, no log line. Each legacy id must be a safe single path segment (`legacyReasonixManagedDir` rejects empty, dot segments, separators, absolute paths, blank padding and control characters), and ids are validated **before** anything is created, modified or deleted, so a traversal-shaped id aborts a run that touched nothing. The only directory retirement may touch is `<project-data-dir>/reasonix/<legacy-id>`.
- **Backup**: before the first state write and the first file removal, `state.json` is copied to `<project-data-dir>/state.json.reasonix-removal.backup` — created `0600` with `O_EXCL` (the race guard for a concurrent start), never overwritten. An existing regular file is reused byte-for-byte; one whose group/other bits are set is kept **and its mode is not tightened** (a file this run did not create is not edited), and it is reported as a sanitized warning. An existing entry of any other type, or any copy/sync failure, aborts before any process is stopped or record deleted (a half-written copy is removed so the retry starts clean). The backup restores instance **records** only — never a stopped process, a runtime token, or an unsent draft — and it stays on the machine: never committed, logged, or copied into evidence.
- **Stop (bounded)**: a signal goes to a record's serve only when that record's own `pid` file parses to a positive integer, its `port` file parses to a valid port, `kill(pid,0)` says the pid is alive, **and** `127.0.0.1:<port>` accepts a TCP connection. Missing file, garbage value, dead pid or closed port is a stale record: no signal at all. When the gate passes: `SIGTERM` to the process group (single pid as fallback), wait up to 5s, `SIGKILL`, wait up to 2s, polling every 100ms. A pid still alive after both signals aborts the run **before** the state commit, so the record keeps its `pid`/`port` files and stays visible instead of being hidden over a live process. There is no process-name scan, no command-line pattern, no `/proc` walk, and no `RemoveAll` of any directory.
- **Clean**: inside a management directory only the five known regular files the retired driver wrote are deleted — `token`, `port`, `pid`, `serve.log`, `serve.log.1`. A known name occupied by something that is not a plain file is kept and never recursed into; anything else (an early `home/`, an old session, any unknown entry) is kept verbatim and reported as a retained-directory count. The directory itself is removed with `os.Remove` only when it is empty — never the `<project-data-dir>/reasonix` root.
- **Commit**: after all records are stopped and cleaned, the in-memory copy (legacy records dropped, their ids dropped from every `tab_order` list, everything else — records, worktrees, order, version — untouched) is written once via `SaveWithVersion` with the version it read. A save failure returns an error, leaves the backup and the on-disk records in place, and prints no "migrated" message; the next start retries the same idempotent path.
- **Failure handling**: retirement never fails startup. It logs counts (`retired` / `serves_stopped` / `stale` / `dirs_retained` / `backup`) and, on an abort, only the stage category — never a path, token, cookie, command line, user home, or the inner error text. By the time a later start retries, a stale record's management files are already gone, so no signal can be sent twice for it.

> Historical records for the retired integration (the 2026-08-12 shared-pool revision and the upstream contract verified on reasonix v1.22.0) live in `docs/plans/reasonix-native-ui/` and in the `CHANGELOG.md` entries of the releases that shipped it; they are not rewritten here. The contract no longer has an owner or a CI home, because the product no longer runs or proxies `reasonix serve`.

## 5. Terminal Protocol Timing Specification

This section defines the strict timing protocol for terminal I/O to prevent escape sequence leakage and ensure reliable data flow.

### 5.1 Terminal Connection State Machine

The terminal connection goes through the following states:

```
IDLE → CONNECTING → HANDSHAKING → READY → DISCONNECTING → IDLE
```

| State | Description | Allowed Actions |
|-------|-------------|-----------------|
| IDLE | No active connection | May initiate connection |
| CONNECTING | WebSocket opening in progress | None (wait) |
| HANDSHAKING | WebSocket open, waiting for server `ready` message | None (wait) |
| READY | Connection fully established | Send input, receive output, resize |
| DISCONNECTING | Connection closing in progress | None (wait) |

### 5.2 WebSocket Handshake Protocol

**Server → Client (on WebSocket open):**
```json
{"type": "ready"}
```

The client MUST wait for this message before:
- Sending any input data
- Sending resize commands
- Focusing the terminal (to prevent query sequence leakage)

**Client → Server (after receiving `ready`):**
```json
{"type": "resize", "cols": 80, "rows": 24}
```

**Timeout:** Client MUST implement a 5-second handshake timeout. If `ready` is not received, fall back to SSE mode.

### 5.3 Instance Switch Protocol

The server's `status` (`internal/framework/status.go`) is a **seven-state** enum, so the frontend MUST NOT collapse it to a boolean "running vs stopped". `POST /api/instances` persists the record as `starting` and returns `201` immediately; the flip to `running` happens on the kind's `ReadySignal` in a separate goroutine (`Manager.runLifecycle`), so a freshly created instance is legitimately observed as `starting` for a short window — and for web-UI kinds for seconds. The frontend classifies each status into exactly one of three buckets (`isInstanceLiveStatus` / `isInstancePendingStatus` / `isInstanceTerminalStatus` in `index.html`, re-exported on `window` for `kinds/pty.js`):

| Bucket | Statuses | Meaning for the terminal |
|---|---|---|
| **live** | `running`, `unhealthy` | The process is alive and accepts I/O. `unhealthy` means a health probe failed but the framework keeps the process alive and re-probes — the PTY still works, so it MUST stay connected. |
| **pending** | `starting`, `stopping` | Transient. No **new** transport, no `[Process Stopped]` banner, no grayscale styling — the instance is between two states and the next poll decides. An existing transport is left alone (never disconnected by a pending tick); only its reconnect retry is skipped, because the promotion re-issues the connect as soon as the status settles. |
| **terminal** | `stopped`, `failed`, `exited`, unknown/absent | The process is gone. Disconnect, replay the log once, show the banner. |

**Stop and the persisted `stopping` state (issue #167 arbitration supersedes #176's interim Manager rules).** With an in-memory handle, `Manager.Stop` persists `stopping` together with `termination_intent` (`user_stop`/`start_cancel`/`failure_teardown`) **before any signal** via `enterStoppingOnce`; if that initial write fails no signal is sent and a later Stop can resubmit a fresh attempt. Driver `Kind.Stop` errors propagate to the caller and leave `stopping + last_error + stop_attempt_failed=true` (handle and unique `stopOperation` retained for explicit Retry) rather than best-effort writing `stopped`. A process exit while `stopping` resolves by the persisted intent (`user_stop`/`start_cancel → stopped`, `failure_teardown → failed`) and never exposes an intermediate `exited`; only parks from an exit-persist write failure carry empty intent (see above). `arbitrateStatus` refuses non-terminal resurrection writes to `starting`/`running`/`unhealthy` from `stopping` (inside the optimistic-concurrency update callback, so version-conflict retries re-check it), covering both `Unhealthy → Running` heals and new `Unhealthy` reports. `Manager.Restart` rejects `stopping` with structured `409 invalid_instance_state` (no new Spawn), and `ReconcileRunningOnStartup` sweeps stale `stopping` without `RestartSurvivor.Reattach` by intent (missing/damaged intent conservatively `stopped`, preserving non-empty `StoppedAt` when present) with `recovery_unconfirmed` and the unconfirmed diagnostic — startup reconcile convergence is management-record convergence, not OS process-reclaim proof.

The persisted transition does **not** guarantee that every Stop is observed as `stopping` by a particular 2-second UI poll: a read must overlap the actual teardown window, and a process that exits instantly can settle between polls. The PTY driver makes that window span the real process-exit wait: `Kind.Stop` sends SIGTERM to the process group (with ESRCH-only probe fallback for already-gone groups), waits up to the grace period (`graceSeconds`, default 5s) for `Handle.exited` (closed by `wait()` right after `cmd.Wait()` reap), escalates to SIGKILL and waits up to `stopReapTimeout` (2s) for the reap, returning any signal or reap-timeout error to the framework rather than swallowing it.

Only the **terminal** bucket means "the process is gone". Treating a **pending** status as stopped strands the session: nothing re-runs the activation path (see below), so the terminal keeps no WS and no SSE, input silently degrades to the buffered HTTP fallback, and output never comes back (issue #80).

When switching between instances (worktree or instance tabs):

```
Terminal instance (stopped / failed / exited)
├── 1. Ensure terminal session exists for the instance
├── 2. Disconnect live transport for that stopped session
├── 3. Replay persisted log into that session
└── 4. Show stopped styling/banner

Pending instance (starting / stopping)
├── 1. Ensure terminal session exists for the instance
├── 2. Do NOT disconnect and do NOT paint the stopped banner
├── 3. Report "starting…"/"stopping…" in the status bar
└── 4. Wait for reconcileTerminalSessions() to promote it (see below)

Live instance (running / unhealthy) with healthy session
├── 1. Keep the existing per-instance xterm/WS session alive
├── 2. Hide previously active terminal containers
├── 3. Show the selected instance container
├── 4. Re-fit and resize the active terminal
└── 5. Focus only after the session is READY

Live instance without healthy session
├── 1. Ensure terminal session exists for the instance
├── 2. Reset that instance's local terminal state
├── 3. Replay recent log once into that same instance session
├── 4. Establish WebSocket/SSE transport for that session
├── 5. Wait for server {"type":"ready"} message
├── 6. Send resize: {"type":"resize","cols":N,"rows":M}
└── 7. Focus only after the session is READY
```

**Re-activation is poll-driven, not selection-driven.** `selectInstance()` returns early when the tab is already selected and `renderTerminalSessions()` (the per-2s-poll render path) only toggles container visibility, so `activate()` runs exactly once per selection change. The liveness transition therefore has to be driven by `reconcileTerminalSessions()`, which runs on every `refresh()` **after** `state.instances` is replaced:

- active session + **live** status + no transport → `connectTTY()` (**promote**). The WS handshake replays the tail on a first connect, only the bytes after the client's `since` cursor once it holds one, and NOTHING when the cursor says the screen is already painted but its offset is unknown (`CURSOR_FOLLOW_LIVE_END`, issue #86) — so the promotion deliberately does **not** also call `loadLog()` (which would duplicate the screen; issue #87 shipped this incremental handshake). The tail is a byte suffix, not a terminal-state snapshot: a cursorless client that opts into `caps=preamble` also receives the synthetic DEC-mode preamble in the `ready` frame (issue #117 follow-up), because the application's one-shot startup modes may already be outside the tail. The preamble is not ring output and does not move the cursor; screen content remains best-effort.
- active session + **pending** status → no-op; the next poll promotes it. This is the self-heal for issue #80.
- active session + **terminal** status → disconnect, and `loadLog()` (banner included) on the transition into that bucket, tracked per session via `lastKnownStatus`. A replay that *fails* is retried — `loadLog()` swallows its own errors, so it latches the outcome and the reconciler backs off 2^n seconds up to 60s (an unbounded 2s retry would append one error line to the terminal per tick forever). An explicit user action bypasses that backoff: `activate()`'s terminal branch calls `loadLog()` unconditionally, so re-selecting the tab paints the banner immediately.
- inactive session + **terminal** status → destroy the session. A pending inactive session is kept.

The promotion is gated by `hasTerminalTransportInFlight(session)` — a single function shared with the activation paths, so the two cannot drift apart — and requires a clean slate: no `loadLogController` (an activation is still inside `await loadLog()`), no `ttySocket` (connected, `CONNECTING`, or a `CLOSED` one the `onclose` handler has not dropped yet), no live SSE `logStream`, `ttyState === 'IDLE'`, and no pending reconnect timer. Without it the 2s poll tears down and re-opens the WebSocket forever, because `hasLiveTTYConnection()` is false while a socket is still `CONNECTING`; and while a second connect no longer replays the whole tail over the live screen (issue #87 made the handshake incremental via `since`/`sync`), an overlapping handshake still appends bytes the first connection already painted.

The activation paths call the same guard with `{ ignoreQueuedRetry: true }`, and that asymmetry is deliberate. The **promotion** is a bystander: it must let a queued retry fire, or it would take over on every tick and flap the connection. The **user** is not — re-selecting a tab is an explicit request, and waiting out a 5s timer to honour it froze the tab on a pre-drop screen that the handshake replay then painted twice. Activation takes the handover and **cancels the pending timer at that moment**, before `loadLog()` starts. It cannot wait for `connectTTY()` → `disconnectTTY()` to do it: `connectTTY()` only runs once `loadLog()` settles, so a retry firing in that window would open one socket and replay the tail, and the connect that follows would open a second and replay it again. The other four conditions still block activation (an activation mid-`loadLog()` is never raced).

When an activation does return early, it is never silent — `deactivate()` leaves the status bar on `idle`, so a bare `return` reads as a dead click. It reports `connecting...`, and says **nothing** when an SSE stream is live, since that session is not connecting and its own message is the accurate one. A queued retry cannot be the reason: the takeover cancels it first, so whatever stopped the activation is a connect already under way.

**Critical Timing Rules:**
1. Live instances MUST NOT be detached purely because another instance becomes active.
2. Each live instance owns its own frontend terminal session; TUI modes are isolated by session rather than cleared out of a shared xterm.
3. The terminal MUST NOT receive focus until that instance session is READY (after `ready` is received and resize is sent).
4. A **pending** status MUST NOT be rendered or wired as terminal. The stopped banner, the grayscale styling, the input guard, and the connect guard are all terminal-bucket-only.

### 5.4 Focus Management Rules

The terminal focus is managed by `focusTerminalIfPossible()` which checks:

```javascript
function focusTerminalIfPossible() {
    if (!term) return;                    // No terminal instance
    if (!windowHasFocus) return;          // Browser window not focused
    if (openDialogs.size > 0) return;     // Modal dialog is open
    if (!state.activeInst) return;        // No active instance
    if (ttyState !== 'READY') return;     // ⚠️ Connection not ready
    const inst = state.instances.find(i => i.id === state.activeInst);
    if (inst && !isInstanceLiveStatus(inst.status)) return; // Instance not live

    term.focus();
}
```

**The `ttyState` check is CRITICAL** - it prevents focus before the WebSocket is ready, which would cause xterm.js to send terminal query sequences (OSC 11, DA, DEC Private Mode queries) before the data path is established.

**The status check uses the live bucket, not `status === 'running'`** - an `unhealthy` instance is still a live process whose PTY accepts focus (issue #80).

### 5.5 Terminal Query Sequence Prevention

When xterm.js gains focus, it sends query sequences to detect terminal capabilities:
- `OSC 11` - Background color query → Response: `\x1b]11;rgb:...`
- `OSC 4` - Palette color query → Response: `\x1b]4;...;rgb:...`
- `DA (Device Attributes)` → Response: `\x1b[?1;2c`
- `DEC Private Mode Report` → Response: `\x1b[?2027;0$y...`

If these responses arrive before the WebSocket is in READY state, they may be incorrectly routed or displayed as garbage text.

**Prevention Strategy:**
1. Never focus terminal before WebSocket is READY
2. Always complete handshake before sending resize
3. Send resize before focusing (this triggers any needed redraw)

### 5.6 Error Handling & Recovery

| Scenario | Detection | Recovery Action |
|----------|-----------|-----------------|
| Handshake timeout | No `ready` in 5s | Close WS, fallback to SSE |
| WebSocket close | onclose event | Retry after 5s delay |
| Instance stopped | status in the **terminal** bucket (`stopped` / `failed` / `exited`) | Disconnect WS, show log with banner |
| Instance starting / stopping | status in the **pending** bucket | No banner, no disconnect; wait for the next poll, which promotes it once the status turns live |
| Instance unhealthy | status `unhealthy` | Process is still alive — keep the transport and the input path open |
| New instance still `starting` when its tab is selected | status in the **pending** bucket at `activate()` | Nothing is painted as stopped; `reconcileTerminalSessions()` promotes it within one poll interval (issue #80) |
| Browser blur | blur event | Track windowHasFocus = false |
| Dialog open | showModal intercept | Track openDialogs.add() |
| Half-open WebSocket (laptop sleep, NAT/proxy idle timeout) | No inbound frame of ANY kind — output or heartbeat — for 30 s after `ready`. `readyState` stays `OPEN` and `onclose` never fires, so the last-frame stamp is the only detector; liveness rides on heartbeat traffic, never on the absence of program output (issue #83) | The **2 s poll is the primary healer**: `ensureTerminalLiveTransport()` sees the stale stamp on the active session at ~30 s and queues the reconnect (returning `false` — queued is not live). The **watchdog** (`TTY_LIVENESS_CHECK_MS` 5 s tick) is the fallback that also covers sessions the poll does not promote. Both route through `reconnectStaleTTY()`: `disconnectTTY`, force `IDLE` past the `DISCONNECTING` state, arm the retry after 5 s (with NO socket to tear down — the overlay-recovery path — the same helper connects immediately: nothing to back off from) — `disconnectTTY` deliberately detaches `onclose` before closing, so the close event cannot be the retry trigger — and the reconnect resumes from the surviving byte cursor (§5.2), no screen clear. The server's 45 s read deadline is the backstop that caps the goroutine/fd/client leak for peers running no watchdog (non-browser clients must Pong or probe themselves) |

A scope note on the server reclaim boundary: the 45 s read deadline bounds inbound stalls, while the current TTY path arms the existing per-write timeout before `ready` and re-arms it for each write (15 s by default via `MYWORKTREE_TTY_WRITE_TIMEOUT_MS`). This supersedes issue #83's historical no-normal-write-deadline scope and also bounds replay, heartbeat and the best-effort authentication close; #82's separate 5 s overflow close deadline remains. The read side has its own boundary, stated at the same precision: the deadline bounds inbound stalls **only while a read is in flight** — `handleInstanceTTYWS`'s reader goroutine arms it immediately before each `conn.ReadMessage()`, and its send on `msgChan` (capacity 64) happens *after* a read has already returned, so `SetReadDeadline` persisting across that send cannot fire there. While that goroutine is parked on a **full** `msgChan` the connection is therefore not measured at all: no false kill, simply no clock running. The window opens only under a replay long enough to fill the channel — `completeHandshake` streaming up to `ttyHandshakeReplayBudget` (8 MB) while the select loop is not draining, which needs ~64 buffered client probes at the 5 s client cadence, i.e. ~5.5 min of stalled loop — and it closes the moment the loop resumes and drains. Remote, self-resolving, and deliberately left as documented behaviour rather than a second deadline armed around the send, which would change the server's teardown timing with no measured failure to justify it.

### 5.7 Protocol Message Summary

**Server → Client Messages:**

| Message | Format | When |
|---------|--------|------|
| Ready | `{"type":"ready"}` | Immediately after WebSocket opens |
| Output (binary) | `ArrayBuffer` | PTY output available |
| Output (text) | `string` | PTY output available |
| Heartbeat | `{"type":"ping"}` (text) | Every 10 s after `ready`. The same tick also writes an RFC 6455 ping, which the browser's network stack answers automatically — invisible to page JS, which is exactly why the TEXT mirror exists (issue #83) |
| Pong | `{"type":"pong"}` (text) | In reply to a client `{"type":"ping"}` probe (issue #83) |

**Client → Server Messages:**

| Message | Format | When |
|---------|--------|------|
| Resize | `{"type":"resize","cols":N,"rows":M}` | After `ready`, on terminal resize |
| Input | raw string/bytes | User keystroke (anytime after `ready`) |
| Liveness probe | `{"type":"ping"}` (text) | Every 5 s while READY; answered `{"type":"pong"}` and never forwarded into the PTY (issue #83) |

Both heartbeat types are control traffic: clients MUST whitelist `ping`/`pong` in `parseTTYControlMessage` — anything that parser rejects is painted into the terminal as literal text — and MUST stamp `lastDataAt` from them without rendering.

### 5.8 Implementation Checklist

When implementing or modifying terminal connection code, verify:

- [ ] `focusTerminalIfPossible()` checks connection state before focusing
- [ ] WebSocket handshake timeout (5s) is implemented
- [ ] `ready` message triggers resize BEFORE focus
- [ ] Live instance switch preserves inactive session attachments
- [ ] Dialog close delays focus until connection is ready
- [ ] Window focus event respects connection state
- [ ] No `status === 'running'` equality test gates terminal I/O — use the live/pending/terminal buckets (§5.3); `starting` must not paint a stopped terminal
- [ ] A pending instance reaches a live transport without user action (`reconcileTerminalSessions()` promotion, §5.3)
- [ ] Liveness rides on heartbeat traffic, never on the absence of program output: `hasLiveTTYConnection()` rejects a READY+OPEN socket whose last inbound frame is older than 30 s, `ping`/`pong` are whitelisted control types that never paint, every reconnect-from-stale path (poll arm, watchdog, `reconnectRunningTerminalSessions`) routes through `reconnectStaleTTY()` — never a bare `connectTTY()` on a dead-but-OPEN socket — the watchdog interval is cleared by BOTH `disconnectTTY` and `onclose` so no stale or stacked watchdog survives a reconnect, and the INPUT gate answers "is this live?" the same way the transport does: `term.onData`'s socket arm in BOTH session factories gates on the heartbeat stamp, `kinds/pty.js` reaching the predicate through the `window.isTTYHeartbeatStale` export, because a transport that says "dead" while the input path still says "OPEN" is how the keystroke got swallowed in the first place (issue #83)
- [ ] `beforeunload` handler triggers browser confirmation on any page close/refresh/navigation

### 5.9 Terminal Query Response Filtering

#### Background & Problem Statement

When xterm.js receives terminal query sequences (e.g., `ESC[c` for Device Attributes), it generates responses (e.g., `ESC[?1;2c`) and sends them via the `term.onData()` callback. These responses are intended to be forwarded to the PTY, which then interprets them.

However, in certain scenarios, these responses may:
1. Be displayed as garbage text in the terminal
2. Confuse shell programs (zsh, bash) that receive unexpected input
3. Appear as split sequences due to data fragmentation

#### Observed Behavior

After a TUI program (like `opencode` CLI) exits and returns to the shell prompt:
- The shell may send terminal capability queries
- xterm.js responds to these queries
- The responses are sent to PTY via `term.onData()`
- The shell displays these responses as text: `;1R`, `rgb:0b0b/1010/2020`, `?2027;0$y`

#### Root Cause Analysis

```
┌─────────────────────────────────────────────────────────────────────┐
│                     Data Flow Diagram                               │
├─────────────────────────────────────────────────────────────────────┤
│                                                                     │
│  [Shell in PTY]                                                     │
│       │                                                             │
│       │ sends query: ESC[c (Device Attributes)                     │
│       ▼                                                             │
│  [PTY stdout] ──► [WebSocket] ──► [xterm.js term.write()]           │
│                                           │                         │
│                                           │ xterm.js generates      │
│                                           │ response: ESC[?1;2c    │
│                                           ▼                         │
│                                    [term.onData()]                  │
│                                           │                         │
│                                           │ forwarded back          │
│                                           ▼                         │
│  [Shell in PTY] ◄── [WebSocket] ◄── [SendInput]                    │
│       │                                                             │
│       │ shell receives unexpected input                             │
│       ▼                                                             │
│  [Displayed as garbage text]                                        │
│                                                                     │
└─────────────────────────────────────────────────────────────────────┘
```

The issue occurs because:
1. Shell sends terminal query to check capabilities (normal behavior)
2. xterm.js receives query and generates response
3. Response is forwarded back to PTY via `term.onData()` → `SendInput()`
4. Shell receives response as keyboard input and displays it

#### Current Mitigation

The frontend implements a response filter in `term.onData()`:

```javascript
term.onData(data => {
    // Filter out terminal query responses
    if (isTerminalQueryResponse(data)) {
        console.debug('Filtered terminal response:', data.length, 'bytes');
        return;
    }
    // ... forward to WebSocket
});
```

The `isTerminalQueryResponse()` function detects only complete, case-sensitive responses with an ESC prefix: CPR, DA, DECRPM, OSC colour reports and DECRPSS. Plain text and bare fragments such as `11R`, `1;2c`, `rgb:...` and `?2027;0$y` are preserved. OSC title input, DCS requests and lowercase `r` sequences such as DECSTBM are not responses and pass through.

Output sanitization follows the same boundary: response-shaped text without ESC is preserved because readline can emit indistinguishable fragments and ordinary content can have the same bytes. OSC responses must carry BEL or ST. Separately, output sanitization strips `ESC[?1007h` (DECSET alternate scroll mode) so wheel events are not translated into Up/Down key input when returning to shell contexts.

#### Known Limitations & Risks

**⚠️ This implementation has limitations documented in `docs/TERMINAL_FILTER_REVIEW.md`:**

1. **Cannot distinguish identical bytes**: A user paste that is byte-for-byte a complete automatic response can still be filtered; public `term.onData()` exposes no source metadata.

2. **Chunk boundaries**: A response split across separate `onData` chunks is not reassembled by the input predicate. Output filtering is also chunk-local: an OSC response split before BEL/ST is deliberately preserved in full across both writes rather than partially removed or buffered, a trade-off accepted to stop ordinary-text loss.

3. **Automatic response policy is unchanged**: Complete automatic responses are still dropped, even when a program might be waiting for one. Issue #163 does not settle that independent protocol question.

4. **Incomplete coverage**: Some terminal response types are not explicitly handled.

5. **Architecture consideration**: The filter is placed in the input path (`term.onData`), which handles user keystrokes. See the review document for detailed analysis of input vs output path considerations.

#### Future Considerations

If issues arise with the current filtering approach:
1. Refer to `docs/TERMINAL_FILTER_REVIEW.md` for detailed analysis.
2. Do not reintroduce bare response-shaped matching on output; investigate source-aware response handling instead.
3. Update `docs/TERMINAL_IO_ANALYSIS.md` with any new findings.

#### Related Documents

- `docs/TERMINAL_FILTER_REVIEW.md` - Detailed review of current implementation
- `docs/TERMINAL_IO_ANALYSIS.md` - Terminal I/O architecture and filtering
- `docs/TERMINAL_TEST_CASES.md` - Test cases for terminal behavior

### 5.10 Browser Output Consumption and Bounded Batching

The output path is a byte stream, not a sequence of terminal-screen frames:

```text
PTY → redaction → in-memory ring → live subscriber / cursor replay
    → one persistent per-connection deflate-raw stream → WS BINARY frames
    → browser feed ledger + backlog accounting
    → one DecompressionStream reader → quiet/bounded batcher
    → one serial awaited term.write chain → xterm.js parser and renderer
```

Replay reads the same ring and then joins the same compressed delivery and
browser-consumption path; it does not become a second terminal-state snapshot.
`pumpTTYDecompressor` batches only inside the browser. The server's ring,
subscriber, replay window, frame schema, deflate format, sync offsets and
logical dropped-byte accounting are unchanged.

**Why fullscreen exit creates a flood.** A fullscreen TUI commonly owns an
alternate screen. On exit it leaves that screen, returns to the main screen and
writes back a transcript so the user retains the history. That operation can
emit tens of thousands of lines in a short burst, while PTY reads, live queue
entries, deflate flush segments and inflate reads all preserve their own much
smaller chunk boundaries. Before issue #154 Track A, every inflate-read chunk
waited for its own xterm write callback. Network delivery could therefore be
complete while thousands of small JavaScript/xterm parse-and-render turns were
still serialized in front of the shell marker. A native terminal usually parses
the incoming byte stream through its own buffered native loop and batches visual
updates; the Web path additionally pays per-write JavaScript scheduling and
xterm parser/scrollback work, so the same bytes can have a much longer visible
tail even though the PTY and network are already done.

The browser pump preserves these invariants:

- **One ordered reader.** At most one `reader.read()` is in flight on the
  persistent inflate stream. Quiet detection observes that same promise; it
  never starts a second read, cancels the read or reorders its result.
- **Original-chunk records survive merging.** Decode with
  `TextDecoder(stream:true)` and `sanitizeTerminalOutput()` remain chunk-local.
  A batch concatenates only sanitized text and keeps ordered original records
  for inflated byte length plus feed-time replay/live/sync identity. After the
  xterm callback and a generation check, cursor, `frameLedger`, closing-sync
  and backlog accounting run once per original record, not once per merged
  write. Empty-after-sanitize records are accounted without an xterm write.
- **Bounded cuts, without a fixed small-message delay.** A zero-delay macrotask
  stall checkpoint quiet-flushes only if the current read is still pending.
  Sustained reads instead accumulate until 65,536 inflated bytes or a 50 ms
  batch-age ceiling measured from the first chunk. The byte threshold is
  checked between reads, so the final appended chunk may cross it; it is not a
  character-count limit on `term.write`.
- **Serial backpressure plus an in-flight gate.** There is only one xterm write
  chain. Ordinary quiet/size/age cuts enqueue while that chain is idle and do
  not make the read loop await the callback. While the chain is busy, reads can
  fill the current batch, but a batch at a cut threshold stops further reads
  until the chain drains; steady-state batches therefore cannot accumulate
  without bound behind a callback. Sync boundaries, end-of-stream and fatal
  drains remain hard boundaries that await the chain.
- **Explicit flush versus discard.** Start/closing sync first flushes the
  pre-sync batch and starts a separate post-sync batch without changing sync's
  absolute-offset event order. `r.done` flushes the tail and awaits the chain.
  The first inflate read/write failure drains and accounts the healthy prefix
  of the current generation on that chain before the visible reset; later
  failures join the same drain. Overflow, reset, reconnect and teardown instead
  bump the generation fence first and discard old pending text. Late timers and
  callbacks from a fenced generation can neither paint nor advance accounting.
- **The memory bound includes every pending batch.** `ttyBacklogBytes` still
  covers pending-decode wire bytes plus all not-yet-accounted pending-write
  inflated bytes, whether a batch is awaiting submission or an xterm callback.
  The 2,000,000-byte guard and its reset/tail-reconnect behavior are unchanged.

## 6. Security model (single-user, dual-layer)

myworktree implements a **dual-layer authentication architecture** backed by one dynamic token authority **per daemon process**. `app.New` mints a random 64-lowercase-hex `daemonID`, initializes only `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json`, and binds `authn.ProcessConfigLoader(daemonID)` to `Server.authRev`. Without explicit `--auth`, startup inherits the legacy global `auth.json` token, generating and persisting it first when empty; the resolved value is copied into the process file. Main, dsh and the current process's Portal consume only that process authority after initialization, never a runtime global fallback. `--auth` supplies only this process's initial client token without changing the global file, while `--opencode-auth` is a separate upstream-only credential.

**Layer 1 — Portal (public-facing)**:
- A successful explicit dashboard login plants two HttpOnly signed lease Cookies for the current holder: `mw_portal_<daemonID>_lease` (purpose `portal`) and `mw_main_<daemonID>_lease` (purpose `main`). Each is `SameSite=Lax`, `Path=/`, `Secure` on HTTPS, with `Max-Age=86400` at mint and a best-effort matching-Path deletion of legacy `mw_token` (each issuer emits the idempotent clear, so the deletion header may appear twice). Neither cookie carries the master token, and the legacy cookie is not accepted as a session.
- The self main lease is minted by the narrow `portal.Config.IssueSelfMainLease` callback, wired by `app.Server.portalConfig` directly to that `Server`'s existing `authIssueMainLease`. Its audience is fixed to the serving holder `Server`'s `daemonID` and its key is the verified holder master token — never chosen from a registry row, `open_port` or browser input. A portal-purpose lease alone still cannot authenticate main or dsh; self Open is authorized by the main gate's ordinary main-lease check, not by registry rows or a relaxed gate.
- Double-submit cookie CSRF protection remains on `/api/auth` and `/api/logout`; CSRF tokens are single-use with a 5-minute TTL and IP rate limiting (1 request/s for `/api/csrf-token`).
- The holder's Portal lease has a 24-hour **sliding** expiration, renewed only after successful Cookie authentication; that renewal re-mints **only** the portal lease and never slides or re-plants the self main lease. Main/dsh leases remain fixed for 24 hours from their own mint and expire or revoke independently of Portal renewal. Portal login mints no dsh lease: for non-loopback peers, dsh keeps its existing valid main lease → one-shot dsh-purpose lease bootstrap when the iframe loads.
- `POST /api/auth` is rate-limited per IP (20 attempts/min). A confirmed empty token keeps its existing `400` response, wrong token `401`, CSRF failure `403`, protected routes `401`, and an unreadable token configuration `503`; none of these states falls back to a startup token or opens access, and failed `/api/auth` responses emit no `Set-Cookie` lease. A self-main mint failure never changes the `200 {"status":"ok"}` response or blocks the portal lease; when the callback returns `false` (even if it logs nothing itself), `handleAuth` logs one static token-free warning (`[portal] warning: self main lease not issued`). The `IssueSelfMainLease` contract forbids implementations from logging, persisting, echoing or otherwise exposing `masterToken` or the minted lease.
- `GET /` serves the dashboard with strict CSP headers (hash-based inline script/style whitelist). Open links are ordinary target-daemon URLs with no token, lease, handoff or automatic SSO; self reuses the holder main lease established at Portal login while external targets authenticate independently.

**Layer 2 — Instance (main/dsh client gates)**:
- Non-loopback client authentication uses the current token from this daemon's process file only. An explicit `--auth` initializes that file but does not override later hot reloads, and the opencode upstream credential cannot authenticate a client. IPv6 loopback handling remains explicitly disabled.
- Loopback requests retain the existing trust model and skip token/origin validation. This includes a same-host reverse proxy whose connection still arrives with a loopback `RemoteAddr`; `X-Forwarded-For` does not reclassify that trust decision. Portal's separate XFF use for CSRF/login rate limiting is unchanged.
- A confirmed empty master token fails closed for every new non-loopback session: main API `401` and browser navigation `302` to `/login`, main `POST /login` `400`, dsh `RequireToken=true` `401`, Portal protected routes `401` and Portal `POST /api/auth` `400`. A non-empty master's wrong token remains `401`; a process-file read/parse/type/permission failure returns `503` at each gate. Empty or unknown token state never mints a lease.
- `validateSecurity` refuses a non-loopback start when the initial process token is empty or unreadable. Loopback may start, but the same fail-closed rules apply to any non-loopback entry. Existing `401`/`429`/`403`/`400`/`503` distinctions remain and no `WWW-Authenticate` challenge is added.
- Origin/Host checking and rate limiting on unauthorized non-loopback attempts remain. Cookie-authenticated state-changing requests with a cross-site `Origin` are rejected with `403` before mutation.
- Optional built-in HTTPS is available via `--tls-cert/--tls-key`.
- Redaction is applied on each PTY chunk *before* it lands in the in-memory ring buffer or is broadcast to live subscribers (e.g. `sk-...` masked). The replayed/streamed bytes never contain the raw secret.

**Proxy authentication bypass (planned)**: The planned Portal reverse proxy (`/s/<repo-hash>/`) will forward requests to instances via `127.0.0.1` (loopback), so instances automatically skip auth. **Currently not yet implemented** — dashboard links connect to instance ports directly.

**Tailscale**: WireGuard tunnel provides network-layer encryption. ~~Portal holder automatically manages `tailscale serve` for HTTPS domain access (`https://<machine>.ts.net`) with Let's Encrypt certificates.~~ **Currently disabled** — tailscale CLI `serve` command on macOS returns success but does not actually configure the proxy. The `tailscaleServeLoop` goroutine and related `cleanupStaleTailscaleServe()` call are removed from the production code path. Users can still securely access Portal via Tailscale IP (`http://100.x.x.x:12345`) over the WireGuard tunnel.

### CLI Flags & Configuration

| Flag / Command | Description |
|---------------|-------------|
| `--portal-port <int>` | Portal claim target port (default: 12345; 0 = disable Portal registration/listener only, not process-token initialization) |
| `--auth <token>` | This process's initial client token, saved only to its own process file; explicit empty is distinct from omitted |
| `--opencode-auth <token>` | Opencode upstream process credential only; omitted/empty generates an independent in-memory random value and never enters a client token file or gate |
| `mw config get-auth --instance <daemonID>` | Read the target process token with masked output by default |
| `mw config get-auth --instance <daemonID> --reveal` | Explicitly print the complete target token |
| `mw config set-auth --instance <daemonID>` | Set only the target token with hidden input and confirmation |
| `mw config regen --instance <daemonID>` | Regenerate only the target token and explicitly print the new value |
| `mw config clear-auth --instance <daemonID>` | Atomically retain the target file with valid `{"auth_token":""}` JSON; do not delete it |

All five config forms require exactly one valid 64-lowercase-hex `--instance`; a missing, repeated or malformed value is a usage error, never an implicit selection of the current repo or sole daemon. Writes affect only the named process file and its remote generation/connections; other daemon files and legacy global `auth.json` remain unchanged. `get-auth`/`regen` read the existing target first (missing/corrupt target is an error and creates nothing); `set-auth`/`clear-auth` write only the named target, creating it when absent. Interactive `mw config` may help the operator choose an explicit target but cannot guess one.

**Credential initialization and exposure.** Without `--auth`, startup inherits the legacy global `auth.json` client token, generating and persisting a random 32-character hex global value first when empty; explicit `--auth` uses its value verbatim, including empty, without changing the global file. The opencode credential has an independent random default, exists only in memory/upstream process state, and is never derived from or written to the client store. The resolved client token initializes the current process file. Daemon and Portal startup output prints it from the authn center; `mw config get-auth --instance <daemonID> --reveal` remains available as an explicit local query. Both explicit credential flags expose values through argv to same-host observers; they exist for compatibility/automation, while normal client-token changes should use hidden-input `set-auth --instance`. Custom tokens must remain high-entropy because a captured signed lease permits offline HMAC guesses of a weak master token.

**`mw start` argument dispatch.** The CLI strips the `start` subcommand before parsing startup flags, so `mw start <flags>` and bare `mw <flags>` produce equivalent startup configuration. Additional positional arguments are an error rather than silently ignored flags.

### 6.1 Hot reload, revocation, and connection bounds

- **One authority and generation per process.** `internal/authn` keeps the last successfully loaded raw token and `authGen` for one daemonID. Successful loads compare the **raw string exactly** (no trim/case folding); token emptiness separately retains the existing `TrimSpace` rule. A successful value change, including non-empty ↔ empty, increments only that daemon's generation. Its single background poller samples `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json` every **1 second**; main-site request refresh and Portal's existing low-frequency synchronization feed the same authority, while dsh proxy requests read its in-memory snapshot rather than adding per-request file I/O. No loader reads legacy global `auth.json` or another daemon's file.
- **Read failure is not revocation or self-repair.** A missing/damaged file, over-permissive directory/file, symlink/non-regular target or other read/parse failure keeps the last successful token and generation, so existing remote connections continue. New gated main-site requests and `POST /login` answer `503`; dsh/Portal also answer `503` and never mint from a last-known-good token after observing the failure. Unlike the legacy global loader, a missing process file is an error, not a successful empty configuration, and runtime never recreates or chmods it.
- **Atomic registration.** Every authenticated non-loopback main-site/proxied data connection that participates in revocation registers at the generation just checked; Portal does not gain a long-connection registry. Registration and generation comparison share one synchronization domain, so a stale generation cannot survive a concurrent revocation. Unregistration is symmetric; revocation callbacks are idempotent, non-blocking and run outside the authority lock. Loopback passthrough is not registered.
- **TTY and SSE delivery.** TTY arms the existing per-write timeout **after Upgrade and before `ready`**, then re-arms it for every write, including every replay chunk and heartbeat/output sequence (default 15 s, tunable through the existing `MYWORKTREE_TTY_WRITE_TIMEOUT_MS`). Log SSE applies a fixed 15 s `SetWriteDeadline` to each initial, ping, log and authentication write. Once revocation or lease expiry is observed, at most one already-in-flight ordinary write may finish before termination. Healthy writable TTY peers get best-effort `4401 authentication revoked` or `4401 authentication expired`; healthy log-SSE peers get best-effort `event: auth_expired` with fixed non-sensitive data. A stalled peer can instead observe a write timeout or abnormal close. The pre-Upgrade handshake is outside the established-connection delivery bound.
- **Proxy teardown, not instance teardown.** Opencode and dsh ordinary streams, hijacked WebSockets and dsh `muxBridge` connections close both the browser/downstream and upstream data paths on revocation or lease expiry. The dsh bridge uses its existing idempotent close/EOF path rather than inventing an authentication frame. These paths do not call instance Stop/Delete, close the per-instance proxy listener, signal the opencode/dsh process, or mark the instance failed. Upstream opencode Basic Auth and dsh `dsh-auth-*` relay mint/cache/invalidate rules are not rotated by myworktree reauthentication.
- **Browser recovery.** `4401`, `auth_expired` and API `401` enter the sticky authentication-expired path, close existing PTY transports and suppress new dialing/reconnects, including hidden sessions; an independent `429` does not actively tear down authorized transports. After re-login, a full page/iframe reload creates new connections to the same instance and listener, preserving its server-side history without spawning a second instance. Unsubmitted browser state is not preserved, and process survival alone does not establish whether an upstream Agent task continued.

### 6.2 Per-daemon signed browser leases

- **Lease primitive.** A lease encodes version, `purpose` (`main`, `dsh` or `portal`), per-process random `instance_id` audience and absolute expiry, with HMAC-SHA256 covering all fields and keyed by the current raw master token. Empty tokens cannot mint or verify leases; wrong purpose/audience, tampering, expiry, token rotation and daemon restart all invalidate a lease. This is stateless verification, not a server-side session table.
- **Cookie names and lifetimes.** Browser sessions use only `mw_main_<daemonID>_lease`, `mw_dsh_<daemonID>_lease` and `mw_portal_<daemonID>_lease` (`HttpOnly`, `SameSite=Lax`, `Path=/`, `Secure` on HTTPS, remaining-lifetime `Max-Age`). Main and dsh leases are fixed at 24 hours and ordinary requests never slide them; Portal's current-holder lease slides to 24 hours after each successful Cookie authentication. Issuance also makes a best-effort, matching-Path deletion of legacy `mw_token`; an old browser holding only `mw_token` must log in again.
- **Server-enforced expiry.** Cookie-authenticated connections retain the verified lease expiry in the connection registry. A per-connection server timer rechecks that expiry with the same clock before disconnecting, and unregistration stops the timer. Expiry uses the same idempotent teardown as revocation but does not increment `authGen` or affect other still-valid leases. Master-token API connections have no lease expiry and remain bounded by token revocation.
- **Host-wide Cookie jar, purpose isolation, and residual replay risk.** Cookies are shared by **host, not port**. A main/dsh/portal Cookie can therefore be sent to another origin on the same host, and a malicious HTTP service on another port can receive and replay that bearer lease to its original daemon. Per-daemon names prevent same-purpose overwrites, while purpose + audience verification prevents a Cookie presented to another port or daemon from authenticating; they do **not** provide cross-port confidentiality. Changing ports or sharing one host through an ordinary path reverse proxy does not remove this risk; stronger isolation requires separate hostnames or an equivalent deployment boundary. Opencode and dsh Directors additionally strip `token`, `mw_lease` and every `mw_` Cookie before forwarding upstream.
- **Cross-origin dsh bootstrap.** With a valid remote main lease, the dsh info response mints a one-shot dsh-purpose `mw_lease` with the **same daemon audience and exact main-lease expiry**. The dsh gate verifies it, plants the current daemon's dsh Cookie with the remaining lifetime and redirects to a URL without either query credential. Without a valid main lease (or with an empty/unknown token), the remote `iframe_src` is empty; it never falls back to a master-token URL. A loopback peer request (`isLoopbackRequest` on `RemoteAddr`, never `X-Forwarded-For` — IPv4 `127/8` for real TCP peers) instead receives the credential-free proxy `iframe_src` without needing a main lease, even when `RequireToken=true`: this matches main `withAuth`'s loopback predicate and is narrower than the proxy's own `loopbackClient` (which also accepts IPv6 loopback, so IPv6 loopback peers stay on the main-lease bootstrap). Loopback, ungated src behavior is unchanged.
- **Portal purpose stays isolated; external daemons stay independent.** A portal-purpose lease authenticates only the current holder's dashboard and is never accepted as a main or dsh session. Explicit Portal login additionally establishes the holder daemon's own fixed-24h main lease so self Open needs only one login; Portal never validates other daemons' tokens, signs their leases, or acts as cross-daemon SSO or a reverse proxy. Portal holder migration or daemon restart requires a fresh Portal login at the current audience; a new holder's login plants only that new holder's own portal and main leases. Portal logout clears legacy `mw_token` and only its own current portal lease — it does **not** clear the self main lease or any main/dsh/other-daemon Cookie, revoke generations or actively disconnect transports, so a main session established at Portal login survives Portal logout within its own expiry/revocation bounds. Portal has no long-connection registry, and a previously issued stateless Portal lease can remain replayable after logout until it expires.
- **Multi-tab, bookmarks, and bounded growth.** A saved explicit `?token=` URL can exchange a still-valid master token for a new lease at its target daemon; after bootstrap the browser removes the address-bar token and subsequent same-origin API/WS/SSE traffic uses the lease Cookie. A new same-daemon login replaces that purpose's Cookie for all tabs, while already-established connections retain their original expiry. Different daemons no longer overwrite one another's same-purpose Cookie. Each daemon contributes at most main/dsh/portal three lease Cookies; old-audience entries age out by `Max-Age`, and frequent restarts can cause browser-jar eviction and re-login without creating server-side session state.
- **Cross-site protections remain.** Main-site Cookie authentication continues to rely on `SameSite=Lax` plus the existing same-origin-host `Origin` check, so a cross-site Cookie-authenticated POST is rejected before mutation. Subject to that existing Origin gate, this does not remove the explicit master-token bookmark exchange on a qualifying top-level GET; `Sec-Fetch-Site` is not an allowlist. Portal retains its separate double-submit CSRF mechanism.
- **Startup banner.** The daemon and Portal access banners print the current process master token as `Remote access token: <token>`, using the authn-center snapshot and the Portal's existing `ClientToken` bridge respectively. Empty or unavailable tokens omit the Portal token line. Outside these deliberate startup lines, no token or lease value belongs in logs, close reasons, SSE data or error responses.

### 6.3 Process-token lifecycle, upgrade, and sandbox boundaries

- **Graceful shutdown order.** Shutdown must stop new main/Portal/dsh requests, stop and join the token poller and every other loader consumer, and wait at most the existing **5 seconds** for ordinary in-flight HTTP requests. Established TTY/SSE/WebSocket and other long connections are closed through the existing listener/connection teardown path and are not awaited for natural termination. Only after ordinary shutdown succeeds and all loader consumers have exited may the daemon delete its own token file. A timeout or any shutdown error retains the 0600 file and logs a token-free, local-path-free warning; premature deletion would otherwise create avoidable `503` responses. Crash leftovers and other daemons' files are never automatically removed.
- **Restart and revocation scope.** A restart mints a new daemonID and, absent explicit `--auth`, inherits the global token again. Even when the master token stays the same, old leases fail because their audience changed. A successful rotation revokes only the target daemon's old token/leases and remote transports; instance processes and per-instance listeners survive and other daemons are untouched. `--portal-port 0` disables Portal registration/listening only and does not alter token initialization, reload, rotation or shutdown ownership.
- **Upgrade and OS-user boundary.** Stop old daemons and old Portal holders before starting the new version; mixed old/new authentication domains are not compatibility guarantees. Upgrades inherit the existing legacy global token by default, generating and persisting it when empty, but never automatically clear or delete it. Explicit `--auth` and instance-targeted config writes leave the global file unchanged. Per-process files keep explicit token overrides independent across daemons but are not a sandbox against a malicious process running as the same OS user.
- **Sandbox authentication.** Runtime probes use an independent worktree, binary, configuration root, fixed non-production ports and log directory. They never read, generate, rotate, clear or delete real user token files and never run instance-targeted config commands against production. Fake tokens stay in the temporary configuration root and never enter argv, logs, screenshots, test failure output or evidence. The default remains one sandbox daemon; an issue-specific two-daemon matrix is allowed only when its owner, both configuration roots/binaries/ports, logs and cleanup commands are explicitly registered. Clean up only task-owned resources and confirm ports/processes are released.

### 6.4 Portal process-scope data flow and threat model

- **Registry → typed response.** `listHandler` sets `Cache-Control: no-store` before `withAuth` or any early return, covering 200, 401, token-unavailable 503 and duplicate-holder 503. Static error bodies contain no registration name/detail. The handler then parses local registry input and serializes `listSelfRow` / `listExternalRow`, never a registry map. Self has exactly `scope`, `repo_name`, `open_port`, `instance_id`, `pid`, `repo_hash`, `started_at`, `path`, `alive`; external has exactly `scope`, `repo_name`, `open_port`. Withheld fields are absent, not null/empty/masked, and raw `port`, `host`, token, lease and authentication state are never external fields.
- **Server-side minimization is the boundary.** Only name, scope and entry port are shared external metadata; `open_port` appears in the resulting URL and is not claimed secret. CSS hiding is not data protection. Portal does not read other daemons' token files, perform token-verification RPCs or issue their leases. The target daemon remains the final authorizer: for self it verifies the ordinary holder main lease planted at Portal login (registry rows are never authorization evidence); for external it applies its own main gate unchanged.
- **Strict parse, dedup, filename order.** Bad JSON, invalid/missing content ID, blank repo name, present non-integer port, or non-integer PID skips a row. A present port that Go's `json.Unmarshal` cannot decode into `int` — outside the Go `int` range or written with an exponent/fraction (`1e3`, `40001.0`) — is a type error and skips the row; a missing port, or an integer within `int` range but out of entry range (`0`, negative, `>65535`), keeps the row with no entry. Missing/null PID is dead. Content IDs are deduplicated across all parsed filenames before filename checks: duplicate external rows are all dropped, duplicate holder IDs return one static no-store 503, and a unique ID whose filename is not `<instance_id>.json` is dropped. No multi-self or alternate self is allowed.
- **Liveness ≠ entry reachability.** `open_port` requires a registered port in 1..65535, live PID and one successful TCP dial. Self `alive` is PID-only and stale self rows retain all details; failed TCP can therefore coexist with `alive=true, open_port=0`. External omits `alive`, and dead external rows remain name-only with `open_port=0`. Dead PIDs and invalid/missing ports do not dial; every other row costs at most one dial.
- **Bounded probing.** The existing one-second `tcpProbeTimeout` and serial list loop are retained. N parsed, unique, filename-valid rows have an N×1-second worst-case probe bound. There is no extra probe for alive, no second timeout system, and the list path itself never unlinks registry entries.
- **Background registry cleanup.** Every Portal-enabled daemon sweeps the registry every `cleanupInterval` (5 minutes) and delegates each foreign file solely to `decideRegistrationCleanup`: dead PID → remove `pid-exited`; legacy/missing/unparseable heartbeat → keep; fresh heartbeat (≤ `registrationLease` = 10 min) → keep regardless of TCP. Once a heartbeat is expired, a PID-reuse gate queries the current process start time (`processStartTime` via a fresh `gopsutil` handle's `CreateTime`): on an unstepped wall clock, a start strictly after `heartbeat_at` + `pidReuseStartTolerance` (10 s, covering RFC3339 second truncation and OS start rounding) and not after `now` (backward clock-step guard) identifies the PID as recycled rather than the heartbeat writer, removing the file with `reason=pid-reused` **before** any TCP dial so a reused PID plus a rebound persisted port cannot keep it (and its duplicate `/api/list` external row) forever (issue #171). A large forward wall-clock step (which can also shift Linux's btime-derived start time) can cause a false-positive removal here — the same risk class as cell 5, extended to TCP-reachable rows — healed only by the owner's next successful heartbeat within one interval if its writes succeed. Lookup errors, starts within tolerance or future-dated starts fall through to the unchanged #131 cells 4/5 (`Port <= 0` keep, TCP reachable keep, TCP unreachable `lease-expired-tcp-unreachable`); `/api/list` `alive`/`open_port` semantics above are unchanged.
- **Two dashboard row types.** Self retains path, identity, start time and alive display. External renders fixed details-not-shared placeholders and independent-authentication guidance from `textContent`; it never claims token mismatch and never reads self-only fields. An unknown scope takes the external safe branch.
- **Login-page project hint (pre-auth, own label only).** The Portal login card (`GET /`) renders `This Portal belongs to <masked project>.` and the main daemon login page (`GET /login`) renders `Currently signing in to project <masked project>.`. The label is the serving holder's `RepoName` / the daemon's own worktree basename passed through `redact.ProjectLabel` (≥9 runes: first/last 3; 5–8: first/last 1; ≤4 or empty: `***`; Unicode counted in runes) and HTML-escaped. It intentionally exposes only a partial project label for human recognition on long-running daemons; it never includes a full project name, daemonID, PID, path, hash, token, copy helper, `get-auth` command or another daemon's details, and it is not an authentication input. The former `Enter your auth token to continue` subtitle is removed from both pages. Both pages set `Cache-Control: no-store` so a holder migration or daemon restart cannot leave a cached identity; protected-route 401/503 bodies and Portal `/api/*` responses remain unchanged and detail-free.
- **Open is not a credential channel.** The page uses only `window.location.protocol`, `window.location.hostname` and numeric `open_port` to form a fixed `/` URL, with no query, fragment, token, lease, handoff, postMessage or SSO. `_blank` links carry `noopener noreferrer` and `no-referrer`. Registry host/URL input cannot choose an arbitrary destination. **Self** is the sole exception to target-on-demand login: the browser already holds the holder daemon's main lease from Portal login, so the target main gate's ordinary main-lease verification passes directly while that lease is valid; otherwise the main site still shows its own login. **External** targets are unchanged and show their own login unless their own valid main lease already exists in the browser; an external target with its own valid main lease opens directly. Portal neither reads nor verifies external tokens and never signs external leases.
- **Holder migration and Cookie/logout boundary.** A→B migration makes A's Portal lease fail B's audience check; B requires B's token and fresh login, self is recomputed solely from B's content ID, and B's login plants only B's own portal and main leases. Per-daemon names plus purpose/audience allow same-host Cookie coexistence without cross-daemon authentication, but do not remove the host-wide replay risk in §6.2. Logout clears only the current holder's Portal lease and legacy `mw_token`, never any daemon's main/dsh Cookie (so the self main session survives Portal logout), another daemon's Portal Cookie or any token generation. `-portal-port 0` writes no registration and is therefore invisible to other Portal lists; `/s/` reverse proxying remains unimplemented.

## 7. MCP extensibility
- Core managers (worktree/instance) are transport-agnostic.
- `internal/mcp` exposes tool names; server dispatch maps tool calls to existing core managers without rewriting core.

## 8. opencode-web integration

myworktree can host `opencode serve` processes as managed instances, embedding opencode's official web UI via reverse proxy instead of the PTY + xterm.js path.

```
Browser (iframe src = /__opencode/<id>/ — full-page SPA root)
  │ GET /__opencode/<id>/
  ▼
myworktree mux (withAuth + Token/Cookie)
  │ Strip /__opencode → ReverseProxy → inject Basic auth
  │   + default x-opencode-directory=<worktree> header for directory-less GET/HEAD API
  │   + classify request directory vs instance worktree → in/out-of-scope
  │   + rewrite HTML (assets re-route, <base> + injected script, CSP hash)
  ▼
opencode serve (127.0.0.1:<port>)
  │ serve opencode SPA → router matches HomeRoute (full page)
  ▼
opencode web app (SolidJS, rendered in iframe — single-worktree view; cross-worktree switch entries hidden)
```

### Design constraints

- **One process per instance**: each `opencode-web` instance = one independent `opencode serve` process. Multiple instances per worktree supported; each has its own session history, provider state, and plugin context.
- **Command locked**: the command, `--hostname 127.0.0.1`, and `--port 0` are hardcoded in Go (user cannot override via `tags.json`). LAN exposure requires running opencode outside myworktree or as a PTY-backed tag.
- **独立上游凭据（separate upstream credential）**: every opencode-web instance's `OPENCODE_SERVER_PASSWORD` uses the daemon's resolved `opencodeAuthToken`, supplied by `--opencode-auth` or generated independently in memory when omitted/empty. Users cannot disable the upstream password (`buildEnv` always forces it), and the reverse proxy injects Basic Auth with that same **upstream-only** value. It is never the client master token, is not written to a client token file, and does not authenticate main/dsh/Portal clients.
- **Non-security env from tag**: `tag.Env` (e.g., `OPENCODE_EXPERIMENTAL`) is merged into the process environment via `buildEnv`.
- **Coexists with PTY**: existing PTY instances are unchanged. The frontend branches on `instance.kind`: `"pty"` → xterm.js, `"opencode-web"` → iframe.
- **No new dependencies**: proxy implemented with `net/http/httputil.ReverseProxy` (stdlib). No third-party Go packages.
- **单 worktree 视角（single-worktree view）**: the reverse proxy classifies every directory-bearing request against the instance worktree and records out-of-scope drift in an in-memory `ScopeTracker`; an injected script hides cross-worktree switch entries (project switch / add-project / open-project) and normalizes the localStorage server list to a single server. This is防误操作 (accident-prevention), not a hard boundary — the user can still reach other directories, and any such navigation surfaces a persistent warning bar. Full design and decision record in `docs/plans/opencode-native-ui/WORKTREE-ISOLATION.md`.
- **版本门 + 隐藏有效性兜底（version gate + hide-effectiveness）**: the injected hide script targets `1.18.x` DOM anchors. A spawn-time `opencode --version` probe (advisory — never blocks startup), plus in-page DOM-anchor / visibility checks reported via `postMessage` and a CSP-anchor drift flag, surface a persistent "hiding not effective" warning when opencode upgrades break the hiding.

### Threat model & trust boundary (separate client/upstream credentials)

The current security model relies on these assumptions:

- **Loopback isolation**: every `opencode serve` binds `127.0.0.1:<port>` (the invocation is hardcoded in `internal/instance/opencode_web/driver.go` `Spawn`). The upstream HTTP server is not directly reachable from the network.
- **Separate credentials**: `OPENCODE_SERVER_PASSWORD` and the Go proxy's Basic Auth password are the resolved opencode upstream credential, not `ClientAuthToken` and not the process-file master token. Holding a client token grants no direct upstream Basic Auth knowledge; holding the upstream password does not pass the myworktree client gate. Every opencode-web instance in this daemon still shares the daemon's one resolved upstream credential.
- **Unprivileged remote attackers** (LAN/Wi-Fi sniffer, cloud-sync adversary, dotfiles-repo leak, issue tracker / CI log exposure, sibling-vhost XSS, etc.) gain no new external attack surface — they still only reach the proxy through `/__opencode/<id>/*` and must pass the mux. Upstream `127.0.0.1` stays unreachable from off-machine.
- **The real amplification is "in-trust-zone but crossing the loopback boundary"**: any future code path that exposes `127.0.0.1:<opencode-port>` outside the loopback namespace — container with `--net=host` or shared netns, reverse-proxy port forward, debug handler returning host/port for direct connection, MCP tool / worker that talks to upstream without going through the mux, SSH / local-tunnel documentation — turns an upstream credential leak into direct access to this daemon's opencode instances. Client-token rotation does not rotate that independent upstream credential, and upstream credential knowledge is not a client API credential. Such paths must be reviewed against this threat model before introduction.
- **In-memory footprint**: `opencodeAuthToken` lives in the myworktree daemon, in every spawned `opencode serve` process's `cmd.Env` (as `OPENCODE_SERVER_PASSWORD`), and in any goroutine / struct that captures it; it is not persisted to either client token store. Same-user reads of `/proc/<pid>/environ` may expose it. Explicit `--opencode-auth` additionally exposes the value in argv, so hidden/non-argv initialization is preferred for sensitive environments.

### Review checklist (token leak paths)

Every review that touches authentication, proxy, token handling, opencode-web, or portal paths must verify:

1. **Disk**: every `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json` is a regular non-symlink file at `0600` inside a real `0700` `auth/` directory; Load never repairs it, Save is atomic, and no client gate reads legacy global `auth.json` at request time. Startup may inherit the global token into a new process file, which is distinct from a runtime fallback. Non-auth global settings such as `log_buffer_bytes` may still use the legacy file.
2. **Logs**: daemon and Portal startup banners intentionally print the current process client token. Access logs, reverse-proxy logs and all other log lines must not print client/upstream tokens, any fragment, or a lease.
3. **Process memory**: the client master token is not written to `os/exec.Cmd.Env` of any subprocess. Only the separate opencode upstream credential may appear as `OPENCODE_SERVER_PASSWORD`; it must not be accepted by main/dsh/Portal gates, and explicit credential flags must be reviewed for argv exposure.
4. **Network**: no endpoint outside the `withAuth` mux forwards to `127.0.0.1:<opencode-port>`; each per-daemon lease Cookie's `Secure` / host-only scope / `Path` is correct for the deployment (TLS termination, reverse proxy), and legacy `mw_token` is never issued as a credential. Review the same-host cross-port replay residual rather than claiming Cookie port isolation.
5. **Error responses**: API errors, panic messages, and log lines do not echo the token, local token-file path, account name or `Authorization` header; missing/damaged process files produce `503`, not token-mismatch `401` or automatic repair.
6. **Test data**: tests, mocks, fixtures do not embed real-form tokens; CI logs do not surface them.
7. **Cross-trust-zone candidates**: any new debug handler, MCP tool, worker, container network config, or SSH / local-tunnel documentation that touches `127.0.0.1:<opencode-port>`, the process auth store or `opencodeAuthToken` must be re-evaluated against the threat model above before merge.
8. **iframe URL credential path**: embedded iframe documents must never receive a client or opencode upstream credential in their own URL (`location.search`) — a script inside the embed could read it. A qualifying main-site page navigation may explicitly exchange `?token=` for `mw_main_<daemonID>_lease`, after which the browser removes the address-bar token and same-origin panels use the lease Cookie. Remote dsh uses only a one-shot dsh-purpose `mw_lease` with the same audience/expiry, then redirects to a credential-free URL. Portal `/api/*?token=` remains a stateless master-token API call and does not plant a dashboard Cookie; dashboard login is explicit.
9. **Reverse-proxy credential scrubbing**: every opencode/dsh Director must run the query through `authq.StripToken` (both `token` and `mw_lease`) and call `authq.StripMyworktreeCookies` to remove every `mw_` Cookie while preserving unrelated Cookies. A forgotten path leaks credentials to the upstream subprocess. When adding a proxied route, inspect raw `RawQuery` and Cookie forwarding; do not re-implement stripping locally.

### Related files

- `internal/instance/opencode_web/driver.go` — Kind implementation (`opencode serve` spawn, listening-address scan, health probe, `--version` probe)
- `internal/instance/opencode_web/proxy.go` — reverse proxy + HTML injection (`/__opencode/<id>/*`, `rewriteRootAttrs`, `buildInjectScript`, CSP hash)
- `internal/instance/opencode_web/scope.go` — directory classification + `ScopeTracker`
- `internal/instance/opencode_web/version.go` — version-gate helpers (`parseVersion`, `isSupportedVersion`)
- `internal/app/app.go` — API endpoints `GET /api/instances/opencode?id=<id>` and `GET /api/instances/opencode/scope?id=<id>`
- `internal/ui/static/index.html` + `internal/ui/static/kinds/opencode_web.js` — iframe panel, warning bar, scope polling + hidden-report listener
- `docs/plans/opencode-native-ui/WORKTREE-ISOLATION.md` — full design + decision record

## 9. dsh-web integration

myworktree can host `dsh web` (DeepSeek Harness's headless HTTP server + embedded SPA) as managed instances, embedding the official browser UI via a **per-instance dedicated loopback origin** — unlike opencode-web (`/__opencode/<id>/` same-origin mount), dsh's SPA hardcodes its API base to `location.origin + '/api'` with no override, so a same-origin subpath mount would collide with myworktree's own `/api`. Decision record: `docs/plans/dsh-native-ui/FEASIBILITY.md`; implementation plan: `docs/plans/dsh-native-ui/PLAN.md`.

```
Browser (myworktree UI, main origin)
  └─ iframe src = http://127.0.0.1:<proxyPort>/          ← dedicated loopback origin (local mode)
       │   (remote mode: the SERVER appends one-shot ?mw_lease= with the main
       │    lease's audience/expiry — the proxy validates, sets its per-daemon
       │    dsh lease Cookie, and 302-redirects credential-free)
       ▼
myworktree dsh_web.LoopbackProxy (per-instance net.Listen 127.0.0.1:<free>)
  │ Director: Host = upstream loopback, delete Origin, StripToken + StripMyworktreeCookies
  │ WS Upgrade passthrough (/api/remote.mux; path-generic, no carrier special-case), FlushInterval=-1
  │ POST /api/<namespace>/<method> body → parse RPC envelope → scope Record + session own-attribution
  │   (record-only, never blocks/rewrites); mid-body failure → abort connection
  ▼
dsh web --patch <restrict.yml> --host 127.0.0.1 --port 0 --no-open   (launcher flags first — see PLAN.md §踩坑 11; cmd.Dir = worktree, env inherited)
  │ restrict.yml: storage-json.root → <dataDir>/dsh/<worktreeHash>/storages
  │               directory-picker disabled + insert directory-picker-browse
  │               (host backend only: keeps the directoryPicker service the
  │               api-gateway depends on; no client surface → no "Add workspace…")
  │               client-hmr disabled
  ▼
dsh SPA (rendered in iframe — workspace registry isolated per worktree;
  cross-worktree sessions appear as 未分组: visible, not clickable)
```

### Design constraints

- **One process per instance**: each `dsh-web` instance = one independent `dsh web` subprocess (`--port 0` — dsh fails loud on port conflict, no fallback; `--no-open` — dsh 0.2.x opens the host's default browser on every boot otherwise, which would spawn a stray tab per Start since the SPA is embedded in an iframe; issue #84). Multiple instances per worktree supported; each has its own upstream port and its own proxy listener.
- **Command locked**: the command, `--host 127.0.0.1`, `--port 0`, and `--no-open` are hardcoded in Go; `--host 0.0.0.0` is rejected by dsh itself. Users cannot override via `tags.json`.
- **Shared DSH_HOME, worktree-scoped registry**: env is inherited (`DSH_HOME` shared — credentials/settings/profiles need no re-configuration); the restrict overlay re-states only `storage-json.root` to `<dataDir>/dsh/<gitx.HashPath(worktreePath)>/storages`, so the **workspace registry is isolated per worktree**. Sessions stay shared (`~/.dsh/sessions`) — a terminal-run `dsh` in the same directory sees the same sessions as the web instance; cross-worktree sessions show up in the sidebar's 未分组 group (visible, not clickable). **Cross-process session boundary (upstream dsh issue, see `docs/plans/dsh-native-ui/CROSS-PROCESS-SESSION.md`)**: live session updates are broadcast only inside the WRITER process (no fs.watch / polling), so another process sees a snapshot at open time and never refreshes; and opening an actively-written session from a second process appends a `session/end-seed` marker with `seq = log length` (no lock, no write-before check), which collides with the writer's next append and permanently corrupts the log (`corrupt session log: seq gap in committed region`). This holds with or without myworktree — the embed only inherits the boundary.
- **Workspace bootstrap**: after ready, myworktree directly POSTs the RPC envelope `{type:'client-request', rpcId, method:'workspace/create', payload:{args:{request:{path:<worktree>}}}}` to `POST /api/workspace/create` on the upstream loopback (idempotent adopt; optional `session/create` preseed with `payload.args.request.cwd`). Failure is warn-only. **RPC wire (dsh 0.2.x, verified against the installed 0.2.0-rc.2)**: endpoint segments are `<namespace>/<method>` — the envelope's `method` must equal the URL-path endpoint, posting to bare `/api` still 404s — and every verb's single object argument nests under `payload.args.request` (`@Remote('create') create(request: WorkspaceCreateRequest)` / `SessionCreateRequest` upstream); the 0.1.x dotted names with a flat payload are gone and 404 / carry nothing.
- **防误操作, not a hard boundary**: the `directory-picker` auto-composer row is disabled AND a bare host-backend row is inserted (`@deepseek-ai/dsh-host-directory-picker-browse`) — simply disabling the row would leave the api-gateway pending on the `directoryPicker` service and the whole plugin tree fails to load (verified on dsh 0.1.0-rc.6; see `docs/plans/dsh-native-ui/PLAN.md` §实施踩坑补充 12 — **all four restrict rows still compose correctly on 0.2.0-rc.2**, re-checked with `dsh web --patch <restrict.yml> --dump-config`, and a live instance's `pluginInventory/list` shows `directory-picker-auto` / `dsh-client-hmr` `enabled:false`, `dsh-host-directory-picker-browse` `enabled:true`/`fiberPhase:active` with **no `dsh-client-ui-directory-picker-*` client surface loaded at all**; on 0.2 the composer mounts BOTH the host backend and the client surface, so disabling the composer + inserting the bare backend is now even more correct). The inserted backend provides the service with NO client surface, so the "Add workspace…" entry never renders; the proxy observes `session/create` (`payload.args.request.{cwd,workspaceId}`) / `workspace/create` (`payload.args.request.path`) bodies and records out-of-scope drift in an in-memory `ScopeTracker` (request forwarded unchanged — the user can still create out-of-scope sessions; their sandbox root is the out-of-scope directory and OS-level write limits still apply). A persistent warning bar (myworktree's own DOM, outside the iframe) shows until the user navigates back.
- **Foreign-session activity advisory (single-writer boundary)**: dsh is a single-writer-per-process system — opening an actively-written session from a second process appends an unguarded `session/end-seed` that collides with the writer's next seq and permanently corrupts the log (see `docs/plans/dsh-native-ui/CROSS-PROCESS-SESSION.md`). A daemon-level `SessionWatch` scans `$DSH_HOME/sessions` every 3s; a `session.jsonl.zstd` modified within 90s counts as active, and sessions this daemon itself drives (attributed from write-driving `session/*` RPC bodies through the proxy — `session/prompt`, `session/cancel`, `session/fork`, `session/rename`, `session/selectModel`, `session/attachment`, `session/updateQueue` and the plural-namespaced `subagents/prompt`, ids read from `payload.args.request` — `session/create` response tees, and the workspace-bootstrap preseed; read-only methods like `session/list` deliberately excluded) are subtracted. While foreign-active sessions exist, `/api/instances/dsh/scope` returns `foreign_active_sessions` and the frontend shows a warning bar telling the user to wait before opening them — record-only, nothing is blocked.
- **Upstream browser-session auth bridged at the proxy, gate on top**: dsh 0.2.x carries its own browser-session auth — the ready line's launch token is exchanged for a `dsh-auth-*` cookie — and the per-instance proxy remains its sole credential holder (`upstreamAuth`, `auth.go`). It performs the exchange itself, injects the relay cookie upstream, strips browser-sent `dsh-auth-*`, and never returns an upstream `dsh-auth-*` Set-Cookie to the browser. The myworktree gate on top retains loopback bypass; remotely (`RequireToken=true`), every non-loopback request must present a valid current-daemon dsh lease or the legacy direct-API query master token. Browser bootstrap uses a one-shot `?mw_lease=` derived from the caller's main lease, never a master token. The proxy plants `mw_dsh_<daemonID>_lease` with the same audience and remaining expiry, clears legacy `mw_token` on a best-effort basis, and 302-redirects to a credential-free URL. Same-host Cookies do cross ports, but a main/portal/other-daemon lease fails dsh purpose/audience verification; lack of a valid main lease therefore produces an empty remote `iframe_src`, not a token fallback. Both `token`/`mw_lease` and all `mw_` Cookies are stripped before forwarding upstream. The gate cannot be disabled, and the proxy mirrors the main listener's TLS scheme to avoid mixed content.
- **Version gate**: hard gate at spawn (`dsh --version` core < `0.2.0` → fail-fast); advisory supported range `[0.2.0, 0.3.0)` covers restrict-overlay row-id / RPC-endpoint / ready-line drift, surfaced as a persistent UI warning (`version_supported: false`). **0.1.x is out of support**: 0.2.0 replaced the dotted RPC method names with `<namespace>/<method>` endpoints and nested every verb's single object argument at `payload.args.request`, so the 0.1 wire is not addressable from this driver at all. The remote floor (`minRemoteVersion`) now coincides with the hard gate at `0.2.0` — kept as two constants because they gate different machinery (the remote bridge vs. spawn).
- **Restriction-effectiveness check (L2)**: at spawn the driver runs `dsh web --dump-config --patch <restrict.yml>` (the launcher prints the composed tree including `--patch` overlays, then exits) and verifies the four overlay rows are present with the expected values → `overlay_verified` in the blob. `false` (or a failed dump) is surfaced as the "裁剪失效" (restriction not effective) warning — the config-level equivalent of opencode's DOM-anchor checks; the DOM-anchor L3 stays deferred with the placeholder client plugin.
- **Missing dependency flow**: spawn preflight `exec.LookPath("dsh")`; when missing, the instance fails with a structured error and the frontend offers a three-way dialog: npx launch (`npx --yes @deepseek-ai/dsh@<pin> web …`, `Setpgid` + process-group kill — npx is the dsh parent process), install now (`npm install -g`, then spawn the absolute bin resolved via `npm prefix -g`; two-step confirm in the dialog + a server-side mutex), or cancel (the poll keeps watching and the dialog stays dismissed until the next outcome). Launch mode persists **per worktree** in `<DataDir>/dsh/<worktreeHash>/launch.json` (not per instance — every Start/Restart allocates a fresh instance id).
- **Coexists with PTY / opencode-web**: the frontend branches on `instance.kind`; existing kinds unchanged.
- **No new dependencies**: proxy implemented with `net/http/httputil.ReverseProxy` (stdlib); restrict overlay and version parsing are hand-written (no yaml/semver packages).

### Threat model & trust boundary

- **Loopback isolation (local)**: every `dsh web` binds `127.0.0.1:<port>`; the per-instance proxy binds `127.0.0.1:<free>`. Neither is reachable from the network. The proxy is unauthenticated **only because** it is loopback-only — the same trust model as the main UI's loopback bypass.
- **Lease/token gate (remote)**: when the main listener is non-loopback or TLS, the dsh proxy binds the main listener's host and requires a current-daemon dsh lease, or a direct-API query master token valid until revocation, from every non-loopback client. Missing/stale/wrong-purpose/wrong-audience credentials → `401`; empty dynamic token → `401`; unreadable configuration → `503`. Loopback clients retain the main-UI bypass. This boundary keeps the loopback-reachable dsh — whose own `settings`/`credentials` surface uses the proxy-held `dsh-auth-*` relay — off the LAN.
- **Credential hygiene**: `token` and `mw_lease` are stripped by `authq.StripToken`, and all `mw_` Cookies by `authq.StripMyworktreeCookies`, before forwarding upstream; the dsh subprocess never sees myworktree browser/API credentials.
- **Cross-worktree drift is user-visible, not exploitable**: out-of-scope sessions are recorded and warned about, never blocked — matching the opencode-web philosophy. The dsh sandbox (OS-level) is the real boundary for writes.
- **Unprivileged remote attackers** gain no new surface locally (loopback only) and face the token gate remotely. The main residual risk is a future code path that exposes a dsh upstream port or disables the token gate — see checklist items below.

### Review checklist (dsh-specific)

Every review that touches dsh-web, the loopback proxy, or remote access must verify:

1. **Remote gate cannot be disabled**: the non-loopback branch requires current-daemon lease validation or the explicit direct-API query master-token path (no config/env escape hatch); tests pin missing/stale/wrong-audience credentials → 401, empty dynamic token → 401, config failure → 503 and loopback bypass.
2. **Credential scrubbing**: every proxied query passes `authq.StripToken` and every Cookie header passes `authq.StripMyworktreeCookies`; neither myworktree query credentials nor `mw_` Cookies reach the dsh subprocess.
3. **Origin deletion**: the Director must delete the browser `Origin` header before forwarding (dsh's `/api` fence requires `Origin.host === Host.host`; an absent Origin is fine). Regression risk if the Director is refactored.
4. **WS upgrade passthrough**: `/api/remote.mux` must pass through with the `Upgrade` handshake intact, both locally and through the remote token gate. The passthrough is path-generic — the proxy does not special-case the carrier path.
5. **Process-tree cleanup**: npx-mode spawns must `Setpgid` and Stop must kill the process group (`kill(-pid)`) — killing only the npx PID orphans the dsh server holding the port.
6. **Row-id drift**: restrict overlay row ids (`storage-json` / `directory-picker` / `directory-picker-browse` / `client-hmr`) are version-sensitive, and the disabled/insert combo rides on the api-gateway ↔ directoryPicker service contract; the advisory version range + `overlay_verified` (L2 `--dump-config` check) are the safety net. Verified on 0.2.0-rc.2: `dsh web --patch <restrict.yml> --dump-config` composes all four rows and `pluginInventory/list` on a live instance shows no enabled non-active entry **and no `dsh-client-ui-directory-picker-*` client surface loaded at all** — the latter is what actually proves the "Add workspace…" entry cannot render.
7. **Bootstrap scope leak**: the workspace-bootstrap RPC must target the instance's own worktree path only; never forward a client-supplied path.
8. **Body parsing must never block or corrupt**: RPC-envelope inspection failures fall back to plain forwarding (record-only semantics).
9. **Global checklist §8 items 1–9 apply**: process auth directory/file `0700`/`0600`, no token/lease in logs/errors/tests, correct lease Cookie attributes, no master token in an iframe's `location.search`, and no legacy-global fallback. The remote iframe's first navigation carries only the server-minted one-shot dsh `mw_lease` (`handleInstanceDshInfo`), inheriting the main lease's audience/expiry; the proxy plants `mw_dsh_<daemonID>_lease` and redirects credential-free. The dsh remote gate and iframe metadata read only the current daemon authn center snapshot, never an upstream credential or startup token snapshot. Same-host Cookies may reach this port but cannot substitute for the required dsh purpose/audience. Proxy-listener death must still fail loud (`MarkFailed` + cleared `iframe_url`), not leave a "running" instance against a dead port.
10. **RPC endpoint naming (dsh 0.2.x)**: the data plane speaks slash-style `POST /api/<namespace>/<method>` with the verb's single object argument nested at `payload.args.request`; the envelope's `method` must equal the URL-path endpoint, and the subagent namespace is PLURAL (`subagents/prompt`). Adding an RPC call means adding both halves of that contract (endpoint + nested payload path) — a dotted name 404s and a flat payload silently records nothing.

### Related files

- `internal/instance/dsh_web/driver.go` — Kind implementation (`dsh web` spawn, ready-line scan, health probe `GET /`, version gate, launch modes, npx process-group handling)
- `internal/instance/dsh_web/overlay.go` — restrict overlay generation (`storage-json` root redirect, `directory-picker` disabled + `directory-picker-browse` insert, `client-hmr` disabled)
- `internal/instance/dsh_web/proxy.go` — per-instance loopback reverse proxy (Origin deletion, Host rewrite, WS passthrough, token gate + token-free redirect, mid-body failure connection abort, RPC-body scope recording + session own-attribution, `ScopeTracker`)
- `internal/instance/dsh_web/sessionwatch.go` — shared-pool foreign-session activity watch (mtime-based, own-traffic attribution)
- `internal/instance/dsh_web/bootstrap.go` — workspace bootstrap RPC client (`workspace/create` + optional `session/create`, arguments nested at `payload.args.request`)
- `internal/instance/dsh_web/version.go` + `launch.go` — version gate (`[0.2.0, 0.3.0)`, npx pin `0.2.0-rc.2`) + launch-mode persistence + the fixed `web --patch … --host … --port 0 --no-open` flag order
- `internal/app/app.go` — API endpoints `GET /api/instances/dsh`, `GET /api/instances/dsh/scope`, `POST /api/instances/dsh/launch`, `POST /api/instances/dsh/install`; shutdown `StopAllKind("dsh-web")` and `StopAllKind("opencode-web")`
- `internal/ui/static/index.html` + `internal/ui/static/kinds/dsh_web.js` — iframe panel, missing-dependency dialog, warning bar, scope polling
- `docs/plans/dsh-native-ui/FEASIBILITY.md` — decision record; `docs/plans/dsh-native-ui/PLAN.md` / `TASK.md` — implementation plan

## 10. Runtime health instrumentation (issue #130)

An unattended daemon ran 82.7 h and killed itself with Go's `fatal error: fault`
— a wild-pointer SIGSEGV (`SEGV_MAPERR`, non-nil address ≥ 0x1000) inside
`net/http`'s per-connection teardown defer (`inFlightResponse.cancelCtx()`). A
fault there is not a nil dereference, so `runtime.sigpanic` prints the fault
address and calls `throw("fault")`: the throw prints a traceback that names the
crash frame, but it cannot recover, and with one dump and no core the root cause
stays undecided — this section documents the safety net, its boundary, and the
attribution instrument, not a verdict.

- **Fault rescue (`debug.SetPanicOnFault`, default ON) — the promise at its
  real width.** D1 arms `SetPanicOnFault` by default on the HTTP connection
  goroutines that pass through the mounted middleware: a fault at a non-nil
  address **inside a handler body** becomes a recoverable `runtime.Error`,
  which `net/http`'s per-conn defer catches at its `recover()`, logs
  `http: panic serving <addr>` with the faulting goroutine's stack, closes
  that one connection, and the daemon keeps serving. A fault that happens
  **after that `recover()` has returned** — the #130 `cancelCtx()` shape —
  cannot be caught by the same defer (recover ends only the panic already in
  flight), so the process still exits, as an unrecovered `panic:` carrying the
  faulting goroutine's stack. **No survival is claimed for a recover-after
  teardown fault**, and that path never prints `http: panic serving`; it is
  pinned by a subprocess test that asserts exit 2 + `panic:`, never liveness.
  The flag is **per-goroutine** — it covers only the goroutine that calls
  `debug.SetPanicOnFault`, and a new goroutine does not inherit it — so
  `Server.Start()` only parses the env, logs the resolved switch and arms the
  goroutine that *calls Start()* (not the accept loop: `Serve` runs on a
  goroutine Start() spawns); the `withPanicOnFault` middleware re-arms every
  request on its own connection goroutine, on **both listeners**, and never
  disarms — staying armed keeps the fault→panic *conversion* alive into
  net/http's teardown defer (a teardown fault there names its frame in a
  `panic:`), which is not the same as surviving it. Cost, stated honestly: a
  fault is still memory corruption and continuing after one may expose more of
  it; the trade is a full-stack log line and a live daemon for the other
  connections *when the fault was inside a handler*. Rollback:
  `MYWORKTREE_PANIC_ON_FAULT=0` (or `false`) restores the runtime's own
  behaviour — the middleware then mounts nothing.
- **Dump width (`GOTRACEBACK`).** An armed teardown fault exits as a Go panic,
  and traceback width is decided by `GOTRACEBACK`: the default `single` prints
  only the panicking goroutine — **narrower than the all-goroutine view a
  `fatal error:` throw can carry** — so an unattended forensics deployment
  should set **`GOTRACEBACK=all`** (`all` ≠ `system` ≠ `crash`; `system` adds
  runtime/internal frames, `crash` writes a core). The code never mutates the
  operator's `GOTRACEBACK`; a single-vs-all subprocess pair over a parked
  marker goroutine pins the difference, exit 2 in both — width never changes
  the liveness verdict.
- **`[runtime-health]` tick (default 60 s).** One line per tick:
  `tick uptMs=… goroutines=… heapMB=… sysMB=… gcCount=… inflight=… reqTotal=… top=(pattern inflight/total, …)`
  from `runtime.NumGoroutine` + `runtime.ReadMemStats`. Uptime starts at
  `Start()`, not at construction. The one expensive call is `ReadMemStats`,
  which stops the world — measured mean ~137 µs at ~200 live goroutines, a
  duty cycle of ~0.0002 % at 60 s. Knobs
  (`MYWORKTREE_RUNTIME_HEALTH_INTERVAL_MS`, read once at construction): ≤ 0 =
  the loop never launches; unparsable = the default.
- **Goroutine alert + dump (threshold default 1000).** Over threshold every
  tick prints `[runtime-health] alert goroutines=… threshold=…`; the alert
  *line* is not rate-limited, so a threshold crossed all day at 60 s cadence
  prints on the order of **1.4 k lines/day** — the magnitude is accepted
  deliberately (the crossing is the fact a reader scans for, and one line per
  minute is the cheapest possible "still leaking" heartbeat); the aggregated
  goroutine profile (`pprof.Lookup("goroutine").WriteTo(w, 1)` — TEXT, not
  gzipped protobuf) is what the 30 min cooldown bounds (≤ ~48 dumps/day), so
  a stuck leak shows its slope without flooding the log. The profile is a
  standing instrument, never a crash traceback. A dump that FAILS hands its
  cooldown slot back (the pre-claim stamp is restored exactly), so the retry
  lands on the next tick (≤ 60 s) instead of losing half an hour of evidence
  to a dump that never happened. The dump leaves in ONE `Printf`, which is
  what makes it one grep-runnable block, and `bytes=` reports the size paid
  for it; the price is logger-mutex hold time that scales with the leak it is
  reporting — a few hundred KB (milliseconds) at the 1000-goroutine threshold,
  several MB to tens of MB (tens to hundreds of milliseconds of write latency,
  with `[tty-metrics]` and request logs queued behind it) at a few thousand to
  tens of thousands of live goroutines — serialised, never dropped, and capped
  at ~48 such writes a day.
  `MYWORKTREE_RUNTIME_HEALTH_GOROUTINE_ALERT` moves the threshold; ≤ 0 falls
  back to the default (an alert on every tick is noise, not an alert).
- **Per-endpoint attribution.** *#130 died with 48 live goroutines out of
  ~1.88 M created and no way to attribute the churn.* Middlewares mounted at
  `http.Server.Handler` on **both listeners** — outside the muxes, so no
  route registration changes — key an atomic in-flight gauge + cumulative
  counter by registered pattern, resolved via the non-mutating `mux.Handler(r)`
  lookup against **the listener's own mux** (main = `s.mux`, rx listener =
  its `rxMux`; `r.Pattern` is only populated *inside* the mux). Unmatched
  requests fall back to `(!pattern:METHOD:/path)` built from
  `r.URL.EscapedPath()` — never the decoded `URL.Path`, because the fallback
  key is unauthenticated input and a decoded space/newline would break the
  space-delimited layout and forge `[runtime-health]` tokens. The same input is
  bounded in LENGTH too (96 bytes per key, an ASCII `+over` marking a cut
  path) and in DELIMITERS (`,` `(` `)` → `%2C %28 %29, which `EscapedPath()`
  leaves raw), so 64 keys cost ~6 KB instead of up to ~64 MB of megabyte-long
  paths, and `top=(…)` splits on `", "` with no ambiguity. The whole map is
  capped at 64 keys with everything past the cap folding into `(!capped)`;
  accepted limitation: before folding starts, unauthenticated random paths can
  occupy real keys and crowd the visible top-5 — the bound is the contract,
  not the ranking. Both listeners share ONE meter, one cap, one sampling loop
  (no second ticker); rx traffic aggregates into `/rx/` (rxMux registers only
  `/rx/`; no per-instance rx attribution is claimed); auth/CORS/cookie/proxy
  behaviour is unchanged. A long-lived TTY/SSE socket holds its gauge for the
  life of the connection by construction.
- **TTY ring steady-state fields (`-tags ttymetrics` only).** The handshake
  and conn-closed `[tty-metrics]` lines append `ringCapBytes=` and
  `ringLagBytes=` — the incident's 256 MiB ceiling and ~194 MiB lag,
  greppable in one pass. **Logs are emitted only in tagged builds**; the
  stable build keeps the existing shared-struct convention with its few dead
  field stores and gains no manager read, no real timer and no log output
  (this is *not* a claim that stable contains zero writes). Distinct
  sentinels, never merged:
  - `ringCapBytes > 0`: capacity measured by the handshake probe; `= 0`: the
    probe ran but there was no ring at that moment (stopped/never-started or
    no buffer); `= -1`: the probe never ran, e.g. the connection closed
    before `completeHandshake`.
  - `ringLagBytes ≥ 0`: known lag, normally `max(headAtStart − since, 0)`;
    `= 0` means caught up, including the `since > head` downward clamp;
    `= -1` means unknown — head read failed, `since = -1` cursorless first
    connect, or `since = -2` follow-live-end. Unknown is never printed as 0.
  Both values are frozen at handshake start; the conn-closed line repeats that
  snapshot and does not claim a live lag at close. Pre-existing columns keep
  their names, order and values; the pair appends before the conditional
  `compress=true` flag. (`tty_ws_test.go`'s frozen-layout assertion
  correspondingly moved from `HasSuffix` to `Contains` plus a new tail regex —
  recorded in the CHANGELOG as a contract change.)

Lifecycle: the sampler starts in `Start()` and is **joined** by `Shutdown()`
(`done` closed by the loop itself — the no-leak proof), sticky in both orders,
mirroring `internal/monitor`'s `AlertSampler` contract. Goroutines a handler
spawns itself (TTY read pump, SSE pumps, proxy pumps) stay un-armed by design —
no claim is made that every fault path in the process is converted. Out of
scope here, by plan: the wild-pointer root cause (no evidence supports any
theory yet), teardown-point in-process survival or service-level auto-restart
(needs a stdlib replacement or a supervisor design), ring capacity / memory
policy, #114's replay semantics, and orphan-`dsh web` cleanup.

### Related files

- `internal/app/runtime_health.go` — the sampler, the alert dumper, the two middlewares, the env resolvers.
- `internal/app/runtime_health_test.go` — resolvers, tick/alert/key/cap/lifecycle tests, rx-listener coverage.
- `internal/app/runtime_health_fault_test.go` — the real-fault subprocess trio (survive / teardown-exit / dump width), plain and `-race`.
- `internal/app/app.go` — `Start()`/`Shutdown()` wiring, the middleware chains on both listeners, the handshake probe that fills the ring pair.
- `internal/app/tty_metrics.go` + `tty_metrics_on.go` — the ring pair on the frozen metric lines.
- `docs/plans/fix-issue130-runtime-health/FIX-PLAN.md` — the plan this implements (D1–D4).

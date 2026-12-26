# 全站按钮异步 Busy UX 统一 — 产品与交互契约（PRD-CHANGE 草案 v1.1）

> **日期**：2026-12-26
> **状态**：草案 v1.1，随 `PLAN.md` 提交评审；Phase 0 UI 设计稿与 owner 确认未通过前，本文不代表已实施行为。
> **分支 / 基线**：`feature/button-busy-ux` / `develop` `8ab6755`
> **依据**：`PLAN.md`（阶段、门禁、主文档同步、验证与隐私流程以 `PLAN.md` 为准；主文档落地同步清单统一维护在 `PLAN.md` §3，本文不重复维护第二份）。
> **主文档边界**：本阶段**不改** `docs/PRD.md`、`docs/API.md`、`docs/ARCHITECTURE.md`、`CHANGELOG.md`；落地时由各实施 PR 按 `PLAN.md` §3 同步。
> **措辞约定**：行号为基线 `8ab6755` 参考值，实施一律以符号锚点定位；未改产品代码前，文中“将/统一后”均为计划口径。

---

## 1. 已核对的现状事实（基线证据）

除特别注明路径外，以下行号均在 `internal/ui/static/index.html`。

| # | 事实 | 位置 / 证据 |
|---|---|---|
| F1 | 顶栏动作容器内是 4 个稳定 `<button>`（`restart-btn` 类 `instance-action-start` 但无对应 CSS 规则、`stop-btn`、`retry-stop-btn`、`delete-btn`）和 2 个文本宿主（`#instance-state-text`、`<div id="instance-pending-notice">`）。`projectInstanceActions` 每轮覆写 `restartBtn.textContent = "Start"`；`stateText.textContent` 也每轮覆写 | `:2854-2861`、`:8323-8391`（`8350`） |
| F2 | 全局 `button` 规则声明 `cursor:pointer`、`background:var(--button-bg)`、`color:var(--text-primary)`，`button:hover` 在 `@media (hover:hover)` 内且未排除 `:disabled`。作者样式优先于 UA 禁用样式，因此顶栏按钮 `disabled` 后颜色/底色/光标基本不变。文件内 `:disabled` 规则只有 `.form-actions button:disabled`（`opacity:.55; cursor:not-allowed`）和预留的 `.quick-key-btn:disabled`（`2735` 注释说明留给未来） | `:2280-2283`、`:2484-2529`、`:2735-2742` |
| F3 | 顶栏按钮 `disabled` 有两个写入者：`projectInstanceActions` 用 `model.disabled`（`instanceActionInFlight.has(inst.id)`）与 `findPendingFor`，并把**所有可见但被锁的按钮**都写成 `aria-busy="true"`；`syncPendingButtons` 用 `btn.textContent` 正则和 `onclick` 认按钮、只查 `findPendingFor` 与 `lifecyclePresentation().actions`、**不查 `instanceActionInFlight`**、不写 `aria-busy`，直接覆写 `btn.disabled` | `:4582-4619`、`:8350-8371` |
| F4 | `getInstanceActionModel`：`running/unhealthy` → `Stop`；`starting` → `Stop` + `stateText="Starting…"`；`stopping` → 无 `Stop`、仅 `stateText="Stopping…"`；显式 `stopped/failed/exited` → `Restart`（UI 标签 `Start`）+ `Delete`；其余/unknown/null 全隐藏。`projectInstanceActions` 另设 `retryVisible = status==="stopping"`，`retryCapable = stop_attempt_failed===true`，所以正常 `stopping` 显示恒 disabled 的 `Retry Stop` | `:3989-4015`、`:8365-8373` |
| F5 | “`Retry Stop` 在 attempt 进行中 disabled、`stop_attempt_failed` 时才开放”是 **#167 T02 已接受并验收的设计**，不是偶然 bug；但 `docs/PRD.md:137` 只写“停止尝试失败后可 Retry Stop”，字面易被理解为 `stopping` 时不显示该按钮。设计资产双层漂移已实测：`ui/sidebar-states.figcraft`（1 页 `Page 1` 共 16 帧，帧名与 `ui/` 16 张 PNG 同名）内 `desktop-action-states`（`id=140`）**源画板本身**仍画 `Restart` 和 `stopping` 无 `Retry Stop` 的旧布局；已提交 `ui/desktop-action-states.png`（`2882×1962`）与当前源 `--scale 2` 重出（`2880×1960`）尺寸和 sha256 也不同（源改过、PNG 未重出，`ui/README.md` 已注明未随迁移重出） | `docs/plans/fix-issue167/VALIDATION.md`（T28/状态矩阵核对行与 `10-stopping-attempt1-light.png` 说明）；`ui/README.md:9,16`；本次 `figcraft-cli info` 与临时副本 `export` 实测 |
| F6 | `acquirePending` 是实例生命周期/新建专用：key 为 `inst:<id>:<action>` 或 `create:<worktreeID>`，同 key 合入同一 promise；每个 entry 有 30s（`PENDING_CONFIRM_TIMEOUT_MS`）计时器，超时删 entry、删对应 `instanceActionInFlight`、写全局 `pendingNotice`（`Result unconfirmed: …`）并调 `renderInstanceStatusPanel`/`renderInstanceActions`。`projectInstanceActions` 只在 `inst`（活动实例）非空时显示 `pendingNotice`，容器是顶栏 flex 行内的一个 `<div>`（无单行省略约束） | `:3422`、`:4525-4560`、`:8374-8377` |
| F7 | `checkPendingConfirmed` 在轮询快照满足时提前释放 pending：`stop` 看 `inst.status==="stopped"`；`restart/start` 看 `replacements[id]` 目标在快照或存在 `restarted_from` successor；**没有 `delete` 分支**（delete pending 靠 POST 流程 `finally` 或 30s 超时释放） | `:4621-4640` |
| F8 | Stop 服务端与 HTTP：`Manager.Stop` 先持久化 `stopping + termination_intent` 再信号，同步有界等待默认 **1s**（`stopWaitBound`）；超时返回 `ErrStopInProgress` → HTTP **409 `stop_in_progress`**，记录保持 `stopping`、后台唯一 owner 继续。前端 `stopOperation` 把**所有 409** 都当并发收敛：`await refresh()` 后返回 `{ok:false, conflict:true}`，`finally` 释放 pending，外层 `stopInstance` `finally` 释放 `instanceActionInFlight`。PTY 驱动默认 `grace` 5s（SIGKILL 后回收上限 2s），因此正常 PTY 停止耗时超过 1s 而返回 409 是常见情况 | `internal/framework/manager.go:242,762-881`；`internal/app/app.go:3208-3269`；`internal/ui/static/index.html:9320-9384`；`docs/API.md` Stop 段（已完整记录 1s/409/grace/reap 契约，并写明 409 “neither asserts failure nor grants completion. Poll the instance for the final state.”） |
| F9 | Restart（顶栏 `Start`）服务端在 Spawn **之前**原子提交“删旧 ID + 增新 `starting` ID + 写 `replacements[old]=new`”并释放 per-ID 锁，再跑 `spawnCommitted`（含 preStart，可能数秒）。2s 轮询（`pollTimer=2000ms`）可能先于 POST 响应看到新快照：`handleReplacementContinuation` 自动 `selectInstance(targetID)`，`checkPendingConfirmed` 释放 restart pending。`restartInstance` 外层 `instanceActionInFlight` 要到 POST + `refresh()` 全完才删，但此时 active 已是新 ID，不锁新 ID 按钮 | `internal/framework/methods.go:255-324`；`index.html:4413-4429,4633-4638,7206,9464-9477` |
| F10 | Delete 服务端先在 store 移除记录并保存，再做提交后清理并返回 200；前端 POST 成功后清 web frame、再 `await refresh()` 才在 `finally` 释放 pending。若清理慢，2s 轮询可先看到实例消失并由 `renderTabs` 改选邻项或清空选择 | `internal/framework/methods.go:43-112`；`index.html:8052-8071,9482-9536` |
| F11 | Web 主面板共享统一圆环图标族（36px 槽、`viewBox 40`），**只有 `starting` 与加载 `loading` 用旋转弧**；`stopping` 用静态圆环＋方块（2026-12-24 owner 设计修订，注释明确“Only starting spins”）。PTY 不显示 `#instance-status-panel`（`renderInstanceStatusPanel` 对非 Web kind 隐藏 panel 后直接 return）。`stopping` 保留旧 iframe 时是 compact 横幅（22px 静态图标），无 iframe 时是全屏卡（`icon` 映射对 `stopping` 走 `none`/共享槽位，同样不旋转） | `internal/ui/static/kinds/opencode_web.js:46-58,323-339,650-667`（`dsh_web.js` 同构）；`index.html:8016-8030` |
| F12 | 侧栏 Open Terminal / Open Finder 已有 L1 busy 雏形：`loadingActions` Set（`term:<id>`/`finder:<id>`）同步加锁 → `renderSidebar()` → 12×12 `.spinner` SVG 替换原图标 → `.wt-action-btn.loading`（`pointer-events:none; cursor:wait`）→ 10s `AbortController` → `finally` 释放锁并在 `!state.renamingWT` 守卫下重绘。它们用 `<span class="wt-action-btn">` 而非 `<button>`（无键盘 Tab/`disabled` IDL），无 `aria-busy`；`@media (hover:none)` 下 `.wt-actions { pointer-events:none }`（触屏不可达为既有接受决策）；`.spinner` 用 `@keyframes spin`（1s），不在现有 `prefers-reduced-motion` 停转名单内 | `:1200-1258`、`:1739-1746`、`:3383`、`:7568-7592`、`:12756-12842` |
| F13 | `Edit templates` 铅笔（`<span id="template-edit-btn" class="wt-action-btn" ...>`）调 `openTagsDir`：有 10s `AbortController` 和 `console.error`+`alert`，但**没有** `loadingActions`/`.loading`/spinner，可连点并发请求 | `:3089`、`:12795-12809` |
| F14 | 侧栏 Import Worktree `↓` 调 `openModal('modal-import-wt')`：先把 `#import-candidates` 写成 `Scanning...`（此时 `display:none`），随后 `await api("/api/worktrees/unmanaged")` 填候选，最后才 `el.showModal()`。扫描期间屏幕上弹窗未开、按钮无 busy，用户看不到 `Scanning...` 且可连点导致并发扫描与重复 `showModal` | `:3041-3064`、`:8823-8884` |
| F15 | Import 弹窗内两种按钮——底部 `Import`（`doImportWorktree`）和候选每行 `Import`（行点击填输入框，行内 `btn` 点击 `stopPropagation` 后调 `doImportWorktreePath(c.path)` 写入输入框再调 `doImportWorktree`）——都没有 `disabled`/busy/锁。`doImportWorktree` 成功后清空输入框并关弹窗 | `:3059-3062`、`:8844-8872`、`:9039-9053` |
| F16 | Create Worktree `Create`（`doCreateWorktree`）无 `disabled`/busy/锁，直接 POST → 关弹窗 → `refresh` → `selectWorktreeByID`，错误 `alert(e)`。Worktree 行尾 `✕` 是 `<span>`（仅 `isActive` 时输出）调 `deleteWorktree`：`confirm("Delete worktree?")` 后 POST `/api/worktrees/delete`，无 busy/锁，成功后 `state.activeWT===id` 清 active、`refresh`、有 `ignored_destroyed>0` 时 alert 提示；遇 `worktree_dirty` 结构化拒绝调 `showWorktreeDirtyDialog` | `:2987-2988`、`:7662-7666`、`:9020-9080` |
| F17 | Dirty `Force delete`（`forceDeleteDirtyWorktree`）是两步确认：首击只设 `btn.dataset.confirm="1"` 与长确认文案并 return；第二击 POST `{id, force:true}` 期间**不 `disabled`、不改 busy**，在飞时再点会发第二个 force delete；失败时重置 `dataset.confirm`、恢复 `"Force delete"`、显示 `errorEl`。`TestWorktreeDirtyDeleteDialog` 钉有 `Confirm force delete?`、`btn.dataset.confirm = ""` 等锚点字符串 | `:9117-9159`；`internal/ui/ui_test.go:795-815` |
| F18 | `generateBranchName`：先查 task 空（alert 并 return），随后 `await api("/api/llm/config")` **完成后**才 `btn.disabled=true; btn.textContent="Generating..."`；前置 config 请求期无锁可连点。`#btnAIGenerate` 在 `.form-group` 内而非 `.form-actions`，不受 `.form-actions button:disabled` 约束；`#btnAIGenerate.muted`（`opacity:.5; cursor:pointer`）特异性为 **(1,1,0)**，高于普通属性选择器。`updateAIGenerateButtonVisual` 只切 `.muted` 和 `title`（不动 `disabled`）；`updateAIGenerateButtonState` 会额外发一次 `/api/llm/config` | `:2523-2529`、`:2964-2969`、`:13401-13429`、`:13540-13560` |
| F19 | `testLLMConnection` 先把表单 PATCH 保存到 `/api/llm/config`，再 POST `/api/llm/test`；全程只更新 `#llm-test-result`（`Testing...` / `OK! Generated: …` / `Failed: …`），**Test、Save、Cancel 按钮都不禁用**。`saveLLMSettings` 也无 disabled/busy（PATCH 后 `loadLLMSettingsVisibility` 再关弹窗，失败写 `#llm-settings-error`）。Test 与 Save 并发会互相覆盖刚保存的配置和结果。`openLLMSettingsDialog` 先 `await api("/api/llm/config")` 填表，最后 `dialog.showModal()`，前置等待期无反馈；失败也写 errorDiv 后照常 `showModal()` | `:3028-3036`、`:13432-13518` |
| F20 | DSH missing 对话框 `_chooseMissingAction` 内定义 `setBusy(busy, text)`：遍历 `dlg.querySelectorAll('button')` 全部置 `b.disabled = busy`（含 Close/Cancel），切换 `#dsh-missing-progress` 显示并写英文文案，隐藏 `errorEl`。`install` 分支二次确认通过后调用 `setBusy`；但 **`npx` 分支不调用 `setBusy`**，直接从 launch POST 走到 `restartOperation(id)` 都无 busy/锁。install 失败后 `_installConfirmFor` 已清 null，但按钮文字若未被后续逻辑重置会停留在确认长句（现有 `setBusy(false)` 不恢复 install 按钮 idle 文案，只有下次 `_showMissingDialog` 才重置） | `internal/ui/static/kinds/dsh_web.js:1068-1085,1094-1166` |
| F21 | `api()` → `fetchAPI(path, opts)` 把 `...opts` 展开传给 `fetch`，因此传 `signal` 有效；但两者本身**不加超时**。`internal/llm` 上游请求超时为常量 `timeout = 10s`（`context.WithTimeout`） | `:3472-3490`；`internal/llm/client.go:18,143` |
| F22 | 已合规或基本合规、不需重做的反馈：Web 面板 `Reload`（`reloadFrame` → `_beginNavigation` 立即显示 spinner 卡）；DSH `install` 的 `setBusy` 进度文字；daemon `/login` 与 Portal 登录按钮（`disabled` + `Signing in…` + `button:disabled{opacity:.7}`，登录失败 shake/文案有专门一致性测试）；Preview 页 tab（内容区立即 `Loading diff...`/`Loading content...` + `activeLoadSeq` + AbortController）、Preview 渲染中 `Stop`（同步 cancel worker 并立即改 label 为 stopped 文案）、Preview `Show safe excerpt`（进入渲染先 yield 一帧让 `Preparing preview…` 绘制再同步高亮）；`Retry` replacement 占位卡（目前只调 `refresh()`，无 busy） | `opencode_web.js:178-183,225-250`；`internal/app/app.go:1578-1590,1633-1654`；`internal/portal/dashboard.html:303,690-742`；`preview.html:857-906,1039-1063,1183-1224,1315-1330,1436-1457`；`index.html:7998-8002,4404-4408` |
| F23 | 样式与测试守卫：
- `TestTouchInteractionAnchors`：每个 `:hover` 必须在 `@media (hover: hover)` 内，且样式表内 `:hover` 子串总数为 **26**（错误信息明确“added or removed hover rule must update this test”）；注释里的 `:hover` 字样也会干扰扫描，不新增；
- `TestUICopyIsEnglishOnly`：`/`、`dsh_web.js`、`opencode_web.js`、`framework.js` 禁 CJK，并正向钉若干英文关键串；
- `TestIndexHTMLInlineScriptIsIndented`：内联脚本声明行不得列 0 等缩进约束；
- `web_lifecycle.test.mjs` 被 `web_lifecycle_test.go` 钉 `wantContractRuns=38`、`wantTotal=44`；
- `terminal_status.test.mjs` 被 `TestTerminalStatusChangelogCount` 钉 `CHANGELOG.md` 中 ``Pinned by N `node --test` cases`` 的每处 `N` 等于该文件 `^test(` 总数；
- `TestResponsiveLayerChangelogCounts` 钉 8 个测试文件在 `CHANGELOG.md` 特定短语前的数字词/数字等于其 `^test(` 数（含 `monitor_alerts.test.mjs`、`quick_keys.test.mjs` 等）；
- `instance_actions.test.mjs` 的 wrapper `TestInstanceActionStateHandling` **不钉用例总数**；`template_buttons.test.mjs` 的 wrapper `TestTemplateButtonsSelection` 也是不钉数的独立模式范本。`ui_test.go` 无 `button:hover` 精确字符串匹配（已 grep） | `internal/ui/ui_test.go:795-815,1788,1993-2049,2723-2802`；`internal/ui/terminal_status_test.go:446-575,1048-1058`；`internal/ui/web_lifecycle_test.go:42-56`；`internal/ui/template_buttons_test.go` |

---

## 2. 目标与非目标（产品视角）

### 2.1 用户可感知结果

1. 点击任何需要等待后端的操作按钮后，**不用等接口返回或下一次轮询**，下一帧就能看到按钮上出现旋转弧且按钮不可再点；不再出现“点了像没点”或“以为卡死又点一次”。
2. 同一时间只有真正在处理的那个按钮转圈；因并发锁暂时不能点的相邻按钮只是变淡/禁用，不跟着转圈误导。
3. 顶栏停止/启动的状态交接自然：停止超过后端 1s HTTP 等待返回 409 `stop_in_progress` 后，进程仍在停止时右上角 `Stopping…` 一直带着旋转指示，直到真正进入终态；终端（无中央状态卡）和 Web 实例在启动/停止中顶栏都有明确的活动提示。
4. 破坏性/写操作不会悄悄重复提交：Create/Import/Delete/Force delete/LLM 保存与测试在请求在途时锁定互斥入口；客户端超时或断网结果不明时不自动重发，而是先刷新状态再提示用户核对。
5. 纯本地开关、选中、折叠类按钮保持干脆即时，不被强加转圈或人为延迟；减少动态效果系统偏好下不转圈但仍可辨认处理中状态。

### 2.2 非目标

- 不缩短或改变后端启动、停止、删除、git worktree、npm 安装、LLM 调用的耗时和超时；不伪造进度百分比、剩余时间或 `Attempt N` 计数。
- 不改实例按钮可见性矩阵、按钮文字（`Start` 不改成 `Restart`，也不把顶栏按钮文字改成 `Stopping…`）、`Delete` 原生 confirm、Worktree 删除两步确认、409/404/410 现有收敛与 alert 边界（`PRD-CHANGE` 未明确点名的保持原样）。
- 不改 Web 主面板圆环图标家族与“Only starting spins”契约（`stopping` 静态方环不变）；不新增第二套实例状态机或修改 `acquirePending` 的 30s 语义。
- 不处理跨标签页/跨浏览器操作去重；不把客户端 busy 等同于 OS 进程已回收或操作已在服务端完成。
- 不动冻结 iPadOS 兼容机制及其控件（具体清单见本文 §5 与 `PLAN.md` §0.3）。

---

## 3. 统一交互模型

### 3.1 三档按钮分类

| 档位 | 进入条件 | 反馈 | 不加什么 |
|---|---|---|---|
| **L0 本地即时** | 同步改本地状态、无网络等待；或同步取消本地任务并立即改文案 | 既有 `active`/`open`/`aria-pressed`/文本切换 | 不加 spinner、不加最小展示延迟、不置 `aria-busy` |
| **L1 一般异步操作** | 点击触发一次或一组串行 HTTP/扫描请求，非七态生命周期 | 同步取锁 → 原生 button `disabled` + `aria-busy="true"` + 12px spinner（或既有弹窗 `setBusy` 进度条文案 + 触发按钮 spinner）；同互斥组其他按钮只 `disabled`；有界超时（例外见 §3.5）；`finally` 释放并局部重绘 | 不用 `acquirePending`（不触发 #167 `pendingNotice`/实例面板刷新），不弹“防重”alert |
| **L2 实例生命周期** | 走 #167 `acquirePending` 与 #176 per-id 锁的实例 Start/Stop/Retry Stop/Delete/Create Start | 本地在飞时触发按钮 spinner；随后交接给服务端状态驱动的顶栏 `Starting…`/`Stopping…` spinner 与既有 Web 主面板/tab 状态展示 | 不改 `visible` 来源，不给非触发兄弟按钮 spinner |

### 3.2 `visible` / `disabled` / `busy` 三维正交

- `visible`：只由所在表面（七态矩阵、`pendingReplacement`、弹窗是否存在、行是否 active 等既有规则）决定。busy 期间按钮保持挂载与占位，不通过 `hidden` 切换制造跳动（L2 因服务端状态改变导致的隐藏除外，如 `running→stopping` 后 `Stop` 按矩阵隐藏）。
- `disabled`：原生 `<button>` 写 `.disabled` 属性。锁定期内拦截鼠标、触摸与键盘激活。非 `<button>` 的 `.wt-action-btn` 维持既有 `pointer-events`/`loadingActions` 入口守卫方式。
- `busy`：统一用 **`aria-busy`** 表达并作为 CSS spinner 的唯一开关：
  - 触发按钮：`aria-busy="true"`；
  - 仅被连带禁用的兄弟按钮：`aria-busy="false"`（显式写 `"false"` 而非移除属性，保持 DOM 属性可预测，CSS 只匹配 `[aria-busy="true"]`）；
  - 空闲按钮：`aria-busy="false"`；
  - 交接状态宿主 `#instance-state-text`：仅当可见且对应服务端 `starting`/`stopping` 时为 `"true"`，其余为 `"false"`。

### 3.3 原生 `<button>` 的 CSS 视觉规范

#### A. Spinner 用 `::before`，JS 只写 `aria-busy` 不改 HTML/文字

理由：F1 的 `textContent` 每轮覆写会清掉子元素；`syncPendingButtons` 还按 `textContent` 识别按钮（PR1 虽把顶栏识别收口，但保留 `textContent` 不变可同时避免宽度抖动与既有测试破坏）。

正式 CSS 规则按阶段分域加入（不污染冻结按钮）：

```css
/* PR1 加前两行；PR2 加 form-actions / btnAIGenerate 行；PR4 加 btnLLMSettings 与 status-panel 行。
   代码里始终合并维护为同一个逗号选择器规则块，声明只写一份。 */
#instance-actions button[aria-busy="true"]::before,
#instance-state-text[aria-busy="true"]::before,
.form-actions button[aria-busy="true"]::before,
#btnAIGenerate[aria-busy="true"]::before,
#btnLLMSettings[aria-busy="true"]::before,
#instance-status-panel button[aria-busy="true"]::before {
    content: "";
    display: inline-block;
    box-sizing: border-box;
    width: 12px;
    height: 12px;
    margin-right: 6px;
    vertical-align: -1.5px;
    border: 2px solid currentColor;
    border-right-color: transparent;
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
}
```

`#instance-status-panel` 内唯一按钮就是 replacement 占位卡的 `Retry`（该面板其余内容均为状态文案节点，`renderInstanceStatusPanel` 每次 innerHTML 重建它），因此按容器内 `button[aria-busy="true"]` 选择即可，无需额外类名。选择器不含 `.term-ctrl-btn`、`.icon-btn`、`.modal-close-btn` 或任何冻结控件。

- **非 busy 不写 `content:""`**：不显式给 `:not([aria-busy="true"])` 设 `content`（`::before` 默认不生成盒），从而 idle 按钮 DOM 布局与今天完全一致，不需要改按钮 `display`（保持 UA `inline-block`）。
- **尺寸不撑高**：12×12px + `border:2px`（`box-sizing:border-box`）小于按钮文字行高，顶栏按钮保持原 `padding:6px 12px`（`index.html` 全局 `button` 规则）与高度，40px header 不变。
- **配色**：`currentColor` 自动跟随普通按钮文字色、`.primary` 白字、`.danger` 危险红字以及浅/深主题，无需新颜色 token；`border-right-color: transparent` 形成 3/4 弧（Phase 0 可在透明 1/4 与半透明其余边之间选定一种，定稿后全站统一一种画法）。
- **span 容器 `#instance-state-text`**：沿用 inline `::before`（`vertical-align:-1.5px` 对齐基线），不改它的 `font-size:12px` 和 `white-space:nowrap`，`tabIndex=-1` 焦点回落逻辑不动。

#### B. `disabled` 与 `hover` 视觉基线

- `button:hover`（在 `@media (hover: hover)` 内的那一条全局规则）原位改为 `button:hover:not(:disabled)`：
  - `:hover` 子串数仍为 **1**，文件总数仍为 **26**，仍位于 `@media (hover: hover)` 内；
  - CSS/JS 注释中都不新增 `:hover` 字面量。
- `#instance-actions` 顶栏（作用域限定，不动 `.icon-btn` 和 `.term-ctrl-btn`）：
  ```css
  #instance-actions button:disabled {
      opacity: 0.6;
      cursor: not-allowed;
  }
  #instance-actions button:disabled[aria-busy="true"] {
      opacity: 0.85;
      cursor: progress;
  }
  ```
- modal 与 `btn-busy-host`（PR2/PR4 加入）：
  - 保留 `.form-actions button:disabled { opacity: 0.55; cursor: not-allowed; }` 作为非 busy 通用值，或按 Phase 0 定稿统一为 `.6`（默认**不改既有 `.55`**，避免无关弹窗视觉漂移；busy 覆盖为 `.85`）。统一原则为“busy 比 disabled 略亮、弧清晰”：
  - `.form-actions button:disabled[aria-busy="true"] { opacity: 0.85; cursor: progress; }`
  - `#btnAIGenerate` 特异性处理：现有 `#btnAIGenerate.muted` 为 `(1,1,0)` 且写 `opacity:.5; cursor:pointer`。新增规则必须用 `#btnAIGenerate:disabled`（`(1,1,1)`）与 `#btnAIGenerate[aria-busy="true"]`（`(1,1,1)` 且后置）写 `opacity` 与 `cursor`，保证 `muted` 按钮 busy 时不被 `.muted` 的 `opacity:.5; cursor:pointer` 盖掉。
  - `#btnLLMSettings` 若在 `.form-actions` 内（实际位于 Create modal 的 `.form-actions`，见 `:2984-2989`）自动命中 `.form-actions` 规则；加 `btn-busy-host` 仅为语义标记或不需要可省，实施以选择器实际覆盖为准并在测试断言。

#### C. `prefers-reduced-motion: reduce`

在现有 `@media (prefers-reduced-motion: reduce)`（`:1739-1746`）选择器组中追加：
- `#instance-actions button[aria-busy="true"]::before`、`#instance-state-text[aria-busy="true"]::before`、`.form-actions button[aria-busy="true"]::before`、`#btnAIGenerate[aria-busy="true"]::before`、`#btnLLMSettings[aria-busy="true"]::before`、`#instance-status-panel button[aria-busy="true"]::before`（实际代码中与 spinner 基础规则共用同一组选择器，只把 `animation` 关掉）；
- 既有 `.spinner`（侧栏 Open Terminal/Finder 与行内 `✕` busy spinner 一并受益）。

这些选择器设 `animation: none;`。注意伪元素选择器与原有类选择器混写时保持同媒体块内合法逗号列表即可；静态态保留 `currentColor` 圆环（非 busy 时伪元素本就不存在，reduced-motion 下留下的静态环 + 兄弟禁用/状态文本仍清楚表达处理中）。

#### D. `#instance-pending-notice` 防挤压

- 仅补 CSS（不改文案、不改显示条件逻辑）：`max-width: min(360px, 26vw); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;`（窄屏媒体查询如需要可再收紧 `max-width`，由 Phase 0 320 帧定）。
- 若 PR1 在 `projectInstanceActions` 设置 `noticeEl.textContent` 时同步 `noticeEl.title = showNotice ? pendingNotice.text : ""`，悬停可看全文；同步检查 `instance_actions.test.mjs` stub 支持 `title` 普通属性（普通对象属性天然支持）。

### 3.4 非 `<button>` 行内动作规范

1. **Open Terminal / Open Finder**（`renderSidebar` 的 `shortcuts`）：
   - 保留 `<span class="wt-action-btn ...">`、`.spinner` SVG 字符串、`.loading` class 和 `loadingActions` key 不变；
   - 在 `<span>` 模板属性中加 `aria-busy="${isTermLoading ? 'true' : 'false'}"`（finder 同理）；
   - 保持行内 `onclick` 传 `event` 与 `event.stopPropagation()`；`@media (hover:none)` 与 hover 媒体块一律不动。
2. **Worktree 行尾删除 `✕`**（`renderSidebar` 第 `7664` 行）：
   - 删除在途 key `wt-delete:<id>` 在 `loadingActions` 时，把 `✕` 文本替换为与 `termIcon` 完全相同的 `.spinner` SVG 字符串（直接复用 `shortcuts` 内已有的 spinner SVG 模板抽成一个常量 `spinnerSvg`，避免复制粘贴两份 12 根 `<line>`），外层 span 加 `aria-busy="true"` 与固定 `display:inline-flex; align-items:center; justify-content:center;`（不 busy 时也保持同盒子尺寸 `width/height` 或等效 padding，避免 `✕` 与 spinner 切换时行右缘抖动）；
   - 外层 `<li>` 的行点击选中不受影响（`deleteWorktree` 首行 `ev.stopPropagation()` 保留）；
   - 把 `✕` 抽成带类名（如 `.wt-delete-btn`）的类选择器样式替代部分内联样式是可以的，但**不改变**它默认字号/颜色/可见条件（仅 active 行显示）——若改内联样式，`ui_test.go` 未钉该行字符串（已 grep `deleteWorktree` 仅 `ui_test.go:800` 的逻辑锚点），仍需保持模板可读且不含 CJK。

### 3.5 锁与超时实现规范（非实例 L1）

#### A. 复用 `loadingActions` Set + 执行令牌表，不接 `acquirePending`

- `loadingActions`（Set）继续作为“哪些 key 在忙”的查询源（`renderSidebar` 等已直接读它）。
- 新增模块内私有 `Map`（如 `buttonBusyRuns`）存 `key → { token, controller, timer, promise }`，解决单纯 Set 的两个缺陷：旧任务晚到的 `finally` 误删新锁、重复点击无法合并到同一 promise。
- 统一助手 `runWithButtonBusy(key, options, task)` 契约（符号名可在实施时定稿并写入 ARCH，但行为必须如下）：
  1. **同步重入检查**：若 `buttonBusyRuns` 中已有 `key` 且未完成，直接返回既有 `promise`（合入，不执行 `task`，不弹 alert）。
  2. **同步建立**：生成唯一 `token`（自增整数即可），创建 `AbortController`（若 `options.timeoutMs > 0`）与计时器，先把 `{token, controller, timer}` 写入 `buttonBusyRuns` 并 `loadingActions.add(key)`，再同步调用 `options.onChange()` 做局部 DOM busy 投影——**以上全部发生在第一个 `await` 之前**。
  3. **执行与信号**：`task(signal)` 被调用，内部把 `signal` 传给 `api(path, { ..., signal })` 或 `fetch`；超时时 `controller.abort()`。
  4. **收尾仅一次**：`finally` 中 `clearTimeout`，且仅当 `buttonBusyRuns.get(key)` 的 `token` 仍等于本次 token 时才删除 map 项与 `loadingActions.delete(key)`；随后调 `options.onChange()` 重算按钮状态（若操作已导航/关弹窗，局部 DOM 更新对隐藏节点也安全；涉及 `renderSidebar()` 时必须包 `if (!state.renamingWT)`）。
  5. `onChange` 投影函数必须是**幂等重算**（按当前 `loadingActions`/map 与其他业务禁用条件重算 `disabled` 与 `aria-busy`），而不是粗暴 `btn.disabled = false` 覆盖其他仍在飞的锁。对于固定两按钮互斥的 LLM 面板，`refreshLlmBusyButtons()` 统一根据 `llm-config` 在飞状态与 `llmBusySource` 计算 Test/Save 的 `disabled` 与 `aria-busy`。

#### B. 超时预算与信号传递规则

| 操作 | `timeoutMs` / Abort 策略 | 依据 |
|---|---|---|
| Worktree Create / Import / Delete / Force delete | 30000ms `AbortController` | git 写操作通常 < 数秒；30s 已足够宽松又避免无限挂锁 |
| Import 候选扫描 `/api/worktrees/unmanaged` | 15000ms `AbortController` | 只读扫描；另由弹窗关闭/重开触发主动 abort |
| `openTagsDir` | **保持既有 10000ms** 不动 | 已有实现与测试预期 |
| LLM `generateBranchName`（config GET + generate POST 串行总预算） | 30000ms `AbortController`（整段共享一个 signal 或分别 20s/20s？**共享一个总预算计时器 + 一个 `AbortController`** 最简单，传给两次 `api` 的 `signal`） | 后端单次上游 LLM 上限 10s，浏览器总预算 30s 大于后端，不会抢先误杀正常请求 |
| LLM `testLLMConnection`（PATCH + test POST）与 `saveLLMSettings`（PATCH） | 共享 `llm-config` 锁，各自一次 `runWithButtonBusy` 持有 30000ms 总预算 | PATCH 本地快、test 上游 10s；30s 充足 |
| `openLLMSettingsDialog` 读取 config | 15000ms `AbortController` | 本地 config 读取；15s 防无限等 |
| Open Terminal / Open Finder | 保持既有 10000ms 不动 | 不改既有行为 |
| DSH missing `npx` launch / `install` / 后续 `restartOperation` | **不新增客户端 `AbortController`**，busy 保持到请求 promise settle（install 的 `npm install -g` 与 npx 首次拉包可能远超 30s；`restartOperation` 自身已有 #167 30s pending 超时管理） | 防止浏览器侧提前 abort 造成“UI 说失败但后台 npm 还在装/已装一半”的新歧义 |
| replacement `Retry`（底层 `refresh()`） | 不新加 abort（不改 `refresh` 签名），锁随 `refresh()` 返回的同一个 promise settle 释放 | `refresh` 自带 single-flight 复用 `refreshInFlight` |

#### C. 超时/网络歧义与错误分类处理

- `fetch` 因 `AbortController.abort()` 拒绝时抛 `DOMException`（`name === "AbortError"`）；断网/连接中断通常是 `TypeError` 且无 `err.status`（`newAPIError` 仅在拿到非 ok HTTP 响应时构造并带 `status`）。
- 因此 catch 内先区分：
  1. **有 `e.status` 的明确 HTTP 回答**（4xx/5xx）：服务端给了确定拒绝或错误，按各函数原有逻辑处理（实例 #167 的 409/404/410 不 alert 收敛不变；Worktree dirty 开 Dirty 弹窗；其余按原 `alert` 或弹窗内错误区展示），不当作“可能已落库的不明写入”。
  2. **超时 `AbortError` 或无 `status` 的网络错误**：对**非幂等写操作**（Create/Import/Delete/Force delete）**绝不自动重发**。先 `try { await refresh(); } catch (_) {}` 做一次快照对账（不抛出新异常覆盖原提示），再给出英文提示，明确“请求超时或连接中断，已刷新列表，请先确认是否已生效再重试”。提示方式默认沿用各函数现有 `alert(...)` 渠道（不新增 modal 内 DOM 容器，减少 HTML 锚点面），文案统一一条英文常量（如 `Request timed out or the connection was lost. The list has been refreshed; check whether it already completed before retrying.`），`TestUICopyIsEnglishOnly` 无 CJK 风险。
  3. **只读请求**（Import 扫描、LLM config 预检、Open Terminal/Finder/Tags 打开本机应用）：失败直接释放 busy 并沿用原错误展示（扫描写列表区错误文本；tags 用原 alert 文案），用户在锁释放后可手动再点即重试。

#### D. `openModal` 重入保护范围（避免误伤 Start/Create）

- **只在 `modal-import-wt` 分支内部**做“已打开/扫描代际”保护：若 `el.open` 已为 true，不重复调 `el.showModal()`（重复对 open modal 调 `showModal()` 在现代规范下是 no-op，但仍显式守卫清晰）；重开扫描时用递增 `importScanSeq` 记录本次扫描序号，迟到响应只在 `seq === importScanSeq` 且弹窗仍 open 时写列表。
- 弹窗关闭监听：给 `#modal-import-wt` 绑定一次 `close` 事件（初始化脚本中绑一次，或复用现有 dialog 关闭监听注册处）或在 `closeModal('modal-import-wt')` 路径使 `importScanSeq++` 并 abort 当前扫描 controller——**推荐在 `openModal` 首次为该弹窗建立闭包/模块级 controller 时绑定一次性 `close` 监听**（放模块级 `let importScanController = null; let importScanSeq = 0;` 加模块初始化绑定一次 `close`，避免每次 `openModal` 重复 `addEventListener` 泄漏监听器），关闭弹窗即 `importScanSeq++` 并 `abort()`。
- **不要**在通用 `openModal` 顶部加全局 `if (el.open) return;`：`promptStartInstance` 会先同步清空 `cmd`/`instName*` 再调 `openModal('modal-start-instance')`，若 modal 已 open 被顶部 return 拦截，`switchStartInstanceTab` 重置也不会执行，导致表单值与 tab 状态不一致。Create/Start modal 保持现有打开语义，Import 分支单独保护即可。

---

## 4. 全量按钮逐面契约

### 4.1 L2：顶栏 `#instance-actions` 与状态文本（PR1）

#### A. 投影函数收口

- `projectInstanceActions(inst)` 是 `restartBtn`、`stopBtn`、`retryBtn`、`deleteBtn` 的 `hidden`、`disabled`、`aria-busy` 以及 `stateText` 的 `hidden`、`textContent`、`aria-busy`（和 `noticeEl` 的 `hidden`/`textContent`/`title`）的**唯一写入者**。
- `syncPendingButtons()` 中 `const actionButtons = document.getElementById("instance-actions")` 之后的整段按钮循环**删除**，改为 `if (typeof renderInstanceActions === "function") renderInstanceActions();`（注意：现有 `syncPendingButtons` 末尾 `if (!actionButtons) return;` 改为直接调 `renderInstanceActions`，或保留 `renderInstanceActions` 自身对 DOM 缺失的安全返回——`projectInstanceActions` 已有 `if (!restartBtn || ...) return;` 保护）。modal Start 的部分保留在 `syncPendingButtons`（PR2 再统一其 `aria-busy`），且放在顶栏委托调用**之前**，避免无 `instance-actions` 时提前 return 漏掉 modal 更新——**调整顺序**：先处理 modal Start，再调 `renderInstanceActions()`。这是 `syncPendingButtons` 内部顺序调整，需在测试里钉住“无顶栏 DOM 时 modal 仍更新、modal 与顶栏互不遗漏”。
- 纯计算建议拆一个无副作用辅助函数 `getInstanceActionBusy(inst, flight, pendingsLookup)` 或直接内联在 `projectInstanceActions`（为让 `instance_actions.test.mjs` 无需新增 slice 也能跑，**默认直接内联在 `projectInstanceActions` 内，不新增它引用的外部函数**，除非把新纯函数加进测试 `sliceBlockQuoted` 列表——实施者二选一并在测试 harness 同步）。为减少切片脆弱性，**默认内联**：

| 元素 | `visible`（即 `!hidden`） | `disabled`（仅 `visible` 时有意义；代码统一写 `visible && busyLock`） | `aria-busy`（写字符串 `"true"`/`"false"`，基于 `visible`） |
|---|---|---|---|
| `restartBtn` | `pendingReplacement` 时 false；否则 `model.Restart` | `visible && (model.disabled \|\| startPending)`，其中 `startPending = findPendingFor(inst.id, ["restart","start"])` | `String(visible && startPending)`（注意：若只有 `instanceActionInFlight` 无 `startPending` 的窗口不存在，因为无 await 间隔；为稳妥可 OR 上 `(model.disabled && <本次触发是 restart>)`——无独立字段时不加，纯用 `startPending`） |
| `stopBtn` | `pendingReplacement` 时 false；否则 `model.Stop` | `visible && (model.disabled \|\| stopPending)`，`stopPending = findPendingFor(inst.id, ["stop"])` | `String(visible && stopPending)` |
| `retryBtn` | `pendingReplacement` 时 false；否则 `inst.status === "stopping"`（保持现行 `retryVisible`） | 保持现行逻辑：`!(retryCapable && !stopPending && !model.disabled)`（其中 `retryCapable = visible && inst.stop_attempt_failed === true`，`model.disabled` 已含 `instanceActionInFlight`） | `String(visible && stopPending)`（正常 `stopping` 下 `stopPending` false 时 Retry 只 disabled 不 busy；点 Retry 后 `stopPending` true 时 Retry busy） |
| `deleteBtn` | `pendingReplacement` 时 false；否则 `model.Delete` | `visible && (model.disabled \|\| deletePending)`，`deletePending = findPendingFor(inst.id, ["delete"])` | `String(visible && deletePending)` |
| `stateText` | `pendingReplacement` 时 false；否则 `!!model.stateText`（即服务端 `starting`/`stopping`） | 不设 `.disabled`（span 无此 IDL） | `String(visible)`（可见即服务端 starting/stopping，正在推进） |
| `noticeEl` | 现行 `pendingNotice` 条件（在 `pendingReplacement` 分支保持隐藏并清 `title`） | — | — |

- 顶栏四个 `<button>` 在 HTML 静态标签上保持原样（`restart-btn` 初始文本 `"Start"`、`title="Start"` 等不动，PR1 只改 CSS 和 JS 投影；`ui_test.go` 若扫 HTML 片段零风险）。
- `projectInstanceActions` 原有焦点回落代码（`focusedAction.hidden` 时按 `stateText` → `.tab.active` → `blur()`）逐行保留不动；普通 disabled 变化不抢焦点。
- `hidden` 按钮的 `disabled` 现行写法是 `btn.disabled = !!(visible && busy)`（隐藏时写回 `false`）；`retryBtn` 隐藏时写 `disabled = true`（初值）还是 `false` 不影响像素，保持现行表达式最小改动，测试只断言可见按钮与必要的不变量。

#### B. 交接时序对照（对应后端真实语义）

1. **运行中点 Stop，进程 0.3s 内停完**：
   - 入口同步段顺序为：`instanceActionInFlight.add(id)` → `renderWorkspace()`（此时 `model.disabled=true`，按钮已 `disabled`，但 `findPendingFor` 尚未建立）→ `stopOperation` 内同步 `acquirePending` → `syncPendingButtons` → 委托 `renderInstanceActions()`（此时 `stopPending=true`，补齐 `aria-busy="true"`）。
   - 两段之间没有任何 `await`，浏览器在同一 JS 任务结束后的 rendering steps 才 paint，因此**用户看到的第一帧**已经是 `aria-busy="true"` + spinner + `disabled` 的最终 DOM；测试应断言入口调用后（首个 `await` 未兑现前）的 DOM 状态，而非中间一次 `renderWorkspace` 调用的瞬时值。
   - **禁止的改法**：不得在外层 `stopInstance`/`restartInstance`/`deleteInstance` 里提前调用 `acquirePending` 再调 `*Operation`——`*Operation` 内部会再次 `acquirePending`，第二次拿到 `isNew=false` 时直接返回 `acquired.pending.promise`，而此刻 `pending.promise` 尚未赋值（`undefined`），会导致外层提前 `return` 一个 `undefined` 而丢失真正的请求 Promise。必须保持“入口加 flight 锁 → `*Operation` 内部首次 acquire”的现有封装。
2. **运行中点 Stop，超过 1s 未停完（常见：PTY grace 5s）**：
   - 后台已 `enterStoppingOnce` 持久化 `stopping`。若 2s 轮询先看到 `stopping`：立即切到 `stopping` 布局（`Stop` 隐藏、`Stopping…` spinner、Retry disabled/可用按 flag），此时本地 `stopPending` 可能还在（Retry disabled）或按钮已隐藏。
   - 若 1s HTTP 先返回 409 `stop_in_progress`：前端 `stopOperation` `refresh()`（拿到 `stopping`）→ `releasePending`（`syncPendingButtons` 调统一投影）→ 外层 `instanceActionInFlight.delete` + `renderWorkspace()`。结果：本地 `stop` pending 与 flight 均释放，但 `inst.status === "stopping"` → `stateText` 显示 `Stopping…` 且 `aria-busy="true"`（spinner 继续转），`Retry Stop` 按 `stop_attempt_failed` 决定 disabled/enabled，**不再出现裸按钮无反馈真空期**。若此刻 `stop_attempt_failed=false` 且后台仍在跑，Retry 保持 disabled 直到停止完成或失败。
3. **stopped 点 Start（`restartInstance`）**：
   - POST `/restart` 发出前已 `instanceActionInFlight.add(oldId)`；`restartOperation` 同步建 `restart` pending。旧卡上 `Start` busy spinner、`Delete` 只 disabled。
   - 服务端原子 commit 后（Spawn 仍在跑），2s 轮询拉到新快照：`handleReplacementContinuation` 自动选中新 ID（新 tab 出现，旧 tab 已被替换），新实例 `status="starting"`：Web kind 出中央 starting 旋转卡，PTY 顶栏显示 `Starting…` + spinner 与可用 `Stop`。
   - 若 POST 比轮询先返回（快启动/快 preStart）：`restartOperation` 内 `await refresh()` 后 `selectInstance(res.id)` 同样切到新实例。两条路径交接目标一致。
4. **stopped 点 Delete**：
   - `confirm` 取消：不取任何锁，按钮原样。
   - `confirm` 确定：同任务内取 flight 锁与 `delete` pending → `Delete` spinner（`Start` 只 disabled）→ POST + `refresh`（或轮询先看到实例消失切邻项）→ 释放锁。`checkPendingConfirmed` 不加 `delete` 分支（避免实例还没从快照消失就误释放按钮锁；Delete 生命周期本来就由 POST+refresh/finally 收尾，最长 30s 有界超时兜底）。

### 4.2 L2 扩展：Start Instance modal `Start` 与 DSH missing（PR2）

1. **Modal `Start`（`#start-instance-btn`）**：
   - `doStartInstance` 保持第一行同步 `acquirePending({ createPending: true, worktreeID: state.activeWT, action: "create" })`，不改。
   - 抽一个小函数 `isCreatePendingActive()` 返回 `[...pendingActionsByKey.values()].some(p => p.createPending && !p.timedOut)`（或直接遍历 `pendingActionsByKey` 不用展开数组，零分配：`for (const p of pendingActionsByKey.values()) if (p.createPending && !p.timedOut) return true; return false;`）。`syncPendingButtons` 与 `updateDshStartAvailability` 共用。
   - `syncPendingButtons` 对 modal Start 按钮同时写 `btn.disabled = createPendingActive` 与 `btn.setAttribute("aria-busy", String(createPendingActive))`（modal Start 只有 `#start-instance-btn` 一个提交入口，`modalButtons` 过滤条件保持现状即可）。在 `syncPendingButtons` 因 timeout/release 恢复按钮时 `aria-busy` 同步归 `"false"`。
   - `updateDshStartAvailability` 中所有给 `btn.disabled` 赋值的分支统一改为：
     - 非 remote dsh 分支：`btn.disabled = isCreatePendingActive()`；
     - 探测失败 / missing / 版本不够 / 其他远端不可用的 return 分支：`btn.disabled = true`（createPending 期间本来就该 true）；
     - 远端探测通过分支（`9015` 附近）：`btn.disabled = isCreatePendingActive()`（不能无条件写 false）；
     - 另注意探测 await 完成后（`8989` 后）若 `createPendingActive` 已在飞，同样受上面统一表达式保护。
     - 若用户在 createPending 在飞期间把 active tab 切离 `dsh-web` 再切回，`updateDshStartAvailability` 也不会把 Start 误解锁；Start 文案保持 `"Start"`，busy spinner 由 `.form-actions button[aria-busy="true"]` 自动画出。
   - `#modal-start-instance` 的 `Cancel` 与 `✕`：createPending 期间保持可点（与现行一致，允许用户关闭弹窗；#167 的 post-refresh 选择保护已处理用户切走选择的情况），不加 disabled。
2. **DSH missing `_chooseMissingAction`**：
   - `setBusy` 保持“禁用弹窗全部按钮 + 切 progress + 清 error 显示”，并补充 `aria-busy`：给当前触发按钮设 `aria-busy="true"`，其余按钮设 `aria-busy="false"`。为避免改 `setBusy` 调用签名太多，把签名定为 `setBusy(busy, text, busyButtonId)`（第三参数可选；`setBusy(false)` 时忽略第三参数，遍历所有按钮写 `b.disabled = false`、`b.setAttribute("aria-busy", "false")`，并把 `dsh-missing-install` 的 `textContent` 恢复为 `"Install now (npm install -g)"`；`setBusy(true, text, id)` 时按 `b.id === id` 决定 `aria-busy`）。同时注意现有 `setBusy(true, ...)` 每次调用都执行 `if (errorEl) errorEl.hidden = true`——第二阶段从 launch 切到 restarting 更新 progress 文案时再次调 `setBusy(true, ...)` 会隐藏 errorEl（此时还没新错误，合理）并保持按钮全 disabled。
   - `npx` 分支（action === `'npx'`）：
     1. 函数入口第一行加整体防重守卫：若 `dlg` 当前处于 busy（例如用一个实例字段 `this._missingBusy` 布尔值或检查 `btnInstall.disabled` 不可靠因 install 可能本就 display:none——**用显式实例字段 `this._missingActionInFlight`** 最稳，初始 `false`，`setBusy` 里同步维护 `this._missingActionInFlight = busy`），`if (this._missingActionInFlight) return;`。这一步必须放在任何 `await` 与二次确认分支**之前**，同时保护 `npx` 和 `install`（`install` 第一次点击不取 busy，`_installConfirmFor` 两步状态照常；只有真正执行时才 `setBusy(true,...)` 置 `_missingActionInFlight=true`）。
     2. `npx`：`this._installConfirmFor = null;`（避免与 install 确认态串扰），`setBusy(true, 'Launching with npx…', 'dsh-missing-npx')` → `await api('/api/instances/dsh/launch', ...)` → 成功后 `setBusy(true, 'Restarting the instance…', 'dsh-missing-npx')`（progress 文案更新，按钮保持全 disabled，npx 保持 `aria-busy=true`）→ 进入共享 `restartOperation(id)` 段。
     3. `install`：二次确认检查保持在前（未确认时只改按钮文案并 return，**不**调 `setBusy`、不置 `_missingActionInFlight`）；确认通过后 `_installConfirmFor = null`、`setBusy(true, 'Running npm install -g @deepseek-ai/dsh …', 'dsh-missing-install')`、POST install；若 `res.resolved_bin` 有值按原逻辑更新 progress 文案（调用 `setBusy(true, 'Installed: ... — restarting the instance…', 'dsh-missing-install')` 或直接改 progress textContent 并保持 busy，推荐直接更新 progress textContent 以免重复循环遍历，效果相同）。
     4. 共享尾部 `restartOperation`：`result.ok` → 关弹窗（**关弹窗成功后也要在 `finally` 或关窗前清 busy 状态/复位内部 `_missingActionInFlight`**，否则下次同实例再弹出 missing 对话框时残留 busy！最稳妥：`try/catch` 内不手动散落 `setBusy(false)`，改在 `finally` 里**若弹窗仍 open 则 `setBusy(false)`，若弹窗已关闭则仅复位内部字段与按钮 `aria-busy`/disabled**——统一封装 `resetMissingBusy()` 在 `finally` 调用，保证无论成功关窗还是失败留窗，内部锁一定释放、下次打开按钮可用且文案 idle）。错误展示：失败留在弹窗时在 `setBusy(false)` 之后写 `errorEl.hidden=false; errorEl.textContent=...`（注意顺序：`setBusy(false)` 若做 `errorEl` 处理——现有 `setBusy` 只在函数体里每次执行 `if (errorEl) errorEl.hidden = true`，包括 `setBusy(false)`！看 `:1105`：`if (errorEl) errorEl.hidden = true;` **无条件执行**，所以现有代码 `setBusy(false)` 后紧跟 `errorEl.hidden=false` 才能显示错误，顺序必须保持“先 `setBusy(false)` 后写 errorEl”——在 `catch` 与 `!result.ok` 分支保持这个顺序，`finally` 若再调一次 `setBusy(false)` 会把刚写的 errorEl 又隐藏掉！**坑！** 正确设计：`setBusy(busy, text, busyButtonId)` 只在 `busy === true` 时隐藏 `errorEl`，`busy === false` 时不动 `errorEl`（交给错误分支自己写/显示，打开新对话框 `_showMissingDialog` 本来就显式 `errorEl.hidden = true`）；然后 `finally` 统一调 `setBusy(false)` 也不会吞错误。这一点写进测试断言！）
   - 总结 DSH `setBusy` 修订要点（防自相矛盾）：`setBusy` 只在 `busy=true` 时隐藏 errorEl；`setBusy(false)` 恢复按钮可用、清全部 `aria-busy`、恢复 install idle 文案、隐藏 progress；`try/catch` 的错误分支在 settle 时写 errorEl（或 `finally` 在成功后不碰 errorEl），测试钉住“失败时 errorEl 最终可见且 progress 隐藏、按钮全部恢复可用”。

### 4.3 L1：Worktree、扫描、tags 与 replacement Retry（PR3 / PR4 部分）

按 §3.5 的 `runWithButtonBusy` 规则，各按钮具体行为：

1. **Import `↓` 与候选扫描**（PR3）：
   - `openModal('modal-import-wt')`：
     - 若 `el.open` 已为 true：不重复 `showModal()`；若当前有扫描在飞，直接返回（不重启扫描）；若无扫描在飞（例如上次失败或已完成，用户主动再点 `↓`），可以触发一次重新扫描或保持现状——默认：**已打开时直接 return，不重新扫描**，避免用户正在看列表/输入时列表被刷新打断。
     - 未打开时：先把 `wtImportName` 旧值不动（保持现状不清输入）或按现状处理（原代码不清 `wtImportName`），`list.style.display = 'block'`（原代码扫描前 `display:'none'`，`Scanning...` 不可见——现在弹窗立即打开，必须把 `list.style.display = 'block'` 在扫描前设好，否则 `Scanning...` 区域还是 `display:none` 看不见！核对 `:8835` 原代码确实先 `list.style.display = 'none'`，成功后才 `block`，catch 也设 `block`。改为扫描前就 `list.style.display = 'block'` 显示 `Scanning...`），写 `list.innerHTML = '<div style="padding:8px;color:var(--text-secondary)">Scanning...</div>'`（复用原英文字符串零新文案），调 `el.showModal()`，**然后**才开始 `await api(...)`。
     - 扫描请求带 15s `AbortController` signal；用 `importScanSeq` 与 `importScanController` 管理；弹窗 `close` 事件递增 seq 并 abort；响应/错误落笔前检查 `seq === importScanSeq && el.open`；成功后 `list.style.display = 'block'` 写候选或 `No unmanaged worktrees found`；失败写现有风格 `<div style="padding:8px;color:var(--danger-text)">Error: ${escapeHtml(e.message)}</div>`（**顺手修 XSS/注入**：原代码 `:8876` 直接 `Error: ${e.message}` 拼 innerHTML 未转义，`e.message` 来自服务端错误文本——既然本次要改这一行渲染，用 `escapeHtml(e.message)` 或 `textContent` 构建节点，是同一行代码的安全最小写法，不扩大范围）。注意 `escapeHtml` 函数在 `index.html` 中定义名就是 `escapeHtml`（`renderSidebar` 用过），确认可用。
     - 候选行内 `Import` 按钮 DOM 不变（仍是 `document.createElement("button")`），但其 click handler 调 `doImportWorktreePath(c.path, btn)` 或把触发按钮传给统一函数（给 `doImportWorktreePath`/`doImportWorktree` 加可选第二参数 `sourceBtn`；底部 HTML `onclick="doImportWorktree()"` 不传则默认取底部 `#import-wt-submit`——给底部 Import 加一个 id 如 `id="wt-import-submit"` 方便投影，新增 id 不破坏任何既有锚点）。投影函数 `syncImportButtonsBusy()` 遍历 `#modal-import-wt` 内所有文本为 `Import` 或直接收集的按钮列表（直接给候选按钮加统一 class 如 `className = "import-row-submit"` + 底部 `id="wt-import-submit"`，选择器 `'#wt-import-submit, #import-candidates .import-row-submit'`，不依赖 `textContent` 匹配，避免以后改文案失效）：
       - 当 `"wt-import"` 锁在飞：全部匹配按钮 `disabled=true`、`aria-busy` 默认 `"false"`，仅当前触发按钮 `aria-busy="true"`（由 `importBusySource` 存按钮引用或候选 path 判断——存按钮引用最直接，但若列表重绘节点替换则引用失效；import 在飞时不会重绘候选列表，存引用安全；为稳妥存 `sourceKey`：底部用 `"manual"`，行内用 `c.path`，按钮上写 `btn.dataset.importKey` 比对）。
       - 锁释放后：所有按钮 `disabled=false, aria-busy="false"`。
2. **Create `Create`**（PR3）：
   - 给 Create 按钮加 `id="wt-create-submit"`（保留 `class="primary"` 与原 `onclick="doCreateWorktree()"`）。
   - `doCreateWorktree` 用 `runWithButtonBusy("wt-create", { timeoutMs: 30000, onChange: syncCreateWorktreeBusy }, async (signal) => { ... })`：
     - `syncCreateWorktreeBusy` 按 `loadingActions.has("wt-create")` 写该按钮 `disabled` 与 `aria-busy`（用 `setAttribute`/`aria-busy` 字符串属性，不写全局样式 hack）；
     - body 在函数开头同步从 DOM 读取构造（与现状一致，锁建立后读取或读取后同任务建立锁均可，读取不 await）；
     - 成功路径 `closeModal("modal-create-wt"); await refresh(); selectWorktreeByID(res.id);` 放在 task 内原顺序执行，`finally` 释放锁（弹窗已关，`onChange` 对隐藏按钮恢复 enabled 无害，下次打开弹窗按钮是可用态）；
     - 错误按 §3.5.C：有 `e.status` → `alert(e)`（与原 `catch (e) { alert(e); }` 一致，注意原代码 `alert(e)` 对 Error 对象会显示 `"Error: ..."` 字符串化，保持 `alert(e)` 不改用户已见格式）；超时/网络不明 → refresh 对账后 `alert` 英文对账提示。
3. **Import 提交**（PR3）：
   - `doImportWorktreePath(path)` 设置 `wtImportName.value = path` 后 `await doImportWorktree(path)`（把 `sourceKey` 传进去，如 `doImportWorktree(sourceKey = "manual")`，HTML `onclick` 不传即 `"manual"`，`doImportWorktreePath` 传 `c.path` 或按钮元素 data key——统一传字符串 `sourceKey` 最简单，行内按钮 `btn.dataset.importKey = c.path` 并在 click 里调 `doImportWorktreePath(c.path)` 内部用 `c.path` 作 sourceKey）。
   - 锁 key 固定 `"wt-import"`，用 `importBusyKey`（模块级变量或复用 `buttonBusyRuns` entry 上存 `sourceKey`）记录触发来源；`onChange` 调 `syncImportButtonsBusy()` 遍历 `#wt-import-submit` 与 `.import-row-submit`：全部 `disabled = importBusy`；`aria-busy` 仅 `importBusy && btn.dataset.importKey === importBusySource`（底部按钮静态 `data-import-key="manual"`）为 `"true"`。
   - 成功：POST 用 `{ name }`（入口捕获的 name 快照），成功后若 `document.getElementById("wtImportName").value === name` 则清空；`closeModal` → `refresh` → `selectWorktreeByID`。失败：按 §3.5 的 C 小节（原行为是 `catch (e) { alert(e); }`，明确 HTTP 错误保持 `alert(e)`）。
4. **Worktree 行内 `✕` 删除**（PR3）：
   - `deleteWorktree(id, ev)`：`ev.stopPropagation()` → 若 `loadingActions.has("wt-delete:" + id)` 直接 return → `confirm("Delete worktree?")` 取消则 return → 通过 `runWithButtonBusy("wt-delete:" + id, { timeoutMs: 30000, onChange: safeRenderSidebar }, task)` 包裹请求与收尾（`safeRenderSidebar` 内部 `if (!state.renamingWT) renderSidebar();`）。
   - `renderSidebar` 中行尾 `✕` 根据 `loadingActions.has("wt-delete:" + w.id)` 渲染 spinner SVG 或 `✕`（见 §3.4 第 2 项）。
   - `worktree_dirty` 分支 `showWorktreeDirtyDialog(id, e.body); return;` 会走 task 返回 → `finally` 释放 `wt-delete:<id>` 锁并安全重绘 sidebar（此时 Dirty 弹窗已 showModal 打开，底层 sidebar 重建在 modal 下不可见且保留重命名守卫，安全）。`state.activeWT === id` 清 null、`refresh()`、`ignored_destroyed` alert 均在 task 内保持原顺序；超时/网络不明分支先 `refresh()` 再 alert 对账提示。
5. **Dirty `Force delete`**（PR3）：
   - `forceDeleteDirtyWorktree()` 保持：
     - `const id = dirtyDeleteID; if (!id) return; const btn = ...;`
     - 若 `loadingActions.has("wt-force-delete")` 直接 return（防第二击连点再发请求）；
     - `if (btn.dataset.confirm !== "1") { ...原两步文案...; return; }`（锚点 `Confirm force delete?` 与 `btn.dataset.confirm = ""` 保留）。
   - 真正请求段用 `runWithButtonBusy("wt-force-delete", { timeoutMs: 30000, onChange: syncForceDeleteBusy }, ...)`：`syncForceDeleteBusy` 设置 `btn.disabled = busy`、`btn.setAttribute("aria-busy", String(busy))`（busy 时 `.form-actions button[aria-busy="true"]::before` 自动加 spinner，**不改按钮长确认文案**以保留锚点与清晰警示，按钮宽度在 dialog 内 wrap 正常；若设计稿认为长文案加 spinner 太宽，busy 时文案改 `"Force deleting…"` 英文——**为保锚点与最小风险默认不改文案**，Phase 0 若改文案需同步 `ui_test.go` 锚点断言但保留 `"Confirm force delete?"` 首击字符串不动，因为首击文案不被改！长确认文案只在首击和 idle 显示，busy 时改成短文案不影响 `Confirm force delete?` 与 `btn.dataset.confirm` 断言——默认仍保持原长文案只加 spinner，除非 owner 在设计稿选短文案）。
   - 成功：`closeWorktreeDirtyDialog()`（清 `dirtyDeleteID`）→ `if (state.activeWT === id) state.activeWT = null; await refresh();`；失败：有 `e.status` 走原 `errorEl` 逻辑（`btn.dataset.confirm = ""; btn.textContent = "Force delete"; errorEl.hidden = false; errorEl.textContent = ...`），超时/网络不明先 `refresh()` 对账、`btn.dataset.confirm = ""`、显示对账英文提示到 `errorEl`（**force delete 失败提示区已有 `errorEl` 在弹窗内，优先写弹窗内 `errorEl` 而非 alert**，体验更好且复用现有 DOM）；`finally` 释放锁时 `syncForceDeleteBusy` 只在弹窗仍 open 且 `dirtyDeleteID === id` 时恢复 `btn.disabled=false`（避免把下一次刚重置的按钮状态覆盖——token 机制已防旧 run 释放新锁，加上 `dirtyDeleteID === id` 双保险）。注意 `showWorktreeDirtyDialog` 每次打开已重置 `btn.dataset.confirm = ""` 和 `btn.textContent = "Force delete"`，也要确保打开时 `btn.disabled = false`、`btn.setAttribute("aria-busy", "false")`（`runWithButtonBusy` 释放时已恢复，再加一行在 `showWorktreeDirtyDialog` 重置段兜底幂等无害）。
6. **`openTagsDir`（Edit templates 铅笔）**（PR3）：
   - 用 `loadingActions` key `"tags-open"`（可以直接用 `runWithButtonBusy("tags-open", { timeoutMs: 10000, onChange: syncTagsDirBusy }, ...)` 替代手写的 10s controller 代码——保持 10s 与相同 catch 文案 `alert("Failed to open tags directory: " + e.message)`；注意 `api("/api/tags/open-dir", { method: "POST", signal })` 把 `signal` 传进 `opts` 原有结构）。
   - `syncTagsDirBusy` 操作 `#template-edit-btn`：`el.classList.toggle("loading", busy)`、`el.setAttribute("aria-busy", String(busy))`，busy 时 `el.innerHTML = spinnerSvg`（12×12 `.spinner`），非 busy 时恢复铅笔 SVG 字符串（把现有 HTML 里的铅笔 SVG 原样抽成常量 `templateEditIconSvg` 或在 JS 里常量字符串，保证像素路径一致；首次页面加载 HTML 已有铅笔 SVG，`syncTagsDirBusy` 只在点击/结束时运行，结束时恢复同路径 SVG）。`.wt-action-btn.loading` 已有 `pointer-events:none; cursor:wait` 生效。
7. **replacement 占位卡 `Retry`**（PR4）：
   - `renderInstanceStatusPanel` 的 `pendingReplacementFor` 分支生成按钮 HTML 时读取 `loadingActions.has("replacement-retry")`：若 busy 输出 `<button class="btn-busy-host" disabled aria-busy="true" onclick="retryReplacementContinuation()" title="Retry">Retry</button>`，否则 `<button class="btn-busy-host" aria-busy="false" onclick="retryReplacementContinuation()" title="Retry">Retry</button>`（或在不忙时省略 `disabled` 属性，忙时带 `disabled`）。
   - `retryReplacementContinuation` 改为：若 `loadingActions.has("replacement-retry")` 直接 return 既有 promise（或 return）；用 `runWithButtonBusy("replacement-retry", { timeoutMs: 0, onChange: syncReplacementRetryBusy }, () => refresh())`（`timeoutMs: 0` 表示不额外设 timer，复用 `refresh` 自身 promise）；`onChange` 局部更新当前 DOM 里的该按钮（通过 `#instance-status-panel button[onclick*="retryReplacementContinuation"]` 或直接给按钮一个 id `id="replacement-retry-btn"` 更干净——`renderInstanceStatusPanel` 生成的 HTML 加 `id="replacement-retry-btn"`，`syncReplacementRetryBusy` 按 id 取元素设置 `disabled`/`aria-busy`，若元素已因面板重绘替换则按新元素重设，幂等）。
   - 注意 `projectInstanceActions` 对 `pendingReplacement` 分支隐藏所有顶栏按钮并 return（不涉及这个 Retry），不受影响。

### 4.4 L1：LLM 按钮（PR4）

1. **共用互斥模型**：
   - `llm-generate`：独立 key，锁 `AI Generate` 自身。
   - `llm-config`：Test 与 Save **共用同一把互斥锁**（因为 `testLLMConnection` 第一步会 PATCH 写配置）；模块变量 `llmConfigBusyAction = null`（`"test"`、`"save"` 或 `null`），由 `onChange`/`refreshLlmConfigButtons()` 统一投影：
     - `busy = loadingActions.has("llm-config")`；
     - Test 按钮（给它加 `id="llm-test-btn"`，保留 `type="button"` 和 `onclick="testLLMConnection()"`）：`btn.disabled = busy`，`aria-busy = String(busy && llmConfigBusyAction === "test")`；
     - Save 按钮（给它加 `id="llm-save-btn"`，保留 `class="primary"` 与 `onclick="saveLLMSettings()"`）：`btn.disabled = busy`，`aria-busy = String(busy && llmConfigBusyAction === "save")`；
     - `runWithButtonBusy` 的 `onChange` 在加锁后同步执行（此时 `llmConfigBusyAction` 须已先赋值为 `"test"`/`"save"`）与释放后执行（释放前先确认 token 匹配，释放后把 `llmConfigBusyAction` 置 `null` 再 `onChange`——简单做法：不用 `runWithButtonBusy` 泛化 `llm-config`，直接由 `testLLMConnection`/`saveLLMSettings` 共用一个小包装 `runLlmConfigBusy(source, task)` 内部设置 `llmConfigBusyAction`，`finally` 仅当本次仍持锁时清空并释放 `loadingActions`，顺序明确不出错）。
   - `Cancel`（关闭 LLM Settings）与 `✕` 在 Test/Save busy 时：保持可点（关闭 `<dialog>` 不会取消请求，请求 settle 后写隐藏 dialog 内的 `#llm-test-result`/`#llm-settings-error` 或关已关的 dialog——**注意坑**：若 `saveLLMSettings` 在飞时用户手动 Cancel 关了 dialog，随后 Save 成功，`closeLLMSettingsDialog()` 对**已经关闭**的 `<dialog>` 调 `.close()` 按 HTML 规范是 no-op 不抛错（`close()` 只在非 open 时不做事），安全；但若用户关闭后又立刻点入口重新打开 LLM Settings，旧 Save 完成时把**新打开的**弹窗关掉了！同理 `testLLMConnection` 迟到结果会写进新会话表单的结果区）。
   - **处理“在飞期间关弹窗又重开”竞态（通用最小规则）**：对上述写 LLM 操作，busy 期间是否直接禁用弹窗的 Cancel/✕ 更干净？dsh missing 的 `setBusy` 就是 busy 期间禁用全部按钮（含 Cancel/Close），防止写配置在飞时关窗状态混乱。对 LLM Settings 弹窗采用同样清晰的契约：
     - Test 或 Save busy 时：**同时禁用 `Cancel` 和 `✕`**（给 LLM Settings 的 Cancel 加 `id="llm-cancel-btn"`，✕ 是 `.modal-close-btn` 且 `onclick="closeLLMSettingsDialog()"` 可用选择器 `#dialog-llm-settings .modal-close-btn` 选中，不改其外观只 `disabled=true`——`.modal-close-btn` 被 disabled 时无全局 disabled 样式但鼠标点不动；Esc 键关闭 `<dialog>` 原生 `cancel` 事件绕过按钮 disabled！还需在 dialog `cancel` 事件上 `if (llmConfigBusy) event.preventDefault();` 阻止 busy 期间 Esc 关闭）。
     - 评估成本：加 `cancel` 事件守卫约 4 行 JS + 禁 2 个关闭按钮，彻底消除“关窗重开被旧响应关掉/写入”的竞态，值得做。测试钉住“busy 时 cancel 事件 preventDefault、close 按钮 disabled，settle 后恢复”。Create/Import modal 同理：Create/Import 写请求 busy 期间若允许关弹窗，`closeModal` 后迟到的成功分支会再次 `closeModal`（no-op）并 `selectWorktreeByID(res.id)` 改变用户选择——但 #167/doCreateWorktree 原本就允许选择变化？Create worktree 原本成功后总是 `selectWorktreeByID(res.id)`；若用户 busy 期间关弹窗去干别的，成功后又跳选新 worktree 会打断用户。为避免扩大交互变更，**Worktree Create/Import 采用与 LLM 一致的“busy 期间禁用本弹窗 Cancel/✕ + 阻止 Esc cancel”规则**（统一原则：非实例表单写请求 busy 期间，提交按钮与关闭出口都锁定，和 dsh `setBusy` 一致；实例 Start 弹窗 createPending 保留 #167 既有的“允许关窗/切选择”合同不改！）。把这条作为统一 L1 表单弹窗规则写清楚：
       - **L2 Start Instance modal**：保留 #167 合同，createPending 只禁 `Start` 提交入口，Cancel/✕/tab 可动（由 generation/selection 守卫兜底）。
       - **L1 表单提交弹窗（Create worktree、Import worktree、LLM Settings、Dirty worktree、DSH missing）**：写操作 busy 期间禁用该弹窗的提交按钮、互斥按钮与 Cancel/✕ 关闭按钮，并 `cancel` 事件 `preventDefault()` 阻止 Esc 关闭；只读扫描（Import `Scanning…` 阶段）**不锁关闭**（关闭即 abort 扫描，完全无副作用，随时可关）。Dirty worktree 只有 Force delete 真正发请求阶段才锁，首击二次确认阶段不锁。这样规则既统一又诚实：写请求一旦发出就不假装“取消窗口=取消服务端操作”，并防迟到响应干扰新会话。
     - 上述 modal 的 `cancel` 事件监听各绑定一次（模块初始化或紧挨现有 `modal-wt-dirty` cancel 监听附近注册，复用同一个守卫函数 `guardBusyDialogCancel(event)` 检查该 dialog 是否有写 busy key），避免每次 open 重复绑定。

2. **各函数精确步骤**：
   - `generateBranchName`：
     1. 读 `task`，空则 `alert("Please enter a task description first.")` return（同步校验在锁前）。
     2. 若 `loadingActions.has("llm-generate")` 直接 return（合入或忽略均可，按钮已 disabled）。
     3. 取锁（30s 总预算 controller），同步 `btn.disabled = true; btn.textContent = "Generating..."; btn.setAttribute("aria-busy", "true");`（从取锁到改 DOM 同步完成，覆盖后续 config fetch 全程）。
     4. `try` 内：`await api("/api/llm/config", { signal })`（注意 `api` 的 `opts` 合并：传 `{ signal }` 即可，`fetchAPI` 默认 GET）→ 若 `!cfg.available`：`openLLMSettingsDialog()` 后 `return`（在 `finally` 释放 `llm-generate` 锁）→ 否则 `await api("/api/llm/generate", { method: "POST", body: JSON.stringify({ task_description: task }), signal })` → 写 `wtBranchName` 与 preview（原代码行不变）。
     5. `catch (e)`：保持原 `alert("AI generation failed: " + (e && e.message ? e.message : e))`（原代码 `alert("AI generation failed: " + e.message)` 直接保留或安全取 message 均可，默认保留原表达式不动文案格式）。
     6. `finally`：`btn.disabled = false; btn.setAttribute("aria-busy", "false"); btn.textContent = "AI Generate";` 释放 `llm-generate` 锁和计时器。**不调用 `updateAIGenerateButtonState()`**（它会多发一次 `/api/llm/config` GET），`.muted` class 保持原状（按钮原本是否 muted 不因一次生成成功/失败改变配置状态；若生成期间配置在别处被改，下一次打开弹窗或 `loadLLMSettingsVisibility` 会刷新，不在本任务扩张）。
   - `openLLMSettingsDialog`：
     - 用 `runWithButtonBusy("llm-open-settings", { timeoutMs: 15000, onChange: syncLlmSettingsEntryBusy }, ...)`，`syncLlmSettingsEntryBusy` 按锁写 `#btnLLMSettings` 的 `disabled` 与 `aria-busy`（该按钮在 `.form-actions` 内自动有 spinner 样式）。若 dialog 已 `open`（`document.getElementById("dialog-llm-settings").open`），入口直接 return 不重复加载/弹窗（用户正常点不到背景里的入口按钮，只防程序重入）。
     - `task(signal)` 内：`api("/api/llm/config", { signal })` 填字段与 `onLLMProtocolChange()` 原逻辑不动；catch 写 `errorDiv` 原逻辑不动；最后 `dialog.showModal()`（若未 open）原逻辑不动；`finally` 释放锁恢复入口按钮。
   - `saveLLMSettings` / `testLLMConnection`：
     - 入口检查 `loadingActions.has("llm-config")` 直接 return；
     - 用 `runLlmConfigBusy("save" | "test", task)` 同步设锁与 `llmConfigBusyAction`，`onChange` 一次更新 Test、Save、LLM Cancel、LLM ✕ 四个按钮的 `disabled` 与触发按钮 `aria-busy`；`dialog` 的 `cancel` 事件在锁期间 `preventDefault()`；
     - `task(signal)` 内 API 调用补 `signal`（PATCH body 与原字段完全一致），成功/失败写结果区/错误区逻辑与文案（`Testing...`、`OK! Generated: ...`、`Failed: ...`、`Save failed: ...`）全部原样保留；
     - `saveLLMSettings` 成功 `await loadLLMSettingsVisibility(); closeLLMSettingsDialog();` 保持在 task 内（在 `finally` 释放锁前关窗，所以关窗时按钮还 disabled，释放后弹窗已隐藏，下次打开时按钮已恢复 enabled——`finally` 的 `onChange` 在关窗后执行把按钮 `disabled=false` 恢复，正好保证下次打开是干净状态）；
     - `finally` 释放锁、`llmConfigBusyAction = null`、调 `onChange` 恢复所有按钮 enabled/`aria-busy="false"`（以及取消 `cancel` 拦截条件）。

### 4.5 既有 L1 小补齐与 L0 清单

- **Open Terminal / Open Finder**（PR4）：`shortcuts` 模板里两个 `<span class="wt-action-btn ...">` 加 `aria-busy`（`"true"`/`"false"`），`.spinner` 加入 reduced-motion 停转名单；不改键名、不改 10s、不改标签类型与几何。
- **DSH `install`**：按 §4.2 第 2 项与 `npx` 共用正确的 `setBusy`/`finally` 状态收敛；不新增客户端 abort。

#### L0 明确不加 spinner 的完整清单（实现红线）

| 区域 | 元素 / 选择器或函数 | 不加理由 |
|---|---|---|
| 外壳/侧栏 | `#sidebar-toggle-btn`、`#sidebar-mask`、`openModal('modal-create-wt')` 的 `+` 按钮 | 本地 class 翻转或同步开弹窗；前两者在冻结范围，后者 `modal-create-wt` 分支无 `await` |
| 模板选择 | `.template-btn`（`onTemplateButtonClick`） | 纯本地选中/取消并填表单，已有 `aria-pressed` 与 `:focus-visible` |
| Modal 页签 | `.modal-tab`（`switchStartInstanceTab`） | 纯 DOM 切换；remote DSH 探测已有 warning 文案与 Start 禁用（PR2 只修 `updateDshStartAvailability` 的 disabled 计算，不给 tab 加 spinner） |
| Git / Monitor 折叠 | `.git-section-header`（`toggleGitSection`）、`#monitor-licenses-toggle`、`subtree-toggle`（`toggleMonitorTree`） | 本地展开收起已存在的数据/DOM，不发请求 |
| 终端控制列（全冻结） | `#quick-keys-toggle`、12 个 `.quick-key-btn`（Esc/Tab/⇧Tab/^C/^D/^S/Copy/↑/Paste/←/↓/→）、`#quick-keys-paste-cancel` | 冻结 iPadOS 快捷控件；pointerdown 保焦点/IME 直发字节；既有视觉与传输反馈不在本次范围 |
| 终端右下/右上滚动与刷新（冻结默认排除） | `scrollCurrentInstanceToBottom` 按钮（纯滚动 L0）、`refreshCurrentInstance` 按钮（**O4 默认排除**，冻结快捷控件；需 owner 明确解冻才单开 PR5） | 前者纯本地；后者虽异步但冻结默认不动 |
| Preview 页 | `#tab-diff`、`#tab-formatted`、渲染状态 `Stop`（`cancelActiveFormattedRender`）、`Show safe excerpt` | 内容区已有 Loading/渲染态与序号/取消管理；Stop 同步取消并立即改 label |
| Web 面板 | `.web-loading-reload`（opencode/dsh `Reload`） | 点击即进 `_beginNavigation` spinner，反馈完整 |
| 登录页 | daemon `/login` submit、Portal `#login-btn` | 已有 `disabled` + `Signing in…` + opacity .7，文案/失败 shake 受专门测试约束 |
| 链接与诊断 | Portal `Open` `<a>`、GitHub `<a class="wt-github-link">`、`viewport_debug.js` 按钮 | `<a>` 非按钮且有专门契约；viewport_debug 属诊断/冻结资产 |

---

## 5. 向后兼容、冻结边界与回滚

1. **DOM 兼容性**：顶栏按钮、`#instance-state-text`、modal 主按钮均保持原标签类型、原 `id`（新增的少数 `id`/`data-*` 仅为定位辅助）、原内联 `onclick`/`onpointerdown` 入口函数名与参数。不新增 DOM 子节点包裹文字，不改 DOM 顺序。
2. **测试切片兼容**：不改被切函数的名字与整体闭合结构；新增纯助手函数若被被切函数调用，在对应测试 harness 的 slice 列表里同步加入（`instance_actions.test.mjs` 的 `syncPendingButtons` slice 若改为调用 `renderInstanceActions`，harness 必须同时 slice `renderInstanceActions`/`projectInstanceActions`/`lifecyclePresentation` 等依赖——实施时先跑该文件看 ReferenceError 并补 slice，不要把 `renderInstanceActions` 在测试里 stub 成空函数导致假通过）。这条非常关键：`syncPendingButtons` 改调 `renderInstanceActions()` 后，`instance_actions.test.mjs` 若原先把 `renderInstanceActions` stub 掉，`syncPendingButtons` 的单测就会失去断言意义——harness 必须装入**真实** `renderInstanceActions` + `projectInstanceActions` 切片。写进测试验收红线！
3. **冻结清单不动项**：`docs/IPADOS-UI-COMPATIBILITY.md` 零改动；`#app` 高度/定位、safe-area 变量与背景、`#status-bar`、`#terminal-controls` 及其内部全部按钮与监听器、`#sidebar-toggle-btn` 与 `#header .icon-btn` coarse 规则、`.icon-btn:hover`、窄屏 drawer/mask/z-index/scroll-snap、touch/IME 处理零改动；`TestTouchInteractionAnchors`、`TestViewportAndHeightAnchors`、`TestTouchInteractionHandling`、`TestQuickKeysAnchors`、`TestQuickKeysHandling` 等必须原样通过（不为过测试改冻结断言）。
4. **回滚**：PR1–PR4 每个原子提交可单独 `git revert`；只改前端静态资源与文档/测试，无数据库 schema、store state、token、alias 或后端协议迁移。回滚 PR1 后顶栏回到原有“仅 disabled 无 spinner”的行为（功能锁仍在，不会引入重复请求回归）；回滚 PR3/PR4 后对应非实例按钮回到原请求逻辑，无残留定时器/监听跨版本问题（页面刷新即重载脚本）。

---

## 6. 行为测试断言清单（落地时逐条对应到真实 slice 测试）

除 `PLAN.md` §4 的测试策略外，以下具体断言必须在对应 Node 测试文件中实现（全部跑真实源码切片，禁止把被测函数 stub 成空壳）：

1. **顶栏模型与投影**：覆盖 §4.1.A 表格每行在 idle / 本操作 pending / 兄弟操作 pending / `instanceActionInFlight` 单独存在 / `pendingReplacement` 下的输出；验证 `syncPendingButtons` 调用后顶栏 `disabled` 与 `projectInstanceActions` 一致（harness 装入真实 `renderInstanceActions`/`projectInstanceActions`/`getInstanceActionModel`/`lifecyclePresentation` slice）；验证 `restartBtn.textContent` 始终为 `"Start"`、`stopBtn.textContent` 不被覆写、`stateText.textContent` 精确为 `"Starting…"`/`"Stopping…"`（U+2026）；验证 `retryBtn` 在 `stopPending=true` 且 `visible` 时 `aria-busy="true"`，非 pending 的普通 stopping 下 `disabled=true, aria-busy="false"`。
2. **Stop 409 交接**：模拟 `stopOperation` 的 `api` reject `{status:409}`，`refresh` mock 写入 `inst.status="stopping"` 后触发 `checkPendingConfirmed`/`render` 或直接走 `refresh` slice——断言完成后 `stopPending` 已释放，但 `stateText` 仍 `hidden=false, textContent="Stopping…", aria-busy="true"`，`stopBtn.hidden=true`。另测服务端直接变 `stopped` 时 `stateText` 隐藏且 `aria-busy="false"`。
3. **Stop 入口同一任务无 `await` 间隔**：通过 deferred `api` 捕获第一次 POST 的 Promise，在 `stopInstance()` 调用后**不 await 它完成**，同步推进到微任务检查点（或检查未 resolve 前的 DOM）断言 `stop-btn.disabled===true`、`aria-busy==="true"`，连续调两次 `stopInstance()` 只产生 **1** 次 `stop` POST。`restartInstance`、`deleteInstance`（confirm stub true / false 两路）同理各验一次；confirm false 断言 0 POST、0 pending、0 flight 锁。
4. **Modal Start**：`updateDshStartAvailability` 的 deferred capability fetch 在 createPending 置位前后 resolve 两种顺序下，`#start-instance-btn.disabled` 在 createPending 未释放时始终 true 且 `aria-busy="true"`；release 后按 capability 结果恢复。`syncPendingButtons` 在无 `#instance-actions` 容器 stub 下仍正确更新 modal Start。
5. **DSH missing**：`dsh_web.js` slice/类加载（参考 `web_lifecycle.test.mjs` 现有加载 dsh renderer 的方式，不执行 `window.registerRenderer` 报错——提供 window stub）驱动 `_chooseMissingAction`：
   - 连续两次调用 `'npx'`（第二次在 launch deferred 未 resolve 时）：launch POST 计数 = 1，所有弹窗按钮 `disabled=true`，npx `aria-busy="true"`，install 按钮 `aria-busy="false"`，progress 可见且文本为 `'Launching with npx…'`；
   - launch resolve 后 restart deferred 期间：progress 变为 restarting 文案、仍全 disabled；
   - launch 或 restart 失败：弹窗仍 open 时所有按钮 `disabled=false`、`aria-busy="false"`、install `textContent === "Install now (npm install -g)"`、progress 隐藏、`errorEl.hidden === false` 且文本非空；
   - `install` 首击不调 api、`textContent` 以 `'Confirm install?'` 开头、`_missingActionInFlight` 仍 false；第二击才 busy；install 失败后 install 文案也恢复 idle 且 errorEl 可见。
6. **Worktree 系列**（按 §4.3 各条与 `PLAN.md` §4 场景矩阵逐条落 `test(...)`）：特别断言 Import 在 deferred 扫描期间 `dialog.open === true` 且列表文本为 `Scanning...`（不是 `display:none`），`showModal` 调用发生在 `api("/api/worktrees/unmanaged")` 调用**之前**（用调用顺序数组断言）；`Force delete` 保留 `TestWorktreeDirtyDeleteDialog` 要求的源码子串。
7. **LLM 系列**：`generateBranchName` 在 config deferred 未 resolve 时 `btn.disabled===true`、`aria-busy==="true"`、`textContent==="Generating..."`，连点两次后 config GET 仍只 1 次；恢复后 `textContent==="AI Generate"`、不额外发 config GET（统计 config 请求次数精确等于预期）；`testLLMConnection` 在 PATCH deferred 期间 Save disabled、`aria-busy=false`，Save 重入零额外 PATCH；busy 期间 LLM dialog 的 `cancel` 事件被 `preventDefault()`、关闭按钮 disabled，释放后恢复；`openLLMSettingsDialog` config 慢时入口 busy、失败仍调用 `showModal` 并显示错误文本。
8. **静态 CSS / Go 锚点**：
   - `:hover` 字面总数仍 26 且都在 `@media (hover: hover)`（跑既有 `TestTouchInteractionAnchors`）；
   - 存在 `button:hover:not(:disabled)`；
   - `[aria-busy="true"]::before` 规则不作用于 `.term-ctrl-btn` 或 `.icon-btn`；
   - 新增 spinner 选择器均出现在 `prefers-reduced-motion` 停转规则中（含 `.spinner`）；
   - `TestWorktreeDirtyDeleteDialog` 全部锚点原样通过；`TestUICopyIsEnglishOnly`、`TestIndexHTMLInlineScriptIsIndented` 原样通过；
   - 若未改 `web_lifecycle.test.mjs`，`TestWebLifecycleHandling` 的 38/44 计数原样通过（若确需改该文件用例数，必须同步 `web_lifecycle_test.go` 两常量并在 `TASK.md` 写明新值与原因）。

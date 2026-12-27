# 全站按钮异步 Busy UX 统一 — 产品与交互契约（PRD-CHANGE v2 · 纯按钮状态机修订）

> **日期**：2026-12-26
> **状态**：v2 已定稿并经 owner 批准（2026-12-26 T03 APPROVE；T04 正式设计已归档至 `ui/button-busy-ux/` 并同步 `ui/sidebar-states.figcraft` 的 `desktop-action-states`）。PR1–PR4 实施前本文仍为计划契约，落地状态以各 PR 代码与主文档为准。
> **分支 / 基线**：`feature/button-busy-ux` / `develop` `8ab6755`
> **依据**：`PLAN.md`（阶段、门禁、主文档同步、验证与隐私流程以 `PLAN.md` 为准；主文档落地同步清单统一维护在 `PLAN.md` §3，本文不重复维护第二份）。
> **主文档边界**：本阶段**不改** `docs/PRD.md`、`docs/API.md`、`docs/ARCHITECTURE.md`、`CHANGELOG.md`；落地时由 PR1–PR4 按 `PLAN.md` §3 同步。
> **措辞约定**：行号为基线 `8ab6755` 参考值，实施按符号锚点定位；未改产品代码前，文中均为计划口径。

## 修订记录

- **v1.1（计划基线，`c9237d9`）**：顶栏按钮 busy spinner + 保留 `#instance-state-text`（`Starting…`/`Stopping…`）做状态交接，沿用 #176 纯 `status` 可见性矩阵与 O1“`stopping` 显示 disabled `Retry Stop`”。
- **v2（2026-12-26，owner T03 评审指令与三项裁定）**：
  1. **去掉顶栏全部进行时状态文字**：删除 `#instance-state-text` DOM 节点与 `Starting…`/`Stopping…` 顶栏文本，**只通过按钮的显隐、`disabled`、旋转（`aria-busy`）覆盖状态机**。范围仅指顶栏按钮区：不动底部 Transport 文案（冻结）、Web 主面板状态卡/横幅文案与 tab 的 `title`/`aria-label` 状态说明。
  2. **Start 两段式**：点击后先只有 `Start` 转圈且不可再点（无文字、无 `Stop`）；到进度信号或倒计时兜底时显示可点的 `Stop`，同时 `Start` 继续转圈不可点；`status` 离开 `starting`（后端 ready）时 `Start` 停转并进入稳态。
  3. **Stop 同理（owner 选择方案 C：倒计时后允许再次点击）**：点击后先只有 `Stop` 转圈禁用（无 `Stopping…` 文字）；倒计时 `N` 秒到仍未停完则允许再次点击（不转圈等待点击，再点又转）；**本条明确取代 v1 的 O1 与 #167 T02“attempt 进行中 Retry 禁用”的前端入口规则**（后端 join/sequenced attempt 安全机制不变）。
  4. 三项裁定记录：① Start 出 Stop 时机 = **进度优先 + 倒计时兜底（N=2s）**；② Start 旋转终点 = **后端 `status` 离开 `starting` 即停**（Web 后续 iframe 加载由主面板既有 Loading 接管）；③ Stop 第二阶段 = **倒计时后 `Stop` 允许再点，attempt 失败时显示可点的 `Retry Stop`**。

- **PR1 实施校准记录（2026-12-26，实现过程中由真实生命周期/既有测试约束校正的细则，代码与主文档以此为准）**：
  1. `ctx` 增补 `stopPending`、`startPending`（由 `buildInstancePhaseContext` 用 `findPendingFor` 计算，纯模型只读 `ctx`）：P2c 增加 `!stopIntent && stopPending` 在 `running`/`unhealthy` 命中 S1（直接调 `stopOperation` 或 HTTP 仍在飞且快照未切 `stopping` 时也转 `Stop`），P4 条件改为 `(ctx.startIntent || ctx.startPending === true)` 在终态命中（dsh missing 直接调 `restartOperation` 时旧终态卡 `Start` 同样旋转禁用，满足 `web_lifecycle` 既有 npx restart leg 断言且不依赖 PR2 modal `setBusy`）。
  2. `stopIntent` entry 增补 `pendingHttp` 与 `priorFailureCleared`：reconcile 对 `running`/`unhealthy` 的 entry 仅在 `pendingHttp===true`（点击后 HTTP 仍在飞、快照尚未切 `stopping` 的 pre-transition 窗口）保留 S1，`pendingHttp` 在 `stopInstance` `finally` 仅对当前 Map 中同一 entry 引用置 `false`，随后若仍是 `running`/`unhealthy` 即删 `stopIntent` 回 P5——同时满足“`running` 点 Stop 同步 S1”与“回 `running` 清 `stopIntent`”。纯模型 P2c 的 `si.phase==='active'` 分支相应允许 `running`/`unhealthy`（entry 存在即由 reconcile 保证仍处于该窗口）。
  3. 有效失败标记 `stopFailed`：`stopInstance` 在点击时若快照已带 `stop_attempt_failed===true` 则置 `priorFailureCleared=false`，reconcile 在快照 `stop_attempt_failed` 为假时置回 `true`；纯模型计算 `stopFailed = inst.stop_attempt_failed && !(si.phase==='active' && si.priorFailureCleared===false)`，P2a 用 `stopFailed`、P2b/P2c 用 `!stopFailed`。这样 `Retry Stop` 点击后首帧立即从 S2b 切 S1 旋转（不被残留旧失败标记留在 S2b 灰可点），而后端一旦清过标记再发生新失败仍立即进 S2b（同时满足 owner “点击后先旋转不可点” 与 `web_lifecycle` C3 契约）。
  4. `startIntent` 30s（`START_INTENT_MAX_MS`）到期在 reconcile 中删除 entry、清 timer 并重投影顶栏（timer 回调调 `renderInstanceActions()`），**不额外发 `refresh()`**：30s `pendingNotice` 与 HTTP pending 释放本由 `acquirePending` 自身 30s timer 负责，额外 `refresh()` 会与其竞争并覆盖本地未刷新的快照（实测会干扰既有同 ID generation 30s 后再重试合同）。
  5. `projectInstanceActions(inst, presetModel)` 对 `pendingRepl` 用全 false 模型分支与统一循环投影（`noticeEl` 同步 `hidden/textContent/title`），焦点回落统一放在末尾执行。
- **PR 评审后 Minor 收尾校准（2026-12-27，独立评审 APPROVE 的 4 条非阻断 Minor 处理口径，代码/主文档以此为准）**：
  1. `saveLLMSettings` 改为 `await loadLLMSettingsVisibility(signal)`：`loadLLMSettingsVisibility(signal)` 向 `GET /api/llm/config` 透传同一锁 `signal`（无参调用仍走不带 `signal` 的原 GET），`catch` 中若 `signal && signal.aborted` 则原样 rethrow 而不写 fallback 按钮可见性，由 `saveLLMSettings` 原 `catch` 写 `Save failed: ...` 并释放锁、保持弹窗打开（30s abort 因此能真正取消挂起的可见性 GET 并释放 `llm-config` 锁，不再误关窗或误置灰/隐藏按钮）。无参初始化 `loadLLMSettingsVisibility()` 行为完全不变。`docs/API.md`、`docs/PRD.md`、`docs/ARCHITECTURE.md` 已同步。
  2. `closeModal` 保持无内锁（仅补契约注释）：L2 弹窗（`modal-start-instance`、`modal-budget-error`）按 L2 契约保持用户 Cancel/✕ 可用，L1 写任务成功路径在锁内 `finally` 前调用 `closeModal` 关窗，因此在 `closeModal` 内加 `loadingActions` 拦截会破坏成功关窗与 L2 契约。L1 用户关闭出口继续只由 `syncL1DialogCloseBusy` 禁用 Cancel/✕ + `cancel` `preventDefault` 承担；新增 Node 回归测试钉住该边界（含 Force busy 下 Esc 不清 `dirtyDeleteID`、非 L1 弹窗不被误锁）。`docs/API.md`、`docs/PRD.md`、`docs/ARCHITECTURE.md` 已同步。
  3. `retryReplacementContinuation` 焦点恢复：`onRetryChange` 在守卫调用 `renderInstanceStatusPanel()` 后，若本次调用发起时焦点在 `#replacement-retry-btn`（`restoreRetryFocus`），且当前 `document.activeElement` 为 `body`/空（未移去其他元素）、新按钮仍渲染且 `!disabled`，则以 `focus({ preventScroll: true })` 恢复焦点；按钮消失时清 `restoreRetryFocus` 不再追。这样只在锁释放后的 `finally` 投影真正恢复焦点，busy 期间 `disabled` 按钮不强行 focus，也不抢用户已移走的焦点。主文档已同步。
  4. `docs/API.md` Stop S1 提前退出措辞精确化：明确终态/消失、`stop_attempt_failed === true` 且 `priorFailureCleared !== false`（立即 S2b）、离开 `starting`/`stopping` 且 `pendingHttp` 为假删 entry 三类条件，并写明 `running`/`unhealthy` pre-transition 窗口在 `pendingHttp === true` 时保持 S1 但同样受 `startedAt + STOP_RETRY_UNLOCK_MS`（2s）上界约束（与第 2 条校准一致）。纯文档措辞精确化，代码行为未变。

- **沙盒手测反馈 Delete 偶发长转圈/残留修复校准（2026-12-27，owner 确认修 3 点后实施）**：手测出现一次顶栏 `Delete` 长时间旋转不停、刷新后实例仍在（服务端 store 未删）、再次删除弹原生 `alert` 后才从前端消失。代码核对确认 `Delete` 持续 busy 严格等价于 `deleteInstance` 的 `await deleteOperation` 未返回，且存在三处结构缺陷并已最小修复（仅 `index.html` + 测试/文档，后端 Go 与纯模型不变）：
  1. `acquirePending` 的 30s `PENDING_CONFIRM_TIMEOUT_MS` timer 原只删 `pendingActionsByKey` 条目，未清 `deleteBusyIds`（后者只等 `deleteOperation` `finally` 删），POST 无客户端超时导致挂起可无限转圈。现 timer 守卫通过后同步 `deleteBusyIds.delete(pending.id)`（仅 `action === "delete" && pending.id`），复用 timer 内既有 `renderInstanceActions()` 立即重投影，30s 必停转并保留原 `Result unconfirmed…` notice。
  2. `deleteOperation` 内 4 处对 `refresh()` 的等待统一改为局部 `refreshBounded()`（`Promise.race` 上限 **5000ms**，`try/finally clearTimeout`，吞掉 refresh 自身 reject 且不取消底层后台 refresh）：正常快照返回立即完成不增加延迟；四件套 single-flight 或慢请求挂住时最多占 Delete busy 5s，随后释放锁交 2s 轮询继续收敛，成功路径不产生 alert 也不提前产生 30s notice。
  3. 非 409/404/410 错误（含后端兜底 **400**、网络错误等）原不 `refresh()` 直接返回 `error` 触发 `alert`，而 `finally` 的 `renderWorkspace()` 不重画 tabs 导致旧实例残留至下一轮成功轮询。现返回 `{ ok: false, error: e }` 前先 `await refreshBounded()` best-effort 对账（`alert` 前刷新 `state.instances` 与列表 DOM；服务端真未删则仍在列表并正常解锁可重试）。`docs/API.md` 既有 `deleteInstance` 客户端段已同步更新。

- **Safari 现场根因突破（Delete“假 busy 卡圈”）与 Stop 5s/置灰调整（2026-12-27，owner 明确新需求与现场确认授权）**：
  1. **真实现场取证推翻“状态机锁未释放”假设**：owner 在 **Safari**（非 Chrome；Chrome headless 25 轮快连点 0 复现）复现“Delete 圆圈卡着不动”，截图看似 `Start` 可见且 `Delete` 带圆弧。通过 AppleScript `do JavaScript`（owner 手动开启权限）读取未刷新现场 DOM：`deleteBusyIds` 为空、`pendingActionsByKey` 为空、`delete-btn` 为 `hidden=false, disabled=false, aria-busy="false"`、`restart-btn` 为 `hidden=false`——**这正是模型 P6 正常终态输出（Start+Delete 均可见且非 busy），DOM 属性与 JS 锁全部正常**！但 `getComputedStyle(delete-btn, '::before')` 返回 `content:""`, `display:inline-block`, `width:12px`, `animationName:spin` 且 `getAnimations({subtree:true})` 含 `playState:running` 的 `spin` CSSAnimation。全样式表遍历证实无任何 `::before` 规则在 `aria-busy=false` 时匹配该按钮，其余 18 个按钮伪元素均为 `content:none`——即 **Safari/WebKit 在该特定节点上残留了旧 `::before` 伪元素渲染对象与动画（伪元素样式失效竞态）**，属于引擎级渲染残留而非前端 busy 状态机问题。普通 `setAttribute` 重写、`removeAttribute`、class 重算均不能清除，`display:none` 同步回流可彻底销毁残留伪元素。
  2. **真实链路复现与方案对照（Safari 现场实测）**：在 Safari 用真实 `renderWorkspace`/`render()`/`reconcile`/`deleteBusyIds` 模拟“2 个 stopped 实例删当前 A 切到 B”跨帧场景，40 轮稳定复现 3 次（~7.5%，解释偶发性）；只调 `renderWorkspace` 不走完整 `render()` 的对照组 0/40。随后 80 轮一组变体对照：基线前测 **5/80**、三属性写前去重 **5/80**、仅 `aria-busy` 去重 **6/80**、先写 `aria-busy` 再写 `hidden` **6/80**、**投影后精准自愈 0/80**、基线后测 **6/80**。结论：DOM 写去重/顺序调整无法规避 WebKit 该竞态，采用投影后按需自愈。
  3. **Delete 自愈实现**：`projectInstanceActions` 在按钮投影循环后遍历 `projection` 中按钮，仅当 `!btn.hidden && btn.getAttribute("aria-busy") !== "true" && typeof btn.getAnimations === "function"` 且 `getAnimations({subtree:true})` 含 `animationName === "spin"` 时，执行一次同步 `btn.hidden = true; void btn.offsetHeight; btn.hidden = false; void btn.offsetHeight` 销毁残留伪元素；若 `document.activeElement === btn` 则 `btn.focus({ preventScroll: true })` 恢复焦点。顶栏按钮无子元素且非 busy 时合法 `spin` 动画为零，自愈不误伤正常按钮与正常 busy 动画，无残留或 Chrome 下零动作；`typeof` 守卫兼容无 `getAnimations` 的测试 stub。原有 3 点 Delete busy 超时/有界刷新/错误对账加固保留作为独立健壮性层。
  4. **Stop 5s 窗口 + 超时同步 + 终端置灰（owner 明确指令，选 5s 对齐后端 `stopGraceSeconds` 默认 5s）**：`STOP_RETRY_UNLOCK_MS` 由 `2000` 改为 `5000`（`START_STOP_REVEAL_MS` 仍 `2000` 不变）；本地 `stopIntent` 两处 S1 timer 回调仅在真实完成 `active→ready`（`unlocked`）时，在 `reconcile` + `renderHeader()` 后经 `Promise.resolve().then(() => refresh()).catch(() => {})` 触发一次非阻塞后台状态同步（不重发 Stop POST、不提前清 `pendingNotice`）；`stop_attempt_failed` 仍立即 S2b，终态/回 running 仍提前退出。`renderWorkspace` 的 PTY 终端置灰条件扩为终态或 `status === "stopping"` 或本地 `stopIntentById` 有该实例 entry（用 `typeof stopIntentById !== "undefined"` 守卫兼容 `web_delete_autoselect` 最小 slice harness），实现点击 Stop 当帧即置灰并贯穿 stopping，回 running 无意图时恢复亮显，`starting`-only 不置灰，Web 面板不动。
  5. **测试与契约同步**：`instance_actions.test.mjs` 原 Stop S1 2s 硬编码期望同步为 5s 并新增 3 个用例（5s 边界与超时一次 `refresh`、终端点击置灰/stopping 保持/running 恢复/starting 不灰、自愈触发与焦点保留且 busy/无残留不触发）；`web_lifecycle.test.mjs` 的 bounded timeout contract 补 `bounded.setSnapshot([instance], {}, 1)`（因 Stop 超时新增 `refresh()`，需同步 controller GET 快照源，防止拉空快照清掉 `inst` 致 `showNotice=false`）并在读取 DOM 前加 `await bounded.refresh()` 消除异步 refresh 微任务落地竞态——**38 contract / 44 tests 数量与原 4 条断言期望完全不变**；连续 3 轮 5 文件合跑 133/133 全绿，`go test ./internal/ui -count=1` 通过，`gofmt -l .` 全仓干净。`API.md`/`PRD.md`/`ARCHITECTURE.md` 已同步。

- **PR #200 新增评审意见处理校准（2026-12-27，review id `6521034990` 的 1 Major + 1 Moderate；逐条核对均成立）**：
  1. **Major（行内评论 `5066060181`，`index.html` L1 写锁可永久持有）判定成立**：`runWithButtonBusy` 按设计仅在 task promise settle 时释放锁（`button_busy_ux.test.mjs` 钉住“abort 本身不提前解锁”不变量），30s timer 只 `abort()` 写 POST 的 `signal`；`doCreateWorktree`/`doImportWorktree`/`forceDeleteDirtyWorktree` 在锁内 `await refresh()`（`refresh()` 无 `signal`、无 fetch 超时，且 single-flight 共享 `refreshInFlight` 可加入已挂起的轮询 refresh）一旦挂起则 task 永不 settle，`loadingActions`/`buttonBusyRuns`/submit `disabled`/`syncL1DialogCloseBusy` 全部永久残留，`openModal('modal-create-wt')` 不重投影无法自愈。**同构第 4 处 `deleteWorktree`（行 `✕` Delete，`key = "wt-delete:<id>"`）也存在完全相同的锁内裸 `await refresh()`，一并纳入本次修复共 4 处全覆盖**。修法不改 `runWithButtonBusy` 锁释放语义、不改签名与任何 harness slice 列表：在 `taskCtx` 增加 `refreshBounded(maxMs = 5000)`（`Promise.race` + `clearTimeout` + `.catch` 吞 refresh 错误 + `typeof refresh === "function"` 守卫），4 个 task 解构 `({ signal, refreshBounded })` 并把 task 内 `await refresh()` 改为 `await refreshBounded()`；锁外 catch 分支的对账 `refresh()` 保持原样。新增 `button_busy_ux.test.mjs` 用例覆盖 4 个 task 在 refresh 永久挂起时 5s 内不误解锁、5s 到点后释放全部锁并恢复按钮/Cancel/✕、清全部 timer、不误 alert，以及 POST 成功后 refresh reject 不误报写失败。
  2. **Moderate（行内评论 `5066060186`，`CHANGELOG.md` 与 PR 描述仍为 Stop 2s 且缺后续 4 项行为变化）判定成立**：`CHANGELOG.md` `Unreleased` 原 PR1 条目写 `STOP_RETRY_UNLOCK_MS (2s)`/`at 2s S2a`，且未收录 `b1c4cf7`/`d602c26`/`d4a9dd5`/`0d4f1fd`（及 L1 本次修复、`c6eeaae` 顺序修复）。处理：将 Stop 5s/超时 refresh/终端置灰与 Delete 加固/Safari 自愈 fold 进现有 **PR1** 条目，L1 post-write `refreshBounded` fold 进 **PR3** 条目，LLM Save visibility `signal` 与 replacement Retry 焦点恢复及 reduced-motion 源码顺序 fold 进 **PR4** 条目——**保持 `Unreleased` 中 button-busy-ux 条目数仍为 4（PR1–PR4 各一条，与 `TASK.md` “恰 4 条”记录自洽）**，不引入 `TestResponsiveLayerChangelogCounts`/`TestTerminalStatusChangelogCount` 受管短语，不改动无关历史条目。PR #200 description 同步更新 Stop 5s/置灰/Delete 说明、changelog 说明与真实验证记录（旧 2s 手测样本明确标为历史 2s 规格阶段记录，不冒充 5s 实测数据）。`API.md`/`PRD.md`/`ARCHITECTURE.md` 已同步 `taskCtx.refreshBounded` 口径。

- **PR #200 第二轮新增评审（review `6521185033`，基于 `7a9c0bb`；1 Major + 1 Moderate + 1 non-blocking）处理校准（2026-12-27，逐条核对后处理）**：
  1. **Major（行内评论 `5066192227`，`retryReplacementContinuation` 第 5 个仍含锁内无界 `refresh()` 的 call site）判定成立**：`retryReplacementContinuation` 在 `timeoutMs: 0` 下直接把 `() => refresh()` 作为 task，锁内无界等待无 `signal`/无 fetch 超时的 `refresh()`（且无 30s abort timer 兜底），一旦挂起则 `replacement-retry` 锁与 `#replacement-retry-btn` 的 `disabled aria-busy="true"` 永久保留、重入守卫永远返回同一挂起 promise。（注：评审标题称“第 5 个也是最后一个 `runWithButtonBusy` 调用点”略不精确，文件里还有 LLM 的 `runWithButtonBusy` 调用，但它们的 task 全部 `await` 带 `signal` 的请求，不存在锁内无界 `refresh()`，故实质判断正确——这是最后一个在锁内直接等待无界 `refresh()` 的调用点。）**修法**：task 改为 `({ refreshBounded }) => refreshBounded()`，复用 `taskCtx.refreshBounded`（5s 上限）；`timeoutMs: 0` 保持（`run.timer === null`，无锁级 abort timer）、`refresh` 签名与无参调用不变；同步更新 `ui_test.go` `TestMiscButtonBusyAnchors` 锚点（由要求含 `() => refresh()` 改为要求含 `refreshBounded` 且禁裸 `() => refresh()`）与 `button_busy_ux.test.mjs` 原 `timers.size === 0` 断言（精确化为 `run.timer === null` 且 pending 时仅有一个 5000ms 刷新等待 timer、settle 后 `timers.size === 0`）。**对评审副作用说明中“今天 refresh reject 会 loud unhandled rejection”的精确纠正**：`runWithButtonBusy` 自身已对 `finish` 挂 `finish.catch(() => {})` 抑制 unhandled rejection，且 `refresh()` 内部 `catch` 已调用 `showConnectionFailure(e)` 展示连接失败提示；因此 `refreshBounded` 吞错后恢复按钮可用是正确的（用户可再次点击 Retry，连接错误由 `refresh()` 既有提示承担），无需新增一套 Retry 专用错误文案。新增用例验证 hung refresh 下 5s 后锁释放、按钮恢复、timer 清零且再次点击能重新发起 `refresh()`。
  2. **Moderate（行内评论 `5066192231`，catch 对账 `await refresh()` 饿死警告）对 3 个 `alert` 分支成立、对 Force 顺序描述有偏差**：Create/Import/row Delete 的 catch 确实为 `try { await refresh(); } catch (_) {}` 后 `alert(buttonBusyUncertainMessage())`，对账 GET 永久挂起会使警告永不出现（且锁已在 `finally` 释放、按钮已可点）；**Force delete 分支（`:9699-9700`）实际已经是先 `errorEl.textContent = buttonBusyUncertainMessage()` 后 `try { await refresh(); }`，提示本身不会被饿死**（评审对四处顺序的描述不完全准确）。修法：提取模块级共享函数 `refreshBoundedSnapshot(maxMs = 5000)`（同步调用 `refresh()` 保持原 `await refresh()` 的同步调用时机，`Promise.race` 5s timer、`.catch` 吞错、`finally` 清 timer），`taskCtx.refreshBounded` 直接引用该同一函数；4 个 worktree catch 的对账（含 Force）全部改用 `await refreshBoundedSnapshot()`——三个 `alert` 分支保持原“先对账后提示”顺序与文案不变，提示最迟 5s 必达；Force 保持“先写提示后对账”原顺序。`stopOperation`/`restartOperation` 另两处非 worktree catch 的 `try { await refresh(); } catch (_) {}` 不在评审范围未改动。`button_busy_ux.test.mjs` 两处 slice `runWithButtonBusy` 的 harness（`createWtHarness`/`createPr4Harness`）slice 列表同步补 `refreshBoundedSnapshot`；新增用例覆盖 3 个 `alert` 分支在 hung 对账下提示最迟 5s 必达且文案不变、无残留 timer，以及 Force 提示先显示且对账 5s 有界结束。现有超时用例 `refreshCalls === +1` 与顺序断言全部保持通过（未多调 refresh）。
  3. **Non-blocking note（行内评论 `5066192237`，`refreshBounded` 不取消后台 refresh 导致全局轮询可能静默冻结）分析成立，作为已知残留记录（本 PR 不改全局 `refresh()` 契约）**：`refresh()` 无 fetch 超时、`refreshInFlight` 仅在其内部 `finally` 清除；若某个快照 GET 永久 pending 且不 reject，即使 `refreshBounded` 解除了按钮锁，后台 `refreshInFlight` 仍会永远指向该挂起 promise，后续所有 `refresh()`（含 2s 轮询）都在入口早退复用它，导致快照与 DOM 静默不再更新且 `showConnectionFailure` 不触发。该问题为 `refresh()` 既有全局超时缺失（非本 PR 引入），评审明确标注 Not a blocker。**处理**：按评审提供的记录备选方案，作为已知残留明确记录到本账本与 PR #200 description 的 `Not verified` 小节；本 PR 不修改全局 `refresh()` 的签名/超时/abort 机制（因其被 2s 轮询及全站各操作共享，加超时/abort 会改变断连横幅与大量既有契约语义，需另开独立任务专项设计验证）。
  4. **验证与同步**：`button_busy_ux.test.mjs` 共 38 用例全过、全量 Node 773 pass / 0 fail / 0 skipped；`go test ./internal/ui -count=1` 通过（含更新后的 `ui_test.go` 锚点与全部 CHANGELOG 计数守卫测试）；`gofmt` 干净。`API.md`/`PRD.md`/`ARCHITECTURE.md`/`CHANGELOG.md` 已同步上述全部口径（含修正上一轮文档中“锁外 catch refresh 不变”的过时句）。

- **PR #200 第三轮新增评审（review `6521421135`，基于 `5a15242`；确认 Round 2 全部 resolved、无新阻断问题，附 2 条非阻断 Minor）处理记录（2026-12-27）**：
  1. **Minor A（review body 末尾，ordering window confirmation only）**：评审确认“锁在 catch 警告 alert 前释放、最多 5s 内按钮已可点而对账未完成”的顺序与已记录“reconcile, then prompt”契约和原行为一致，明确不要求改代码，只建议若保留该窗口则在 PR description 的 Known residual 写明。判定：事实准确且为既定契约顺序，**代码不改**，已按要求在 PR description 的 Known residual 中补写该 ≤5s 窗口（以及 Force 为 prompt-first 的差异）。
  2. **Minor B（行内评论 `5066401393`，`deleteOperation` 局部重复 `refreshBounded` 定义）判定正确**：模块级 `refreshBoundedSnapshot(maxMs = 5000)` 提取后，`deleteOperation` 内仍保留一份硬编码 5000ms 的相同 race/clearTimeout/swallow 局部副本（且签名略分叉），纯去重无行为变化。处理：将局部定义替换为 `const refreshBounded = refreshBoundedSnapshot;`（保留局部别名使下方调用点零改动），在 `instance_actions.test.mjs` 的 slice 列表补 `${sliceBlockQuoted(inlineScript, "async function refreshBoundedSnapshot(")}`（全仓仅该 harness slice `deleteOperation`）。纯重构原子提交独立可回退；全量 Node 773 pass / 0 fail / 0 skipped、`go test ./internal/ui -count=1` 通过（`ok` 208.924s）、`gofmt` 干净。

---

## 1. 已核对的现状事实（基线证据 + 本次新核后端事实）

除特别注明路径外，行号均在 `internal/ui/static/index.html`（基线 `8ab6755`）。

| # | 事实 | 位置 / 证据 |
|---|---|---|
| F1 | 顶栏动作容器现有 4 个稳定 `<button>`：`restart-btn`（无对应 CSS 规则的类 `instance-action-start`，JS 每轮写 `textContent = "Start"`）、`stop-btn`（`Stop`）、`retry-stop-btn`（`Retry Stop`）、`delete-btn`（`Delete`），以及 `#instance-state-text` 与 `<div id="instance-pending-notice">`。`projectInstanceActions` 每轮覆写 `stateText.textContent` | `:2854-2861`、`:8323-8391` |
| F2 | 全局 `button` 设 `cursor:pointer`、`background:var(--button-bg)`、`color:var(--text-primary)`，`button:hover` 在 `@media (hover:hover)` 内且未排除 `:disabled`；作者样式覆盖 UA 禁用外观，顶栏按钮 `disabled` 后视觉上几乎无变化。文件内现有 `:disabled` 规则只有 `.form-actions button:disabled`（`.55`）与预留 `.quick-key-btn:disabled` | `:2280-2283`、`:2484-2529`、`:2735-2742` |
| F3 | 顶栏 `disabled` 当前有两个写入者：`projectInstanceActions`（看 `model.disabled` 与 `findPendingFor`，并给所有可见锁定按钮都写 `aria-busy="true"`）与 `syncPendingButtons`（按 `textContent`/`onclick` 认按钮，不查 `instanceActionInFlight`，不写 `aria-busy`） | `:4582-4619`、`:8350-8371` |
| F4 | 当前 `getInstanceActionModel` 可见性纯按 `inst.status`：`running/unhealthy` → `Stop`；`starting` → `Stop`；`stopping` → `model.Stop=false` 仅给 `stateText="Stopping…"`（另有 `projectInstanceActions` 的 `retryVisible` 令 `stopping` 恒显示 `Retry Stop`，未失败时 disabled）；终态三态 → `Restart`（显示 `Start`）+ `Delete`。这就是 v2 要替换的顶栏可见性矩阵 | `:3989-4015`、`:8365-8373` |
| F5 | `instance-state-text` 引用面很小：全仓 grep 在 `internal/ui/` 内只出现在 `index.html` 与 `testdata/instance_actions.test.mjs`（`ui_test.go` 无该 id 断言）。`instance_actions.test.mjs` 的 wrapper `TestInstanceActionStateHandling` 不钉用例数 | `grep internal/ui`；`internal/ui/terminal_status_test.go:1048-1058` |
| F6 | `acquirePending` 为实例生命周期专用：key `inst:<id>:<action>` / `create:<worktreeID>`，同 key 合并 promise；30s `PENDING_CONFIRM_TIMEOUT_MS` 超时删 entry、删 `instanceActionInFlight`、写 `pendingNotice`（`Result unconfirmed…`）并刷新面板。`projectInstanceActions` 只在有激活 `inst` 时显示 notice，它是顶栏 flex 行内无单行省略的 `<div>` | `:3422`、`:4525-4560`、`:8374-8377` |
| F7 | `checkPendingConfirmed` 提前释放规则：`stop` 在快照为 `stopped` 时释放；`restart/start` 在 `replacements[id]` 目标存在或 successor 存在时释放（**早于 Spawn 完成**）；无 `delete` 分支 | `:4621-4640` |
| F8 | Stop 后端：`Manager.Stop` 先持久化 `stopping + termination_intent` 再信号，HTTP 同步有界等待默认 **1s**（`stopWaitBound`），超时返回 **409 `stop_in_progress`** 而记录保持 `stopping`、后台 owner 继续。前端 `stopOperation` 把所有 409 都 `refresh()` 后返回 `{ok:false, conflict:true}` 并在 `finally` 释放 pending，外层 `stopInstance` `finally` 删 `instanceActionInFlight` 并 `renderWorkspace()`。PTY 默认 grace 5s（KILL 后回收上限 2s），慢停止超过 1s 返回 409 很常见 | `internal/framework/manager.go:242`；`internal/app/app.go:3208-3269`；`index.html:9320-9384`；`docs/API.md` Stop 段 |
| F9 | Restart 后端在 Spawn **之前**原子提交“删旧 ID + 增新 `starting` ID + `replacements[old]=new`”（`created_at` 取新提交时刻）并释放 per-ID 锁，随后 `spawnCommitted`（含 preStart/Spawn）在 Spawn 完成后才返回 HTTP 201。2s 轮询可能先于 POST 响应看到新记录并 `handleReplacementContinuation` 切到新 ID | `internal/framework/methods.go:253-324`；`index.html:4413-4429,4633-4638,7206` |
| F10 | Delete 后端先在 store 提交移除记录再做提交后清理返回 200；前端 POST 后 `await refresh()` 才在 `finally` 释放 pending；慢清理时 2s 轮询可先看到实例消失并改选邻项 | `internal/framework/methods.go:43-112`；`index.html:8052-8071,9482-9536` |
| F11 | Web 主面板圆环图标家族只有 `starting` 与 iframe 加载中旋转；`stopping` 用静态“圆环＋方块”（2026-12-24 owner 修订“Only starting spins”）。PTY 无中央状态面板。v2 **不改**这些主面板与横幅展示 | `internal/ui/static/kinds/opencode_web.js:46-58,323-339`；`index.html:7975-8031` |
| F12 | 侧栏 Open Terminal / Open Finder 已有 L1 busy：`<span class="wt-action-btn">` + `loadingActions` Set（`term:`/`finder:`）+ `.spinner` SVG + `.loading`（`pointer-events:none; cursor:wait`）+ 10s `AbortController` + `!state.renamingWT` finally 守卫；无 `aria-busy`，`.spinner` 不在 `prefers-reduced-motion` 停转名单内 | `:1200-1258,1739-1746,7568-7592,12756-12842` |
| F13–F21 | 非实例按钮缺口基线（与 v1 一致，不在本次顶栏 v2 修订中变化）：`Edit templates` 铅笔（`openTagsDir`）无锁；Import `↓` 在 `showModal()` 前先 `await` `/api/worktrees/unmanaged` 扫描；Import 底部/行内按钮、Create `Create`、行尾 `✕`（`deleteWorktree`）、Dirty `Force delete` 二击请求期均无 busy/锁；`generateBranchName` 在 `await config` 后才置 disabled 且 `#btnAIGenerate.muted` 特异性 `(1,1,0)` 压普通选择器；`testLLMConnection` 先 PATCH 保存再 POST 测试且 Test/Save 均不禁用；DSH missing `setBusy` 只被 `install` 调、`npx` 漏调且 `setBusy(false)` 不恢复 install idle 文案、无条件隐藏 `errorEl`；`api()`/`fetchAPI` 透传 `opts.signal` 但无内置超时；`internal/llm` 上游超时 `10s` | `PRD-CHANGE` v1 F13–F21 对应源码位置（`index.html:3089,7664,8823-8884,9020-9159,12795-12809,13401-13518,3472-3490`；`dsh_web.js:1094-1166`；`internal/llm/client.go:18,143`） |
| F22 | 已合规不改参考：Web `Reload`（`_beginNavigation` 立即 spinner）、dsh `install` progress 文字、两登录页 `Signing in…` + disabled opacity .7、Preview tab/Stop/excerpt、L0 本地按钮清单（见 §4.5） | 对应源码与 `preview.html`（同 v1 F22） |
| F23 | 测试与样式守卫：R11 `TestTouchInteractionAnchors` 钉 `:hover` 在 `@media (hover:hover)` 内且字面总数 **26**（注释不新增该字面量）；`TestUICopyIsEnglishOnly` 禁 CJK；`TestIndexHTMLInlineScriptIsIndented` 管脚本缩进；`web_lifecycle.test.mjs` 被 `web_lifecycle_test.go` 钉 `wantContractRuns=38`、`wantTotal=44`；`TestTerminalStatusChangelogCount` 与 `TestResponsiveLayerChangelogCounts` 钉 CHANGELOG 受管短语数字；`TestWorktreeDirtyDeleteDialog` 钉 Dirty 两步确认锚点。`ui_test.go` 无 `button:hover` 精确字符串匹配 | `ui_test.go` / `terminal_status_test.go` / `web_lifecycle_test.go` 对应行 |
| F24 | **后端进程/ready 里程碑无需改协议即可区分**：`instanceView` 已返回 `"pid": it.PID`、`status`、`created_at`、`restarted_from`、`stop_attempt_failed` 等。三种驱动都在 `SetPublishers`（`k.Spawn` 返回句柄之后、preStart 已过）里调 `p.SetPID(h.cmd.Process.Pid)`；`SetPID` 只经 `arbitrateAux` 写 `inst.PID = pid` **不改 status**。`runLifecycle` 等到 `ri.ready.Channel()` 才 `setStatusGen(..., StatusRunning)`（Web 服务 ready；PTY 对应其 ready 信号） | `internal/app/app.go:2401-2446`；`internal/framework/manager.go:1187-1200,613-640`；`pty/driver.go:169-175,193-205`；`opencode_web/driver.go:283-289`；`dsh_web/driver.go:595-605` |
| F25 | **POST 返回点本身就是“进程句柄已注册”里程碑**：`spawnCommitted` 在 `k.Spawn` 返回句柄、注册 `m.running`、执行 `SetPublishers`（含 `SetPID`）、启动 `go m.runLifecycle(...)` 后立即 `op.complete(m); return inst, nil`（`manager.go:429-475,510-513`）。因此 `/api/instances`（POST create）与 `/api/instances/restart` 的 POST 成功返回都发生在**进程已拉起之后、不必等 HTTP ready `running` 之前**。注意 `spawnCommitted` 返回的 `inst` 局部结构体可能尚未回填最新 `PID` 字段，所以不要用 `res.pid` 判断，用 **POST 成功返回这一事件本身（`localSpawnDone`）** 或后续快照 `inst.pid > 0` | `internal/framework/manager.go:412-513`；`internal/framework/methods.go:302-323` |
| F26 | **后端对 `starting` 允许取消 Stop、对 `stopping` 允许 join/重试，但禁止 Start/Delete**：`CanStart` 仅 `stopped/failed/exited`；`CanStop` 为 `starting/running/unhealthy`；`Manager.Delete` 要求终态。HTTP 终态 gate 只拒绝 `stopped/failed/exited` 的 Stop。`Manager.Stop` 在 `stopping` 时先 `lookupStop(id)`：有活跃 stopOperation 则 `joinStopOperation`（**join 现有 attempt，不重复发信号**，1s 有界等不到返回 `ErrStopInProgress`→409）；无活跃 attempt 时才走新的 sequenced attempt（`starting` 走 `stopStartOperation` 取消/加入启动）。另外 `instanceActionAllowedForId` 当前对 `stopping` 只在 `stop_attempt_failed===true` 放行 Stop——v2 要按新 S2 模型更新这条前端守卫 | `internal/framework/lifecycle.go:54-65`；`methods.go:97-104,205-212`；`manager.go:770-781`；`app.go:3188-3200`；`index.html:4021-4030` |

---

## 2. 目标与非目标（v2）

### 2.1 用户可感知结果

1. **点击顶栏 `Start` 的确定节奏**：
   - 第一帧只有 `[Start 转圈且不可点]`（没有 `Stop`、没有 `Delete`、没有 `Starting…` 文字）；即使后端 `Restart` 换 ID 或轮询切到了 `starting` 新卡，仍是 `Start` 转圈（不会瞬间变成孤零零的 Stop 或蹦出 `Starting…` 文字）。
   - 检测到进程已拉起的进度信号，或 2s 倒计时兜底到且目标 `starting` 已可停时，出现**可点的 `Stop`**，同时 **`Start` 仍转圈且不可点**。
   - 后端 `status` 离开 `starting`（到 `running`/`unhealthy` 或终态）时，`Start` 立即停止旋转并按稳态显示（`running`/`unhealthy` 只留 `Stop`；终态给 `Start`+`Delete`）。Web 前端 iframe 后续加载由主面板既有 Loading spinner 呈现，不靠顶栏文字。
2. **点击 `Stop` 的确定节奏（纯按钮、无 `Stopping…` 文字）**：
   - 点击后只显示 `Stop` 转圈且不可再点（S1，默认 2s 窗口）。即使后端 1s 就返回 409 `stop_in_progress` 释放了 HTTP pending，按钮也不会提前解锁乱闪。
   - 满 2s 仍未停完且未失败：进入 **S2a**——`Stop` 按钮**恢复可点、不转圈**（标签仍为 `Stop`）；用户再点一次就回到 S1 再转一轮（后端 join 当前 attempt，或在无活跃 attempt 时发起下一次 sequenced attempt）。
   - 若停止 attempt **提前失败**（`stop_attempt_failed === true`）：**不用等满 2s**，立即进入 **S2b**——显示可点的 `Retry Stop`（不转圈），点击后发新 attempt 并回到 S1。
   - 若停止在 2s 内完成（到 `stopped`/`failed`/`exited`）：**终态优先于倒计时**，立即停转并显示稳态 `[Start][Delete]`，不人为多转满 2s。
3. **纯按钮状态机自洽**：任一时刻顶栏只呈现能代表当前阶段的按钮组合；不会同时出现两个不同动作一起旋转让人分不清在启动还是停止（Start 阶段点了 Stop 取消 → 立即只让 Stop 转）。
4. **跨页面/非本页触发也一致**：本标签页没点过、由另一个标签页或自动恢复进入 `starting`/`stopping` 的实例，也按同一套纯按钮状态机显示，而不是两套不同表现。
5. L1 一般异步按钮（Worktree/LLM/DSH missing/tags 等）继续统一 busy spinner + 防重锁 + 超时不重发先对账；L0 本地按钮不加 spinner。

### 2.2 非目标与边界（v2 明确更新）

- **不改后端与 HTTP API**：不改后端七态、`CanStart`/`CanStop` 后端函数、`Manager.Stop` 的 join/attempt 仲裁、`stopWaitBound`（1s）、grace、路由/payload/状态码、`stop_attempt_failed` 语义。`instanceActionAllowedForId` 的修改纯属前端入口复核，不放宽任何后端校验。
- **顶栏前端可见性/入口合同按 owner v2 明确调整**（覆盖 #176/#167 原前端规则中冲突的部分）：
  - 可见性不再单独由 `inst.status` 决定，而由 **`status` + 前端 intent 阶段 + 进度/时间信号**共同决定（因此 `starting` 下可以同时显示转圈禁用的 `Start`；`stopping` 下 S1 显示旋转的 `Stop` 而不是 disabled 的 `Retry Stop`，S2a 允许 `stop_attempt_failed=false` 时点击 `Stop`）。
  - `instanceActionInFlight`（#176 的 per-id Set）**不再参与按钮 `disabled` 计算**，避免旧挂起请求的 `finally` 提前删掉新锁或挡住 S2 合法再点；同实例互斥与防重由阶段 intent 模型 + `acquirePending` 的 promise 合并共同保证。
  - 保留：`Start` 标签（不改成 `Restart`）、`Stop`/`Retry Stop`/`Delete` 固定标签、`unknown` fail-closed 无按钮、`Delete` 原生 `confirm`、409/404/410 收敛与错误 alert 边界（用户手动在 S2 再点 Stop 属明确新意图，按新模型处理）、Web 主面板“Only starting spins”和卡片/横幅文案。
- **删除范围精确**：只删除顶栏 `#instance-state-text` 元素、相关 CSS 与 JS 写入、`Starting…`/`Stopping…` 顶栏文本；**不动** `#instance-pending-notice`（30s 结果未确认提示，非进行时状态文字，保留原显示条件 + 单行省略 CSS）、底部 Transport、Web 主面板标题/说明。
- L1/L0/冻结资产非目标同 v1（不改 `acquirePending` 的 30s 语义与 ambiguous create 合同，不把非实例按钮塞进 `acquirePending`；不改历史 plans、`ui/archived`、`preview-safe-area.html`；不改冻结 iPadOS 机制、`.icon-btn` 44px 几何、`#terminal-controls` 与 12 个快捷按钮；终端 Refresh 按 O4 排除；`:hover` 总数保持 26；不引新依赖）。

---

## 3. 统一交互模型（v2）

### 3.1 三档按钮分类

- **L0 本地即时**：同步本地切换，无 spinner、无 `aria-busy`（清单见 §4.5）。
- **L1 一般异步操作**：`loadingActions` + `runWithButtonBusy` 同步取锁，触发按钮 `disabled` + `aria-busy="true"` + 12px spinner；互斥兄弟按钮只 `disabled` 不转；有界超时（写 30s / 扫描 15s / config 15s，dsh npm install 例外不提前 abort）；非幂等超时不自动重发先 `refresh()` 对账；L1 表单写 busy 锁弹窗 Cancel/✕/Esc（只读扫描不锁）。
- **L2 实例顶栏与生命周期相关入口**：
  - **顶栏 4 个固定按钮**：按 §3.4 纯按钮状态机（含 L2 的两段/倒计时语义）显示与旋转，**无任何顶栏进行时文字**。
  - **Start 弹窗 `Start`（modal `#start-instance-btn`）与 DSH missing**：仍属弹窗内操作按钮（PR2），`Start` modal 用 `createPending` 驱动 `disabled` + `aria-busy` + spinner（按钮文字保持 `Start`），DSH missing 用弹窗 `setBusy` + progress 文案。它们不涉及顶栏 `stateText`（已删除），规则不变。

### 3.2 顶栏四个固定按钮与属性不变量

顶栏 DOM 只保留原有 4 个 `<button>`（删除 `<span id="instance-state-text"></span>`）：

| DOM id | 固定 `textContent` / `title` | 角色 |
|---|---|---|
| `restart-btn` | `Start`（`projectInstanceActions` 原有覆写 `"Start"` 保留） | 稳态启动入口；`starting` Stage 1/Stage 2 与点击后 pre-commit 窗口的旋转启动指示（disabled） |
| `stop-btn` | `Stop` | 稳态运行停止入口；Start Stage 2 的可点取消 `Stop`；Stop S1 旋转禁用的 `Stop`；Stop S2a 倒计时后可再点的 `Stop` |
| `retry-stop-btn` | `Retry Stop` | **只在 S2b（`status==="stopping"` 且 `stop_attempt_failed===true`）可见**的可点重试入口（不转圈） |
| `delete-btn` | `Delete` | 终态删除入口；Delete 在飞时唯一旋转的按钮 |

不变量：
1. `projectInstanceActions(inst)` 是这 4 个按钮 `hidden`/`disabled`/`aria-busy` 与 `#instance-pending-notice`（`hidden`/`textContent`/`title`）的**唯一写入者**；`syncPendingButtons` 顶栏段只调用 `renderInstanceActions()`，不直接写顶栏 `btn.disabled`。
2. `aria-busy` 字符串：`visible && busy` 时为 `"true"`，其余一律 `"false"`（`hidden` 按钮也写 `"false"` 与 `disabled=false` 或统一安全默认）。**任何时刻最多只有一个按钮 `aria-busy="true"`**（不存在 Start 和 Stop 同时旋转的合法状态！）。被连带隐藏的按钮直接 `hidden=true`，不摆一排灰按钮。
3. 四个按钮的 `textContent` **从不因 busy 改变**（`projectInstanceActions` 继续把 `restartBtn.textContent` 写为 `"Start"`，其余三个保持 HTML 静态文本不被覆写）；因此 CSS `::before` spinner 不会被 `textContent` 抹掉，宽度稳定。
4. `title` 保持与固定标签一致（`Start`/`Stop`/`Retry Stop`/`Delete`），不拼接动态状态句（状态说明仍由 tab 的 `title`/`aria-label` 与 Web 主面板提供）。
5. `#instance-pending-notice` 保留原 `pendingNotice` 显示条件（仅在有激活 `inst` 且无 `pendingReplacement` 时显示），补 `max-width:min(360px,26vw); overflow:hidden; text-overflow:ellipsis; white-space:nowrap;`，写 `textContent` 时同步 `noticeEl.title = showNotice ? pendingNotice.text : ""`。
6. **按钮 class 与配色 token 不变**：`restart-btn` 保留 `class="instance-action-start"`（产品里无绿色 `.primary` 规则，默认浅底深字，busy spinner 为其 `currentColor` 深色弧），`delete-btn` 保留 `class="danger"`（红字浅底，busy spinner 红弧），`stop-btn`/`retry-stop-btn` 保持默认无额外 class。组件稿与部分矩阵示意图中 `Start` 的绿底仅作 `.primary` 变体/强调示意，实施时**不得**给 `restart-btn` 加 `.primary` 或新增配色 CSS（`ui/desktop-action-states.png` 已按产品真实默认浅底 `Start` 绘制）。

### 3.3 视觉与 CSS 规范（v2 更新选择器，不再含 stateText）

#### A. `::before` spinner（由 `aria-busy="true"` 唯一驱动）

```css
/* 全项目合并维护为同一个逗号选择器规则块；PR1 加前 1 行，PR2 加第 2 行，PR4 加后 3 行 */
#instance-actions button[aria-busy="true"]::before,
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

- 非 busy 时伪元素不生成盒（默认无 `content`，不另写 `content:""`）；不改全局 `button` 的 `display`（保持 `inline-block`），不改按钮 `padding:6px 12px`；12px 高不撑大按钮行高（按钮高约 30px，header 40px 不变）。
- `border` 用 `currentColor`（产品 `.primary` 绿底白字 → 白弧；`.danger` 红字浅底 → 红弧；默认按钮深色文字 → 深色弧），零新颜色 token。
- 选择器严格白名单，**不含** `#instance-state-text`（节点已删）、`.modal-close-btn`、`.icon-btn`、`.term-ctrl-btn`。

#### B. `disabled` 与 hover 基线

- 全局 `button:hover`（在 `@media (hover: hover)` 内）原位改为 `button:hover:not(:disabled)`；`:hover` 字面总数仍 **26**，注释不新增 `:hover` 字面量。
- 顶栏作用域：
  ```css
  #instance-actions button:disabled { opacity: 0.6; cursor: not-allowed; }
  #instance-actions button:disabled[aria-busy="true"] { opacity: 0.85; cursor: progress; }
  ```
  （v2 里顶栏过渡态禁用按钮本身就是 busy 按钮，稳定落到 `.85` 清晰可辨；`Start` 在 Stage 1/2 的 spinner 是 `currentColor` 深色弧。）
- PR2 加 `.form-actions button:disabled[aria-busy="true"] { opacity: 0.85; cursor: progress; }`（非 busy 保留原 `.55`）；`#btnAIGenerate` 用 `#btnAIGenerate:disabled` / `#btnAIGenerate[aria-busy="true"]`（`(1,1,1)`）压过 `#btnAIGenerate.muted`（`(1,1,0)` 的 `opacity:.5; cursor:pointer`）。

#### C. `prefers-reduced-motion: reduce`

在现有 `@media (prefers-reduced-motion: reduce)` 名单追加：所有上述按钮 `::before` 伪元素选择器（与 spinner 基础规则同一组选择器）和既有 `.spinner`，统一 `animation: none;`。
- 顶栏 Stop S1 在 reduced-motion 下同样显示静态环 + `disabled`（opacity .85），表示 S1 观察窗内不可点；S2a 到点后 `disabled=false`（静态环随 `aria-busy=false` 消失），仍然形成“不可点 → 可点”的明确视觉状态切换，不依赖旋转动画本身才能读懂状态（这是 v2 状态机在减弱动效下依然可辨识的关键：`disabled` 有无和按钮组合始终随 S1/S2 翻转）。

#### D. 非 `<button>` 行内动作（`.wt-action-btn` / `✕`）

与 v1 一致：保留 `<span>` 标签；Open Terminal / Open Finder 保留 `.spinner` SVG + `.loading` 并在 `<span>` 模板加 `aria-busy="true"/"false"`；worktree 行尾 `✕` 删除在飞时换同款 12×12 `.spinner` SVG + 固定 18px 占位盒 + `aria-busy="true"`（行高不变），`deleteWorktree` 保留 `ev.stopPropagation()`；重命名时遵守 `!state.renamingWT`。

### 3.4 L2 顶栏纯按钮状态机（核心契约）

#### A. 时间常量（顶部常量集中定义，不加设置 UI）

- `START_STOP_REVEAL_MS = 2000`：Start 进入 Stage 2（显示可点 `Stop`）的倒计时兜底阈值。
- `STOP_RETRY_UNLOCK_MS = 2000`：Stop 从 S1（转圈禁用）进入 S2a（可点不转）的倒计时阈值。
- `START_INTENT_MAX_MS = PENDING_CONFIRM_TIMEOUT_MS`（30000）：本地 `startIntent` 在旧卡无响应窗口的最大保留时长（与现有 30s 有界确认对齐，防异常永久盖住终态按钮）。复用既有常量引用，不新增重复字面量。

#### B. 前端阶段记录（仅内存，页面刷新即由快照重建）

1. `startIntentById = new Map()`：key 为发起点击时的 `originID`，value `{ originID, startedAt, localSpawnDone, pendingRequest, timerID }`。
   - 点击顶栏 `Start` 时同步创建（`startedAt = Date.now()`，`localSpawnDone=false`），再调 `renderWorkspace()`；**首个 `await` 前已就位**。
   - `restartOperation` 的 `POST /api/instances/restart` 成功 resolve 时（在 `await refresh()` 之前或之后均可，投影在 refresh 后会重算），把当前仍存活的对应 `startIntent.localSpawnDone = true` 并触发一次顶栏投影（若页面仍在相关实例上）。语义：`spawnCommitted` 返回即进程句柄已注册（F25）。
   - 清理：`reconcileInstanceActionPhases()` 在每次 `refresh()` 快照应用后、入口 `finally` 和 timer 回调里执行：
     - 若快照出现本次 restart 的目标实例（`targetID = state.replacements[originID]` 且存在于 `state.instances`，或存在 `restarted_from === originID` 的实例）：把 intent 关联到 `targetID`；一旦目标 `status !== "starting"`（已 ready 或落终态）就删除该 `startIntent` 并清 timer（后续完全由 P3/P5/P6 状态接管，旋转自然结束）。
     - 若 `restartOperation` 明确失败返回且快照 `inst.status` 仍停留在原终态（如 pre-commit 400、`{ok:false, error}`、用户选择未变且未生成 replacement），立即删除 `startIntent` 并清 timer → 旧卡恢复 `[Start][Delete]` + 原有错误提示。
     - 若满 `START_INTENT_MAX_MS` 仍未离开旧终态：删除 `startIntent` 并清 timer，并触发一次 `refresh()` 对账（`pendingNotice` 沿用 `acquirePending` 既有 unconfirmed 规则，不重复造 notice）。
   - `startIntent` 的 `timerID` 只有一个用途：在 `startedAt + START_STOP_REVEAL_MS` 时刻触发一次 `reconcileInstanceActionPhases()` + `renderInstanceActions()`（让 Stage 1 到点自动切 Stage 2，而不用等下一次 2s 轮询恰好同刻）。**不用 `setInterval`**。
2. `stopIntentById = new Map()`：key 为当前实例 ID（普通实例即 `inst.id`；若在 `starting` 上点了 Stop 取消，key 就是该 `starting` 实例的 `id`），value `{ id, phase: "active" | "ready", startedAt, timerID }`。
   - 点击允许触发的 `Stop` / `Retry Stop` 时同步设置 `phase = "active"`、`startedAt = Date.now()`，并配 `setTimeout(STOP_RETRY_UNLOCK_MS)` 到点（仅当 map 中同一 entry 未替换且实例仍处于 `starting`/`stopping`）把 `phase` 置为 `"ready"`、清 `timerID` 并调 `renderInstanceActions()`。
   - **提前解锁 / 提前结束规则**（由 `reconcileInstanceActionPhases()` 在每次快照更新、POST settle、`renderWorkspace` 前幂等执行）：
     - 若实例不存在或 `inst.status` **不在** `{"starting", "stopping"}`（已到 `running`/`unhealthy` 或三终态）：立即删除 `stopIntent` 并 `clearTimeout(timerID)` → 立即回稳态按钮（**不等满 2s**）。
     - 若 `inst.status === "stopping"` 且 `inst.stop_attempt_failed === true`：立即清 timer 并置 `phase = "ready"`（模型走 S2b 显示 `Retry Stop`；**提前失败不等满 2s**）。
     - `inst.status === "starting"` 且 `!stop_attempt_failed`：保持 `phase`（timer 到点变 `"ready"` 时若仍在 `starting`，S2a 也允许显示可点的 `Stop`——因为后端 `CanStop("starting")` 仍合法）。
   - **外部/跨标签页 `stopping`（本页未点 Stop、`stopIntentById` 无记录）**：模型在无 `stopIntent` 时按 `ctx.observedStoppingSince` 计算已观察时长——首次在快照观察到该实例 `stopping` 且 `!stop_attempt_failed` 时由 `reconcile` 记录 `observedStoppingSince[id] = now` 并起一个一次性到点 timer 重投影；已观察 `< STOP_RETRY_UNLOCK_MS` 按 S1 显示（只转圈禁用），到点未停完按 S2a 显示（可点 `Stop` 不转）。若观察到 `stop_attempt_failed === true` 立即按 S2b。实例离开 `stopping` 时清理对应 `observedStoppingSince` 与 timer。这样跨标签页点击的停止在本页也是同一套纯按钮状态机。
   - 同理，外部 `starting`（本页无 `startIntent`）的倒计时起点取 `Date.parse(inst.created_at)`（有效数字则 `now - createdAtMs`，并 reconcile 一个到 `createdAtMs + START_STOP_REVEAL_MS` 的一次性 timer；缺失/无效则用本地首次观察时间 `observedStartingSince[id]` 起算，保证 N 秒有界）。

#### C. 纯投影函数签名与完整优先级表（无副作用、不碰 Map、不起 timer）

- **唯一规范签名**：`getInstanceActionModel(inst, ctx)`（纯函数，不读写任何模块级 Map、不调 `Date.now()`、不调 `setTimeout`；所有时间与 intent 输入由 `ctx` 显式传入）：
  - `ctx` 字段：`{ now, startIntent, stopIntent, localSpawnDone, deleteBusy, observedStartElapsedMs, observedStoppingElapsedMs }`。
    - `startIntent` / `stopIntent` 为当前 `inst` 关联到的 intent 记录对象引用（无则 `null`），模型只读其 `startedAt` / `phase` 字段；
    - `localSpawnDone`：关联的 `startIntent.localSpawnDone`（无则 `false`）；
    - `deleteBusy`：本实例 Delete busy 是否在飞（布尔）；
    - `observedStartElapsedMs` / `observedStoppingElapsedMs`：无本地对应 intent 时由包装器算好的已观察/已存在毫秒数（无则 `0`）。
  - **唯一规范返回结构**：
    ```text
    {
      show: { restart: bool, stop: bool, retry: bool, delete: bool },
      busy: { restart: bool, stop: bool, retry: bool, delete: bool }
    }
    ```
  - 模型不变量（测试逐条断言）：
    1. `busy[k] === true` ⇒ `show[k] === true`（不可见按钮 `busy` 必为 `false`）；
    2. `busy.retry === false` 恒成立（`Retry Stop` 出现时无 attempt 在跑，不旋转）；
    3. **全表任意输出中 `busy` 为 `true` 的按钮数 ≤ 1**（严格单 spinner，不会 Start 与 Stop 同时转）。

- **DOM 投影规则（`projectInstanceActions(inst)` 只读上面模型写 DOM，不写模型、不改 Map、不动 intent timer）**：
  - 先按既有规则处理 `pendingReplacementFor`：若 `inst` 非空但 `pendingReplacementFor(inst.id)` 命中，直接把四个按钮全部 `hidden=true, disabled=false, aria-busy="false"` 并隐藏 `noticeEl` 后返回（与模型 P0 一致，避免把 replacement 信息丢失）。
  - 否则取 `m = getInstanceActionModel(inst, buildInstancePhaseContext(inst))`（`buildInstancePhaseContext` 是唯一读 Map/`Date.now()` 并负责 `reconcile` 后组装 `ctx` 的包装器；也可由测试直接注入固定 `ctx` 测 `projectInstanceActions`——为便于切片测试，`projectInstanceActions` 接受可选第二参数 `presetModel`：测试传 `presetModel` 时直接投影不碰 Map，生产调用不传时内部调用 `getInstanceActionModel(inst, buildInstancePhaseContext(inst))`。`instanceActionAllowedForId` 与入口 handler 共用同一 `buildInstancePhaseContext`）。
  - 对四个固定按钮逐个写三属性（并仅在 `restartBtn` 保持原 `restartBtn.textContent = "Start"`，其余三个按钮**永不写 `textContent`**）：
    - `restartBtn` ↔ `m.show.restart / m.busy.restart`；`stopBtn` ↔ `m.show.stop / m.busy.stop`；`retryBtn` ↔ `m.show.retry / m.busy.retry`；`deleteBtn` ↔ `m.show.delete / m.busy.delete`。
    - `btn.hidden = !show`；`btn.disabled = !!(show && busy)`（v2 顶栏不存在“可见但非 busy 禁用”的按钮——`disabled` 与 `busy` 在可见时恒等价）；`btn.setAttribute("aria-busy", String(!!(show && busy)))`。
  - `#instance-pending-notice` 按 §3.2 第 5 条与单行省略/`title` 规则处理。
  - 焦点回落按 §3.4.F 执行。
  - 调用方负责在状态/时间变化点调用 `reconcileInstanceActionPhases()`（在 `refresh()` 快照赋值完成且 `render()` 之前、各入口 handler 创建/clear intent 后、intent 的一次性 timer 回调里调用；**不在 `projectInstanceActions` 或 `getInstanceActionModel` 内调用 `reconcile`**，保证投影本身纯净无副作用，timer 对齐只发生一次）。

- **完整优先级表**（`getInstanceActionModel` 自上而下先命中先生效；表内每项给出 `show` 与 `busy`，未列出的键均为 `false`）：

| 优先级 | 命中条件 | 输出 `show` / `busy` | 说明 |
|---|---|---|---|
| **P0** fail-closed | `!inst`；或 `inst.status` 不在七态集合 `{starting,running,unhealthy,stopping,stopped,failed,exited}`（`pendingReplacement` 由 `projectInstanceActions` 与 `instanceActionAllowedForId` 在调用模型前显式拦截，见对应规则） | `show` 全 false；`busy` 全 false | `unknown`/null/无记录/无活动实例/pendingReplacement 均无按钮 |
| **P1** Delete 在飞 | `ctx.deleteBusy === true` 且 `inst.status` ∈ `{stopped,failed,exited}` | `show:{delete:true}`，`busy:{delete:true}` | 只显示旋转 `Delete`；与 P2 条件（要求 `starting`/`stopping`）天然互斥。成功删完实例消失回 P0，失败释放 busy 回 P6 |
| **P2a** Stop S2b（失败可重试） | `inst.status === "stopping"` 且 `inst.stop_attempt_failed === true`（**优先级高于本地 `phase==="active"`**） | `show:{retry:true}`，`busy` 全 false | **提前失败不等满 2s** 立即出 `Retry Stop`（enabled、不转）；`stop` 隐藏（不摆灰 `Stop`） |
| **P2b** Stop S2a（倒计时后可再点） | `inst.status` ∈ `{starting,stopping}` 且 `!inst.stop_attempt_failed`，且满足 `(ctx.stopIntent && ctx.stopIntent.phase === "ready")` 或 `(!ctx.stopIntent && inst.status === "stopping" && ctx.observedStoppingElapsedMs >= STOP_RETRY_UNLOCK_MS)` | `show:{stop:true}`，`busy` 全 false | 只显示 enabled 的 `Stop`（`stop-btn`，文字 `Stop`、不转）；再点调 `stopInstance()` 回 P2c |
| **P2c** Stop S1（活动旋转窗） | `inst.status` ∈ `{starting,stopping}` 且 `!inst.stop_attempt_failed`，且满足 `(ctx.stopIntent && ctx.stopIntent.phase === "active")` 或 `(!ctx.stopIntent && inst.status === "stopping" && ctx.observedStoppingElapsedMs < STOP_RETRY_UNLOCK_MS)` | `show:{stop:true}`，`busy:{stop:true}` | 只显示转圈 disabled 的 `Stop`；即使 1s POST 已 409 释放 HTTP pending，只要本地 `stopIntent.phase==="active"` 就保持到 2s timer；无本地 `stopIntent` 的外部 `stopping` 在观察满 N 秒后转 P2b |
| **P3** 服务端 `starting`（未被 P2 命中） | `inst.status === "starting"` | `show:{restart:true}` 且 `busy:{restart:true}`（`Start` 恒转圈 disabled）；另外当 `stage2 === true` 时加 `show:{stop:true}`（`busy.stop` 仍 false） | `stage2` 判定：`!!inst.pid && inst.pid > 0` **或** `ctx.localSpawnDone === true` **或**（`ctx.startIntent` 存在且 `ctx.now - ctx.startIntent.startedAt >= START_STOP_REVEAL_MS`）**或**（`!ctx.startIntent` 且 `ctx.observedStartElapsedMs >= START_STOP_REVEAL_MS`）。Stage 2 下 `Start` 转 + `Stop` 可点静止，全表仍只有 1 个 busy |
| **P4** 本地 `startIntent` 在旧终态卡窗口 | `ctx.startIntent` 存在（且未超 `START_INTENT_MAX_MS`，由 reconcile 保证超时已清除）且 `inst.status` ∈ `{stopped,failed,exited}` | `show:{restart:true}`，`busy:{restart:true}` | 快照还没切到新 `starting` 目标时只转 `Start`（`Stop`/`Delete` 全 hidden）；即使 2s 倒计时已过也**不出 Stop 指向旧 stopped ID**；一旦快照目标 `starting` 出现即按 P3 判定（若已过 2s 或已有进度立即 Stage 2） |
| **P5** 运行稳态 | `inst.status` ∈ `{running,unhealthy}` | `show:{stop:true}`，`busy` 全 false | 后端 ready 后只留可点 `Stop` |
| **P6** 终态稳态 | `inst.status` ∈ `{stopped,failed,exited}`（未被 P1/P4 命中） | `show:{restart:true, delete:true}`，`busy` 全 false | 标准 `[Start][Delete]` |

补充：
- P2 内部 P2a → P2b → P2c 顺序不可交换：保证 `stop_attempt_failed=true` 永远优先于本地仍 active 的 timer 窗口（一旦后端标了 attempt 失败就立即给可点 `Retry Stop`，而不是再空转剩余时间）。
- P3 与 P4 互斥（P3 要求 `status==="starting"`，P4 要求终态）；P5/P6 只在前述本地 intent/忙碌未命中时显示稳态。

#### D. `buildInstancePhaseContext(inst)` 与 `reconcileInstanceActionPhases()` 职责

- `buildInstancePhaseContext(inst)`（每个入口/投影处生成 `ctx`）：
  - `now = Date.now()`；
  - `startIntent` 关联规则：先查 `startIntentById.get(inst.id)`；找不到时遍历 `startIntentById` 找 `originID` 满足 `state.replacements[originID] === inst.id`（或 `inst.restarted_from === originID`）的条目；关联到当前 `inst` 但保留原 entry 引用与 timer key（timer 回调按引用相等性校验，不按猜测 id 删错对象）。
  - `stopIntent` 取 `stopIntentById.get(inst.id) || null`（Stop 不换实例 ID；若用户在 Start 的 `starting` 目标上点 Stop，`inst.id` 就是当前 `starting` 目标 ID）。
  - `localSpawnDone = !!(startIntent && startIntent.localSpawnDone)`；
  - `deleteBusy = deleteBusyIds.has(inst.id)`；
  - `observedStartElapsedMs`：仅当 `!startIntent && inst.status === "starting"` 时有意义——若 `Date.parse(inst.created_at)` 为有限数取 `Math.max(0, now - createdMs)`；否则取 `now - (observedStartingSince.get(inst.id) ?? now)`（首次未记录为 0）。
  - `observedStoppingElapsedMs`：仅当 `!stopIntent && inst.status === "stopping"` 时取 `Math.max(0, now - (observedStoppingSince.get(inst.id) ?? now))`。
- `reconcileInstanceActionPhases()`（幂等对齐副作用与一次性 timer；只使用 `setTimeout`，**禁止 `setInterval`**；所有 timer 回调先检查 Map 中仍是同一 entry 引用再执行）：
  1. **`startIntent` 清理与关联**：
     - 对每个 `startIntent`（key `originID`）：若超 `START_INTENT_MAX_MS`（自 `startedAt`）→ 删 entry、清 timer、触发一次 `refresh()` 对账（沿用既有 `acquirePending` 30s `pendingNotice` 规则，不新造提示文案）。
     - 若 `state.replacements[originID]` 指向快照中存在的目标，或快照中存在 `i.restarted_from === originID`：解析目标 `target`；一旦 `target` 的 `status !== "starting"`（已 ready 或已落终态）→ 删除该 `startIntent` 并 `clearTimeout`（此后由 P5/P6 接管，Start 自然停转）。目标仍 `starting` 时保留 intent 至 ready（模型 P3 已由 `status==="starting"` 驱动 Start busy；intent 保留主要为提供 `startedAt` 起点与 `localSpawnDone`；即便 `checkPendingConfirmed` 早释了 `startPending` 也不影响 Start 旋转）。
     - 若该 `originID` 实例仍在快照中且状态仍为原终态、且已知该次 restart 已**明确失败**（入口 `restartOperation` 返回 `{ok:false, error}` 或 pre-commit 失败返回时由入口直接 `clearStartIntent(originID)`，不依赖 reconcile 猜错误）：入口负责立即清。reconcile 另在“`originID` 与目标均不在 `starting` 且无 `restart` pending 且非在飞请求窗口”时不乱删仍合法的短窗口（以入口显式清理 + 30s 上限双保险，避免误删正常在途 intent）。
     - timer 对齐：若 `startIntent` 仍存在且 `inst` 侧尚未进入 `status==="starting"` 的明确 Stage 2（简化：只要 `startIntent` 存活且尚未触发过 stage 阈值 timer），确保有一个在 `max(0, startedAt + START_STOP_REVEAL_MS - now)` 后触发的一次性 timer；到点若 entry 仍存活则只调 `renderInstanceActions()`（投影重算后自然进 Stage 2 或继续 P4 等目标），timer 句柄字段清 `null` 不重复起同刻 timer。若进度信号（`pid>0` 或 `localSpawnDone`）已使目标处于 Stage 2，timer 到点也只是幂等重绘一次并结束，无危害；也可在进度满足时提前 `clearTimeout`（可选项，清理更干净）。
  2. **`stopIntent` 与观察计时**：
     - 对 `stopIntentById` 每个 entry（key `id`）：在 `state.instances` 找 `inst`；若找不到或 `inst.status` 不在 `{starting,stopping}` → 删 entry、`clearTimeout(timerID)`。若 `inst.status==="stopping"` 且 `inst.stop_attempt_failed === true` → 清 timer 并置 `entry.phase = "ready"`（timerID=null，后续 P2a 优先级也保证）。若 `entry.phase === "active"` 且 `entry.timerID === null`（如重入需要补 timer 的情况）→ 补一次性 timer 在 `startedAt + STOP_RETRY_UNLOCK_MS` 到点（剩余毫秒 `max(0, ...)`），回调内确认 `stopIntentById.get(id) === entry` 后把 `phase` 置 `"ready"`、`timerID=null` 并 `renderInstanceActions()`。
     - 外部 `stopping`（`!stopIntentById.has(inst.id)` 且 `inst.status==="stopping"` 且 `!inst.stop_attempt_failed`）：若 `observedStoppingSince` 无该 id 则记 `now` 并起一次性 timer 在 `STOP_RETRY_UNLOCK_MS` 后触发 `renderInstanceActions()`（并清理自身 timer 记录）；当实例不再是 `stopping` 或转为 `stop_attempt_failed=true` 或用户在本页点击建立 `stopIntent` 时，清理对应 `observedStoppingSince` 和观察 timer。
     - 外部 `starting`（`!startIntentById.has(...)` 关联不到且 `inst.status==="starting"` 且 `!inst.pid`）：`observedStartElapsedMs` 若用 `created_at` 计算且距阈值还剩 `rem > 0` ms，则确保有一个到点 `renderInstanceActions()` 的一次性 timer（以 `obsStartTimerFor[id]` 记录，离开 `starting` 即清除，不重复建）；`created_at` 无效时 `observedStartingSince` 用首次观察时刻并同样起到点 timer。

#### E. 入口守卫 `instanceActionAllowedForId` 与三个入口函数

- **单一模型真源**：`instanceActionAllowedForId(action, id)` 不再用 `instanceActionInFlight.has(id)` 一票否决，也不再调用 `lifecyclePresentation(inst).actions` 或 `getInstanceActionModel` 旧矩阵：
  1. `if (!id) return false;` 取 `inst = state.instances.find(i => i.id === id)`（找不到 `return false`）；
  2. `const m = getInstanceActionModel(inst, buildInstancePhaseContext(inst));`（`pendingReplacementFor(inst.id)` 命中时直接 `return false`）；
  3. 判定：
     - `action === "Restart"` ⇔ `m.show.restart && !m.busy.restart`；
     - `action === "Delete"` ⇔ `m.show.delete && !m.busy.delete`；
     - `action === "Stop"` ⇔ `(m.show.stop && !m.busy.stop) || (m.show.retry && !m.busy.retry)`；
     - 其他 `action` 一律 `false`。
  - 这样 `Start`/`Delete` 在飞或处于 P1–P4 时模型不给可点，`Stop` 在 S2a/S2b/Stage 2 允许点击（包括 S2a 时 `instanceActionInFlight` 可能仍残留旧挂起 HTTP 标记的情况）；S1（P2c）模型 busy 为 true → 直接拒绝点击零请求。
- **`instanceActionInFlight` 处理**：顶栏模型与入口守卫不再读它。清理入口里对它的 `add/delete`（或保留 Set 变量但不再写——**契约选择直接删除 `instanceActionInFlight` 的所有引用与该变量声明**，并在 `acquirePending` 的 30s timeout 回调里删除 `instanceActionInFlight.delete(pending.id)` 那两行残留引用；先 grep `instanceActionInFlight` 确认全部出现位置一并清理，`instance_actions.test.mjs` harness 同步移除）。HTTP 并发防重完全交给各操作函数内的 `acquirePending`（`stop`/`restart`/`delete` key 相同则合并 promise）+ 模型 S1 busy disabled 拦截。
  - 关于 S2a 在旧 HTTP 仍挂起未回时点 `Stop`：`stopInstance` 进入 `stopOperation` → `acquirePending` 对同 key `stop` 返回 `isNew:false` 合入原 promise（**不会发第二个并发 HTTP POST**），本地按钮按用户点击反馈重新进入 S1 转；当原 promise settle 后外层 `finally` 只调 `reconcile` + `renderInstanceActions()`，模型仍按当前 `stopIntent.phase` 与 `inst.status` 决定 S1 还是 S2a（旧 HTTP settle 不会直接改 `stopIntent.phase` 提前解锁，只有 2s timer 或失败/状态迁移能改 `phase`）。这从结构上保证“重按 UI 有反馈、网络无并发重复 POST、旧 settle 不提前解锁”。在契约与测试中明确钉住这一条！
  - 若用户希望 S2a 在 2s 后重按时**一定新发一次 HTTP join 请求**（而不是合并到仍未结束的旧 HTTP）：由于常见路径下 HTTP 在 1s 已以 409 `stop_in_progress` 返回并 `releasePending`，2s 时旧 pending 早已释放，`acquirePending` 会正常发新 POST join；只有 HTTP 异常挂起 >2s 时才合入仍在飞的同一请求，等待它（合理且安全）。计划采用此默认并在 ARCH/PRD 写清。
- **`restartInstance()`**：
  1. `const id = state.activeInst; if (!instanceActionAllowedForId("Restart", id)) return;`
  2. 同步 `startIntentById.set(id, { originID: id, startedAt: Date.now(), localSpawnDone: false, timerID: null })`；`reconcileInstanceActionPhases()`（配好阈值 timer）；`renderWorkspace()`（P4 立即只转 `Start`）。
  3. `try { const result = await restartOperation(id); if (result && result.error) alert(result.error); } catch (e) { alert(e); } finally { clearStartIntentIfSettled(id); reconcileInstanceActionPhases(); renderWorkspace(); }`
     - `clearStartIntentIfSettled(id)`：检查关联的 `startIntent`——若快照中该实例及任何 replacement/successor 目标都**不在** `starting` 状态（如 pre-commit 失败回 `stopped`、409 冲突未变），删除 `startIntent` 并清 timer；若目标已在 `starting`，保留到目标离开 `starting` 由 reconcile 清理（或即使提前清掉 intent 也**不影响** P3：P3 下 `Start` 的 busy 由 `status==="starting"` 决定，`pid>0`/`elapsed` 也能独立推导 Stage 2——**注意这一点**：目标已进入 `starting` 后即便 `startIntent` 被清，Stage 2 判定的 `elapsed` 会退回到 `created_at` 差值；因为 `created_at` 在 Restart 原子提交时就是当前时间，与 `startedAt` 几乎相同，`pid>0` 或 `localSpawnDone` 又常常已满足，偏差极小。为完全无偏差，目标仍在 `starting` 时保留 `startIntent` 至离开 `starting`，最简单准确）。
- **`restartOperation` 内的唯一增量标记**：在 `const res = await api("/api/instances/restart", ...)` 成功 resolve 的下一行插入：
  `markStartSpawnDone(requestedID);`（小 helper：找到 `requestedID` 或其 `state.replacements` 关联的现有 `startIntent` entry，若存在且未超时则置 `entry.localSpawnDone = true` 并调 `renderInstanceActions()`；找不到 entry 时**什么都不创建**直接 return——因此 dsh missing 直接调 `restartOperation` 的路径不会造出多余 `startIntent`，`getInstanceActionModel` 在目标 `starting` 期间仍按 P3 纯状态显示）。其余 `restartOperation` 代码逐行不动（含 `isCurrentPending`/`timedOut` 早退判断位置：标记放在 `if (!isCurrentPending...)` 早退**之后**还是**之前**？放在 `api` resolve 后、原 `if (!isCurrentPending(pending.generation) || pending.timedOut) return ...` **之前**——即使本地 pending 超时被释，POST 成功返回本身已证明进程句柄注册里程碑；但若已超时实例可能已终态，置字段只更新还活着的 intent 字段、随后 refresh/模型按真实 `status` 接管，安全无副作用）。为最小审查面，放在该早退检查**之后**更保守（pending 仍当前才记进度）：放在 `if (!isCurrentPending(pending.generation) || pending.timedOut) return { ok: false };` **之后**一行，正常路径 100% 覆盖。写进契约固定此位置。
- **`stopInstance()`**：
  1. `const id = state.activeInst; if (!instanceActionAllowedForId("Stop", id)) return;`（P6 稳态 Stop、P3 Stage 2 Stop、P2b S2a Stop、P2a S2b Retry Stop 均通过；P2c S1 busy 拒绝）。
  2. 同步建 `entry = { id, phase: "active", startedAt: Date.now(), timerID: null }`，先 `clearTimeout` 该 id 旧 entry 的 timer，再 `stopIntentById.set(id, entry)`；`reconcileInstanceActionPhases()`（配 timer 并清外部观察计时）；`renderWorkspace()`（P2c S1 立即只转 `Stop`）。
  3. `try { const result = await stopOperation(id); if (result && result.error) alert(result.error); } catch (e) { alert(e); } finally { reconcileInstanceActionPhases(); renderWorkspace(); }`（不在 `finally` 里把 `entry.phase` 改回 `"ready"`——只有 timer 到点、提前失败、状态离开三途能改变它）。`stopOperation` 内部代码与 `acquirePending` 使用**完全不改**。
- **`deleteInstance()`**：
  1. `const id = state.activeInst; if (!instanceActionAllowedForId("Delete", id)) return;`（P6）→ `if (!confirm("Delete instance?")) return;`（取消零锁零请求，保留 #176 原语义）。
  2. 同步 `deleteBusyIds.add(id)` → `renderWorkspace()`（P1 只转 `Delete`）→ `try { const r = await deleteOperation(id); if (r && r.error) alert(r.error); } catch (e) { alert(e); } finally { deleteBusyIds.delete(id); reconcileInstanceActionPhases(); renderWorkspace(); }`。`deleteOperation` 内部不改（其 `acquirePending` `"delete"` 同 key 合并仍兜底）。

#### F. 焦点回落（删除 `stateText` 后的 #176 调整）

- 保留“投影前记录 `focusedAction`（4 个按钮中 `document.activeElement === b` 的那个），**仅当投影后 `focusedAction.hidden === true`** 才回落”的规则；普通 `disabled` 变化、按钮仍 visible 但变 busy/disabled、2s 轮询重绘均不移动焦点（`disabled` 后浏览器自身焦点行为保持现状，不加额外抢焦点逻辑）。
- 回落目标两级：
  1. `const tab = document.querySelector ? document.getElementById("tabs-container").querySelector(".tab.active") : null`（或经 `tabsContainer.querySelector` 现有写法，保持与原 `tabsContainer && typeof tabsContainer.querySelector === "function"` 守卫风格一致）；存在则 `tab.tabIndex = -1; tab.focus({ preventScroll: true })`；
  2. 否则 `if (typeof focusedAction.blur === "function") focusedAction.blur()`。
- 删除 `model.stateText` 判断分支；`projectInstanceActions` 顶部 DOM 获取与空守卫列表移除 `stateText`（改为检查 `restartBtn/stopBtn/deleteBtn` 与可选 `retryBtn`，原有 4 个按钮存在性守卫按实际代码保留）。`#instance-state-text` 不再出现在 JS 任何位置。

### 3.5 L1 非实例按钮锁、超时与错误收敛（与 v1 一致，供 PR2–PR4 执行）

- 非实例 L1 用 `loadingActions` Set + 模块内 `buttonBusyRuns`（`key → {token, controller, timer, promise}`）实现 `runWithButtonBusy(key, { timeoutMs, onChange }, task)`：
  - 同 key 在飞时重入直接返回原 promise（不执行 task、不 alert）；同步写 map 与 Set 后同步调 `onChange(true)` 投影（首个 `await` 前完成）。
  - `timeoutMs > 0` 时用 `AbortController` + `setTimeout` abort（`api`/`fetchAPI` 透传 `opts.signal`）；`finally` 清 timer，仅当 map 中 token 仍是本次 token 才删 map 项与 `loadingActions.delete(key)`，再 `onChange(false)` 幂等重算 `disabled`/`aria-busy`（不得粗暴 `disabled=false` 盖掉其他仍持有的锁）。
- 超时预算与收敛（不变）：
  - Worktree Create/Import/Delete/Force delete：30s；Import 候选扫描：15s；`openTagsDir`：保持既有 10s；LLM `generateBranchName`（config + generate 串行总预算）：30s 单 `AbortController`；LLM Test/Save（`llm-config` 互斥锁）：30s；`openLLMSettingsDialog` 读 config：15s；Open Terminal/Finder：保持既有 10s；replacement `Retry`：不新加 abort（不改 `refresh` 签名），锁随同一个 `refresh()` promise settle 释放。
  - DSH `npx`/`install` 及其后续 `restartOperation`：不新增客户端 abort，busy 至请求 settle（防 npm 后台仍在装而 UI 误报失败）。
  - 错误分类：有 `e.status` 的明确 HTTP 回答走各函数原有错误/收敛分支（实例 #167 的 409/404/410 不 alert 收敛不变；Dirty `worktree_dirty` 开原弹窗；其余原 `alert(e)` 或现有 `errorEl`/`errorDiv`）。超时 `AbortError` 或无 `status` 网络错误：非幂等写请求**绝不自动重发**，先 `try { await refresh(); } catch (_) {}` 对账，再给统一英文提示（默认沿用原 `alert` 渠道；Dirty Force delete 用已有 `errorEl`）：提示已刷新列表、请先确认是否已生效再重试。只读请求失败直接释放锁并沿用原错误展示（用户可手动再点重试）。
  - 关闭出口：L1 表单写 busy 禁本弹窗 Cancel/✕ 并一次性 `cancel` 监听 `event.preventDefault()` 拦 Esc（只读 Import 扫描不锁关闭，关闭即 abort 扫描）；L2 Start modal createPending 保留 #167 允许关窗合同；L2 顶栏按钮不在 `<dialog>` 内，无此规则。
  - `runWithButtonBusy` 用于 replacement `Retry`（key `"replacement-retry"`）时，`renderInstanceStatusPanel` 在 `pendingReplacementFor` 分支生成的 `<button>` 加 `id="replacement-retry-btn"` 并按锁输出 `disabled`/`aria-busy`（CSS `#instance-status-panel button[aria-busy="true"]::before` 自动出 spinner）。

---

## 4. 各表面逐面契约与文件边界

### 4.1 顶栏实例操作（PR1）

按 §3.2–§3.4 全部条款执行。补充 DOM/CSS 删除与清理清单：
- HTML 删除 `<span id="instance-state-text" hidden></span>`（`:2859` 那一行）。
- CSS 删除或不再保留 `#instance-state-text` 规则（`:1779-1783` 旧规则一并删除，避免死 CSS）；新增 §3.3 顶栏 `:disabled` / busy `::before` / reduced-motion 规则与 `#instance-pending-notice` 省略规则。
- JS 删除 `getInstanceActionModel` 内的 `stateText` 赋值与 `projectInstanceActions` 里所有 `stateText` 读取/覆写/焦点引用、`syncPendingButtons` 里对顶栏按钮的循环覆写（改为委托 `renderInstanceActions()`，保持先处理 modal Start 或按函数内顺序先 modal 后顶栏且不提前 return）。
- `lifecyclePresentation()` **保留不动其主面板/tab 用途**（Web 状态卡、横幅、`tabTitle`/`ariaLabel` 以及 `actions` 对 renderer 的参考继续用）；但顶栏 `projectInstanceActions` 与 `instanceActionAllowedForId` **改为只消费新的 `getInstanceActionModel(inst, ctx)`**，不再用 `lifecyclePresentation(inst).actions` 或 `pres.actions.stop` 写顶栏按钮（消除双矩阵冲突！`syncPendingButtons` 委托后自然也不再用它写顶栏）。若 `lifecyclePresentation.actions` 没有其他顶栏调用方，保留给 Web renderer/现有契约测试使用（先 grep 确认 `pres.actions` / `lifecyclePresentation` 调用点，Web 面板测试 `web_lifecycle.test.mjs` 的 38/44 计数与断言因此不受影响——**实施前先跑 `TestWebLifecycleHandling` 确认顶栏改造不影响 Web 面板 lifecyclePresentation 合同；若 `web_lifecycle.test.mjs` 本身有断言顶栏旧矩阵的用例，停下来只最小更新受影响断言并同步 `web_lifecycle_test.go` 的两个计数常量（若增删用例数才变，改断言文字不改数量则 38/44 不变）并记录证据**）。这是重要的实施预检项，写进 T10 任务卡。

### 4.2 L2 扩展：Start 弹窗 `Start` 与 DSH missing（PR2，不受顶栏 v2 文字删除影响）

- Start modal `#start-instance-btn`：`doStartInstance` 首行同步 `acquirePending({createPending:true,...})` 不变；抽 `isCreatePendingActive()`（遍历 `pendingActionsByKey` 不展开数组）供 `syncPendingButtons` 与 `updateDshStartAvailability` 共用；`syncPendingButtons` 对 modal Start 写 `disabled` 与 `aria-busy`；`updateDshStartAvailability` 所有 `btn.disabled` 出口改为 `isCreatePendingActive() || capabilityBlocked`（探测通过分支和非 remote 分支用 `isCreatePendingActive()`，探测失败/不支持分支仍 true）。modal `Start` 标签保持 `Start`，busy 时加 spinner（`.form-actions button[aria-busy="true"]::before`）。Start modal 的 Cancel/✕/tabs 保持可用（L2 关窗合同）。
- DSH missing `_chooseMissingAction` / `setBusy`（`kinds/dsh_web.js`）：
  - `setBusy(busy, text, busyButtonId)`：遍历弹窗全部按钮写 `b.disabled = busy`；给 `busyButtonId` 对应按钮 `aria-busy = String(busy)`、其余按钮 `aria-busy = "false"`（`setBusy(false)` 全部 `"false"`）；只在 `busy === true` 时隐藏 `errorEl`；`setBusy(false)` 隐藏 `progress`、恢复 `#dsh-missing-install` 的 `textContent = "Install now (npm install -g)"`。
  - 实例字段 `_missingActionInFlight`（构造函数或 `_showMissingDialog` 初始化为 `false`；在 `setBusy` 内同步 `this._missingActionInFlight = busy`）：`_chooseMissingAction` 入口首行检查 `if (this._missingActionInFlight) return;`（在任何 `await` 与 install 二次确认分支之前）。
  - `npx` 分支：清 `_installConfirmFor = null`（或保留原 dismiss 字段逻辑：原代码 `this._dismissedMissingFor = null` 保留），第一行执行 `setBusy(true, 'Launching with npx…', 'dsh-missing-npx')` → `await api('/api/instances/dsh/launch', ...)` → 成功后 `setBusy(true, 'Restarting the instance…', 'dsh-missing-npx')` → 进入共享 `restartOperation(id)`。
  - `install` 分支：二次确认文案判断在前（首击只改文案 return 不进 busy）；二击后 `_installConfirmFor = null`、`setBusy(true, 'Running npm install -g @deepseek-ai/dsh …', 'dsh-missing-install')`、POST install；`res.resolved_bin` 有值时直接更新 `progress.textContent` 为原 `'Installed: … — restarting the instance…'`（或再调 `setBusy(true, ...)` 不重复改文案）→ 进入共享 `restartOperation(id)`。
  - `finally` 统一收尾：若弹窗仍 open 且最终是失败（`catch` 或 `!result.ok`），先保证 `setBusy(false)` 已执行再写 `errorEl.hidden=false` 和 `errorEl.textContent`（与 `setBusy(false)` 不隐藏 errorEl 配合双保险）；成功已关弹窗的分支也在 `finally` 中确保内部 busy 字段/按钮 `aria-busy` 不残留脏状态（`if (!dlg || !dlg.open)` 时调用一次仅复位内部字段和按钮属性的清理函数，不触碰新打开的其他状态——用捕获的操作 token `this._missingOpToken` 防止旧操作 `finally` 清掉新操作的 busy）。所有 UI 文案英文（`TestUICopyIsEnglishOnly`），不改 `restartOperation` 返回语义。

### 4.3 L1：Worktree、扫描、tags 与 replacement `Retry`（PR3 / PR4）

按 §3.5 锁模型，逐按钮契约与 v1 一致（此处完整保留要点，实施按此核对）：

1. **Import `↓` 扫描（PR3）**：`openModal` 只在 `modal-import-wt` 分支加守卫（**不改通用 `openModal` 顶部为 `if (el.open) return`**，避免 `promptStartInstance` 先清空字段后被拦截造成不一致）。弹窗未 open 时：先设 `list.style.display = 'block'` 和原串 `Scanning...`（HTML `innerHTML`），同步 `el.showModal()`，**然后**发起 `/api/worktrees/unmanaged`（15s `AbortController`）；弹窗已 open 时直接 return（不重复 `showModal`、不打断在途扫描/输入）。`importScanSeq` + 一次性 `close` 监听（递增 seq、abort 当前 controller）；响应/错误落笔前检查 `seq === importScanSeq && el.open`；成功写候选或原 `No unmanaged worktrees found`；失败写 `Error: …`（用 `escapeHtml(e.message)` 或 `textContent` 防未转义 HTML）。扫描阶段不锁关闭出口。
2. **Create `Create`（PR3）**：加 `id="wt-create-submit"`（保留 `class="primary"` 与 `onclick="doCreateWorktree()"`）；`doCreateWorktree` 入口 body 同步快照，经 `runWithButtonBusy("wt-create", {timeoutMs:30000, onChange:syncCreateBusy})` 执行：只锁 `Create` 提交按钮与弹窗 Cancel/✕/Esc 关闭出口；`AI Generate` 与 `LLM Settings` 保持各自独立锁不被误伤（提交 body 已快照）。成功路径 `closeModal` → `refresh` → `selectWorktreeByID` 原顺序；明确 HTTP 错误 `alert(e)`；超时/网络不明先 `refresh()` 对账再英文提示。
3. **Import 提交（PR3）**：底部按钮加 `id="wt-import-submit"`、`data-import-key="manual"`；候选按钮 `className = "import-row-submit"` 并写 `btn.dataset.importKey = c.path`。共用 `"wt-import"` 锁与 `importBusySource`（字符串 key），`syncImportButtonsBusy()` 遍历 `#wt-import-submit, #import-candidates .import-row-submit` 写 `disabled = busy`、仅匹配 `data-import-key === importBusySource` 的按钮 `aria-busy="true"`（不重建列表、不靠 `textContent` 匹配按钮）。`doImportWorktreePath(path)` 写输入框后调 `doImportWorktree(c.path)`，`doImportWorktree(sourceKey = "manual")` 供底部 HTML `onclick` 无参调用。成功后仅当 `wtImportName.value === name` 才清空再关弹窗、`refresh`、`selectWorktreeByID`；busy 期间锁本弹窗 Cancel/✕/Esc；错误按 §3.5。
4. **Worktree 行尾 `✕`（PR3）**：`deleteWorktree` 保留 `ev.stopPropagation()`，查 `wt-delete:<id>` 锁与 `confirm("Delete worktree?")`（取消不加锁）后用 `runWithButtonBusy("wt-delete:"+id, {timeoutMs:30000, onChange:safeRenderSidebar}, ...)`（`safeRenderSidebar` 内 `if (!state.renamingWT) renderSidebar()`）。`renderSidebar` 依锁把 `✕` 渲染为复用的 `spinnerSvg` 常量 + 固定占位 + `aria-busy`（§3.3 视觉不变）。保留 `worktree_dirty` 路由 Dirty 弹窗、`state.activeWT` 清理、`ignored_destroyed > 0` 提示原文案；超时/网络不明先 refresh 对账再提示。
5. **Dirty `Force delete`（PR3）**：保留 `TestWorktreeDirtyDeleteDialog` 全部源码子串锚点（`Confirm force delete?`、`btn.dataset.confirm = ""`、`{ id, force: true }` 等）与两步确认流程；首击只改确认态 return；第二击检查 `wt-force-delete` 锁后发请求前 `runWithButtonBusy` 同步置 `btn.disabled` 与 `aria-busy="true"`（spinner 由 `.form-actions` 规则出）；busy 时默认保留原确认长文案只加 spinner（不改锚点、宽度由 dialog wrap 承载），并锁本弹窗 Cancel/✕/Esc。失败重置 `dataset.confirm=""`、恢复 `"Force delete"`、解除 `disabled`/`aria-busy` 后写 `errorEl`（源码继续包含原表达式 `(e && e.body && e.body.message) || (e && e.message)` 分支用于明确 HTTP 错误；超时分支写英文对账提示到 `errorEl`）；成功 `closeWorktreeDirtyDialog()` → 清 `activeWT`（若匹配）→ `refresh`；`showWorktreeDirtyDialog` 打开重置段确保 `btn.disabled=false`、`btn.setAttribute("aria-busy","false")`；所有收尾检查当前 `dirtyDeleteID === id`。
6. **`openTagsDir`（PR3）**：改用 `"tags-open"` 锁 + 既有 10s 预算，保留原 catch `alert("Failed to open tags directory: " + e.message)`；`onChange` 切换 `#template-edit-btn` 的 `.loading`、`aria-busy` 与内部铅笔 SVG ↔ 12×12 `.spinner` SVG（原铅笔 SVG path 抽常量原样恢复，不重排 DOM 其他部分）。
7. **replacement `Retry`（PR4）**：`renderInstanceStatusPanel` 在 replacement 分支生成 `<button id="replacement-retry-btn" ...>` 并按 `loadingActions.has("replacement-retry")` 输出 `disabled`/`aria-busy`；`retryReplacementContinuation` 在锁在飞时直接 return，否则用 `runWithButtonBusy("replacement-retry", {timeoutMs: 0, onChange}, () => refresh())` 包住同一个 `refresh()` promise，不额外 abort、不改 `refresh` 签名。

### 4.4 L1：LLM 按钮（PR4）

- `AI Generate`（`generateBranchName`）：空 `task` 的 `alert` 在锁前；入口立即同步取 `llm-generate` 锁（30s 单 `AbortController` 覆盖 config GET + generate POST 串行），同步设 `btn.disabled=true; btn.textContent="Generating..."; btn.setAttribute("aria-busy","true")`；`try` 内 `await api("/api/llm/config", {signal})` → 若 `!cfg.available` 调 `openLLMSettingsDialog()` 后 return → 否则 `await api("/api/llm/generate", {method:"POST", body:..., signal})` 并填原两个字段；`catch` 保持原 `alert("AI generation failed: " + e.message)`；`finally` 恢复 `btn.disabled=false; btn.setAttribute("aria-busy","false"); btn.textContent="AI Generate"` 并释放锁/timer——**不调用 `updateAIGenerateButtonState()`**（不多发 config GET），不改 `.muted` class。CSS 用 `#btnAIGenerate[aria-busy="true"]` 特异性压过 `.muted`。
- LLM Settings `Test`/`Save`：HTML 给 Test 加 `id="llm-test-btn"`、Save 加 `id="llm-save-btn"`、Cancel 加 `id="llm-cancel-btn"`（✕ 用 `#dialog-llm-settings .modal-close-btn` 选中，不动其结构与类）。共用 `"llm-config"` 锁与 `llmConfigBusyAction`（`"test"`/`"save"`/null），由一个 `refreshLlmConfigButtons()` 统一投影：busy 时 Test/Save/Cancel/✕ 全部 `disabled=true`，仅 `llmConfigBusyAction` 对应按钮 `aria-busy="true"`（显示 spinner），其余按钮 `aria-busy="false"`；`#llm-test-result` 文案原样更新（`Testing...` / `OK! Generated: ...` / `Failed: ...`），Save 失败写 `#llm-settings-error` 原 `"Save failed: ..."`。`runLlmConfigBusy(source, task)` 同步设 `llmConfigBusyAction` 与锁，`finally` 仅当本次仍持锁时清 `llmConfigBusyAction=null`、释放锁并 `refreshLlmConfigButtons()`（恢复所有按钮 `disabled=false`）。请求体与 `saveLLMSettings` 成功路径（`await loadLLMSettingsVisibility(); closeLLMSettingsDialog();` 在 task 内执行，`finally` 随后恢复隐藏弹窗里的按钮供下次打开）保持不变。busy 期间 LLM dialog 的 `cancel` 事件 `preventDefault()`。
- `openLLMSettingsDialog`：dialog 已 `open` 时入口直接 return；用 `"llm-open-settings"` 锁 + 15s `AbortController`，`#btnLLMSettings` 位于 `.form-actions` 内自动获得 spinner CSS，`onChange` 写其 `disabled`/`aria-busy`；保留原填表、`onLLMProtocolChange()`、catch 写 errorDiv 后 `dialog.showModal()` 的完整行为；`finally` 释放锁恢复入口。

### 4.5 既有小补齐与 L0 排除清单（不变）

- Open Terminal / Open Finder（PR4）：`shortcuts` 的 `<span class="wt-action-btn ...">` 加 `aria-busy`（`isTermLoading`/`isFinderLoading` 转字符串），`.spinner` 加入 `prefers-reduced-motion` 停转名单；其余全不动。
- L0 明确不加 spinner / 排除（完整保留）：
  - 侧栏 `+` New Worktree（同步 `showModal`）、`↓` 按钮本身不加 spinner（其扫描 busy 在弹窗内 `Scanning...`）；`#sidebar-toggle-btn`、`#sidebar-mask`（冻结/本地）。
  - `.template-btn` 模板按钮（本地选中、`aria-pressed`）、`.modal-tab` 类型页签（本地切面板；remote DSH 探测提示在 warning 区不在 tab 转）。
  - `.git-section-header`、`#monitor-licenses-toggle`、`.subtree-toggle`（本地展开已有数据）。
  - `#terminal-controls` 内全部控件（冻结）：`#quick-keys-toggle`、**12 个** `.quick-key-btn`（Esc/Tab/⇧Tab/^C/^D/^S/Copy/↑/Paste/←/↓/→）、`#quick-keys-paste-cancel`、`Refresh & Scroll to Bottom`（O4 已确认排除）、`Scroll to Bottom`。
  - Preview 页全部按钮（`#tab-diff`、`#tab-formatted`、渲染中 `Stop`、`Show safe excerpt`）、Web 面板 `.web-loading-reload`、daemon 与 Portal 登录按钮（已有 `Signing in…`）、Portal/GitHub `<a>` 链接、`viewport_debug.js` 诊断按钮、`ui/archived/` 与历史 plans。

---

## 5. 向后兼容、冻结边界、测试接线与回滚

1. **DOM / 函数锚点**：
   - 删除 `#instance-state-text` 后，保留 `restart-btn`、`stop-btn`、`retry-stop-btn`、`delete-btn`、`instance-pending-notice` 的 id、内联 `onclick`（`restartInstance()`/`stopInstance()`/`deleteInstance()`）与标签文字；`restartInstance`/`stopInstance`/`deleteInstance`/`projectInstanceActions`/`renderInstanceActions`/`syncPendingButtons`/`getInstanceActionModel`/`instanceActionAllowedForId` 函数名保留（切片测试可寻址）。新增模块级常量与 intent Map/辅助函数用顶层 8 空格缩进（守 `TestIndexHTMLInlineScriptIsIndented`）。
2. **测试 slice 接线（防假通过）**：
   - `instance_actions.test.mjs`：从 stub `els` 列表与断言中移除 `instance-state-text`，改为断言 DOM 中不存在该 id（可用静态 HTML 断言 `!indexSource.includes('id="instance-state-text"')`）；更新 `getInstanceActionModel` slice 调用为 `(inst, ctx)` 新签名（harness 提供可控 `ctx`），`projectInstanceActions` slice 若引用新增的纯辅助函数需一并 slice 装入或保持 `projectInstanceActions` 只内联消费模型字段（**推荐 `projectInstanceActions` 只调用 `getInstanceActionModel` 而不引用其他外部 helper**，`instanceActionAllowedForId` 也调用 `getInstanceActionModel` + 纯 `buildInstancePhaseContext`——测试 harness 对 handler 测试装入真实 `buildInstancePhaseContext` 及依赖 Map，**禁止**把 `getInstanceActionModel` 或 `renderInstanceActions` stub 成固定返回值来测投影/handler，那会变成测 stub 不测产品代码）。
   - `syncPendingButtons` 委托 `renderInstanceActions()` 后，harness 必须装入真实 `renderInstanceActions` + `projectInstanceActions` + 真实 `getInstanceActionModel`（不是空函数 stub）。
   - 计时器测试用**注入 `ctx.now`** 直接驱动纯模型覆盖 1,999/2,000ms 边界（零 sleep），另用极少量 stub `setTimeout`（捕获回调手动触发）测试 intent 清理与 timer 回调触发 `renderInstanceActions` 的行为，绝不让测试真睡 2s/30s。
   - 顶栏纯按钮模型改动后：`instance_actions.test.mjs` 中所有基于旧矩阵（`starting` 只有 `Stop` 无 `Start`、`stopping` 显示恒 disabled `Retry Stop`、`stateText` 文案与焦点回落到 `stateText`）的断言**按 owner v2 新契约重写**，不是删测试降低覆盖——用例数只增不减地覆盖新状态表与旧安全不变量（fail-closed、stale click、防重复请求、焦点不抢输入）。
   - `web_lifecycle.test.mjs` / `web_lifecycle_test.go`：实施前先 grep `web_lifecycle.test.mjs` 是否断言了顶栏按钮/`getInstanceActionModel`/`instance-state-text`（`syncPendingButtons` slice 在部分测试加载列表里见过）。若仅 slice `syncPendingButtons` 为其他 pending 测试提供函数体，更新该测试文件的 slice 加载列表使其包含新的真实依赖（**只要不增删 `test(`/`contract(` 用例数与合同运行标记数，`wantContractRuns=38`/`wantTotal=44` 就不用变**——先跑 `node --test` 与 `TestWebLifecycleHandling` 验证实际计数，只有真实用例/contract 执行数变了才同步常量并在 `TASK.md` 登记新旧值）。`web_lifecycle` 的 `lifecyclePresentation`/主面板合同保持不动（我们改了顶栏投影函数，不改 `lifecyclePresentation` 本身和 renderer `_presentationFor`）。
3. **冻结与样式守卫**：`docs/IPADOS-UI-COMPATIBILITY.md`、冻结几何/监听/控件、`TestTouchInteractionAnchors`（`:hover` 26 与媒体块）、`TestViewportAndHeightAnchors`、`TestUICopyIsEnglishOnly`、`TestIndexHTMLInlineScriptIsIndented`、`TestQuickKeysAnchors` 等全部原样通过；不改测试守卫去迁就代码。
4. **回滚**：PR1–PR4 各为单原子提交可独立 `git revert`；纯前端静态资源与文档/测试，无后端/存储/alias/token 迁移。回滚 PR1 会连同 `#instance-state-text` 删除一起恢复到 v1 之前的原状态，干净一致。

---

## 6. 行为测试断言清单（v2 必测项）

以下全部跑真实源码切片（不得 stub 被测核心模型）：

1. **DOM 与静态守卫**：served HTML 不含 `id="instance-state-text"`；`projectInstanceActions` 源码不含 `instance-state-text` 与 `"Starting…"`/`"Stopping…"` 顶栏赋值；`button:hover:not(:disabled)` 存在、`:hover` 总数 26；spinner `::before` 选择器列表不含 `stateText`、`.icon-btn`、`.term-ctrl-btn`、`.modal-close-btn`；reduced-motion 名单覆盖全部新 spinner 选择器与 `.spinner`；`#instance-pending-notice` 有单行省略样式。
2. **纯模型优先级表逐行**（`instance_actions.test.mjs`）：构造已知七态 + `unknown`/null/无记录/`pendingReplacement` × 各种 `ctx`（`startIntent`/`stopIntent` 的 `phase`、`localSpawnDone`、`now - startedAt` 在 `0`、`1999`、`2000`、`2001`ms，`observedStoppingElapsedMs` 在 `1999`/`2000`ms，`pid` 为 `0`/`>0`，`stop_attempt_failed` true/false，`deleteBusy` true/false）输入真实 `getInstanceActionModel`：
   - 严格断言输出 `show`/`busy` 符合 §3.4.C 表每一行优先级（尤其 P1 Delete busy > P2 Stop？——**优先级顺序复核**：P1 放在 P2 前时，若 Delete 在飞且状态意外变 `stopping` 会走 P1 只转 Delete；实际 Delete 只允许终态发起，后端 Delete 一旦提交就移除实例或失败回终态，正常不会进 `stopping`；而 P1 条件已限定 `inst.status` 属三终态，所以与 P2（要求 `starting`/`stopping`）**条件天然互斥**，顺序不影响正确性，测试两个方向都构造不到交叉属正常，写明条件互斥）。
   - 每条断言 `busy` 为 true 的按钮数 **≤ 1**，且 `show=false` 时对应 `busy=false`；`Retry` 的 `busy` 恒 false。
3. **Start 序列关键用例**：
   - 终态点 Start（同步部分）：`startIntent` 写入后立即投影只有 `Start` busy disabled（`Stop`/`Delete` hidden，无文字）；同 tick 调两次 `restartInstance` 只发 **1** 次 restart POST。
   - `status` 变 `starting` 但 `pid=0`、无 `localSpawnDone`、elapsed `1999ms` → Stage 1（只有 `Start` 转）；`now` 推到 `2000ms` → Stage 2（`Start` 仍 busy disabled + `Stop` visible enabled 不 busy）；`pid>0` 在 elapsed `500ms` 时也立即 Stage 2；`localSpawnDone=true` 在 elapsed `300ms` 时也立即 Stage 2（前提 P3 目标已 `starting`）。
   - P4 旧卡仍 `stopped` 且 `startIntent` 在飞：即使 `elapsed=3000ms` 或 `localSpawnDone=true` 也只显示 `Start` 转（不出 Stop）；一旦 `inst.status` 变 `starting` 立即进 Stage 2（`elapsed>2000` 或 `localSpawnDone`）。
   - `status` 变 `running`（elapsed 仅 500ms）→ 立即只剩 enabled `Stop`（Start 停转隐藏，不等 timer）；变 `stopped`/`failed`/`exited` → 立即 `[Start][Delete]` enabled。
   - `restartOperation` POST 明确失败（pre-commit 400）且快照仍 `stopped` → `startIntent` 清除，恢复 `[Start][Delete]` 并有原错误提示；409 冲突按原 refresh 收敛。
4. **Stop 序列关键用例（Option C）**：
   - `running` 点 `Stop`（不 await POST）：同步立即只有 `Stop` visible disabled + busy（`Start`/`Delete` hidden）；连点两次只发 **1** 次 stop POST。
   - `stop` POST 在 `1000ms` 以 `{status:409, body:{error:"stop_in_progress"}}` reject 且 `stopOperation` 完成 `releasePending`：若 `stopIntent.phase` 仍 `"active"`（2s timer 未触发），模型仍是 `S1`（`Stop` disabled+busy）；模拟 timer 到点把 `phase` 置 `"ready"`（`now=2000ms`）且实例 `status="stopping"`、`stop_attempt_failed=false` → `S2a`（`stop-btn` visible enabled not busy，`retry` hidden）。
   - `S2a` 再点 `Stop`：即使模拟旧 `instanceActionInFlight` 仍含该 id（构造挂起 HTTP 未返回场景），`instanceActionAllowedForId("Stop", id)` 仍为 **true**；点击后 `stopIntent.phase` 重置 `"active"` 并回 S1（最多 1 个新 HTTP stop 尝试或合入 `acquirePending` 同 key promise——测试钉住**不产生并发双 POST**，且旧请求晚到的 `finally` 不会把新 S1 的按钮提前解锁）。停止在 `startedAt` 重计后 2s 再次到点 → 再次回 `S2a`。
   - 提前失败：S1 未满 2s（如 `500ms`）时快照 `status="stopping"` 且 `stop_attempt_failed=true` → 立即 `S2b`（`retry-stop-btn` visible enabled、`stop-btn` hidden、无任何 busy）；点 `Retry Stop`（其内联也调 `stopInstance`）→ 回到 `S1`（`stop-btn` busy disabled，`retry` hidden）并发新 stop 尝试（前一次 HTTP 已结束时后端新 sequenced attempt）。
   - 终态优先：S1 `300ms` 时 `status` 变 `stopped` → 立即 `[Start][Delete]` enabled（不等满 2s）；旧 timer 在 `2000ms` 后触发回调也不得把已变 `stopped` 的按钮改成 busy 或复活 `stopIntent`（timer 回调做身份/状态检查）。
   - Stop intent 落在 `starting` 上：Start Stage 2 点 `Stop` → 即使快照下一瞬仍 `starting`，因有 `stopIntent(phase=active)` 优先命中 P2 → 只有 `Stop` 转（`Start` hidden 不转）；若随后状态离开 `starting`/`stopping` 回 `running`（取消未成功）→ 清 `stopIntent` 回 P5 `Stop` enabled idle。
5. **外部/跨标签页一致性**：无本地 `startIntent` 但快照出现 `status="starting"` 且 `pid>0`（或 `created_at` 距今 ≥2s）→ 直接 Stage 2；`created_at` 距现在 1s → Stage 1。无本地 `stopIntent` 但观察到 `stopping` 且 `!stop_attempt_failed`：观察时长 `<2000ms` → S1（`Stop` 转禁用），`>=2000ms` → S2a；`stop_attempt_failed=true` → 立即 S2b。无激活实例/`unknown` 全 hidden。
6. **焦点与 notice**：`focusedAction` 由 `hidden=false` 变 `hidden=true`（如 `starting` 点取消后 `Start` hidden，或 `running`→`stopped` `Stop` hidden）→ 焦点回落到 `.tab.active`（`tabIndex=-1`、`preventScroll:true`），无 tab 时 `blur`；仅 `disabled` 变化或按钮仍 visible 时不抢焦点；`pendingNotice` 显示/清空与 `title` 同步正确，`pendingReplacement` 时 notice 强制隐藏。
7. **Modal / DSH / Worktree / LLM / Open Terminal 行为**：保持 v1 `PRD-CHANGE` 与 `TASK.md` T11–T13 卡中的全部用例断言（`button_busy_ux.test.mjs` 在 PR2 建立，覆盖 `isCreatePendingActive` 不被 `updateDshStartAvailability` 覆盖、`dsh` `npx`/`install` `setBusy`/`errorEl`/idle 文案/防重、Import 先 `showModal` 后 `await` 的顺序数组断言与 seq 守卫、各非幂等操作超时 refresh 对账不重发、Worktree `Force delete` 锚点、LLM 互斥与关闭守卫、replacement `Retry` 锁合入）。测试真定时器一律用短 `timeoutMs` 参数注入或捕获回调手动触发，不做秒级 sleep。

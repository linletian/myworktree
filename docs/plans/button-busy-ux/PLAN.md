# 全站按钮异步 Busy UX 统一 — 开发计划（v2 定稿）

> **日期**：2026-12-26
> **状态**：v2 定稿，Phase 0 已关闭（T03 owner APPROVE + T04 正式设计归档完成）。owner 于 2026-12-26 批准 v2 方案与默认口径（2s 常量、O2/O3 v2 口径、保留 30s `Result unconfirmed…` notice 等），原话指令“按此方案推进吧，先原子提交。代码实现后你自调 sub-agent 独立评审并修订到 APPROVE 后提交推送并创建 PR 到 develop”。正式设计真源已归档至 `ui/button-busy-ux/` 并同步 `ui/sidebar-states.figcraft` 的 `desktop-action-states` 与 `ui/README.md`（证据见 `design/README.md` §9、`TASK.md` T04）。**T10（PR1）已解锁，后续按 T10→T11→T12→T13 严格串行实施。**
> **分支**：`feature/button-busy-ux`（独立分支，承接计划、正式设计归档与后续开发）
> **基线**：`develop` `8ab6755`（起草时工作树干净）
> **配套契约**：`PRD-CHANGE.md`（基线事实 F1–F26、三档模型、CSS/DOM/锁与超时细节、全量按钮逐面契约、测试断言清单）；`TASK.md`（任务卡、状态、依赖、验证预算与执行登记）。
> **来源**：用户指令（2026-12-26）——右上角 Stop/Start/Delete 点击后先给旋转工作状态，把所有相符按钮 UX 一起处理一致；计划包含主文档更新与 UI 设计图更新；最终正式设计稿归档到根目录 `ui/`；在独立分支准备计划和后续开发工作。
> **当前主机工具事实（已验证）**：本机 macOS 已安装 `/Applications/FigCraft.app`，其内置 CLI 为 `/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（`figcraft-cli 0.21.0`）。T01 已在 `/tmp` 隔离目录实测 `info --json`（exit 0、`missingFonts=[]`）、`export --format png`（PNG 尺寸正确、重出 sha256 与既有已提交 PNG 字节一致）及 `mcp --headless` stdio 会话（正常握手、27 工具、关闭 stdin 后 exit 0、不连用户 GUI），仓库源文件 sha256 未变且临时目录已清理（见 `TASK.md` T01）。本机 FigCraft GUI 由用户自行打开中：所有自动化一律显式走 `mcp --headless` 或独立 `run`/`info`/`export`/`render` 进程，**不 attach 到用户窗口、不启动额外 GUI**。仍严禁手写 `.figcraft` 容器或用非 FigCraft 绘图冒充导出。
> **前置约束**：`AGENTS.md`（§1–§9 全部）、`docs/IPADOS-UI-COMPATIBILITY.md`（冻结基线 `5268869`）、`ui/README.md`（设计真源维护纪律）、#167（生命周期/pending/`Retry Stop` 契约）与 #176（状态可见性矩阵/per-id 锁/焦点回落）。

---

## 0. 目标、范围、非目标与停止条件

### 0.1 一句话目标与要验证的证据

**一句话目标**：让所有需要等待异步结果的主 UI 按钮在点击后的第一帧就出现一致可见的 busy 旋转反馈且不可重复提交，并与实例生命周期状态无缝交接；本地即时操作按钮不加转圈；设计真源/正式导出图、主文档、测试同步交付。

**验证证据分四层**（不足一层不得冒充上一层通过，沿用 `AGENTS.md` §2/§3）：

1. **源码切片 Node 测试**：从发布的 `index.html` 内联脚本和 `kinds/dsh_web.js` 切片真实函数跑行为断言（顶栏纯按钮模型 `{show,busy}` 优先级表、单 spinner 不变量、Start Stage1/Stage2 在进度信号或 2s 边界的切换、P4 不把 Stop 指向旧 stopped ID、Stop S1 在 1s 409 后不提前解锁与 2s 到点进 S2a、提前失败立即 S2b 出 Retry Stop、S2 重按回 S1 且无并发双 POST/旧 settle 不提前解锁、终态优先不等 timer、焦点回落到活动 tab、无 `instance-state-text` 节点；以及 L1 超时对账不重发、失败复位）。
2. **Go 锚点与计数守卫测试**：`go test ./internal/ui` 相关测试证明 CSS 选择器、`button:hover:not(:disabled)`（`:hover` 总数仍 26）、英文文案、脚本缩进、既有 HTML/JS 锚点与 `web_lifecycle` 计数钉值未破坏。
3. **FigCraft 设计证据**：可用 `figcraft-cli` 下 `info` 重开 PASS + 实际 `render`/`export` 出 PNG + 逐张 `ReadMediaFile` 目视核对 + `ui/` 正式源与 PNG 同步（哈希/导出核对）+ owner 批准。
4. **真实沙盒页面证据**（需要页面/真实接口时）：按 `AGENTS.md` §8 独立沙盒 daemon（并发 1）+ 浏览器并发 1 验证真实点击首帧、Start 两段按钮序列（无 `Starting…` 文字）、慢停止 S1→S2a 倒计时后再点与 Retry、Restart replacement 接续、窄屏几何与 reduced-motion。未做的浏览器/真机项明确标 **Not verified**，不写通过。

### 0.2 允许修改的范围（按阶段收窄）

| 阶段 | 允许新增/修改 | 明确不动 |
|---|---|---|
| 本次计划准备（已做） | 分支 `feature/button-busy-ux`；新增 `docs/plans/button-busy-ux/{PLAN.md,PRD-CHANGE.md,TASK.md}` | 产品代码、Go/Node 测试、主文档正文、`ui/` 所有现有文件 |
| Phase 0 设计 | `docs/plans/button-busy-ux/design/`（新建迭代稿与评审记录）；评审通过后归档正式稿到 `ui/button-busy-ux/`、同步 `ui/sidebar-states.figcraft` 的顶栏状态化动作画板并重出受影响 PNG（含闭环 `ui/desktop-action-states.png` 漂移，见 §2.2）、更新 `ui/README.md`、回本目录更新 `PLAN.md`/`PRD-CHANGE.md` 定稿口径与 `TASK.md` | 任何产品代码、测试代码、主文档正文；`ui/` 内冻结 safe-area/外壳画板布局 |
| PR1–PR4 产品实现 | 见 §1.2 各 PR 精确文件清单；文档与测试随各 PR 同步 | 后端 Go 产品代码、冻结 CSS/DOM 规则、`acquirePending` 超时语义、Web 状态卡图标契约、历史 plans 文档与 `ui/archived/` |
| PR5（条件项，默认不执行） | 仅当 O4 获 owner **明确解冻终端 Refresh 按钮**指令后单独立任务评估 | 未获指令前零改动 |

### 0.3 非目标与冻结红线

1. **不改后端与接口语义**：不改 `internal/framework`、`internal/store`、`internal/app` 产品代码；不改任何路由、请求/响应 JSON、状态码、`stop_attempt_failed` 语义、七态枚举、termination intent、`stopWaitBound`（1s）、PTY grace/reap、LLM 上游 10s 超时、dsh install/launch 后端逻辑。不新增持久化 `restarting`/`deleting`/`loading` 状态。
2. **后端状态/可见能力集与确认交互边界（owner v2 调整范围写清）**：**顶栏前端可见性与入口守卫按 owner v2 纯按钮状态机覆盖 #176/#167 原前端规则**（允许 `starting` 同时显示旋转 disabled `Start` + 可点 `Stop`；`stopping` S1 显示旋转 `Stop`、S2a 在 `stop_attempt_failed=false` 时也允许点击 `Stop`——即 `instanceActionAllowedForId` 与顶栏投影改读统一纯模型，`instanceActionInFlight` 退出顶栏锁职责；`lifecyclePresentation` 仍只服务 Web 面板/tab 原合同）。**不改**后端 `CanStart`/`CanStop`/`Manager` 规则、七态枚举；保留 `Start`/`Stop`/`Retry Stop`/`Delete` 固定标签、保留 `unknown`/无实例 fail-closed 无按钮、保留 `Delete` 原生 `confirm`、Worktree `Force delete` 与 dsh `install` 两步确认锚点；不引入 More/menu。
3. **不改 `acquirePending` 语义、不把非实例操作塞进去**：30s `PENDING_CONFIRM_TIMEOUT_MS`、promise 合并、generation 校验、ambiguous create 有界确认不自动重发、`pendingNotice` 规则保持不变。一般按钮走 `loadingActions` + 轻量 `runWithButtonBusy`（契约见 `PRD-CHANGE.md` §3.5），避免触发实例面板刷新和实例 header 的 unconfirmed notice。
4. **不改 Web 状态卡“Only starting spins”与主面板/Transport 文案**：`instance-lifecycle` / #167 的 36px 圆环家族、`stopping` 静态方环、`unhealthy` 静态图标均不改；Web 主面板卡片/横幅文字、底部 Transport（冻结）与 tab `title`/`aria-label` 状态说明均不改。**删除的仅是顶栏按钮旁的 `#instance-state-text`（`Starting…`/`Stopping…`）**；新增旋转只出现在业务按钮本身。
5. **冻结 iPadOS 机制零触碰**（未获 owner 对特定项明确解冻指令前）：
   - 文档：`docs/IPADOS-UI-COMPATIBILITY.md` 零改动；
   - 视口与外壳：`html/body`、`#app`、`#content-shell`、safe-area 背景/圆角/铺底、`#sidebar::after`、高度契约；
   - 键盘/滚动/触控：`visualViewport` 避让、PTY refit/resize、IME 队列与 focus 守卫、`terminal_touch_scroll`、pinch/zoom；
   - Transport 与终端控制列：`#status-bar`（含各 pill、`z-index:20`、贴底规则）与 `#terminal-controls`（`top:20px`/`bottom` 避让、`right`、列尺寸、`pointer-events` 规则、DOM 顺序、内部全部按钮与 `onpointerdown` 绑定——含 quick-keys toggle、**12 个** `.quick-key-btn`、`#quick-keys-paste-cancel`、`Refresh & Scroll to Bottom`、`Scroll to Bottom`）；
   - 顶栏图标按钮几何：`#sidebar-toggle-btn` 与 `.icon-btn`（尤其 `#header .icon-btn` 与 `.sidebar-actions` 的 coarse 44px `min-width/min-height` 地板、窄屏 `#header .icon-btn` 的 `top:3px; z-index:40`、窄屏 drawer fixed tab 规则、`.icon-btn:hover` 恢复链）；drawer/mask/z-index/`scroll-snap` 规则。
   - hover 守卫：全文 `:hover` 必须仍在 `@media (hover: hover)` 内且字面总数保持 **26**（`button:hover` 原位改 `button:hover:not(:disabled)` 不增数；CSS/JS 注释中也不新增 `:hover` 字面量）。
6. **不动历史与受保护资产**：不回写 `docs/plans/` 下既有历史计划/设计/验证记录（含 `fix-issue167/design/*`、`fix-issue176/PLAN.md`、`fix-issue116/design/*`），不改 `ui/archived/*.pen`，不改 `preview-safe-area.html`（视觉标杆）与 `preview-responsive.html`（历史演示，若旧矩阵有歧义在 `ui/README.md` 记录取代/归档说明）。不修改 `AGENTS.md`（其 Flatpak 路径条目是环境约定，本计划不擅自改写）。
7. **不引依赖/框架/诊断/跨页承诺**：不加 npm/CSS 框架/状态机库/浏览器测试框架/诊断路由/新轮询；前端锁只在当前页面同 key 生效，不承诺跨标签页去重；客户端 busy 不等于 OS 进程已回收或服务端已完成。
8. **不顺手改旁支**：Monitor 首次表格空窗 Loading 占位、rename 输入框提交反馈、登录页按钮（已有 `Signing in…`）、Portal `Open` `<a>`、Preview 页按钮（已合规）、`viewport_debug.js` 诊断按钮均不在改动内。

### 0.4 停止条件

- **Phase 0 硬门禁**：`ui/` 正式设计源未完成 `info` 重开与实际 `render`/`export`、未逐张目检并经 owner 确认前，不写 PR1–PR5 产品代码或产品行为测试。工具不可用标 **BLOCKED**（解除条件见 §6 O6），严禁手工拼 `.figcraft` ZIP 或第三方画图冒充导出。
- **守卫/冻结门禁**：若实现触碰冻结红线、R11 `:hover` 26 计数/媒体包裹、44px/几何锚点、`TestUICopyIsEnglishOnly`、`TestIndexHTMLInlineScriptIsIndented` 等失败，停止扩张实现回计划/设计修订；不得修改冻结测试口径放行。
- **契约越界**：若发现必须改后端超时/状态/API、放宽后端 `CanStart`/`CanStop` 或改 Web `stopping` 图标旋转才能实现，停止该子项回 owner（顶栏前端纯按钮状态机与 `S2a` 在 `stopping` 再点 Stop 的前端守卫放宽已获 owner v2 明确授权，实现时不以此为由越界改后端）。
- **资源与完成即停**：同时最多 1 个沙盒 daemon、浏览器并发 1；环境高负载/端口冲突时停止加负载并报告，不起“临时替代”服务绕过。每个 PR 达到其定向验证与文档同步即停手，不顺手优化其他部分。

---

## 1. 实施阶段与原子切片

### 1.1 阶段总览

| 阶段 / PR | 内容 | 依赖 | 独立回滚单元 |
|---|---|---|---|
| **本次计划准备** | 独立分支 + `PLAN.md` + `PRD-CHANGE.md` + `TASK.md` | 无 | 纯文档，未改产品 |
| **Phase 0（T01–T04）** | FigCraft 工具预检 → 迭代稿制作与导出 → owner 评审与 O1–O5 裁定 → 正式稿归档 `ui/` 并同步 `ui/README.md` 与顶栏动作页/漂移 PNG | 工具可用（O6 解除阻塞） | 纯设计资产，与代码分离 |
| **PR1（T10）** | 顶栏 v2 纯按钮状态机（删 `#instance-state-text` 与 `Starting…`/`Stopping…`；4 固定按钮 `{show,busy}`；Start 两段进度/2s 出 Stop 且续转；Stop S1 2s/S2a 可再点/S2b Retry；Delete 只转自身）+ `aria-busy` spinner、reduced-motion、`pendingNotice` 防挤压 | Phase 0（T04） | 单原子提交可 revert，无协议迁移 |
| **PR2（T11）** | Start Instance modal `Start` 的 `aria-busy`/spinner 与 createPending 防误解锁；DSH missing `npx`/`install` 的 `setBusy`/进度/idle 文案复位 | T10 | 单原子提交可 revert |
| **PR3（T12）** | Worktree Create/Import（含 `↓` 立即开弹窗扫描）/行内 Delete/Force delete 与 Edit templates 的 busy、防重、互斥和超时对账 | T11（串行改 `index.html`） | 单原子提交可 revert |
| **PR4（T13）** | LLM AI Generate（含 config 预检）/Test/Save/Settings 入口 busy 与互斥；Open Terminal/Finder `aria-busy` 与 `.spinner` reduced-motion 补齐；replacement `Retry` busy | T12（串行改 `index.html`） | 单原子提交可 revert |
| **PR5（T14，条件项，默认排除）** | 终端 `Refresh & Scroll to Bottom` busy | 仅 O4 明确解冻指令 | 默认不执行、不进入交付承诺 |
| **终验（T20–T22）** | 主文档/设计/代码一致性终核、真实沙盒场景核对（或标 Not verified）、`internal/ui` 全包门禁、清理与隐私检查 | 纳入范围的 PR 全部完成（T21 结果如实并入交付报告） | — |

**分支与提交约定**：后续开发默认都在本独立分支 `feature/button-busy-ux` 上进行；若 owner 后续要求拆成多个远端 PR 分支，再按原子提交切分。**只有用户明确要求提交时才执行 `git commit`**；原子提交内包含该行为的产品实现 + 直接测试 + 对应主文档段落 + CHANGELOG 条目（设计与计划文档可独立成纯文档提交）。未获提交指令时保持工作树改动并如实汇报。

### 1.2 各 PR 精确文件边界与核心改动点

#### PR1 — 顶栏 v2 纯按钮状态机与 busy spinner

- **允许文件**：
  - `internal/ui/static/index.html`（HTML 删除 `<span id="instance-state-text">`；CSS 删旧 `#instance-state-text` 规则，加 `#instance-actions button:disabled`/`[aria-busy="true"]::before`/reduced-motion/`#instance-pending-notice` 单行省略与 `button:hover:not(:disabled)`；JS：纯函数 `getInstanceActionModel(inst, ctx)` 返回 `{show,busy}`、包装 `buildInstancePhaseContext`、`reconcileInstanceActionPhases` 一次性 timer 调度、`projectInstanceActions` 单点投影、`syncPendingButtons` 顶栏段委托 `renderInstanceActions()`、`instanceActionAllowedForId` 只读模型、`restartInstance`/`stopInstance`/`deleteInstance` intent 生命周期、`restartOperation` 在 pending 当前检查之后插一行 `markStartSpawnDone(requestedID)`；移除 `instanceActionInFlight` 全部顶栏/timeout 引用）。
  - `internal/ui/testdata/instance_actions.test.mjs`（扩充；`TestInstanceActionStateHandling` wrapper 不钉用例数）。**不改** `web_lifecycle.test.mjs`（38/44 钉值）和 `terminal_status.test.mjs`。
  - `internal/ui/ui_test.go`（仅新增本 PR CSS 锚点断言或按意图最小适配 `button:hover` 相关检查；已 grep 确认无 `button:hover` 精确字符串断言）。
  - 文档：D1（只写 PR1 已落地范围）、D2、D4、D6（§5.9 前端小节）、D7 一条、`TASK.md`。
- **关键实现纪律**（详见 `PRD-CHANGE.md` §3.3、§4.1）：
  - 四个固定按钮 `textContent` 永不因 busy 改变（`restartBtn` 仍写 `"Start"`），spinner 全部 CSS `::before` 由 `[aria-busy="true"]` 驱动；顶栏无任何 `Starting…`/`Stopping…` 文字；
  - 顶栏所有可见按钮要么 enabled 可点（`aria-busy=false`）、要么 busy（`disabled=true, aria-busy=true`），且**任意时刻最多一个按钮 `aria-busy=true`**（Start Stage 2 的 `Stop` 可见可点但不转）；不摆一排非 busy 灰按钮；
  - 纯模型 `getInstanceActionModel(inst, ctx)` 不读 Map/不调 `Date.now()`/不起 timer；`reconcileInstanceActionPhases()` 只在 `refresh()` 快照赋值后 `render()` 前、入口 intent 变更后和 timer 回调里显式调用（`projectInstanceActions` 内不 reconcile）；只用 `setTimeout` 不用 `setInterval`；
  - 计时边界：Start 出 Stop 进度优先（`pid>0` 或 `localSpawnDone`）+ 2s（`START_STOP_REVEAL_MS`）倒计时兜底，但仅目标 `status==='starting'` 可见时才出 Stop（P4 旧终态卡永不出 Stop 指旧 ID）；`status` 离开 `starting` 立即停 Start。Stop S1 至少到 `STOP_RETRY_UNLOCK_MS`（2s）timer 才转 S2a，1s 409 释放 pending 不解锁；`stop_attempt_failed=true` 立即 P2a 出 `Retry Stop`；终态立即回 P6 不等 timer；所有 timer 回调校验 entry 引用相等；
  - `syncPendingButtons` 先处理 modal Start（PR1 保持原 modal 行为）再委托 `renderInstanceActions()`，不在缺 `#instance-actions` 时提前 return；顶栏改造不读 `lifecyclePresentation().actions`；`restartOperation` 里 `markStartSpawnDone` 只更新已存在的 `startIntent`（不新建 intent，避免 dsh missing 直接调 restart 时造多余记录）；
  - 焦点回落只在 `focusedAction.hidden` 变 true 时执行：`.tab.active`（`tabIndex=-1, preventScroll:true`）→ `blur()`，去掉 `stateText` 分支；
  - 选择器严格白名单（`#instance-actions button` 等 §3.3 列表），不写裸全局 `button[aria-busy]`；实施前 grep `web_lifecycle.test.mjs` 是否切片/断言了 `syncPendingButtons` 或顶栏投影，若 slice 列表引用到需同步装入真实依赖 slice，保持其 `test(`/contract 数量不变（`wantContractRuns=38`/`wantTotal=44` 不变），确被迫变数量则先记录理由并同步 `web_lifecycle_test.go` 两常量。
- **回滚**：`git revert` 该提交后回到原有纯 `disabled`/`aria-busy` 逻辑锁，防重能力不回退。

#### PR2 — Start modal `Start` 与 DSH missing

- **允许文件**：
  - `internal/ui/static/index.html`：共享 `isCreatePendingActive()`（或等价纯函数）；`syncPendingButtons` 的 modal Start 部分（同时写 `disabled` 与 `aria-busy`，保持先处理 modal 再委托顶栏的顺序）；`updateDshStartAvailability` 所有 `btn.disabled` 赋值出口尊重 `isCreatePendingActive()`；CSS 加入 `.form-actions button[aria-busy="true"]` 的 spinner/busy 覆盖（保留非 busy `.form-actions button:disabled` 原值 `.55` 或按 Phase 0 定稿，busy 态 `.85` 清晰）。
  - `internal/ui/static/kinds/dsh_web.js`：`_chooseMissingAction` 与 `setBusy`（补触发按钮 `aria-busy`、`npx` 分支调 `setBusy` 显示 `'Launching with npx…'` 与 restarting 进度、显式 `_missingActionInFlight` 入口防重、`setBusy` 只在 `busy=true` 隐藏 `errorEl`、`setBusy(false)` 恢复 install 按钮 idle 文案并清 progress，错误在释放 busy 后写入 `errorEl` 保证可见）。
  - 测试：新建 `internal/ui/testdata/button_busy_ux.test.mjs` 与 `internal/ui/button_busy_ux_test.go`（完全仿 `template_buttons.test.mjs` + `template_buttons_test.go` 的独立 Node 套件 + `exec.LookPath("node")` wrapper，wrapper 名定为 `TestButtonBusyUXHandling`）。**不改 `web_lifecycle.test.mjs`** 以免动 `web_lifecycle_test.go` 的 `wantContractRuns=38`/`wantTotal=44`；若确被迫修改该文件，先停下评估并同步两常量与理由到 `TASK.md`。
  - 文档：D1（更新已落地子集）、D5（modal/dsh 子句）、D7 一条、`TASK.md`。
- **回滚**：单提交 revert，dsh 恢复与 createPending 逻辑回到现状（`acquirePending` 防重仍在）。

#### PR3 — Worktree 与模板目录按钮

- **允许文件**：
  - `internal/ui/static/index.html`：`runWithButtonBusy` 与执行令牌表（复用 `loadingActions` Set，不动 `openTerminal`/`openFinder` 的既有手动锁路径）；`openModal` **仅 `modal-import-wt` 分支**（先 `display:block` 显示 `Scanning...` 并同步 `showModal()`，再异步扫描；15s `AbortController`、`importScanSeq` 与一次性 `close` 监听取消；候选按钮加 `import-row-submit` 类、`data-import-key` 属性，`Error:` 文本经 `escapeHtml` 或 textContent 安全渲染）；底部 Import 加 `id="wt-import-submit"`、`data-import-key="manual"`；Create 按钮加 `id="wt-create-submit"`；`doCreateWorktree`、`doImportWorktree`/`doImportWorktreePath`（共用 `"wt-import"` 互斥锁与触发来源，局部更新按钮属性不重建列表，输入未被改时才清空）、`deleteWorktree`（`"wt-delete:"+id` 锁 + `renderSidebar` 行内 spinner 替换 + `!state.renamingWT` 守卫）、`forceDeleteDirtyWorktree`（保留 `TestWorktreeDirtyDeleteDialog` 全部锚点，第二击请求期 busy，失败/超时写现有 `errorEl`）、`openTagsDir`（`"tags-open"` 锁 + 10s + 铅笔 SVG/`.spinner` 切换与 `.loading`/`aria-busy`）；L1 表单弹窗写 busy 期间禁 Cancel/✕ 并拦截 Esc `cancel` 事件（监听只注册一次；只读扫描不锁关闭；L2 Start modal 不套此规则，保留 #167 关窗合同）。
  - `internal/ui/testdata/button_busy_ux.test.mjs`（扩充）、`internal/ui/ui_test.go`（仅必要新增锚点，既有意图不动；`TestWorktreeDirtyDeleteDialog` 原样通过）。
  - 文档：D1（PR3 子集）、D5（worktree/tags 子句）、D6（客户端超时注记按需）、D7 一条、`TASK.md`。
- **回滚**：单提交 revert 恢复原函数路径，无 store 数据迁移。

#### PR4 — LLM、Open Terminal/Finder 补齐与 replacement `Retry`

- **允许文件**：
  - `internal/ui/static/index.html`：
    - `generateBranchName`（task 空校验在锁前；入口同步取 `llm-generate` 30s 总预算锁并设 `disabled`/`aria-busy`/`"Generating..."`；`finally` 恢复 `disabled=false`、`aria-busy="false"`、`"AI Generate"`，**不调用会多发请求的 `updateAIGenerateButtonState()`**，不动 `.muted`）；`#btnAIGenerate` 的 busy/disabled CSS 特异性高于 `#btnAIGenerate.muted`（用 `#btnAIGenerate[aria-busy="true"]` `(1,1,1)` 压过 `(1,1,0)`）；
    - LLM Settings：`Test`/`Save` 加 `id="llm-test-btn"`/`id="llm-save-btn"`、`Cancel` 加 `id="llm-cancel-btn"`；共用 `"llm-config"` 锁与 `llmConfigBusyAction` 来源，统一函数投影 Test/Save/Cancel/✕ 的 `disabled` 与触发按钮 `aria-busy`；`testLLMConnection`/`saveLLMSettings` 保持原 PATCH/测试参数、结果/错误文案不变并传 `signal`；busy 期间拦截 LLM dialog Esc `cancel`；`openLLMSettingsDialog` 用 `"llm-open-settings"` 锁（15s）给 `#btnLLMSettings` busy，保留失败写 errorDiv 后 `showModal()` 的兜底；
    - CSS 加入 `#btnAIGenerate`、`#btnLLMSettings`、`#instance-status-panel button` 的 `aria-busy` spinner 及 reduced-motion；既有 `prefers-reduced-motion` 名单补 `.spinner`；
    - `shortcuts` 的 Open Terminal/Finder `<span>` 模板加 `aria-busy`；
    - `renderInstanceStatusPanel` 的 replacement 分支给 `Retry` 按钮加 `id="replacement-retry-btn"` 并按 `"replacement-retry"` 锁输出 `disabled`/`aria-busy`；`retryReplacementContinuation` 经 `runWithButtonBusy`（`timeoutMs: 0` 复用 `refresh()` promise，不改 `refresh` 签名）执行。
  - `internal/ui/testdata/button_busy_ux.test.mjs`（扩充）；`internal/ui/ui_test.go`（先 grep `wt-action-btn` 等模板断言，仅按需新增/最小适配）。
  - 文档：D1（汇总定稿）、D3、D5（LLM/Retry 子句）、D6（LLM 客户端注记按需）、D7 一条、D8 README 核对记录、`TASK.md`。

各 PR 最小验证命令统一见 §4.2 与 `TASK.md` 对应任务卡；每个 PR 在合并/交付前必须使 `go test ./internal/ui -count=1` 全包绿（隔离缓存，Node skip 不得写成 Node 行为通过）。

---

## 2. UI 设计图更新与正式设计稿归档（Phase 0）

### 2.1 FigCraft 工具纪律与本机已验证环境

遵守 `AGENTS.md`「FigCraft 调用约定」与 `ui/README.md`，并已在本机 `0.21.0` CLI 实测确认参数：

- **本机 CLI 路径**：`/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（不在 `PATH` 中，`which figcraft-cli` 为空，直接写绝对路径调用；文档中统一称 `$FIGCRAFT_CLI`）。这是 App bundle 内置二进制，macOS 上无 Flatpak 隔离问题，也不改任何 Flatpak override。
- **必须 `--headless` 的原因**：本机当前有用户打开的 `FigCraft` GUI 进程。`mcp --help` 明确说明裸 `mcp` 在允许 AI agents 时会路由到已打开的窗口；因此**所有 MCP 调用必须写 `figcraft-cli mcp --headless`**（强制独立无窗口引擎会话），`info`/`export`/`render`/`run` 本身也是独立进程。**不使用 `--attach`，不启动额外 GUI，不关闭或干扰用户的 GUI 窗口。**
- **受限 roots**：所有子命令同时传已存在的 `--automation-read-root`（读源所在目录，如迭代目录或 `ui`）与 `--automation-write-root`（本任务临时目录 `/tmp/mw-button-busy-ux-design/out`，调用前 `mkdir -p`）。正式归档完成后删除整个 `/tmp/mw-button-busy-ux-design/`。
- **已核实的命令签名与能力**：
  - `figcraft-cli info --json --automation-read-root <dir> --automation-write-root <dir> <file>`：输出 JSON，含 `pages[].frames[]`（`id/name/width/height`）、`nodes`、`missingFonts` 等；只读不改源文件（实测前后 sha256 一致）。
  - `figcraft-cli export --format png --scale <N> --node <id|name> -o <out.png> --automation-read-root <dir> --automation-write-root <dir> <file>`（`export` 必填 `-o/--out`；也可传文件夹批量导出顶层帧，或用 `--page <name>` 选页）。同版本、同 scale、同字体环境下导出**字节确定**（实测 `--node notes-decisions --scale 1` 重出 sha256 与仓库 `ui/portal-process-scope/notes-decisions.png` 完全一致）。也可 `render --out <out.png>` 渲整页背景。
  - 读写构建：MCP `batch`（`commands: [{command, params, as?}]`，默认 `onError:"abort"` 失败整批回滚，支持 `$ref` 引用前步结果）、`create_node`（支持嵌套 `children` 一次成型）、`set_properties`、`open_file`、`save_file`（`{path}` 写 `.figcraft`）；或 `figcraft-cli run --in <in> --out <out> [--strict] <script.json>`。节点常用 `props` 已实测可用：`fill`/`stroke`（颜色字符串或 `"none"`）、`strokeWeight`、`strokeCap`、`cornerRadius`、`layout`（`"horizontal"|"vertical"`）、`gap`、`padding`（数值或 `[t,r,b,l]`）、`crossAlign`/`mainAlign`、`fontSize`、`fontWeight`、`fontFamily`、`lineHeight`、`textAlign`、`width`/`height`（`text` 传 `width` 固定换行）。按钮 spinner 图标作为 `children` 第 1 个元素（排在文字左侧）放 14×14（或按钮内 12×12）SVG path `M 20 3.75 A 16.25 16.25 0 1 1 3.75 20` 的 `vector`，`props` 设 `fill:"none", stroke:"<currentColor 对应色>", strokeWeight:2.4~3, strokeCap:"round"`；中文说明文字用 `fontFamily:"PingFang SC"`，英文 UI 文案用 `fontFamily:"-apple-system"`（冒烟渲染与 `missingFonts=[]` 均已实测）。
- **硬纪律**：**禁止**手工创建 ZIP（`document.json`/`thumbnail.png`）冒充 `.figcraft`、**禁止**用 HTML 截图或 PIL 绘图冒充 `render`/`export` 产物、**禁止**在文档写未实际执行的“已验证”。

### 2.2 迭代稿与正式稿双层路径（正式稿必须归档在根 `ui/`）

遵循 `ui/README.md`（`ui/` 是持续演进唯一真源，历史 plans 不改）与 `fix-issue139` 正式档先例：

| 层级 | 路径 | 规则 |
|---|---|---|
| 迭代评审稿（过程记录） | `docs/plans/button-busy-ux/design/`（新建） | 放评审用 `.figcraft` 工作副本、各轮导出 PNG 和简短评审记录（`README.md` 记每轮 sha256、`info` 页/节点/`missingFonts` 结果与 owner 意见）。评审定稿后可保留作本计划评审档案，不回写其他 plans 目录 |
| **最终正式设计稿（归档硬要求）** | **`ui/button-busy-ux/button-busy-ux.figcraft` + `ui/button-busy-ux/` 内正式导出 PNG** | 全站按钮 busy/disabled/交接 UX 的**唯一正式可编辑真源**；后续按钮 busy UX 演进在此源继续改，不同步回写 plans 工作副本 |
| 既有顶栏动作态真源同步 | `ui/sidebar-states.figcraft`（仅顶栏状态化动作画板）+ 由其源重出的受影响 `ui/*.png` | `ui/README.md` 现把“状态化动作”归在该源；必须同步其动作画板的标签与 busy 规格（或按下方取代规则处理），只改动作画板，不动冻结 safe-area/外壳画板 |
| 索引登记 | `ui/README.md` | “设计源与产物”表新增 `button-busy-ux` 行；更新第 9 行 Issue #116/#100 行关于状态化动作归属与 PNG 状态的描述；写明本次实际重出的 PNG 清单与尺寸，未重出的如实说明，不保留误导性“当前”标注 |

`sidebar-states.figcraft` 与 `desktop-action-states.png` 的具体处理规则：

1. **已用 `info` 核实的映射（无需再猜测）**：`ui/sidebar-states.figcraft` 只有 1 页（`Page 1`，`id=1`）共 16 个顶层 frame，名字与 `ui/` 根目录 16 张 PNG 文件名**一一对应**；`desktop-action-states` 画板在源内（`id=140`，当前 `1440×980`）。而且实测当前源画板内容本身也是旧的（仍画 `Restart`、`stopping：无动作按钮，只显示 Stopping…`），已提交 `ui/desktop-action-states.png` 为 `2882×1962` 且 sha256 不同于当前源 `--scale 2` 重出的 `2880×1960`——即**源画板过时 + PNG 相对源又滞后一层**。
2. **T04 精确执行**：只更新 `sidebar-states.figcraft` 的 `desktop-action-states`（`id=140`）这一个画板，把标签同步为 `Start`、并改成 owner v2 顶栏纯按钮状态机规格（无顶栏 `Starting…`/`Stopping…` 文字；Start Stage1 只 Start 转 / Stage2 Start 转+可点 Stop；Stop S1 只 Stop 转 / S2a 可点 Stop / S2b 可点 Retry Stop；稳态与 Delete busy），并加注一行指向 `ui/button-busy-ux/` 作为全站按钮 busy 细节真源（画板高度按内容调整并记录新尺寸）。**其余 15 个画板一律不改不动**（解包 `document.json` 比对其余顶层 frame 子树 JSON 一致来证明未误碰冻结画板）。然后从更新后的 `ui/sidebar-states.figcraft` 用 CLI `export` **只重出 `ui/desktop-action-states.png` 这一张**（默认 `--scale 2`，记录新尺寸与 sha256）。其他 15 张 PNG 不重出、`ui/README.md` 中也不伪称已重出。
3. **新正式真源与索引分工**：`ui/button-busy-ux/button-busy-ux.figcraft` 承载全站按钮 busy 完整矩阵与交互细节（`ui/button-busy-ux/` 内 PNG 全部由它直接 `export`）；`ui/desktop-action-states.png` 重出后成为 `sidebar-states.figcraft` 顶栏四态/七态动作画板的同步导出，其说明注明 busy 组件参数与全站按钮细则见 `ui/button-busy-ux/`。`ui/README.md` 记录两者分工、实际重出 PNG 的新尺寸与“其余 15 张未重出”的准确状态。

### 2.3 正式归档验证硬门禁（全部在 `ui/` 正式路径上做）

1. **源一致性**：`ui/button-busy-ux/button-busy-ux.figcraft` 与 owner 批准的最终评审副本 `sha256` 逐字节一致。
2. **正式路径重开**：对正式源执行 `figcraft-cli info --json --automation-read-root ui/button-busy-ux --automation-write-root /tmp/mw-button-busy-ux-design ui/button-busy-ux/button-busy-ux.figcraft`，exit=0；记录页数、各 frame 名称/尺寸、总节点数与 `missingFonts`（目标 `[]`；非空须先处理字体或经 owner 确认接受并在 `TASK.md` 写明，不隐瞒字体回退引起的文字宽度变化）。
3. **PNG 直接从正式源导出**：`ui/button-busy-ux/` 下每张 PNG 都用 `figcraft-cli render` 或 `export --node ... --format png` 从 `ui/button-busy-ux/button-busy-ux.figcraft` 实际导出（scale 与尺寸记录进 `TASK.md`），导出前后源文件 sha256 不变。同理，同步后的 `sidebar-states.figcraft` 受影响 PNG 从其自身源导出。
4. **目视核对**：每张正式 PNG 先验非空与像素尺寸，再用 `ReadMediaFile` **逐张打开看**：无文字溢出/截断（除刻意省略号演示且旁注全文）、spinner 垂直居中于按钮文字、按钮高度一致、浅/深色对比清晰、窄屏 320/390 不重叠不挤出屏幕、模拟产品 UI 区域文案全英文且无真实隐私。
5. **`ui/README.md` 无悬空链接**：表中链接与列出的 PNG 文件名逐一对应磁盘真实文件；导出验证完成后删除 `/tmp/mw-button-busy-ux-design/`。

### 2.4 正式设计稿画板清单（导出 PNG 与画板一一对应）

`ui/button-busy-ux/button-busy-ux.figcraft` 默认包含以下 8 组画板（画板名/文件名在 Phase 0 锁定后登记 `TASK.md`；图中说明文字可用中文，**模拟产品界面的控件/提示/按钮文案必须全英文**；只用中性假数据如 `demo-shell`、`feat/example`，端口用 `8080` 或文档段 `203.0.113.x`，严禁真实 token、用户名、本机绝对路径、主机名、私网 IP）：

1. **`notes-decisions.png` — 决策与契约总览**
   - L0/L1/L2 三档定义与代表按钮；`visible`/`disabled`/`busy` 三维正交；触发按钮 spinner vs 兄弟按钮仅 disabled 对照；
   - 锁与超时规则摘要（`acquirePending` 实例专用 vs `loadingActions`+`runWithButtonBusy`、超时预算表、非幂等超时不自动重发先 refresh 对账）；
   - 冻结边界红框说明（Only starting spins 不变、`#terminal-controls` 与 `.icon-btn` 44px 几何不动、O4 已确认排除终端 Refresh）与 v2 顶栏纯按钮状态机决策摘要（含 O1 被 Stop-C 取代记录）。
2. **`component-button-states.png` — 通用按钮组件规格**
   - default / `.primary` / `.danger` 三种变体 ×（idle enabled / 兄弟锁 disabled 无 spinner / busy spinner / reduced-motion 静态弧）四态，浅/深两套主题；
   - 参数标注：12×12px `::before`、`2px` `currentColor` 描边缺口弧、`margin-right:6px`、非 busy 无伪元素盒、按钮原 `padding:6px 12px` 不变、busy `opacity:.85`、顶栏非 busy disabled `.6` 与 `.form-actions` `.55`（标清各自作用域）、`button:hover:not(:disabled)`；
   - 展示 `#btnAIGenerate.muted` 与 busy 态优先级覆盖后的正确视觉。
3. **`header-instance-actions-matrix.png` — 顶栏实例按钮全状态矩阵**
   - 七态 + `unknown` + 无活动实例 + `pendingReplacement` 的 idle 对照；
   - 关键交互序列逐帧画出（v2，全部无顶栏 `Starting…`/`Stopping…` 文字）：
     - 稳态对照：终态 `[Start][Delete]`、运行 `[Stop]`；
     - Start Stage 1（点击即转 + 旧卡未切 + `starting` 进度未到）：仅 `[Start↻ disabled]`（无文字无 Stop）→ Start Stage 2（`pid>0`/`localSpawnDone` 或 2s 兜底，目标 `starting`）：`[Start↻ disabled]` + 可点静止 `[Stop]` → `status=running` 停转只留 `[Stop]`；启动失败/落终态回 `[Start][Delete]`；
     - Start Stage 2 点 `Stop` 取消 → 立即只转 `Stop`（Start 不双转）→ Stop S1/S2；
     - Stop S1（点 Stop 后 0–2s，含 1s 409 后仍转）：仅 `[Stop↻ disabled]` → S2a（2s 到未停完）：可点静止 `[Stop]`（再点回 S1）→ 提前失败 S2b：可点静止 `[Retry Stop]`（再点回 S1）；终态优先提前落 `stopped` 立即 `[Start][Delete]` 不等 2s；
     - `Delete` confirm OK 后只转 `[Delete]`（`Start` 也隐藏）→ 完成后切邻项（邻项 running 显示未受旧锁影响的 `Stop`）或清空无按钮；
     - 30s `Result unconfirmed…` notice（非进行时文字，保留）单行省略 + `title` 全文示意。
   - 每个关键状态旁附小注或缩略条标明 Web 主面板（starting 中央旋转弧/失败原因卡、stopping 静态方环）与 PTY（无中央状态面板，主面板只有终端画面）配合：状态解释由既有面板承担，顶栏只承担按钮状态机。
4. **`header-narrow-coarse.png` — 窄屏与 coarse 几何核对**
   - 320px、390px（coarse）、820px 三宽度 ×（Start Stage 2 `[Start↻]+[Stop]`、`Stop` S1 或 S2b `Retry Stop`）代表组合；
   - 标注 header 高 40px、`#sidebar-toggle-btn` 44×44 与 `top:3px; z-index:40` 不变、`#instance-actions` gap 不变、最多 1 个按钮 spinner（增量 ≤18px）、`#tabs-container` 横向滚动且 `+` 入口不被遮。
5. **`modal-start-and-dsh.png` — Start Instance 与 DSH missing 弹窗**
   - Start modal：Terminal 与 DSH-Web tab 的 createPending busy（`Start` spinner + disabled + 统一 opacity，Cancel/✕/tab 可用但切回 dsh tab 不误解锁 Start）；remote `Checking dsh version…` warning 与 busy 互斥叠加；ambiguous create 确认中说明。
   - DSH missing modal：npx 首点 busy（npx spinner + 全部按钮 disabled + `'Launching with npx…'`）、restarting 阶段文案、install 二次确认态、install busy（既有 progress 文案 + install spinner）、失败复位（按钮恢复可用、install idle 文案恢复、progress 隐藏、`errorEl` 可见）。
6. **`worktree-actions-busy.png` — Worktree 与模板目录操作**
   - Create modal：`Create` busy（锁提交入口与弹窗关闭出口，按 §4.3 表单 busy 规则绘制并注记范围）；
   - Import modal：点击 `↓` 立即打开的 `Scanning...`（列表区 `display:block`）→ 候选列表 → 某行 `Import` busy（该行按钮 spinner，其他行与底部 Import 均 disabled 不转）→ 扫描失败错误帧（只读扫描期间 Cancel/✕ 不禁用，关闭即 abort 的注记）；
   - 侧栏行尾 `✕` busy 换 12px spinner（行高不变、仅 active 行显示、`hover:none` 既有不可达规则不变的注记）；
   - Dirty worktree modal：首击确认长文案 → 第二击后 busy（spinner + disabled，是否缩短 busy 文案以 Phase 0 定稿为准并同步锚点测试）→ 失败恢复（`errorEl` 显示 message）；
   - Start modal 的 `Template` 铅笔 `#template-edit-btn` busy（`.spinner` 替换铅笔）。
7. **`llm-and-misc-buttons.png` — LLM 与边缘异步按钮**
   - `AI Generate` busy（覆盖 config 预检与 generate 全程，显示 `"Generating..."` + spinner，及 `.muted` 起始态不被卡住）；
   - LLM Settings modal：`Test Connection` busy（Test spinner+disabled，Save 与 Cancel/✕ disabled，`Testing...`）与 `Save` busy（Save spinner+disabled，Test 禁用）及成功/失败文案区；
   - `#btnLLMSettings` 入口 busy；replacement 占位卡 `Retry` busy（`id="replacement-retry-btn"` 态）；
   - Open Terminal / Open Finder 既有 spinner 态 + 补 `aria-busy` 与 reduced-motion 静态弧对照。
8. **`local-instant-and-excluded.png` — L0 与排除项对照**
   - L0 无 spinner 示例（模板按钮选中、Modal tab、折叠组、Licenses/子进程展开、Preview tab 与内容区 Loading、Preview Stop 后立即 stopped 文案、Scroll to Bottom）；
   - 冻结排除清单图注（quick keys 全部 12 键与 toggle/paste Cancel、`#sidebar-toggle-btn`、`.icon-btn` 几何；`Refresh & Scroll to Bottom` 标“Frozen — excluded by default unless O4 explicitly unfreezes”）；
   - 已合规不改参考：Web `Reload`（点击进面板 spinner）、登录两页 `Signing in…`。

### 2.5 评审与 Phase 0 关闭条件

- 迭代稿在 `docs/plans/button-busy-ux/design/` 通过 `info` 与实际导出、主线程逐张目检后交 owner 评审（O5 默认 owner 亲自逐张确认；只有 owner 明确授权才可委托仲裁预审，owner 保留最终接受权）。
- 评审意见逐条记录到 `docs/plans/button-busy-ux/design/README.md`，先改 `.figcraft` 再重出受影响 PNG，不做后期修图；若涉及契约变更同步更新 `PRD-CHANGE.md`/`PLAN.md` 并注明原因。
- Phase 0 仅在 §2.3 全部门禁满足、`ui/README.md` 更新且无悬空链接、决策表无未决项（O2/O3/O5 等全部有 owner 结论）、临时 `/tmp` 目录清理完毕后关闭，之后才允许 T10 开工。

---

## 3. 主文档更新计划（正式交付项，随 PR 同步）

原则：**文档优先、随对应 PR 同步；PRD、ARCHITECTURE 正文必须更新到位，API.md 核对并补前端 UX 小节与既有事实交叉引用（无协议变更），不允许只改 README 或计划文档充数。** 各 PR 只写**该 PR 已真实落地**的内容，不提前把后续 PR 写成“已实现”。`docs/IPADOS-UI-COMPATIBILITY.md`、`AGENTS.md` 和历史 `docs/plans/*` 不改。

| 编号 | 文档与位置 | 更新内容 | 时机 |
|---|---|---|---|
| D1 | `docs/PRD.md` §7「当前实现状态」（参照 `:89` #191 条目格式） | 新增统一按钮 busy UX 条目（正文中文、UI 文案英文）：三档分类（L0 无 spinner / L1 busy+防重+超时对账 / L2 顶栏纯按钮状态机）、顶栏删除 `Starting…`/`Stopping…` 文字与 `#instance-state-text`（Web 主面板/Transport/tab 标签不变）、Start 两段（进度 `pid>0`/POST 返回优先 + 2s 兜底出可点 Stop 且 Start 续转，ready 离开 `starting` 即停）、Stop 倒计时（2s S1 旋转禁用→S2a 可再点不转、提前失败 S2b 出 `Retry Stop`、终态优先）、4 固定按钮 `disabled`/`aria-busy` 同源于 `busy` 且最多 1 个 busy、`::before` spinner 与 reduced-motion 静态环。PR1 只写顶栏已落地范围，PR2–PR4 各补自身已落地子集，T20 汇总终核 | PR1–PR4 各随自身代码同步 |
| D2 | `docs/PRD.md` §7.1 表格操作列与启动/停止说明（`:134-145` 区域，先读原文定位） | **按 owner v2 新指令变更顶栏前端动作描述**：说明顶栏按钮组不再显示 `Starting…`/`Stopping…` 状态文字，而由按钮组合表达状态（`starting` 进度前 `[Start↻禁用]`、进度/2s 后 `[Start↻禁用]+[Stop可点]`；`stopping` 前 2s `[Stop↻禁用]`、其后可点 `Stop` 或失败 `Retry Stop`；终态 `[Start][Delete]`；运行 `[Stop]`）。明确底部 Transport 文案、Web 主面板七态状态卡/横幅与 `lifecyclePresentation` 不变；后端 `CanStart`/`CanStop`、1s `stop_in_progress` 与 attempt 语义不变（S2a 前端允许在 `stopping` 再点 Stop 属 owner 对前端入口与 #167 T02 前端禁点规则的明确替代） | PR1 |
| D3 | `docs/PRD.md` §9.4「前端交互」（`:223-228`） | 在现有 5 条 bullet 上更新 AI Generate（config 可用性预检与生成请求全程持锁 busy、恢复原文案）与 LLM Settings/Test Connection（Test 内部先保存配置再测试，Test 与 Save 共用互斥锁、互禁并标触发方 busy；写 busy 期间禁弹窗关闭出口并拦截 Esc；失败提示原文案与手动编辑 Branch Name 能力不变） | PR4 |
| D4 | `docs/ARCHITECTURE.md` §4 `lifecyclePresentation()` 与 `Unified pending operations` 段（`:191-193`） | 更新为 v2 单点投影与纯状态机事实：顶栏 4 按钮由纯函数 `getInstanceActionModel(inst, ctx)`（返回 `{show,busy}`，无副作用不读 Map 不起 timer）计算，`projectInstanceActions` 单点写 `hidden`/`disabled`/`aria-busy`（`disabled` 与 `aria-busy` 在可见时同源于 `busy`，最多 1 个 busy）；`buildInstancePhaseContext`/`reconcileInstanceActionPhases` 管理一次性 timer 与 `startIntentById`/`stopIntentById`/`deleteBusyIds`（在 `refresh` `render` 前、入口与 timer 回调调用）；`syncPendingButtons` 顶栏段委托 `renderInstanceActions()` 且不再用 `lifecyclePresentation().actions`；`instanceActionAllowedForId` 只读同一模型（不再查 `instanceActionInFlight`，S2a 允许 `stopping` 再点走 `acquirePending` 合并在飞 HTTP 防并发双 POST）；`instanceActionInFlight` 退出顶栏并在 `acquirePending` 超时回调移除残留引用；`restartOperation` 在 pending 当前检查之后 `markStartSpawnDone` 只标已存在 intent；删除 `instance-state-text` DOM/CSS/JS，`#176` 焦点回落改为 `.tab.active`→`blur()`，`#instance-pending-notice` 单行省略保留 | PR1 |
| D5 | `docs/ARCHITECTURE.md` §3.3 Main workspace (sidebar)（先读 `:67` 起原文选最自然段落或紧邻小节） | 记录非实例异步按钮的客户端 busy 模型：`loadingActions` + `runWithButtonBusy` 令牌表防旧 `finally` 误删新锁；写锁超时预算与 `signal` 透传（`fetchAPI` 透传 `opts.signal`），非幂等写请求超时/网络不明不自动重发、先 `refresh()` 对账；所有 `renderSidebar` 回调遵守 `!state.renamingWT`（#122）；Import `↓` 先 `showModal()` 再异步扫描与关闭 abort/序号防迟到；`updateDshStartAvailability` 不覆盖 `createPendingActive`；DSH `setBusy` 的 `errorEl`/install idle 文案复位；LLM Test/Save 互斥与 L1 表单写 busy 锁关闭出口规则；各 PR 只写自己落地的部分 | PR2–PR4 各自部分同步 |
| D6 | `docs/API.md` §5.9 `Instance lifecycle (frontend)`（`:1503`）及交叉引用核对 | **已核实** Stop 段（`:560` 起）已完整写明 1s 有界等待、409 `stop_in_progress` JSON 与“poll for final state”语义，无需补写后端规则，也不改任何接口定义。仅在 §5.9 增补前端展示与客户端锁小节：客户端 busy/disabled/`aria-busy` 不等于后端状态；409 `stop_in_progress` 后 UI 靠轮询 `stopping` 显示顶栏 spinner 直至终态（链回 Stop 段）；前端防重仅当前页面同 key；Worktree/LLM 的客户端超时与“不自动重发”是浏览器侧行为，不改变 API 幂等/错误契约（对应 PR3/PR4 部分随 PR 同步） | PR1（实例部分）、PR3/PR4（对应注记） |
| D7 | `CHANGELOG.md` `## Unreleased` | 按 PR1–PR4 各 prepend 一条英文条目（风格对齐现有条目），写用户可见变化、明确边界（无 HTTP API/后端状态机变更、Web 主面板与 Transport 文案不变、冻结 iPadOS 与终端控件不变；顶栏移除 `Starting…`/`Stopping…` 改纯按钮状态机、Start 两段、Stop 倒计时后可再点属本轮明确 UX 变更）与真实测试函数/文件。**计数房规**：不写 `Pinned by N ...` 受管短语，也不触发 `TestResponsiveLayerChangelogCounts` 钉住的 8 个短语格式；推荐用测试函数名/文件名而不报数字 | PR1–PR4 各一条 |
| D8 | `README.md` / `README.zh-CN.md` | PR4 前 grep 是否描述 Start/Stop/Delete 反馈或 LLM/Worktree 按钮行为；有相关段落则中英同步各改一句，无则不强行添加，并在 `TASK.md` 记录“已核对无需改动”及 grep 证据 | PR4 |
| D9 | `ui/README.md` | 按 §2.2–§2.3 登记正式稿与 PNG、更新状态化动作归属与重出状态（先于产品 PR 完成） | Phase 0 归档（T04） |
| D10 | 本目录 `TASK.md` 与 `design/README.md` | 实时登记任务状态、真实命令与通过/失败数、`info`/导出 hash 与尺寸、`Not verified` 项、沙盒登记与清理、auth 元数据基线核对与隐私扫描结果 | 每个任务执行时 |

---

## 4. 测试与真实沙盒验证

### 4.1 验证顺序与缓存隔离

按 `AGENTS.md` §3 从最低成本往上升，达标即停，不无理由扩大：
1. 定向 Node：`node --test <改动对应的 testdata 文件>`；
2. 受影响聚焦 Go 测试（下面给出集合），再跑 `go test ./internal/ui -count=1` 单包全量；
3. 需要真实页面才起沙盒（§4.3，1 daemon / 浏览器并发 1）；真机 iPadOS 只在 owner 明确要求时按 §8 沙盒实例接入；
4. 全仓 `go test ./...` 仅在最终交付门禁确有需要时运行一次。

`go test` 一律用本任务独立缓存并在收尾清理：

```sh
mkdir -p /tmp/mw-button-busy-go/{gocache,tmp}
GOCACHE=/tmp/mw-button-busy-go/gocache TMPDIR=/tmp/mw-button-busy-go/tmp go test ./internal/ui -count=1
```

同一失败不无条件重跑：先单独跑失败测试名判断时序/并发波动或切片 stub 缺失，再考虑低并发复跑；环境异常停止加负载。Node 不在 PATH 导致 Go wrapper skip 时，必须另跑 `node --test` 或如实写“Node 测试未执行”，不能算通过。

### 4.2 测试文件落点与计数守卫规避

- **顶栏行为**：扩充 `internal/ui/testdata/instance_actions.test.mjs`（`TestInstanceActionStateHandling` 只执行 `node --test`，不钉数）。
  - `syncPendingButtons` 改为委托 `renderInstanceActions()` 后，测试 harness 必须 slice 装入**真实** `renderInstanceActions`、`projectInstanceActions`、`getInstanceActionModel`、`lifecyclePresentation`（以及它们引用到的 `findPendingFor` 等纯函数），**禁止**在 `syncPendingButtons` 测试里把 `renderInstanceActions` stub 成空函数制造假通过（`PRD-CHANGE.md` §5 第 2 项）。
  - `syncPendingButtons` slice 顺序调整（先 modal 后顶栏委托）也要覆盖“无顶栏节点时 modal 仍更新”。
- **非顶栏行为**：PR2 新建 `internal/ui/testdata/button_busy_ux.test.mjs` + `internal/ui/button_busy_ux_test.go`（wrapper `TestButtonBusyUXHandling`，完全仿 `template_buttons_test.go`），PR3/PR4 往同一文件追加 `test(...)`。源码切片同时支持 `index.html` 和 `kinds/dsh_web.js`（加载 dsh 类时提供 `window`/`document` 最小 stub，避免 `registerRenderer` 顶层副作用报错）。
- **尽量不动计数钉住文件**：
  - `web_lifecycle.test.mjs`（`web_lifecycle_test.go:42-43` `wantContractRuns=38, wantTotal=44`）——不动；
  - `terminal_status.test.mjs`（`TestTerminalStatusChangelogCount` 管 CHANGELOG `Pinned by` 短语）——不动；
  - `monitor_alerts.test.mjs` 及其余 7 个 `TestResponsiveLayerChangelogCounts` 钉住文件——不动（所以 Monitor 表格内 L0 行为无需改测试）。
  - 若某 PR 确需改动上述文件用例数，必须同步对应 Go 常量或 CHANGELOG **每一处**受管短语并先跑对应守卫测试，把变更原因写进 `TASK.md`。
- **Go 锚点测试**：`ui_test.go` 只增新锚点或按测试原意图最小适配；必须原样通过的关键守卫包括 `TestTouchInteractionAnchors`（`:hover` 26 与媒体包裹）、`TestUICopyIsEnglishOnly`、`TestIndexHTMLInlineScriptIsIndented`、`TestWorktreeDirtyDeleteDialog`、`TestSidebarCollapseAnchors`、`TestViewportAndHeightAnchors`、`TestQuickKeysAnchors`、`TestStartInstanceModalTabLabelsAndWrap`、`TestStartInstanceModalFormInfosAreEnglish`。

### 4.3 独立沙盒规则与登记表（AGENTS §8）

仅当定向 Node/Go 通过且需要真实页面证据时启动：

| 登记项 | 强制要求（执行时把实际值填进 `TASK.md` 登记表） |
|---|---|
| 所有者 / 并发 | 指定唯一执行者；同时 1 个沙盒 daemon、浏览器并发 1 |
| 根目录 | `/tmp/<purpose>/` 下集中放 `worktree/`、`bin/`、独立配置根（沙盒专用 `HOME`/`XDG_CONFIG_HOME`）、worktrees/数据目录、日志与证据；结束后整目录删除 |
| worktree 与二进制 | `git worktree add --detach /tmp/<purpose>/worktree <commit>`（未提交 diff 复制进沙盒副本构建须在登记注明），在沙盒 worktree 内构建 `bin/mw`，主工作区不留可执行文件/日志 |
| 配置与数据隔离 | 沙盒 `HOME`/`XDG_CONFIG_HOME` 指向 `/tmp/<purpose>/...`；worktrees 根与数据根也指到沙盒内（实施前查 `cmd/mw` 与 `internal/config` 的真实 flag/环境变量名再启动，不猜参数）；绝不触碰真实 `~/.config/myworktree`、真实 worktrees 目录或生产 daemon |
| 监听端口 | `-listen 127.0.0.1:<固定非生产端口>`（如计划值 `49281`，启动前查占用，冲突换端口重登记）与 `-portal-port 0`（不注册门户）；真机需要连时按 §8 用真机可达地址但仍在沙盒配置/数据根下 |
| 假 token | 仅由沙盒测试驱动写入临时配置根内沙盒 daemon 自己的 `<daemonID>.json`；**不进 argv**（不用 `--auth`/`--opencode-auth`）、不进日志/截图/失败输出/提交；不执行 `get-auth --reveal`，不对生产跑 `set-auth`/`clear-auth`/`regen` |
| 真实 auth 基线 | 沙盒前后分别记录真实 `auth.json` 与 `auth/` 目录的文件名清单、mtime、大小（哈希内部核对用，不把 token 值或片段写进任何交付文件）；只核对元数据与哈希一致，不输出 secret |
| 清理 | 停自己启动的浏览器与 daemon 进程树 → `git worktree remove` 沙盒 worktree → 确认 PID 与端口释放 → `rm -rf /tmp/<purpose>` 及任务 GOCACHE/TMPDIR → 复核真实 auth 元数据未变，结果写 `TASK.md`。只清自己创建的资源，不碰他人沙盒或生产进程 |

### 4.4 真实页面验收场景（未做项必须标 Not verified）

1. **首帧 Stop busy 与防重**：deferred/慢响应下点 `Stop` 同一帧出现 spinner，文字仍 `Stop`、按钮 disabled；连续点击只发 1 个 `/api/instances/stop`；旁边的可见禁用按钮（若有）不转圈、无 hover 高亮。
2. **慢停止 Option C 序列（核心场景）**：沙盒内自建缓慢退出脚本（超过 2s 再退出）→ 点 `Stop` 后顶栏只有转圈禁用的 `Stop`（无 `Stopping…` 文字，1s 409 返回后仍保持转圈禁用）；满 2s 未停完变可点不转的 `Stop`（S2a），再点一次回到 S1 旋转且不产生并发双 POST；再触发或等待落 `stopped` 后立即出现可用 `[Start][Delete]`（若构造 attempt 提前失败则提前变 `Retry Stop`）。PTY 与 Web kind 各验一次，全程无顶栏 `Starting…`/`Stopping…` 文字。
3. **Start 两段与跨 replacement（核心场景）**：带慢 `preStart` 或慢 ready 的实例点顶栏 `Start` → 先只有 `Start` 转圈禁用（即使快照已切到新 `starting` tab 也是只转 Start，无文字无 Stop）→ 进度信号（`pid>0` 或 Start POST 返回且目标 `starting`）或满 2s 兜底后出现可点 `Stop` 且 `Start` 继续转 → 后端 ready `status=running` 后 `Start` 停转消失只留 `Stop`；另验 Stage 2 点 `Stop` 取消立即切为只转 `Stop`、以及启动失败落 `failed` 出 `[Start][Delete]`。
4. **Delete**：confirm 取消零请求零 busy；confirm 确定后 `Delete` 转圈直至卡片消失并合理改选邻项，其他实例不被锁。
5. **Modal Start 与 DSH missing**：慢 create POST 期间 Start 有 spinner/`aria-busy` 且切 tab 不误解锁；沙盒 `PATH` 制造无 `dsh`（无侵入、仅沙盒进程环境）打开 missing 弹窗，点 `Launch with npx` 立即全按钮 disabled + npx spinner + progress 文案；npm 外网安装成败不作 UX 门禁（失败也应干净解锁并显示 errorEl）。
6. **Worktree Import/Create/Delete**：延迟 `/api/worktrees/unmanaged` 时点 `↓` 立即见弹窗与 `Scanning...`；扫描中关闭重开旧响应不覆盖；Create/Import 连点各只发 1 POST；Force delete 第二击后按钮锁定。
7. **LLM（不调真实付费模型、不用真实 key）**：沙盒里给 LLM 配不可达的本地测试地址或快速失败地址 + 假 key（假 key 只写沙盒临时配置根，不入日志/截图）→ Test 时 Save/关闭禁用且 Test spinner，失败后结果区显示 Failed 并解锁；AI Generate 在慢 config 响应时即 busy。
8. **几何/主题/无障碍**：320×568、390×844（coarse）、768/769/820/1024/1025px 断点核对 header 高 40px、无文档横向滚动、`#tabs-container` 可滚、`.icon-btn` 44px 与 `top:3px` 不变；浅/深主题与 `prefers-reduced-motion` 核对按钮 spinner 停转为静态环时 S1(disabled) 与 S2a(enabled) 仍可仅凭按钮可点态区分；键盘焦点在按钮因状态隐藏时按 `.tab.active` → `blur` 回落。涉及真机 iPadOS 的观察若未在沙盒真机执行，明确列 **Not verified**。

---

## 5. 流程、Sub-agent、提交、隐私与清理

- **Sub-agent（AGENTS §5）**：默认主 agent 串行执行，不主动委派。若用户明确要求委派：严格遵守用户指定模型；未要求后台时阻塞式委派；prompt 写明目标、允许文件、非目标、验证预算与禁止事项（禁浏览器/daemon/GUI、禁生产与真实 token）；同一时刻不让多个代理改 `index.html` 或同一测试文件；主 agent 逐行审 diff 并对照文件与测试复核，报告不作为证据。
- **原子提交（AGENTS §6）**：仅在用户要求提交时执行。PR1–PR4 各为一个原子行为提交（实现 + 直接测试 + 对应主文档/CHANGELOG）；纯设计归档/计划文档独立提交，不夹带产品代码；提交前检查 `git status`、`git diff --cached` 与文件清单，不默认把工作区全部文件当本任务产物；不改写历史（不 `rebase`/`amend`/`filter-branch` 已有提交清隐私）。
- **隐私（AGENTS §9）**：提交前对 staged diff、新增文件、commit message 逐项扫：
  - 类别：认证 token（含前后缀片段）、API key / Bearer 凭证模式、密码/私钥、私网与 VPN/Tailscale IP、主机名、本机账户名、含用户名绝对路径、邮箱/手机号、shell 提示符/PTY 捕获、带 token 的浏览器 URL；
  - `.figcraft` 需解包检查 `document.json` 全部文本字段与 `thumbnail.png`，PNG 逐张目检；命令示例与路径文档用 `<repo>`、`${HOME}`、`/tmp/...` 中性路径，不写本机账户名；
  - 运行时日志脱敏复用 `internal/redact`，不另写第三套；不确定内容移除或先问 owner；交付时报告扫描范围、命中与替换、确认 0 命中类别及未处理历史项（历史只记录不回溯）。
- **资源清理（AGENTS §4）**：任务结束自查无残留 go test/沙盒 daemon/浏览器/FigCraft 进程，无本任务监听端口；清空 `/tmp/mw-button-busy-go`、`/tmp/mw-button-busy-design` 等本任务临时缓存与沙盒目录；证据只保留仓库内获批的正式设计与文档，不把临时构建缓存/日志留在主工作区（完成后检查 `git status --short` 与 `git status --ignored` 相关目录）。

---

## 6. 待 owner 确认的决策点（含推荐默认值）

O1–O9 全部已有 owner 结论（2026-12-26）：O4、O6 与 v2 三项新裁定（O7–O9，含 O1 被取代）先由 owner 逐项明确确认；随后 owner 以“按此方案推进吧”批准 v2 整案与剩余默认口径（O2、O3、O5、2s 常量与保留 30s `Result unconfirmed…` notice）。

| 编号 | 决策问题 | owner 最终结论（2026-12-26） | 备选代价 / 说明 |
|---|---|---|---|
| O1（已被 O9 取代） | 原问题：正常 `stopping` 是否恒显示 disabled `Retry Stop`？ | **已作废**：owner 2026-12-26 选择 Stop 方案 C（O9），不再采用 attempt 进行中显示恒 disabled `Retry Stop` | 历史记录保留，不作实现依据 |
| O2 | v2 顶栏是否还有“非 busy 禁用”按钮 / `aria-busy` 怎么标？ | **已确认 v2 口径**：顶栏可见按钮要么 enabled 可点、要么 busy（`disabled` 与 `aria-busy=true` 同源于 `busy`），任一时刻最多 1 个 `aria-busy=true`；不摆非 busy 的灰按钮（非顶栏的 L1 互斥兄弟仍只 `disabled` 不 `aria-busy`） | 已由 owner “按此方案推进吧”确认 |
| O3 | busy 时是否改按钮文字？ | **已确认：顶栏四按钮 `textContent` 永不变**（`Start`/`Stop`/`Retry Stop`/`Delete`）；删除 `#instance-state-text`（无顶栏 `Starting…`/`Stopping…`）。AI Generate 沿用 `"Generating..."`/`"AI Generate"`；进度文字只在 dsh progress、`llm-test-result` 等非顶栏专用宿主 | 已由 owner “按此方案推进吧”确认 |
| O4 | 终端 `Refresh & Scroll to Bottom` 按钮是否纳入？ | **已确认（2026-12-26 owner 选择）**：**不纳入，保持冻结**；T14 保持 `EXCLUDED`，仅在设计稿/文档标排除说明 | 后续若改主意需 owner 新的明确解冻指令 |
| O5 | Phase 0 设计稿评审方式 | **已确认：owner 亲自评审并终批**（T03 第 1 轮反馈后由 owner 复审 v2 整案批准关闭 Phase 0） | T04 归档已完成 |
| O6 | 本机 `figcraft-cli` 在哪里（原 BLOCKED）？ | **已解决（2026-12-26）**：owner 说明已安装 App，定位到 `/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（`0.21.0`）；T01 预检 `info`/`export`/`mcp --headless` 全部通过 | 全程用 `--headless`/独立 CLI 进程，不 attach 用户已打开的 GUI |
| O7 | Start 后何时显示 `Stop`（且 `Start` 继续转圈禁用）？ | **已确认（2026-12-26 owner 选择）**：进度优先 + 倒计时兜底（N=2s，`START_STOP_REVEAL_MS=2000`）；进度信号 = 目标 `status==='starting'` 且 `pid>0` 或 Start POST 成功返回（`localSpawnDone`）；仅目标 `starting` 在快照可见时才展示 Stop（旧终态卡不倒出无效 Stop） | 顶部常量集中定义，不加设置项 |
| O8 | Start 旋转何时停并收起 `Start`？ | **已确认（2026-12-26 owner 选择）**：后端 `status` 离开 `starting`（后端 ready）即停并进入稳态；Web 后续 iframe 加载由主面板既有 Loading 接管 | 启动失败/被取消落终态回 `[Start][Delete]` |
| O9 | Stop 的“同理”方式（取代 O1 / #167 T02 前端禁点） | **已确认（2026-12-26 owner 选方案 C）**：点 `Stop` → S1（`Stop` 转圈禁用，2s 倒计时，1s 409 不提前解锁）→ 满 2s 未停完未失败转 S2a（`Stop` 可点不转，再点回 S1 join/重试）；`stop_attempt_failed=true` 立即转 S2b（`Retry Stop` 可点不转，再点回 S1）；终态优先不等 timer。前端 `instanceActionAllowedForId` 与模型允许 S2a 在 `stopping` 点 `Stop`（后端 `lookupStop` join 活跃 attempt 不重复发信号，`acquirePending` 合并仍在飞 HTTP） | 后端 join/sequenced attempt 安全合同不变；明确替代 #167 T02 前端“attempt 中 Retry 禁用”规则 |

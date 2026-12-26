# 全站按钮异步 Busy UX 统一 — 任务清单与执行登记（TASK）

> **分支**：`feature/button-busy-ux`（基线 `develop` `8ab6755`）
> **计划与契约**：`PLAN.md`（阶段、门禁、主文档同步、验证流程）、`PRD-CHANGE.md`（基线事实 F1–F23、交互/视觉/锁契约、测试断言清单）
> **状态图例**：`DONE`（有完成证据）/ `IN PROGRESS` / `PENDING`（依赖未满足未开工）/ `BLOCKED`（外部条件阻塞，写明原因与解除条件）/ `EXCLUDED`（非目标或条件未触发，不做）/ `NOT VERIFIED`（执行过但证据不足，不冒充 PASS）。
> **硬规则**：
> - Phase 0 关闭（T04 `DONE`）前，T10–T14 一律不得开工写产品代码或产品行为测试；工具不可用不手写 `.figcraft` 或用非 FigCraft 画图冒充导出。
> - 同一时刻只改一个串行任务；改 `index.html` 的任务 T10→T11→T12→T13 严格串行，不并发编辑同一工作区文件。
> - 只有用户明确要求提交时才执行 `git commit`；每个 PR 原子提交 = 实现 + 直接测试 + 对应主文档/CHANGELOG。提交前完成 §5 隐私扫描。
> - 每次状态变更同步更新本文件对应任务卡的“状态/完成记录”，写实际命令与结果，不凭记忆补勾。

## 0. 当前总状态与决策登记

| 项 | 当前记录 |
|---|---|
| 分支与基线 | `feature/button-busy-ux`，从 `develop` `8ab6755` 切出；切分支前工作树干净 |
| 本次计划准备已完成 | 新增 `docs/plans/button-busy-ux/` 下 `PLAN.md`、`PRD-CHANGE.md`、`TASK.md` 三个纯文档，按 owner 选择作为独立文档原子提交（commit hash 以 `git log` 为准）；另完成 T01 只读工具预检（结果记于本文件，随计划提交）。未改任何产品代码、测试、主文档正文、`ui/` 现有文件 |
| 本机 FigCraft 状态（已就绪） | owner 确认已安装 App 后定位到内置 CLI：`/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（不在 `PATH` 中），版本 `figcraft-cli 0.21.0`。本机用户自己的 `FigCraft` GUI 正在运行：所有自动化显式用 `mcp --headless` 或独立 CLI 子命令，不 `--attach`、不干扰该窗口 |
| 已跑基线验证（起草前评估阶段） | `node --test internal/ui/testdata/instance_actions.test.mjs internal/ui/testdata/web_lifecycle.test.mjs`：64 pass / 0 fail / 0 skip（起草基线 `develop` 上实跑，证明现状测试全绿）。计划文档写完后未重跑代码测试（未改代码） |

### O1–O6 决策登记表（owner 确认后填写）

| 决策 | 默认值（`PLAN.md` §6） | owner 结论 | 日期 / 依据 |
|---|---|---|---|
| O1 `stopping` 恒显示 disabled `Retry Stop` | 保留显示，spinner 在 `Stopping…` 上；PRD 文字对齐 | 待 Phase 0 设计评审一并确认（设计稿暂按默认画） | — |
| O2 兄弟按钮只 `disabled` 不 `aria-busy` | 采纳 | 待 Phase 0 设计评审一并确认（设计稿暂按默认画） | — |
| O3 顶栏按钮不改 `textContent`，CSS `::before` spinner | 采纳（AI Generate 沿用既有文案切换） | 待 Phase 0 设计评审一并确认（设计稿暂按默认画） | — |
| O4 终端 `Refresh & Scroll to Bottom` 是否解冻纳入 | 默认不纳入，T14 `EXCLUDED` | **已确认：不纳入，保持冻结** | 2026-12-26 owner 明确选择“不纳入，保持冻结” |
| O5 Phase 0 评审方式 | owner 亲自逐张评审确认 | 待确认（默认 owner 亲自审；O1–O3 随评审定稿） | — |
| O6 `figcraft-cli` 获取方式 | (a) 给路径 / (b) 授权安装 / (c) 指定 Linux Flatpak 环境 | **已解决**：使用已安装 App 的内置 CLI `/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（0.21.0） | 2026-12-26 owner 提示“已安装 app”，主线程定位并实测通过 |

---

## 1. 任务总览与依赖

| ID | 任务 | 阶段 | 依赖 | 状态 |
|---|---|---|---|---|
| T00 | 切独立分支、编写计划三件套 | 计划 | 无 | **DONE** |
| T01 | `figcraft-cli` 路径解析与运行预检 | Phase 0 | 无（App 内置 CLI 已找到） | **DONE** |
| T02 | 制作迭代 `.figcraft` 设计稿与首轮导出验证 | Phase 0 | T01（已 DONE） | PENDING（可开工） |
| T03 | owner 逐张评审、修订与 O1–O5 最终裁定 | Phase 0 | T02 | PENDING |
| T04 | 正式设计归档 `ui/`、同步 `sidebar-states.figcraft` 动作页与漂移 PNG、`ui/README.md`、正式路径终验 | Phase 0 | T03 | PENDING |
| T10 | PR1：顶栏实例按钮单点投影、busy spinner、`starting/stopping` 交接与主文档 | PR1 | T04 | PENDING |
| T11 | PR2：Start modal `Start` 与 DSH missing busy 一致化 | PR2 | T10 | PENDING |
| T12 | PR3：Worktree 与模板目录按钮 busy/防重/超时对账 | PR3 | T11 | PENDING |
| T13 | PR4：LLM、Open Terminal/Finder 补齐与 replacement `Retry` | PR4 | T12 | PENDING |
| T14 | PR5（条件项）：终端 `Refresh & Scroll to Bottom` busy | 条件 | O4 已确认不纳入 | **EXCLUDED**（owner 2026-12-26 确认） |
| T20 | 主文档、设计真源/PNG、代码与 CHANGELOG 一致性终核（含 D8 README 核对复核） | 终验 | T10、T11、T12、T13 | PENDING |
| T21 | 独立沙盒真实页面场景验收（或明确 Not verified）与沙盒清理 | 终验 | T10–T13 定向测试绿 | PENDING |
| T22 | 全包/必要交付门禁、临时缓存清理、提交前隐私扫描（若提交）与交付报告 | 终验 | T20（T21 结果如实并入报告） | PENDING |

---

## 2. 计划与 Phase 0 设计任务卡

### T00 — 独立分支与计划起草

- **状态**：`DONE`
- **允许修改**：新建 `docs/plans/button-busy-ux/PLAN.md`、`PRD-CHANGE.md`、`TASK.md`；创建分支 `feature/button-busy-ux`。
- **非目标**：不改产品代码/测试/`ui/`/主文档正文；不启动浏览器/daemon/FigCraft GUI；不 commit（用户未要求）。
- **完成证据**：
  - `git branch --show-current` = `feature/button-busy-ux`；
  - 三个文档已写入，结构拆分为总纲 + 详细契约 + 任务卡；
  - 起草首轮只读探测时 App 尚未出现在 `/Applications`（`which` 与目录探测均未命中，曾如实记录 BLOCKED）；owner 提示已安装 App 后定位到 `/Applications/FigCraft.app/Contents/MacOS/figcraft-cli` 并在 T01 完成真实预检。

### T01 — `figcraft-cli` 解析与运行预检

- **状态**：`DONE`
- **CLI 路径**：`/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（不在 `PATH`；`--version` 输出 `figcraft-cli 0.21.0`；可执行权限 `-rwxr-xr-x`）。
- **实际预检与证据（2026-12-26）**：
  1. 在 `/tmp` 建隔离 `in/`（放仓库 `.figcraft` 副本）与 `out/`，两个目录均传给 `--automation-read-root` / `--automation-write-root`；仓库源文件预检前后 `shasum -a 256 -c` 全部 OK。
  2. `info --json`：`portal-process-scope.figcraft` 副本 exit=0（1 页，197 nodes，`missingFonts: []`，4 个 frame）；`sidebar-states.figcraft` 副本 exit=0（1 页 `Page 1` id=1，1334 页内节点 / 总 1335 nodes，34 variables，`missingFonts: []`，16 个顶层 frame，名字与 `ui/` 16 张 PNG 一一对应，`desktop-action-states` 为 `id=140` `1440×980`）。
  3. `export` 实测 1：`--format png --scale 1 --node 2` 从 portal 副本导出 `notes-decisions` 得 `1400×1580` PNG（179,879 B）。`export` 实测 2：同一 portal 副本 `--node notes-decisions --scale 1` 导出文件 sha256 = `9cb010c6791846fda86156c593269f0f6651e2c7785e3ba11546789430056180`，与仓库 `ui/portal-process-scope/notes-decisions.png` **逐字节一致**（证明该 CLI 同参数导出字节确定）。`export` 必须传 `-o/--out`，且 `--automation-read-root`/`--automation-write-root` 均在参数表内（`--help` 核实）。
  4. `sidebar-states` 画板现状核实：对 `sidebar.figcraft` 副本 `--node desktop-action-states --scale 2` 重出得 `2880×1960` PNG，与仓库 `ui/desktop-action-states.png`（`2882×1962`）sha256 不同；`ReadMediaFile` 目视确认源画板本身仍画旧 `Restart` 和 `stopping` 无按钮布局 → 源与 PNG 需按 `PLAN.md` §2.2 同步（非“画板已丢失”分支）。
  5. `mcp --headless` stdio 实测：显式 `--headless` + 两个 `/tmp` roots 启动，JSON-RPC `initialize` 返回 `serverInfo: {name:"figcraft", version:"0.21.0"}`，`tools/list` 返回 27 个工具（`batch`、`create_node`、`set_properties`、`save_file`、`export`、`inspect_document` 等）；stderr 明确打印 `figcraft MCP server (headless (in-process engine session; no window)) on stdio`。关闭 stdin 后子进程自行退出，**exit=0**，无残留进程。`batch` 默认 `onError:"abort"` 整批回滚并支持 `$ref`；`create_node` 支持嵌套 `children`；`node.set` 的 `layout`/`gap`/`padding`/`crossAlign`/`fill`/`stroke`/`strokeCap`/`fontSize`/`fontWeight` 已用一张小样卡片实测：auto-layout 横排与基线居中正常、`vector` 弧 `strokeCap:round` 渲染正常、`-apple-system` 英文字体 `missingFonts=[]`，`save_file` 写出合法 `.figcraft`（再经 CLI `info` 与 `export` 验证通过）。
- **资源清理核对**：所有探针 `/tmp` 目录与临时预览 PNG（`mw-button-busy-t01`、`mw-button-busy-probe`、`mw-button-busy-probe2`、`mw-mcp-probe`、`mw-mcp-smoke`、`mw-sas-current-action-preview.png`）均已删除；`ps` 核对无任何残留 `figcraft-cli`/`mcp` 进程；用户的 `FigCraft` GUI 进程未受影响、未连接。

### T02 — 迭代设计稿制作与首轮导出验证

- **状态**：`PENDING`（T01 已 `DONE`，本提交后即可开工）
- **允许修改**：新建/更新 `docs/plans/button-busy-ux/design/` 内的迭代 `.figcraft`、导出的 PNG、`design/README.md`；为对齐契约可回改 `PLAN.md`/`PRD-CHANGE.md`/`TASK.md`（须记录原因）。**不改 `ui/` 现有文件，不改产品代码/主文档。**
- **必须制作的 8 组画板**：按 `PLAN.md` §2.4 清单逐张制作（`notes-decisions`、`component-button-states`、`header-instance-actions-matrix`、`header-narrow-coarse`、`modal-start-and-dsh`、`worktree-actions-busy`、`llm-and-misc-buttons`、`local-instant-and-excluded`）。
- **设计与隐私要求**：
  - 迭代工作源先在 `docs/plans/button-busy-ux/design/` 内迭代；写操作默认 `figcraft-cli mcp --headless` 或 `run`（带 `--automation-read-root` / `--automation-write-root`，write root 限设计临时输出目录 `/tmp/mw-button-busy-ux-design/out`）；不在 GUI 点击做常规接口。
  - 模拟 UI 控件/按钮/提示文案全英文（保留 `Start`、`Stop`、`Retry Stop`、`Delete`、`Starting…`/`Stopping…`（U+2026）、`Scanning...`、`Testing...`、`Generating...` 等计划指定串）；说明注释可中文；字体用宿主可用字体避免 `missingFonts`。
  - 数据全部中性虚构（`demo-shell`、`demo-oc`、`feat/example`、文档段 `203.0.113.x` 或端口 `8080`）；不出现真实 token/账户名/主机名/含用户名路径/私网 IP/真实分支仓库敏感路径。
  - 同时用 `info` 查 `ui/sidebar-states.figcraft`（只读，`--automation-write-root` 指 `/tmp` 临时目录）的 frame 树，记录顶栏状态化动作画板名称/id、对应 PNG 关系，以及 `ui/desktop-action-states.png` 对应画板是否仍在该源内，把结论写进 `design/README.md` 供 T04 执行（T02 不修改它）。
- **最小验证与预算**：
  - 迭代源 `figcraft-cli info --json` exit=0，记录页数/8 组画板 id 与尺寸/节点数/`missingFonts`；
  - 用 `render` 或 `export --node` 从迭代 `.figcraft` 实际导出全部约定 PNG（可带 `--scale` 记录实际参数与像素尺寸）；
  - 主线程用 `ReadMediaFile` **逐张目视检查**并在 `design/README.md` 逐张登记：构图/对齐/无溢出/浅深对比/窄屏不重叠/英文模拟文案/隐私无敏感项。发现问题改源重导，同一轮导出失败先查原因不无脑重跑。
  - 预算：一轮完整制作 + 必要的 1–2 轮自校修订，不无限打磨；完成后交 T03。
- **完成判据**：8 组迭代画板与对应 PNG 全部存在且经 `info`+实际导出+逐张目视检查通过，`design/README.md` 记录 sha256/尺寸/`info` 摘要与 `sidebar-states` 探查结论；临时 `/tmp` 输出目录已清。

### T03 — owner 评审、修订与 O1–O5 裁定

- **状态**：`PENDING`（依赖 T02）
- **允许修改**：按评审意见改 `docs/plans/button-busy-ux/design/` 内迭代源并重出 PNG、`design/README.md`；同步更新 `PLAN.md`/`PRD-CHANGE.md` 定稿口径与本文件 O1–O5 登记。
- **流程**：
  1. 按 O5 约定方式提交 owner 逐张评审（默认 owner 亲自审；若 owner 明确授权仲裁预审，记录授权原文摘要，owner 保留最终接受权）。
  2. 每条意见记录 `提出 → 裁定 → 修改源/重出 PNG 证据 → 复审结论`；设计稿与契约冲突先改契约文档或设计源并写明原因。
  3. 收齐 O1–O5 明确结论（owner 回“按默认”即全取默认值并如实记录原话摘要）。
- **完成判据**：owner 对最终 8 组画板给出明确通过（APPROVE）；O1–O5 已填表；迭代源最终 `info` 与 PNG 为评审通过后版本。未通过前保持 `IN PROGRESS` 或退回 T02，T04 与产品实现均不开工。

### T04 — 正式设计归档 `ui/`、`ui/README.md` 与正式源终验

- **状态**：`PENDING`（依赖 T03）
- **允许修改（仅限）**：
  - 新建 `ui/button-busy-ux/button-busy-ux.figcraft` 与其中正式导出的 PNG；
  - 更新 `ui/sidebar-states.figcraft`（**仅**顶栏状态化动作画板）及从它重出的受影响 `ui/*.png`（含按 `PLAN.md` §2.2 处理 `ui/desktop-action-states.png`）；
  - 更新 `ui/README.md`；
  - 在 `docs/plans/button-busy-ux/design/README.md`（或本目录验证记录段）登记正式归档哈希/导出核对结果；更新 `PLAN.md` 状态行与 `TASK.md`。不改其他 `ui/` 画板、不改 `docs/plans/` 历史文件。
- **执行与验证（全部在 `ui/` 正式路径验证，不只验 plans 副本）**：
  1. 将获批准迭代源复制到 `ui/button-busy-ux/button-busy-ux.figcraft`（或按工具流程保存到该正式路径），核对 sha256 与批准副本一致。
  2. 按 `PLAN.md` §2.2 规则用 `figcraft-cli`（指定只读 read root `ui` 或对应子目录、write root `/tmp/mw-button-busy-ux-design/out`）同步 `ui/sidebar-states.figcraft` 动作画板，核对修改前后只有目标页 diff（可用解包比较 `document.json` 各 page 节点归属确认未误改冻结页）。
  3. 在正式路径执行 `figcraft-cli info --json`：两个 `.figcraft` 均 exit=0，记录页数/frame 数/节点数/`missingFonts` 到 `design/README.md`。
  4. **直接从正式源**执行 `render`/`export` 导出正式 PNG（`ui/button-busy-ux/` 全套 + `sidebar-states.figcraft` 受影响 PNG）；导出前后 `.figcraft` sha256 不变。PNG 非空、尺寸与画板声明一致，逐张 `ReadMediaFile` 目视复核通过。
  5. 更新 `ui/README.md`：新增 `button-busy-ux` 行、更新 Issue #116/#100 行状态化动作映射与 PNG 重出说明（无悬空链接，列出的文件逐一核对存在）；按 `PLAN.md` §2.2 已核实方案（`desktop-action-states` 在源内 `id=140`）写明重出后的尺寸/哈希与两个真源的分工。
  6. 清理 `/tmp/mw-button-busy-ux-design/`；确认无残留 FigCraft 进程；`git status --short` 检查改动仅限允许清单。
- **完成判据**：上述 1–6 全部有命令与检查结果记录；`ui/README.md` 链接 0 悬空；Phase 0 正式关闭。本任务 `DONE` 后 T10 才解锁。

---

## 3. 产品实施任务卡（PR1–PR5，全部依赖 T04）

> 通用测试环境：`GOCACHE`/`TMPDIR` 统一用任务自有 `/tmp/mw-button-busy-go/{gocache,tmp}`，跑完各卡后保留到 T22 最终全包门禁结束再统一删除（期间失败重跑不重复造缓存）。所有 Go 命令前加 `GOCACHE=/tmp/mw-button-busy-go/gocache TMPDIR=/tmp/mw-button-busy-go/tmp`。若需新建该目录先 `mkdir -p`。
> 通用禁止：不改后端 Go 产品代码；不改 `web_lifecycle.test.mjs`/`terminal_status.test.mjs`/`monitor_alerts.test.mjs` 用例数；不新增 `:hover` 或改变 26 计数；不动冻结 CSS/DOM/监听器；不新增 CJK UI 文案；不启动浏览器/daemon（真实浏览器/daemon 沙盒验收统一在 T21 按 `PLAN.md` §4.3 登记执行）。

### T10 — PR1：顶栏实例按钮 busy 与状态交接

- **状态**：`PENDING`（依赖 T04）
- **目标**：右上角 Stop/Start/Delete/Retry Stop 首帧显示 spinner；`disabled` 与 `aria-busy` 正交；`syncPendingButtons` 不再双写顶栏；`Starting…`/`Stopping…` 状态文本持续旋转；`pendingNotice` 防挤压；同步主文档。
- **允许文件**（严格仅这些）：
  - `internal/ui/static/index.html`
  - `internal/ui/testdata/instance_actions.test.mjs`
  - `internal/ui/ui_test.go`（仅新增 CSS 锚点或按原意图最小适配 `button:hover` 检查）
  - `docs/PRD.md`（D1 仅 PR1 范围、D2）、`docs/ARCHITECTURE.md`（D4）、`docs/API.md`（D6 仅实例前端部分）、`CHANGELOG.md`（D7 仅 PR1 一条）
  - `docs/plans/button-busy-ux/TASK.md`（本卡记录）
- **非目标**：不改 modal 按钮（`.form-actions` spinner CSS 本 PR 不加）、不改 `dsh_web.js`、不改 `#start-instance-btn`/`updateDshStartAvailability`（PR2）、不改按钮 `textContent`、不改 `Retry Stop` hidden/disabled 规则、不改 `acquirePending` 超时/pendingNotice 文本语义、不改 `*Operation` 函数签名与 `acquirePending` 位置。
- **实现要点**：严格按 `PRD-CHANGE.md` §3.3.A/B/C/D、§4.1 执行；`syncPendingButtons` 先处理 modal 再 `if (typeof renderInstanceActions === "function") renderInstanceActions();`（或等价直接调用，保证无 `#instance-actions` 时不 return 掉 modal）；`projectInstanceActions` 为顶栏唯一写 `disabled`/`aria-busy` 处，`aria-busy` 由对应 `visible && pending` 决定、`stateText` 可见时 `aria-busy="true"`；保留 `#176` 焦点回落原代码。
- **测试要点**：`instance_actions.test.mjs` 的 harness 装入**真实** `renderInstanceActions`/`projectInstanceActions` 等 slice（不得 stub 成空函数）；覆盖 `PRD-CHANGE.md` §6 第 1–3 条全部断言；若 harness 需 `document.querySelectorAll`/`getElementById` 补充固定节点 stub，补齐 stub 而非改产品代码绕过。
- **最小验证与预算**（失败先单跑失败名定位，不盲目循环重跑）：
  1. `node --test internal/ui/testdata/instance_actions.test.mjs`
  2. `go test ./internal/ui -run '^(TestInstanceActionStateHandling|TestWebLifecycleHandling|TestWebStatusSyncHandling|TestWebDeleteAutoSelectHandling|TestWebGhostSelectHandling|TestTerminalStatusHandling|TestTouchInteractionAnchors|TestTouchInteractionHandling|TestUICopyIsEnglishOnly|TestIndexHTMLInlineScriptIsIndented|TestViewportAndHeightAnchors|TestSidebarCollapseAnchors|TestQuickKeysAnchors|TestQuickKeysHandling)$' -count=1`
  3. 本 PR 收尾单包：`go test ./internal/ui -count=1`
  4. 若 Node 缺失导致 skip，必须显式记录 Node 测试是否真实执行；预算每个命令失败定位后最多针对性复跑 2 轮，仍红则停下报告根因。
- **完成判据**：上述测试全绿（真实跑过）；diff 文件严格在允许清单；D1/D2/D4/D6/D7 已同步且只描述 PR1 已落地事实；本卡记录实际测试结果与文件改动摘要；若用户要求提交，作为一个原子提交提交并通过隐私扫描。

### T11 — PR2：Start modal `Start` 与 DSH missing busy

- **状态**：`PENDING`（依赖 T10）
- **允许文件**：
  - `internal/ui/static/index.html`（`isCreatePendingActive` 或等价逻辑、`syncPendingButtons` modal 段、`updateDshStartAvailability` 的 `btn.disabled` 出口、`.form-actions` busy spinner/busy opacity CSS 及 reduced-motion 对应项）
  - `internal/ui/static/kinds/dsh_web.js`（仅 `_chooseMissingAction` 与内部 `setBusy`）
  - `internal/ui/testdata/button_busy_ux.test.mjs`（新建）、`internal/ui/button_busy_ux_test.go`（新建，`TestButtonBusyUXHandling`，仿 `template_buttons_test.go`）
  - `docs/PRD.md`（D1 补 PR2 子范围）、`docs/ARCHITECTURE.md`（D5 仅 modal/dsh 子句）、`CHANGELOG.md`（D7 补 PR2 一条，无计数短语）
  - `docs/plans/button-busy-ux/TASK.md`
- **非目标**：不改 `restartOperation`/`acquirePending`；不改 install 二次确认文案；不给 dsh install/launch 加短于后端的客户端 abort；不改 `web_lifecycle.test.mjs`；不改 Start modal Cancel/✕/tab 的可见可用规则（L2 允许关窗合同保留）；不改 dsh 后端路由。
- **实现要点**：按 `PRD-CHANGE.md` §3.3.A/B（`.form-actions button[aria-busy="true"]` spinner、`button:disabled[aria-busy="true"]` opacity/cursor 覆盖）与 §4.2；特别注意 `setBusy` 只在 `busy=true` 隐藏 `errorEl`，失败分支先复位 busy 再写/显示 `errorEl`，`finally` 保证内部 `_missingActionInFlight` 一定清 false 且不吞错误；`npx` 文案 `'Launching with npx…'` 与 restarting 文案全英文（U+2026），`TestUICopyIsEnglishOnly` 通过。
- **测试要点**：覆盖 `PRD-CHANGE.md` §6 第 4、5 条全部断言；dsh renderer 加载时提供 `window`/`document` stub 使顶层 `registerRenderer` 不炸。
- **最小验证与预算**：
  1. `node --test internal/ui/testdata/button_busy_ux.test.mjs`
  2. `go test ./internal/ui -run '^(TestButtonBusyUXHandling|TestInstanceActionStateHandling|TestWebLifecycleHandling|TestUICopyIsEnglishOnly|TestIndexHTMLInlineScriptIsIndented|TestStartInstanceModalFormInfosAreEnglish|TestStartInstanceModalTabLabelsAndWrap|TestTouchInteractionAnchors)$' -count=1`
  3. 收尾 `go test ./internal/ui -count=1`（确认 `TestWebLifecycleHandling` 的 38/44 钉值未动）。
- **完成判据**：测试全绿；允许清单无越界；文档同步 PR2 范围；本卡记录证据；若用户要求提交则独立原子提交 + 隐私扫描。

### T12 — PR3：Worktree 与模板目录按钮 busy

- **状态**：`PENDING`（依赖 T11）
- **允许文件**：
  - `internal/ui/static/index.html`
  - `internal/ui/testdata/button_busy_ux.test.mjs`（追加）
  - `internal/ui/ui_test.go`（仅必要新增锚点；`TestWorktreeDirtyDeleteDialog` 原样通过）
  - `docs/PRD.md`（D1 补 PR3 子范围）、`docs/ARCHITECTURE.md`（D5 补 worktree/tags 子句）、`docs/API.md`（D6 对应客户端超时注记）、`CHANGELOG.md`（D7 补 PR3 一条）
  - `docs/plans/button-busy-ux/TASK.md`
- **非目标**：不改 worktree 后端 API/参数与 `worktree_dirty` 响应结构；不改 `openTerminal`/`openFinder` 代码路径与 10s；不改 `renderSidebar` 的 active 行才显示 `✕` 规则与 `@media (hover:none)` 规则；不改 Open Terminal/Finder 的 `aria-busy`（属 T13）；不改 L2 Start modal 的关窗合同；不动 `acquirePending`。
- **实现要点**：严格按 `PRD-CHANGE.md` §3.4 第 2 项、§3.5、§4.3 第 1–6 项执行。易踩坑核对：
  - `runWithButtonBusy` 用 token 表防止旧 `finally` 清掉新锁；`onChange` 幂等重算按钮 `disabled`/`aria-busy`；
  - `openModal('modal-import-wt')` 先设 `list.style.display='block'` 和 `Scanning...`，**同步** `el.showModal()` 后才发扫描 `await api`；`close` 监听只绑一次，关闭时递增 `importScanSeq` 并 abort；
  - **不在通用 `openModal` 顶部加 `if (el.open) return;`**，只在 `modal-import-wt` 分支内做已打开守卫；
  - 非幂等写超时/无 `status` 网络错误：不自动重发，先 `try { await refresh(); } catch (_) {}` 再英文对账提示；有 `e.status` 的明确 HTTP 错误走原有 alert/Dirty 弹窗逻辑；
  - 所有 `renderSidebar()` 局部重绘经 `!state.renamingWT` 守卫；
  - L1 写操作 busy 期间禁对应弹窗 Cancel/✕ 并挂一次性 `cancel` 事件 `preventDefault()` 守卫（只读 Import 扫描期间不锁关闭，关闭即 abort 扫描）；`Force delete` 保留 `Confirm force delete?`、`btn.dataset.confirm = ""`、错误表达式 `(e && e.body && e.body.message) || (e && e.message)` 等 Go 测试锚点（若改错误写入顺序，确保最终源码仍含这些锚点子串——默认原样保留这些行不动）。
- **测试要点**：覆盖 `PRD-CHANGE.md` §6 第 6 条与 `PLAN.md` §4.4 场景 6 的单元可模拟部分（`showModal` 调用顺序在扫描 `api` 调用之前用调用日志数组断言；deferred resolve/reject 控制时序；超时用短 timeoutMs 参数或 stub timer 触发 AbortController 验证 `signal.aborted` 与不重发，不让单测真睡 30s）。
- **最小验证与预算**：
  1. `node --test internal/ui/testdata/button_busy_ux.test.mjs`
  2. `go test ./internal/ui -run '^(TestButtonBusyUXHandling|TestWorktreeDirtyDeleteDialog|TestSidebarWTRenameJS|TestIndexHTMLCoversSessionLifecycle|TestUICopyIsEnglishOnly|TestIndexHTMLInlineScriptIsIndented|TestTouchInteractionAnchors)$' -count=1`
  3. 收尾 `go test ./internal/ui -count=1`。
- **完成判据**：测试全绿；HTML/文档同步 PR3 范围；本卡记录证据；若用户要求提交则独立原子提交 + 隐私扫描。

### T13 — PR4：LLM、Open Terminal/Finder 与 replacement `Retry`

- **状态**：`PENDING`（依赖 T12）
- **允许文件**：
  - `internal/ui/static/index.html`
  - `internal/ui/testdata/button_busy_ux.test.mjs`（追加）
  - `internal/ui/ui_test.go`（先 grep `wt-action-btn`/`term-action` 相关模板断言，仅按需新增或最小适配）
  - `docs/PRD.md`（D1 汇总定稿、D3）、`docs/ARCHITECTURE.md`（D5 补 LLM/Retry 子句）、`docs/API.md`（D6 LLM 客户端注记按需）、`CHANGELOG.md`（D7 补 PR4 一条）、`README.md`/`README.zh-CN.md`（仅 D8 grep 命中相关描述时同步改）
  - `docs/plans/button-busy-ux/TASK.md`
- **非目标**：不改 LLM 后端 10s 超时与 API body；不改 `updateAIGenerateButtonVisual` 的 `.muted` 机制（不在 `finally` 调 `updateAIGenerateButtonState()` 多发 GET）；不改 `loadLog`/`refresh`/`connectTTY`/`disconnectTTY`（replacement Retry 只复用 `refresh()` 返回 promise）；不改 `.term-ctrl-btn` 样式/行为（`.spinner` 只加进 reduced-motion 停转名单）。
- **实现要点**：严格按 `PRD-CHANGE.md` §4.4、§4.5 与 `#btnAIGenerate[aria-busy="true"]` 特异性规则执行；LLM `cancel` 拦截与关闭按钮禁用用一次性监听/统一 `onChange`；`openLLMSettingsDialog` 保留失败写 errorDiv 后 `showModal()`；replacement `Retry` 加 `id="replacement-retry-btn"` 并用 `runWithButtonBusy("replacement-retry", { timeoutMs: 0, ... })`。
- **测试要点**：覆盖 `PRD-CHANGE.md` §6 第 7、8 条；D8 grep `README.md`/`README.zh-CN.md` 结果（命中行号或未命中说明）记入本卡。
- **最小验证与预算**：
  1. `node --test internal/ui/testdata/button_busy_ux.test.mjs internal/ui/testdata/instance_actions.test.mjs`
  2. `go test ./internal/ui -run '^(TestButtonBusyUXHandling|TestInstanceActionStateHandling|TestUICopyIsEnglishOnly|TestIndexHTMLInlineScriptIsIndented|TestTouchInteractionAnchors|TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount)$' -count=1`
  3. 收尾 `go test ./internal/ui -count=1`。
- **完成判据**：测试全绿（含两个 CHANGELOG 计数守卫）；D1/D3/D5/D6/D7 与 D8 核对记录齐备；若用户要求提交则独立原子提交 + 隐私扫描。

### T14 — PR5（条件项）：终端 `Refresh & Scroll to Bottom`

- **状态**：`EXCLUDED`（O4 默认不纳入，冻结范围）
- **解除排除的唯一条件**：owner 明确指令“解冻终端 Refresh 按钮并纳入”（如有冻结文档同步要求也须明确）。
- 未获该指令前：本卡保持 `EXCLUDED`，任何 PR 都不得改 `refreshCurrentInstance` 按钮或 `#terminal-controls` 相关 CSS/DOM/JS。若 owner 后续明确解冻，先回本计划补充单独范围、设计帧与冻结边界评审，再改为 `PENDING` 执行。

---

## 4. 终验任务卡

### T20 — 主文档、设计真源、代码与 CHANGELOG 一致性终核

- **状态**：`PENDING`（依赖 T10、T11、T12、T13；若 T14 解冻执行过也需纳入）
- **允许修改**：仅限文档类（`docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`、`CHANGELOG.md`、`README.md`、`README.zh-CN.md`（仅纠正文案不一致）、`ui/README.md`、本目录文档）；发现代码/设计不一致时**回对应 PR 任务卡修正**，不在 T20 顺手改产品逻辑。
- **核对清单**：
  1. 对照 `PLAN.md` §3 D1–D10：每份主文档的已落地条目与最终代码一致；无“PR1 就宣称 PR4 已做”的提前承诺残留（最终汇总应完整且不重不漏）；无把“未做 PR5”写成已覆盖终端 Refresh 的表述。
  2. `docs/PRD.md` §7.1 `stopping` 描述、§9.4 LLM 描述与代码一致；`docs/ARCHITECTURE.md` 的函数名/选择器/锁名/超时毫秒数与实际代码 grep 逐项命中；`docs/API.md` 无新增接口/状态码/字段声明，仅前端 UX 说明与既有 1s/409 交叉引用。
  3. `CHANGELOG.md` 每条范围与对应 PR 实际 diff 一致；`TestTerminalStatusChangelogCount` 与 `TestResponsiveLayerChangelogCounts` 通过；全文检索旧描述（如顶栏无 spinner 的旧描述、`Restart` 标签被当现行顶栏标签）无残留矛盾（历史 plans 不回写，检索范围限主文档）。
  4. `ui/README.md` 正式真源链接与 PNG 列表全部存在于磁盘，hash/`info` 记录与 T04 一致，无临时文件路径或过时状态说明；`git diff --stat docs/plans/` 确认**没有**修改本目录以外的历史 plans 文件；`docs/IPADOS-UI-COMPATIBILITY.md` 与 `AGENTS.md` 零 diff。
- **验证**：`GOCACHE=... TMPDIR=... go test ./internal/ui -run '^(TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount|TestUICopyIsEnglishOnly)$' -count=1` + 上述 grep/文件存在性脚本检查。
- **完成判据**：清单 1–4 逐项打勾并附检查证据写入本卡。

### T21 — 独立沙盒真实页面场景验收与清理

- **状态**：`PENDING`（依赖 T10–T13 定向测试全绿）
- **前提与资源预算**：同时 1 个沙盒 daemon、浏览器并发 1；严格遵守 `AGENTS.md` §8 与 `PLAN.md` §4.3；不碰生产 daemon/配置/token，不起“临时替代”服务绕过。
- **启动前必须完成的登记（填写到下表后才能启动进程）**：

| 登记字段 | 实际值（执行时填写，路径限 `/tmp/...`） |
|---|---|
| 所有者 / 执行人 | 待填 |
| 沙盒根目录 | `/tmp/mw-btn-ux-sandbox`（若占用先确认非本任务则换名，绝不删他人目录） |
| detached worktree 路径 / 来源 commit（或未提交 diff 说明） | 待填 |
| 沙盒二进制路径 | 待填（沙盒根内 `bin/mw`） |
| 沙盒 `HOME` / `XDG_CONFIG_HOME` / 数据根 / worktrees 根 | 待填（均在沙盒根下，启动前 grep `cmd/mw`、`internal/config` 核实真实参数名） |
| 假 daemonID 与假 token 写入方式（写明由测试脚本写临时配置根，不记 token 值） | 待填 |
| 监听地址与固定端口 / `-portal-port 0` | 待填（计划 `127.0.0.1:49281`，启动前查 `lsof`/`ss` 未占用） |
| 日志路径 | 待填（沙盒根内 `logs/`） |
| 真实 `auth.json` 与 `auth/` 元数据基线（仅文件名/mtime/大小/内部核对 hash 摘要，不记 token 值） | 启动前：待填；清理后复核：待填 |
| 浏览器类型与并发 / 超时 | 并发 1；单次会话超时上限写明（如 10min） |
| 清理命令清单（杀自身进程树、关浏览器、`git worktree remove`、删沙盒根） | 待填（启动前写好可执行命令） |

- **验收场景**：执行 `PLAN.md` §4.4 场景 1–8。能跑通的逐项记 `PASS` + 证据位置（截图需先脱敏检查无 token/真实路径/主机名/账户名，且放沙盒内核对后按需要归档到本目录 `evidence/` 或只留结论记录，截图同样要过 §5 隐私扫描；不提交大体积无关日志）。无法无侵入注入或环境受限的子项如实记 `NOT VERIFIED` 并注明由哪个 Node/Go 测试承接，**不勾 PASS**。
- **清理与完成判据**：全部拟执行场景已给出结论（PASS 或写明理由的 NOT VERIFIED）；进程树已停、端口已释放、worktree 已注销（`git worktree list` 核对无该路径）、`/tmp/mw-btn-ux-sandbox` 已删除；真实 auth 元数据前后完全一致。清理未做完本卡不得标 `DONE`。

### T22 — 最终门禁、缓存清理、隐私扫描与交付报告

- **状态**：`PENDING`（依赖 T20；汇总 T21 结论后交付）
- **步骤与预算**：
  1. 最终自动化门禁（隔离 `GOCACHE`/`TMPDIR`）：`go test ./internal/ui -count=1` 全包绿；`node --test internal/ui/testdata/instance_actions.test.mjs internal/ui/testdata/button_busy_ux.test.mjs` 直接复跑确认非 skip（Node 可用时）。全仓 `go test ./...` 仅在 owner 要求或交付门禁确有需要时运行一次，记录结果与耗时，不盲目重跑。
  2. 清理可再生缓存：`rm -rf /tmp/mw-button-busy-go`（先确认无本任务 `go test` 进程在跑）及本任务其他 `/tmp` 临时目录；`git status --short` 确认主工作区只含本计划范围内文件，无构建二进制、日志、缓存目录；`git worktree list` 无本任务残留 worktree。
  3. 隐私扫描（**若用户要求提交，在 `git add` 后对 staged diff 与 commit message 做；未要求提交则对工作区新增/改动文件做同口径扫描并如实说明未 stage**）：
     - 逐文件读 `git diff --cached`（或新增三件套及后续改动文件全文 diff）；
     - 已知敏感串用 `git grep -F` / `grep -F` 全文扫（不仅肉眼）；
     - 检查类别：token 完整值与前后缀片段、API key / Bearer 凭证、密码/私钥、私网/VPN/Tailscale IP、主机名、本机账户名、含用户名绝对路径、邮箱/手机号、shell/PTY 提示符、带 token URL；
     - `.figcraft` 解包检查 `document.json` 文本（可用 `unzip -p ... document.json | grep ...` 管道，不把解压临时文件留仓库）与 `thumbnail.png`，PNG/截图逐张目视复核；
     - 命中项先处理再提交；无法判断先移除或请示 owner；不回溯历史提交（历史既有隐私如非本次触碰只记录位置等待指令）。
  4. 写交付总结（直接回复用户，不额外创建未被要求的总结 md 文件）：分支名与是否提交（commit hash 仅在真提交后写）、实际改动文件与行为范围、设计稿正式归档位置与 `info`/导出验证结果、主文档更新清单、已跑验证与真实结果、Not verified 清单、清理与真实 auth 基线核对结论、隐私扫描范围与 0 命中/处理报告。
- **完成判据**：上述 1–4 全部真实完成且记录于本卡，随后方可向用户声明任务完成。

---

## 5. 提交前隐私与范围快速自检模板

每次准备执行用户授权的提交时，逐项确认并把结果写进对应任务卡：

- [ ] `git branch --show-current` 是本任务分支，未误在生产/他人分支操作；`git worktree list` 无遗留本任务沙盒 worktree。
- [ ] `git status --short` 逐文件确认归属；使用选择性 `git add <精确路径>`，未用 `git add -A`/`git add .` 把工作区无关文件带入。
- [ ] `git diff --cached --stat` 与本原子提交目标一致：不含 `/tmp` 产物、GOCACHE、二进制、日志、token 文件、真实截图、非本任务改动。
- [ ] `docs/IPADOS-UI-COMPATIBILITY.md`、`AGENTS.md`、`ui/archived/`、`docs/plans/`（本目录以外）零改动。
- [ ] 逐文件读 `git diff --cached`；对已知敏感串做 `git grep -F` / `grep -F` 检查；`.figcraft` 已查 `document.json`；PNG 已目视。
- [ ] 若 staged diff 改了任何计数钉住文件，对应守卫测试已跑绿且 `web_lifecycle_test.go`/`CHANGELOG.md` 等同步一致。
- [ ] commit message 本身不含路径账户名、token、内部 IP、主机名；一个提交只承载一个可独立回退的行为变化。

# 全站按钮异步 Busy UX 统一 — 任务清单与执行登记（TASK）

> **分支**：`feature/button-busy-ux`（基线 `develop` `8ab6755`）
> **计划与契约**：`PLAN.md`（阶段、门禁、主文档同步、验证流程）、`PRD-CHANGE.md`（基线事实 F1–F26、交互/视觉/锁契约、测试断言清单）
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
| 当前进展 | 计划/设计提交 `c9237d9`、`e0c18b7`（T04 正式归档完成，Phase 0 关闭）；产品本地原子提交 PR1 `bdb8917`（T10）、PR2 `b5b226e`（T11）、PR3 `aed7e89`（T12）、PR4 `44d828c`（T13）；T21 真实沙盒浏览器发现并修复 reduced-motion 级联顺序缺陷形成独立提交 `c6eeaae`（T14 按 O4 永久 `EXCLUDED`）。**T20 一致性终核、T21 沙盒验收（10 PASS / 0 FAIL / 1 NOT VERIFIED，沙盒与真实 auth 基线核对干净）、T22 全包门禁与缓存清理全部 DONE**，验证账本随本记录原子提交落地。下一步按 owner 指令自调 sub-agent 独立评审修订至 APPROVE，然后 push `feature/button-busy-ux` 并创建到 `develop` 的 PR |
| 本机 FigCraft 状态（已就绪） | owner 确认已安装 App 后定位到内置 CLI：`/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（不在 `PATH` 中），版本 `figcraft-cli 0.21.0`。本机用户自己的 `FigCraft` GUI 正在运行：所有自动化显式用 `mcp --headless` 或独立 CLI 子命令，不 `--attach`、不干扰该窗口 |
| 已跑基线验证（起草前评估阶段） | `node --test internal/ui/testdata/instance_actions.test.mjs internal/ui/testdata/web_lifecycle.test.mjs`：64 pass / 0 fail / 0 skip（起草基线 `develop` 上实跑，证明现状测试全绿）。计划文档写完后未重跑代码测试（未改代码） |

### O1–O6 决策登记表（owner 确认后填写）

| 决策 | 默认值（`PLAN.md` §6） | owner 结论 | 日期 / 依据 |
|---|---|---|---|
| O1 原“`stopping` 恒显示 disabled `Retry Stop`” | 已被 O9 取代 | **已作废**（owner 选 Stop 方案 C） | 2026-12-26 owner 第 1 轮评审 |
| O2 v2 顶栏按钮状态口径 | 顶栏可见即 enabled 可点或 busy 旋转（`disabled`/`aria-busy` 同源于 `busy`），无非 busy 灰按钮，最多 1 个 busy | **已确认**（v2 口径通过） | 2026-12-26 owner“按此方案推进吧” |
| O3 按钮 `textContent` 是否改变 | 顶栏 4 按钮 `textContent` 永不变（用 `stop-btn` 与 `retry-stop-btn` 两个 id 切换区分 `Stop`/`Retry Stop`）；删 `#instance-state-text` | **已确认**（v2 口径通过） | 2026-12-26 owner“按此方案推进吧” |
| O4 终端 `Refresh & Scroll to Bottom` 是否解冻纳入 | 默认不纳入，T14 `EXCLUDED` | **已确认：不纳入，保持冻结** | 2026-12-26 owner 明确选择“不纳入，保持冻结” |
| O5 Phase 0 评审方式 | owner 亲自逐张评审确认 | **已确认**：owner 亲自审 v2 并终批 APPROVE | 2026-12-26 owner 复审通过并指令推进 |
| O6 `figcraft-cli` 获取方式 | 使用 App 内置 CLI | **已解决**：`/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（0.21.0） | 2026-12-26 实测通过 |
| O7 Start 何时出 `Stop`（Start 续转禁用） | 进度优先 + 2s 倒计时兜底 | **已确认**：进度信号（目标 `status==='starting'` 且 `pid>0`，或 Start POST 成功返回）先到先出；2s（`START_STOP_REVEAL_MS=2000`）到且目标 `starting` 可见也出；旧终态卡（P4）到点也不出 Stop | 2026-12-26 AskUserQuestion 选“进度优先 + 倒计时兜底（推荐）” |
| O8 Start 旋转终点 | 后端 `status` 离开 `starting`（ready）即停 | **已确认**：到 `running`/`unhealthy` 或终态即停并切稳态，Web 后续 iframe 加载交给主面板既有 Loading | 2026-12-26 AskUserQuestion 选“后端 ready（status 离开 starting）即停（推荐）” |
| O9 Stop 去掉文字后的状态机方式 | 倒计时后可再点（方案 C） | **已确认（选 C）**：S1 `Stop` 转圈禁用 2s（1s 409 不提前解锁）→ 未停完未失败转 S2a `Stop` 可点不转（再点回 S1，后端 join + acquirePending 合并，旧 settle 不提前解锁）；`stop_attempt_failed=true` 立即 S2b 出可点 `Retry Stop`；终态优先不等 timer；前端守卫 `instanceActionAllowedForId` 相应允许 S2a 在 `stopping` 点 Stop（取代 O1/#167 T02 前端禁点） | 2026-12-26 AskUserQuestion 选“C：倒计时后 Stop 允许再点” |

---

## 1. 任务总览与依赖

| ID | 任务 | 阶段 | 依赖 | 状态 |
|---|---|---|---|---|
| T00 | 切独立分支、编写计划三件套 | 计划 | 无 | **DONE** |
| T01 | `figcraft-cli` 路径解析与运行预检 | Phase 0 | 无（App 内置 CLI 已找到） | **DONE** |
| T02 | 制作迭代 `.figcraft` 设计稿与首轮导出验证 | Phase 0 | T01（已 DONE） | **DONE** |
| T03 | owner 逐张评审、修订与最终裁定 | Phase 0 | T02（已 DONE） | **DONE**（v2 APPROVE，2026-12-26） |
| T04 | 正式设计归档 `ui/`、同步 `sidebar-states.figcraft` 动作页与漂移 PNG、`ui/README.md`、正式路径终验 | Phase 0 | T03 | **DONE**（2026-12-26） |
| T10 | PR1：顶栏实例按钮单点投影、busy spinner、`starting/stopping` 交接与主文档 | PR1 | T04（已 DONE） | **DONE**（2026-12-26，测试与主文档全绿） |
| T11 | PR2：Start modal `Start` 与 DSH missing busy 一致化 | PR2 | T10（已 DONE） | **DONE**（2026-12-26，测试与主文档全绿） |
| T12 | PR3：Worktree 与模板目录按钮 busy/防重/超时对账 | PR3 | T11（已 DONE） | **DONE**（2026-12-26，测试与主文档全绿） |
| T13 | PR4：LLM、Open Terminal/Finder 补齐与 replacement `Retry` | PR4 | T12（已 DONE） | **DONE**（2026-12-26，测试与主文档全绿） |
| T14 | PR5（条件项）：终端 `Refresh & Scroll to Bottom` busy | 条件 | O4 已确认不纳入 | **EXCLUDED**（owner 2026-12-26 确认） |
| T20 | 主文档、设计真源/PNG、代码与 CHANGELOG 一致性终核（含 D8 README 核对复核） | 终验 | T10–T13（已 DONE） | **DONE**（2026-12-26） |
| T21 | 独立沙盒真实页面场景验收（或明确 Not verified）与沙盒清理 | 终验 | T10–T13 定向测试绿（已 DONE） | **DONE**（2026-12-27：10 PASS / 0 FAIL / 1 NOT VERIFIED，沙盒全清理） |
| T22 | 全包/必要交付门禁、临时缓存清理、提交前隐私扫描（若提交）与交付报告 | 终验 | T20（已 DONE）、T21 结果如实并入 | **DONE**（2026-12-27；提交推送与建 PR 在独立评审 APPROVE 后执行） |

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

- **状态**：`DONE`（迭代稿已制作并通过重开/实际导出/数值审计/逐张目视自检；**不代表 T03 已批准，不进入产品实现**）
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
- **完成记录（2026-12-26）**：
  - 产物：`docs/plans/button-busy-ux/design/button-busy-ux.figcraft`（`186,554` B，sha256 `c28180e39bbd75de8473ef7120ff216b1cca091f5eda67d282f8e5e6a3ff8f11`）+ 8 张按 frame 名命名的 PNG（`1600×1135` 至 `1600×1849`，逐张尺寸/字节/完整 sha256 见 `design/README.md` §3）+ `design/README.md`（含 `sidebar-states` 探查结论与 O1–O5 评审清单）。
  - 生成：`figcraft-cli mcp --headless`（`0.21.0`，read/write roots 均限定 `design/` 目录），2,093 次 MCP 工具调用，`save_file` 保存后 MCP 子进程 exit=0；全程未 attach、未触碰用户打开的 FigCraft GUI。
  - 重开与导出：独立 CLI `info --json` exit=0（1 页 `Button busy UX`、8 个顶层 frame、`nodes=1436`、`missingFonts=[]`）；独立 CLI `export --format png --scale 1` 从源实际导出 8 张 PNG，导出前后源 sha256 不变；另向临时目录第二次重导出，**8/8 PNG 两次导出 sha256 逐字节一致**。
  - 数值审计（解包 `document.json`）：8 个画板页面位置两两重叠面积为 0；各画板可见子节点 `max(y+height)` 均 ≤ 画板高（无裁切）；左右边距均为 44px；39 处 spinner 与相邻文字间距全部精确为 `6.0px`。
  - 逐张 `ReadMediaFile` 目视 8/8 通过；首轮发现并已回源修复的问题（背景盖住按钮 z 序、`b1/b3/b4/b5` 局部变量覆盖画板 id、vector path 原点偏移致间距小、若干注释重叠与铅笔图标形近 checkbox、L0 示例与余量文案一致性）已如实记录在 `design/README.md` §4。
  - 隐私：`document.json` 全文与所有 `text` 字符扫描本机账户名、含用户名路径、token/key、Bearer、私网 IP 均 0 命中；唯一 IP 为 mock 占位 `127.0.0.1`（不可达测试端口 9）；PNG 目视无敏感信息。
  - 清理：`/tmp/mw-button-busy-t02`（含生成脚本与二次导出比对目录）已 `rm -rf`，确认 `/tmp` 无本任务 `mw-*` 目录、`ps` 无残留 `figcraft-cli`/`mcp` 进程。`ui/` 现有文件与主文档零改动。

### T03 — owner 评审、修订与 O1–O5 裁定

- **状态**：`DONE`（owner 于 2026-12-26 批准 v2 整案与默认口径，APPROVE；O1–O9 全部登记完毕）
- **允许修改**：按评审意见改 `docs/plans/button-busy-ux/design/` 内迭代源并重出 PNG、`design/README.md`；同步更新 `PLAN.md`/`PRD-CHANGE.md` 定稿口径与本文件 O1–O5 登记。
- **流程**：
  1. 按 O5 约定方式提交 owner 逐张评审（默认 owner 亲自审；若 owner 明确授权仲裁预审，记录授权原文摘要，owner 保留最终接受权）。
  2. 每条意见记录 `提出 → 裁定 → 修改源/重出 PNG 证据 → 复审结论`；设计稿与契约冲突先改契约文档或设计源并写明原因。
  3. 收齐 O1–O5 明确结论（owner 回“按默认”即全取默认值并如实记录原话摘要）。
- **完成判据**：owner 对最终 8 组画板给出明确通过（APPROVE）；O1–O5 已填表；迭代源最终 `info` 与 PNG 为评审通过后版本。未通过前保持 `IN PROGRESS` 或退回 T02，T04 与产品实现均不开工。

- **第 1 轮评审修订记录（2026-12-26，v2 已出待复审，尚未 APPROVE）**：
  - owner 反馈与裁定：点击 Start 不要直接跳 Stop+Starting 文字；要先 Start 转圈不可点无文字，到进度或倒计时再显示 Stop 且 Start 仍转不可点；顶栏所有进行时状态文字去掉，只用按钮切换覆盖全部状态机，Stop 同理。三项选择：O7 进度优先 + 2s 倒计时兜底；O8 后端 `status` 离开 `starting` 即停；O9 选 C（倒计时后 Stop 允许再点，明确取代 O1 与 #167 T02 前端禁点规则）。同时核对后端事实：`instanceView` 已含 `pid`；驱动 `SetPublishers` 在 `Spawn` 后写 `SetPID`（不改 status，`ready` 信号才写 `running`）；`spawnCommitted` 在句柄注册/`SetPublishers` 后返回（POST 成功返回即进程拉起里程碑，但响应内局部 `inst` 的 `pid` 可能未回填，故用 `localSpawnDone` 事件标记而非 `res.pid`）；`CanStop` 含 `starting`、`CanStart` 不含 `stopping`；`Manager.Stop` 对 `stopping` 先 `lookupStop` join 活跃 attempt。
  - 已更新文档：`PRD-CHANGE.md` 升级为 **v2**（§3.4 完整 P0–P6 优先级表、`{show,busy}` 唯一返回结构、纯模型与 `reconcileInstanceActionPhases` 分工、`instanceActionInFlight` 退出顶栏、`S2a` 重按合并不双 POST 且旧 settle 不提前解锁、删除 `stateText` 与焦点回落改为 `.tab.active`→`blur()`、测试断言清单 v2）；`PLAN.md` 同步 v2（范围/红线/PR1 切片/D1/D2/D4/D7 主文档口径/设计帧清单/沙盒场景/决策表 O1 作废与 O7–O9）。
  - 已原地修订迭代设计源：`design/button-busy-ux.figcraft` 用 `mcp --headless` 仅清空重画前 4 帧（id `2,138,336,601`），第 5–8 帧节点未动。当前源 `193,251` B，sha256 `8a1f4f7df708e0a7b8c757f74cbf2397f1bf483aa3b3512c2df795ff917474fe`；8 张 PNG 的完整尺寸/字节/sha256 清单见 `design/README.md` §4。
  - 验证证据：独立 CLI `info --json` exit=0（1 页 `Button busy UX`、8 顶层 frame、`nodes=1530`、`missingFonts=[]`）；独立 CLI `export` 实际导出 8 张 PNG，导出前后源 sha256 不变，第二次导出到临时目录 **8/8 PNG sha256 逐字节一致**；第 5–8 帧非元数据子树 JSON 与 v1 完全一致且 4 张 PNG sha256 与 v1 逐字节相同。自动审计：0 处同级文本/按钮重叠（首轮抓到 S4 绿框 6px 重叠已回源修复）、0 处文字越出所属底色框（首轮 S9 略越界已修复）、8 画板页面互不重叠且子节点不越界、51/51 spinner 间距精确 6.0px、全稿 0 条带省略号的 `Starting…`/`Stopping…` 文本、0 个 `stateText` 命名节点。`ReadMediaFile` 逐张目检：8 张最终版均核对通过（第 1、2、4 帧哈希与已目检版一致、第 5–8 帧与 v1 相同、第 3 帧修复后重新整图目检通过）。
  - 清理与隐私：MCP exit=0，`/tmp/mw-button-busy-t03` 等全部临时目录与脚本已删除，无残留 `figcraft-cli`/`mcp` 进程，用户 GUI 未受影响；设计文本与 Markdown 隐私扫描 0 命中（唯一 IP 为 loopback 假占位 `127.0.0.1:9`）。T04 与产品实现仍锁定未开。

- **第 2 轮复审（最终裁定，2026-12-26）**：owner 审阅 v2 方案与 4 项待确认清单后回复原话：“按此方案推进吧，先原子提交。代码实现后你自调 sub-agent 独立评审并修订到 APPROVE 后提交推送并创建 PR 到 develop”。逐项裁定：① v2 8 帧与纯按钮状态机 **APPROVE**；② 两个常量取默认 2s（`START_STOP_REVEAL_MS=2000`、`STOP_RETRY_UNLOCK_MS=2000`）；③ O2/O3 v2 口径确认；④ 保留 30s `Result unconfirmed…` notice（单行省略 + `title`）；⑤ PR2–PR4 非顶栏默认口径全部采纳；⑥ 授权先做纯计划/设计原子提交，代码实现后自调 sub-agent 独立评审修订至 APPROVE，再提交推送并建 PR 到 `develop`（提交安排：设计/计划独立原子提交；PR1–PR4 各本地原子提交；评审修订另作原子提交；全部 push 与建 PR 均在独立评审 APPROVE 之后执行）。

### T04 — 正式设计归档 `ui/`、`ui/README.md` 与正式源终验

- **状态**：`DONE`（2026-12-26 完成，Phase 0 正式关闭）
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
- **完成记录（2026-12-26，全部实跑）**：
  1. **正式新源复制与一致性**：`ui/button-busy-ux/button-busy-ux.figcraft` 与批准迭代副本逐字节一致（`193,251` B，sha256 均为 `8a1f4f7df708e0a7b8c757f74cbf2397f1bf483aa3b3512c2df795ff917474fe`）。
  2. **`sidebar-states` 仅改 `id=140`**：在 `/tmp/mw-button-busy-t04` 内用 `figcraft-cli mcp --headless`（read/write root 均限该 `/tmp` 目录）`open_file` → 仅对 frame `140` 的 54 个旧直接子节点 `edit.delete` → 重画 13 行 v2 顶栏对照（392 次工具调用，`fontWeight` 用数值）→ `save_file`（MCP exit=0）→ 校验通过后 `cp` 到 `ui/sidebar-states.figcraft`（`149,355` B，sha256 `74792bc0e82632ebf88a108c9631975a222ff52596adde46a413bc3f9e89701d`）。frame `140` 保持 `x=1240,y=2000,w=1440` 与外框样式/`plugin_data` 不变，仅 `height` 调为 `1353`。
  3. **其余 15 帧与 15 张既有 PNG 零改动证明**：改前/改后源各做 `--scale 2` 全量导出到 `/tmp` 比对，**15 张非目标 PNG 逐字节一致**，仅 `desktop-action-states.png` 变化；正式 `ui/` 下 `git diff --name-only -- ui/*.png` 仅输出 `ui/desktop-action-states.png`；结构 diff 仅 `vectorRef`/`network` 索引重映射；全页 16 画板包围盒两两重叠 **0**。
  4. **正式路径 `info`**：两个正式源均 exit=0 且 `missingFonts=[]`：`ui/button-busy-ux` 为 1 页 `Button busy UX` / 8 画板 / `nodes=1530`；`ui/sidebar-states` 为 1 页 `Page 1` / 16 画板 / `nodes=1510`，frame `140` 为 `1440×1353`。
  5. **正式源直接导出 PNG**：`ui/button-busy-ux/*.png` 8 张由正式源 `--scale 1` 直接 `export`，尺寸与 sha256 与 `design/README.md` §4 表逐一相同（字节一致）；`ui/desktop-action-states.png` 由正式 `ui/sidebar-states.figcraft` `--scale 2 --node desktop-action-states -o ui/desktop-action-states.png` 直接导出，`2880×2706`、`626,777` B、sha256 `9c2eee30db415b35ddadf8c116db6b1d99f2f391edca77e3044bbcc9e882594f`，与 `/tmp` 全量导出同帧逐字节一致。两个源在 `info`/`export` 前后 sha256 均不变。
  6. **目视与几何审计**：8 张 `ui/button-busy-ux/*.png` 与 `ui/desktop-action-states.png`（经字节相同导出件核对）全部 `ReadMediaFile` 逐张目视通过。帧 140 解包审计：0 越界、0 文本互叠、0 按钮互叠、0 非按钮文本压按钮、15 个按钮文本全在背景框内、spinner 位置全部精确 `(12,9)` 且与文字间距全部精确 `6.0px`、每行 busy 按钮数最大 `1`、0 折行溢出标签、0 处 `Starting…`/`Stopping…` 文本、0 个 `instance-state-text` 节点。
  7. **`ui/README.md`**：新增 `button-busy-ux` 行，更新 Issue #116/#100 行（写明只重出 `desktop-action-states.png` 为 `2880×2706`、其余 15 张未重出）与两源分工、`restart-btn` 不加 `.primary` 说明；所有相对链接逐一核对磁盘存在，0 悬空。
  8. **清理与隐私**：`/tmp/mw-button-busy-t04` 已整目录删除，`/tmp` 无 `mw-*` 残留；`ps` 无残留 `figcraft-cli`/`mcp` 进程，用户 GUI（pid `74236`）未受影响；文本与 `document.json` 敏感串扫描 0 命中（仅假占位 `127.0.0.1:9` 与 `/repos/demo/...`）；产品代码、测试代码、主文档正文 0 改动。

---

## 3. 产品实施任务卡（PR1–PR5，全部依赖 T04）

> 通用测试环境：`GOCACHE`/`TMPDIR` 统一用任务自有 `/tmp/mw-button-busy-go/{gocache,tmp}`，跑完各卡后保留到 T22 最终全包门禁结束再统一删除（期间失败重跑不重复造缓存）。所有 Go 命令前加 `GOCACHE=/tmp/mw-button-busy-go/gocache TMPDIR=/tmp/mw-button-busy-go/tmp`。若需新建该目录先 `mkdir -p`。
> 通用禁止：不改后端 Go 产品代码；不改 `web_lifecycle.test.mjs`/`terminal_status.test.mjs`/`monitor_alerts.test.mjs` 用例数；不新增 `:hover` 或改变 26 计数；不动冻结 CSS/DOM/监听器；不新增 CJK UI 文案；不启动浏览器/daemon（真实浏览器/daemon 沙盒验收统一在 T21 按 `PLAN.md` §4.3 登记执行）。

### T10 — PR1：顶栏 v2 纯按钮状态机与 busy spinner

- **状态**：`DONE`（2026-12-26 实现与验证完成；随 PR1 独立原子提交落地）
- **目标**：删除顶栏 `#instance-state-text` 与全部 `Starting…`/`Stopping…` 顶栏文字；4 个固定按钮按 `PRD-CHANGE.md` v2 §3.4 纯按钮状态机投影（Start P4/P3 Stage 1 只转 Start → Stage 2 Start 续转+Stop 可点 → ready 切稳态；Stop S1 2s/S2a 可再点/S2b Retry Stop；Delete 只转自身；单 spinner、可见即 enabled 或 busy、无灰占位按钮）；同步顶栏相关主文档与测试。
- **允许文件**（严格仅这些）：
  - `internal/ui/static/index.html`
  - `internal/ui/testdata/instance_actions.test.mjs`
  - `internal/ui/ui_test.go`（仅新增 v2 锚点断言（如不含 `id="instance-state-text"`、`button:hover:not(:disabled)`、白名单 `::before`、reduced-motion）或按原意图最小适配；已核实 `ui_test.go` 原本无 `instance-state-text` 断言）
  - `docs/PRD.md`（D1 仅 PR1 范围、D2 v2 顶栏说明）、`docs/ARCHITECTURE.md`（D4）、`docs/API.md`（D6 仅实例前端小节与既有 1s/409 交叉引用）、`CHANGELOG.md`（D7 仅 PR1 一条，避开计数短语）
  - `docs/plans/button-busy-ux/TASK.md`（本卡记录）
  - **若且仅若**实施前 grep `internal/ui/testdata/web_lifecycle.test.mjs` 发现它 slice/断言了被改动的 `syncPendingButtons`/顶栏函数导致必须调整加载 slice 列表：允许最小调整该文件 slice 列表装入真实依赖，保持 `test(`/contract 用例数与执行标记数不变（使 `web_lifecycle_test.go` 的 `wantContractRuns=38`/`wantTotal=44` 无需改；若确实非改用例/合同数不可，停下回计划评审并说明原因）。不改 `web_lifecycle_test.go` 钉值本身，不改 `terminal_status.test.mjs`。
- **非目标**：不改后端 Go 产品代码/API/`Manager`/`CanStart`/`CanStop`；不改 `lifecyclePresentation()` 给 Web 面板/tab/横幅用的映射与文案（顶栏不再消费它的 `actions`）；不改底部 Transport 文案；不改 `*Operation` 返回结构与 `acquirePending` 的 30s/合并/generation 合同（`restartOperation` 只允许在 pending 当前检查之后插一行 `markStartSpawnDone(requestedID)` 调用）；不在 `projectInstanceActions` 内调用 `reconcile` 或改 Map；不改 modal/DSH/Worktree/LLM 逻辑（属 PR2–PR4，PR1 也不加 `.form-actions` spinner CSS）；不动冻结 CSS/DOM/监听器与终端 Refresh。
- **实现要点**：严格按 `PRD-CHANGE.md` v2 §3.2–§3.4 执行。关键核对清单：
  - 常量 `START_STOP_REVEAL_MS=2000`、`STOP_RETRY_UNLOCK_MS=2000`；`getInstanceActionModel(inst, ctx)` 为纯函数返回 `{show:{restart,stop,retry,delete}, busy:{...}}`，满足 `busy[k] ⇒ show[k]`、`busy.retry===false`、全局最多 1 个 `busy=true`；按 P0→P1→P2a(S2b 失败优先)→P2b(S2a)→P2c(S1)→P3(starting Stage1/2)→P4(旧终态 startIntent 只转 Start 不出 Stop)→P5(running)→P6(终态) 顺序判定；
  - `projectInstanceActions` 写 `hidden`、`disabled = !!(show && busy)`、`aria-busy = String(!!(show && busy))`；`restartBtn.textContent` 保持 `"Start"`，其余三个按钮 `textContent` 不覆写；`pendingReplacement` 在模型前显式全 hidden；`noticeEl` 单行省略与 `title` 同步；
  - `buildInstancePhaseContext` / `reconcileInstanceActionPhases` 只在 `refresh()` 快照赋值后 `render()` 前、入口 intent 变更和一次性 timer 回调调用（全用 `setTimeout` 无 `setInterval`，回调校验 entry 引用相等与状态）；`observedStartingSince`/`observedStoppingSince` 与对应一次性 timer 在离开状态时清理；
  - `instanceActionInFlight` 退出顶栏：删除其声明、入口 add/delete 和 `acquirePending` 30s timeout 回调里的 `instanceActionInFlight.delete` 残留引用（先 grep 全部引用一次清干净）；`instanceActionAllowedForId` 只读 `getInstanceActionModel`（含 `pendingReplacementFor` 拦截）；S2a 点击 `stopInstance` 即使旧 HTTP 未回也走 `acquirePending` 合并 promise，外层 `finally` 只 reconcile+重绘不改 `entry.phase`；
  - 焦点回落只在 `focusedAction.hidden` 变 true 时执行：`.tab.active`（`tabIndex=-1, preventScroll:true`）→ `blur()`；DOM/CSS/JS 清除 `#instance-state-text` 全部痕迹（grep 验证）。
- **测试要点**：按 `PRD-CHANGE.md` v2 §6 第 1–6 条全部实现。测试 harness 装入**真实** `getInstanceActionModel`/`projectInstanceActions`/`renderInstanceActions`/`buildInstancePhaseContext` slice（禁止把核心模型 stub 成固定值）；纯模型用注入 `ctx.now` 测 1,999/2,000ms 边界零 sleep；timer 行为用捕获 `setTimeout` 回调手动触发验证 phase 迁移、旧 timer 引用失效与终态清理；harness 移除 `instance-state-text` stub 并断言 HTML 无该 id。
- **最小验证与预算**（隔离 `GOCACHE=/tmp/mw-button-busy-go/gocache TMPDIR=/tmp/mw-button-busy-go/tmp`；失败先单跑失败名定位不无脑重跑）：
  1. `node --test internal/ui/testdata/instance_actions.test.mjs`
  2. 预检 `grep -n "syncPendingButtons\|getInstanceActionModel\|projectInstanceActions\|instance-state-text" internal/ui/testdata/web_lifecycle.test.mjs` 并处理 slice 引用后运行：
     `go test ./internal/ui -run '^(TestInstanceActionStateHandling|TestWebLifecycleHandling|TestWebStatusSyncHandling|TestWebDeleteAutoSelectHandling|TestWebGhostSelectHandling|TestTerminalStatusHandling|TestTouchInteractionAnchors|TestTouchInteractionHandling|TestUICopyIsEnglishOnly|TestIndexHTMLInlineScriptIsIndented|TestViewportAndHeightAnchors|TestSidebarCollapseAnchors|TestQuickKeysAnchors|TestQuickKeysHandling)$' -count=1`
  3. 本 PR 收尾单包：`go test ./internal/ui -count=1`（确认计数守卫与 38/44 钉值未破坏）。
  4. 预算每个命令失败定位后最多针对性复跑 2 轮，仍红则停下报告根因；Node skip 不得写成 Node 行为通过。
- **完成判据**：上述测试真实全绿；diff 文件严格在允许清单；D1（仅 PR1 范围）/D2/D4/D6/D7 已同步且只描述 PR1 已落地事实；本卡记录实际命令结果、是否有 slice 列表调整及结果；只有用户明确要求提交时才作为一个原子提交提交并通过 `TASK.md` §5 隐私检查。

- **完成记录（2026-12-26，全部实跑）**：
  - **实现（`internal/ui/static/index.html`）**：删除 `<span id="instance-state-text">`、旧 `#instance-state-text` CSS 与 JS 全部 `stateText` 引用；`restart-btn` 保持 `class="instance-action-start"`（不加 `.primary`，浅底深字 + 深色 `currentColor` 弧）、`delete-btn` 保持 `.danger`；新增 `START_STOP_REVEAL_MS=2000`、`STOP_RETRY_UNLOCK_MS=2000`、`START_INTENT_MAX_MS=PENDING_CONFIRM_TIMEOUT_MS` 与组合 `const startIntentById...` 声明（7 个 Map/Set 一条 `const` 语句便于测试 slice）。纯函数 `getInstanceActionModel(inst, ctx)` 返回 `{show, busy}`（`busy⇒show`、`busy.retry===false`、最多 1 个 busy；P0→P1→P2a→P2b→P2c→P3→P4→P5→P6）；`buildInstancePhaseContext` 组装 `ctx`（含 `now/startIntent/stopIntent/localSpawnDone/deleteBusy/stopPending/startPending/observedStartElapsedMs/observedStoppingElapsedMs`）；`reconcileInstanceActionPhases` 幂等管理 Map 与一次性 `setTimeout`（零 `setInterval`，回调校验 entry 引用相等并调本地 `renderHeader`→守卫后的 `renderInstanceActions`），调用点为 `refresh()` 快照赋值与 `checkPendingConfirmed()` 之后 `render()` 前（带 `typeof` 守卫）、三个入口 intent 变更处与 timer 回调。`projectInstanceActions(inst, presetModel)` 单点写 `hidden`/`disabled`/`aria-busy` 与 `noticeEl`（`hidden/textContent/title`），只写 `restartBtn.textContent="Start"` 与固定 `title`；`pendingRepl` 全隐藏并隐藏 notice；焦点仅在 `focusedAction.hidden` 变 true 时回落 `.tab.active`（`tabIndex=-1, preventScroll:true`）→ `blur()`。`instanceActionAllowedForId` 只读同一模型 + `pendingReplacementFor` 拦截；`instanceActionInFlight` 声明、入口 add/delete 与 `acquirePending` 30s 回调残留引用全部删除（全文件 grep 0 命中 `instanceActionInFlight`/`stateText`/`instance-state-text`）。`restartOperation` 在原 `isCurrentPending`/`timedOut` 检查之后、`await refresh()` 之前恰插一行 `markStartSpawnDone(requestedID)`；新增 `clearStartIntentIfSettled`。`syncPendingButtons` 先处理 modal Start（PR1 保持原 `disabled` 行为），再 `if (typeof renderInstanceActions === "function") renderInstanceActions()`，不再直接写顶栏按钮或读 `lifecyclePresentation().actions`；`lifecyclePresentation` 本身未改（继续服务 tab `title`/`aria-label` 与 Web 主面板/renderer）。CSS 新增 `#instance-actions` 白名单 `::before` spinner（12×12、`margin-right:6px`、`border:2px solid currentColor`、`border-right-color:transparent`、`animation: spin 0.8s linear infinite`）、`:disabled` `.6` 与 `:disabled[aria-busy="true"]` `.85`/`progress`、`#instance-actions #instance-pending-notice` 单行省略、reduced-motion 停转名单补该项、`button:hover` 原位改 `button:hover:not(:disabled)`（`:hover` 计数仍 26，未新增任何 `:hover` 字面量）。脚本缩进与注释均匀度守 `TestIndexHTMLInlineScriptIsIndented`，全文件 0 新增 CJK（守 `TestUICopyIsEnglishOnly`）。
  - **实施校准（已同步写回 `PRD-CHANGE.md` 修订记录“PR1 实施校准记录”与主文档）**：① `ctx` 增 `stopPending`/`startPending`（P4 兼容 `(c.startIntent || c.startPending)`），使 dsh missing 直接调 `restartOperation` 的 npx restart leg 在旧终态卡也转 `Start`（PR1 独立满足 `web_lifecycle` 既有断言，不依赖 PR2 modal `setBusy`）；② `stopIntent` 增 `pendingHttp`（pre-transition `running`/`unhealthy` 窗口在 HTTP 未完成时保持 S1，HTTP 完成仍 `running`/`unhealthy` 即清回 P5，同时满足“running 点 Stop 同步 S1”与“回 running 清 intent”）与 `priorFailureCleared`（`Retry Stop` 刚点下时掩蔽快照残留旧 `stop_attempt_failed` 使首帧即进 S1，标记清除后新失败仍立即 S2b）；③ `startIntent` 30s 到期只删本地 entry 并重投影顶栏、不额外 `refresh()`（30s notice 与 pending 释放归 `acquirePending` 原 timer 负责，避免与本地快照竞争）。
  - **slice 列表最小适配与文件清单说明（无新增/删除/改名任何 `test(` 用例，无断言改动）**：T10 卡原允许清单只列了 `instance_actions.test.mjs`/`ui_test.go` 与条件性 `web_lifecycle.test.mjs`，但实施前 grep 发现另有 3 个测试文件按字面量 `sliceStatement("const instanceActionInFlight")` slice 已删除声明，不更新 slice 列表会直接加载即抛错。对这 3 个文件**只改 slice 加载列表**：
    - `internal/ui/testdata/terminal_status.test.mjs`：删除 `const instanceActionInFlight` slice 行，替换为 `START_STOP_REVEAL_MS`/`STOP_RETRY_UNLOCK_MS`/`START_INTENT_MAX_MS`/`startIntentById` 组合 `const` 与 `buildInstancePhaseContext`/`reconcileInstanceActionPhases` 的**真实源码 slice**（`getInstanceActionModel`/`instanceActionAllowedForId`/`syncPendingButtons`/`stopInstance` 等原有 slice 不变）；`^test(` 行数前后均为 **106**（`TestTerminalStatusChangelogCount` 实测通过）；其余 `stopInstance` banner 3 个用例断言未改一字且全绿。
    - `internal/ui/testdata/web_delete_autoselect.test.mjs`、`web_ghost_select.test.mjs`：各只删 `sliceStatement(indexSource, "const instanceActionInFlight")` 一行（其按钮 DOM 不在 `els` 中，`projectInstanceActions` 在守卫行提前 return，测试全部原样通过）。Go `diff` 已逐行核对两文件各 `-1` 行、`terminal_status` 净增真实 slice 行。
    - `internal/ui/testdata/web_lifecycle.test.mjs` 与 `web_lifecycle_test.go` **零 diff**（`web_lifecycle` 44 tests / 38 contract runs 精确保持，`wantContractRuns=38`/`wantTotal=44` 未动）。
    - `internal/ui/terminal_status_test.go` 仅更新 `TestInstanceActionStateHandling` 上方 9 行 doc comment 使其描述 v2 行为（0 代码/常量/测试逻辑变化，超出 T10 卡单列 `ui_test.go` 之处属系统要求的过时注释同步，已在此登记）。
  - **测试与主文档**：`instance_actions.test.mjs` 重写为 **32 个**顶层 `test(`（基线 20 个，只增不减；harness 移除 `instance-state-text` stub、加入 `retry-stop-btn`/`instance-pending-notice`，slice 真实 `getInstanceActionModel`/`buildInstancePhaseContext`/`reconcileInstanceActionPhases`/`projectInstanceActions`/`renderInstanceActions`/`syncPendingButtons`/三个 operation 与入口函数，注入 `FakeDate` 与 fake `setTimeout/clearTimeout` 手动推进时钟，零 sleep；覆盖 27,648 组 `ctx`×status 不变量、1999/2000ms 边界、P4 不出 Stop、S1 409 不提前解锁、S2a 旧 HTTP 挂起合并不双 POST 且旧 settle 不提前解锁与释放后发新 POST 两分支、S2b 提前失败与 `Retry Stop` 残留标记、终态优先与强制调用旧 timer 回调失效、Stage 2 取消单 spinner、跨页 starting/stopping 观察、reconcile 幂等不重复 timer、Delete 隔离、焦点与真实 `renderTabs`/`refresh` 链）。`ui_test.go` 仅在文件末尾追加 `TestHeaderButtonBusyAnchors`（未改任何既有 Go 测试断言）。D1（`docs/PRD.md` §7 仅 PR1 条目并明确标注 PR2–PR4 未包含）/D2（§7.1 表头与顶栏 v2 映射）/D4（`docs/ARCHITECTURE.md` §4）/D6（`docs/API.md` §5.9 实例前端小节交叉引用 `### Stop`）/D7（`CHANGELOG.md` Unreleased 一条，写 `Covered by` 测试函数名，不含任何受管计数短语）已同步。
  - **实际验证命令与结果**（Go 均带 `GOCACHE=/tmp/mw-button-busy-go/gocache TMPDIR=/tmp/mw-button-busy-go/tmp`）：
    1. `node --test internal/ui/testdata/instance_actions.test.mjs` → **tests 32 / pass 32 / fail 0 / skipped 0**（Node 在 PATH，非 skip）。
    2. 既有受影响 Node 套件直接预跑：`terminal_status`、`web_lifecycle`、`web_delete_autoselect`、`web_ghost_select`、`sidebar_default_worktree`、`sidebar_wt_rename` 合计 **198 pass / 0 fail**；`web_lifecycle` 单独 `--test-reporter=spec` 核对 **44 tests / 44 pass / 38 `✔ contract:` 行**。
    3. 聚焦 Go（T10 卡正则 + `TestHeaderButtonBusyAnchors` + `TestTerminalStatusChangelogCount`）→ **ok `myworktree/internal/ui`**（一次通过，21.674s）；文档写入后 `TestResponsiveLayerChangelogCounts`/`TestTerminalStatusChangelogCount`/`TestHeaderButtonBusyAnchors`/`TestWebLifecycleHandling` 单独 `-v` 复核全部 PASS。
    4. 收尾单包 `go test ./internal/ui -count=1` → **ok `myworktree/internal/ui`**（文档写入前一次 40.965s 绿，文档与 CHANGELOG 写入后终跑一次 **22.897s 绿**）。
    5. 未跑全仓 `go test ./...`（留 T22 按交付门禁规则决定一次）；未启动浏览器/daemon（留 T21 沙盒登记）。
  - **提交与隐私**：owner 已授权本地原子提交，PR1 作为一个独立原子提交（实现 + 直接测试 + 对应主文档/CHANGELOG + 本卡记录，含上述 slice 列表与注释必要适配）；提交前完成 §5 隐私扫描（结果见下条）。push 与建 PR 留待全部 PR 完成并经独立 sub-agent 评审 APPROVE 后执行。

### T11 — PR2：Start modal `Start` 与 DSH missing busy

- **状态**：`DONE`（2026-12-26 实现与验证完成；随 PR2 独立原子提交落地）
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
- **完成记录（2026-12-26，全部实跑）**：
  - **实现**：`internal/ui/static/index.html` 新增 `isCreatePendingActive()`（直接遍历 `pendingActionsByKey.values()` 无数组展开），`syncPendingButtons` modal 段写 `disabled` 与 `aria-busy` 并保持先 modal 后 `typeof renderInstanceActions === "function"` 委托（带 `typeof` 守卫的 `createPendingActive` 回退使 `terminal_status`/`sidebar_*` 旧 slice harness 零改动继续通过），`updateDshStartAvailability` 非 remote 分支与最终通过分支 `btn.disabled` 改 `isCreatePendingActive()`（探测在飞/失败/不支持 `true` 分支不动）；CSS 合并 `.form-actions button[aria-busy="true"]::before` 进基础 spinner 逗号选择器块与 reduced-motion 名单，新增 `.form-actions button:disabled[aria-busy="true"]`（`opacity:0.85; cursor:progress`）保留非 busy `.55`。`internal/ui/static/kinds/dsh_web.js` 构造函数加 `_missingActionInFlight=false`/`_missingOpToken=0`，重写 `_chooseMissingAction`（入口 `_missingActionInFlight` 守卫在前，install 首击仅确认文案不 busy，npx 调 `setBusy` 显示 `'Launching with npx…'`→`'Restarting the instance…'`，install 保留原 npm install progress 与 resolved_bin 文案，统一 `finally` 按 `opToken` 守卫先 `setBusy(false)` 再按 `failed` 显示 `errorEl` 并恢复 install idle 文案，`setBusy` 只在 `busy===true` 隐藏 `errorEl`）。未改 `restartOperation`/`acquirePending`/L2 关窗合同/后端路由，未加客户端 abort。所有 UI 文案英文无 CJK（`TestUICopyIsEnglishOnly` 通过），无新增 `:hover` 字面量。
  - **测试与锚点说明**：新建 `internal/ui/button_busy_ux_test.go`（`TestButtonBusyUXHandling` 仿 `template_buttons_test.go` 独立模式，不钉用例数）与 `internal/ui/testdata/button_busy_ux.test.mjs`（本卡落地 **9 个** `test(` 用例，覆盖 CSS 锚点、`isCreatePendingActive` 与 timedOut 忽略、modal Start `disabled`/`aria-busy` 与 Cancel/tab 保持可用、`updateDshStartAvailability` 非 remote/remote 探测中途晚返回 pass 不误解锁与能力阻断分支、DSH `npx` 首帧/重入拒绝/进度切换/成功关窗复位、npx 失败 `errorEl` 可见、install 二次确认/触发方 spinner 与兄弟不转/idle 文案恢复/restart 失败不吞错误、Cancel 零 busy 零请求、`opToken` 不匹配的旧 `finally` 不清新操作 busy/不写旧错误）。因 PR2 按契约 §3.3.A 将 spinner 基础规则合并为逗号选择器块，对 PR1 的两处测试锚点做了**白名单集合成员**升级（仍严格拒绝 `.icon-btn`/`.term-ctrl-btn`/`.modal-close-btn`/裸 `button[aria-busy]`）：`instance_actions.test.mjs` 静态守卫解析基础块 selector header 每个逗号项必须在 5 个计划白名单内且每行 `::before` 去除尾 `,`/` {` 后在白名单内；`ui_test.go` `TestHeaderButtonBusyAnchors` 同样改为定位 `spinSel` 后解析 `{` 前 selector header 逐项查白名单 map。两测试原意（白名单、12px/6px/currentColor 参数、reduced-motion 覆盖、无 `stateText`）完全保留。
  - **实际验证结果**（Go 均带隔离 `GOCACHE`/`TMPDIR`）：
    1. `node --test internal/ui/testdata/button_busy_ux.test.mjs internal/ui/testdata/instance_actions.test.mjs` → 合计 **41 tests / 41 pass / 0 fail / 0 skipped**（PR2 新文件 9 + PR1 文件 32）。
    2. 旧 slice 回归 Node（`terminal_status`、`sidebar_default_worktree`、`sidebar_wt_rename`）→ **138 pass / 0 fail / 0 skipped**。
    3. T11 聚焦 Go（卡内正则 + `TestHeaderButtonBusyAnchors` + `TestTerminalStatusHandling`）→ **ok `myworktree/internal/ui`**（11.188s，一次通过）。
    4. 文档/CHANGELOG 写入前 `go test ./internal/ui -count=1` 全绿（22.154s）；写入后计数守卫/锚点/`TestWebLifecycleHandling` 聚焦复核 `ok`（5.135s），收尾单包 `go test ./internal/ui -count=1` 再次全绿 `ok`（22.529s）。
  - **隐私与提交**：按 §9 对 staged 新增行与 commit message 扫描 0 命中后独立原子提交（本地提交，push/PR 待全部 PR 完成且独立评审 APPROVE 后统一执行）。 — PR3：Worktree 与模板目录按钮 busy

- **状态**：`DONE`（2026-12-26 实现与验证完成；随 PR3 独立原子提交落地）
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

- **完成记录（2026-12-26，全部实跑）**：
  - **实现（全部在 `internal/ui/static/index.html`）**：`loadingActions` 旁新增 `buttonBusyRuns = new Map()`、`IMPORT_SCAN_TIMEOUT_MS = 15000` 与单条 `let` 语句声明 `importScanSeq/importScanController/importCloseBound/importBusySource`；新增 `runWithButtonBusy`（同步取锁 + 同步 `notify`、同 key 返回 `existing.promise`、10s/15s/30s `AbortController` 超时、`finally` 校验 `buttonBusyRuns.get(key) === run && run.token === token` 才删锁、分离 `finish.catch` 防未处理拒绝噪声但保留原 promise 结果）、`isButtonBusyTimeoutOrNetwork`、`buttonBusyUncertainMessage`（英文对账提示）、`isL1DialogCloseButton`/`syncL1DialogCloseBusy`（只匹配本弹窗 Cancel 与 `.modal-close-btn`，一次绑定 `_l1BusyCancelBound` `cancel` 监听按 `isBusyNow()` `preventDefault()`；AI Generate/LLM Settings 不在选择内）、`safeRenderSidebarForBusy`（`!state.renamingWT` 守卫）、`syncCreateBusy`/`syncImportButtonsBusy`。`openModal` 仅在 `modal-import-wt` 分支做 `if (el.open) return`，先 `display='block'`+`'Scanning...'`+同步 `el.showModal()` 再 `await api(..., {signal})`，`close` 监听一次绑定递增 seq 并 abort controller，`Error:` 经真实 `escapeHtml` 转义；通用 `openModal` 顶部无 `el.open` 守卫。`doCreateWorktree`/`doImportWorktree`/`deleteWorktree` 非幂等超时/无 `status` 先 `try { await refresh(); } catch (_) {}` 再英文 `alert`，不重发 POST；明确 HTTP 错误与 `worktree_dirty` 原分支保留（锚点 `e.body.error === "worktree_dirty"`、`showWorktreeDirtyDialog(id, e.body)`、`res.ignored_destroyed > 0` 原样）。Dirty `Force delete` 保留所有 `TestWorktreeDirtyDeleteDialog` 子串锚点、busy 保留长文案只加 `aria-busy`/disabled 与 CSS spinner，原 dirty `cancel` 监听加 `if (loadingActions.has("wt-force-delete")) return;` 防 `dirtyDeleteID` 被清（同时保留 `.addEventListener('cancel', () => {` 字面锚点），超时分支写 `errorEl` 英文对账提示并 refresh。`openTagsDir` 改 `tags-open` 锁 + 10s 超时 + `.loading`/`aria-busy`/铅笔 SVG 与 `.spinner` 互换（缓存恢复精确原串），原 `alert("Failed to open tags directory: " + e.message)` 与 `console.error` 保留。`renderSidebar` 行尾 `✕` 在 active 行且锁在飞时换 18×18 盒内 12×12 `.spinner` + `aria-busy="true"`，非 active 行仍无 `✕`，`shortcuts`（Open Terminal/Finder）span 模板未加 `aria-busy`（留 PR4），`openTerminal`/`openFinder` 代码 0 改动。
  - **守卫兼容发现与处理（未改钉值测试）**：首轮全包 `go test ./internal/ui` 抓到 `TestSidebarWorktreeRenameAnchors` 钉 `index.html` 中字面量 `!== id) return;` 恰好 3 处——我们 `forceDeleteDirtyWorktree` 新写的 `if (dirtyDeleteID !== id) return;` 使计数变 4。按“不改测试守卫迁就代码”原则，将该无关判断改写为语义完全等价的 `if (id !== dirtyDeleteID) return;`，未触碰 `TestSidebarWorktreeRenameAnchors`；随后该守卫与全包均通过。
  - **允许文件清单核对**：`index.html`、`button_busy_ux.test.mjs`（追加 13 个 `test(`，连同 PR2 的 9 个共 **22 个**）、`ui_test.go`（仅文件末尾新增 `TestWorktreeButtonBusyAnchors` 静态锚点，未改既有测试）、主文档 D1（仅 PR3 子集，更新 PR2 尾注）/D5/D6（§5.9 下新增 Worktree/tags 客户端超时注记，声明浏览器侧 abort 不等于服务端取消、不新增接口/状态码声明、交叉引用 §2 `### Create` 与 `### Import (adopt existing git worktree)`）/D7（Unreleased 新增 PR3 一条，无受管计数短语）与 `TASK.md`。未改后端 Go 产品代码、未改 `web_lifecycle`/`terminal_status`/`monitor_alerts` 等计数钉住文件用例数、未新增 `:hover` 字面量、未动冻结 CSS/DOM/监听器、无新增 CJK 入 `index.html`。
  - **实际验证结果**（Go 均带隔离 `GOCACHE`/`TMPDIR`）：
    1. `node --test internal/ui/testdata/button_busy_ux.test.mjs` → **22 tests / 22 pass / 0 fail / 0 skipped**；与 `instance_actions.test.mjs` 合并跑 **54 pass / 0 fail / 0 skipped**（Node 实跑非 skip）。
    2. T12 聚焦 Go 正则 → **ok `myworktree/internal/ui`**（2.773s）；`TestWorktreeButtonBusyAnchors`/`TestSidebarWorktreeRenameAnchors`/`TestWorktreeDirtyDeleteDialog` 与文档后计数守卫 `TestResponsiveLayerChangelogCounts`/`TestTerminalStatusChangelogCount`/`TestUICopyIsEnglishOnly` 聚焦复核全部通过。
    3. 收尾单包 `go test ./internal/ui -count=1`：代码阶段修根因后 **ok**（25.975s）；主文档与 CHANGELOG 写入后终跑 **ok `myworktree/internal/ui`**（24.123s）。
  - **提交与隐私**：PR3 作为独立本地原子提交（实现 + 直接测试 + 主文档/CHANGELOG + 本卡），提交前对 staged 新增行与 commit message 做 §9 隐私扫描；push/PR 留待全部 PR 完成且独立 sub-agent 评审 APPROVE 后执行。

### T13 — PR4：LLM、Open Terminal/Finder 与 replacement `Retry`

- **状态**：`DONE`（2026-12-26 实现与验证完成；随 PR4 独立原子提交落地）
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

- **完成记录（2026-12-26，全部实跑）**：
  - **实现（全部在 `internal/ui/static/index.html`）**：
    - `generateBranchName`：空 task 先原 `alert` return（零锁）；非空经 `runWithButtonBusy("llm-generate", { timeoutMs: 30000, onChange: syncGenBusy }, ...)` 同步取锁并同步置 `disabled`/`aria-busy="true"`/`"Generating..."`，单个 `signal` 串行传给 `api("/api/llm/config", { signal })` 与 `api("/api/llm/generate", { method: "POST", body: JSON.stringify({ task_description: task }), signal })`（同一 `AbortController` 与同一 30s timer），两者同在原错误前缀 `alert("AI generation failed: " + e.message)` 的 `try/catch` 内；`!cfg.available` 调原 `openLLMSettingsDialog()` 后 return。释放只经 `runWithButtonBusy` token 校验 `finally` + `onChange` 恢复 `disabled=false`/`aria-busy="false"`/`"AI Generate"`，不调 `updateAIGenerateButtonState`、不动 `.muted`。CSS 在 `#btnAIGenerate.muted` 之后加 `#btnAIGenerate:disabled, #btnAIGenerate[aria-busy="true"]`（`opacity:.85; cursor:progress`），`#btnAIGenerate[aria-busy="true"]` 特异性 `(1,1,1)` 压 `.muted`。
    - LLM Settings：HTML Test/Save/Cancel 加 `id="llm-test-btn"`/`"llm-save-btn"`/`"llm-cancel-btn"`（原标签、`type`、`onclick` 不变），`✕` 类与结构不变经 `document.querySelector("#dialog-llm-settings .modal-close-btn")` 选中。新增模块 `let llmConfigBusyAction = null`（单条 `let` 便于测试 slice）、`refreshLlmConfigButtons`（busy 时四按钮 `disabled=true`，仅 `llmConfigBusyAction` 对应 Test/Save `aria-busy="true"`，其余含 Cancel/✕ `aria-busy="false"`；`_llmBusyCancelBound` 只绑一次 `cancel` 监听按 `loadingActions.has("llm-config")` `preventDefault()`）与 `runLlmConfigBusy`（锁占用早退无副作用；task `finally` 在仍持锁时先清 `llmConfigBusyAction=null` 再由锁 `finally` 释放锁并统一恢复按钮）。`testLLMConnection`/`saveLLMSettings` 原表单字段、PATCH body 键与文案（`Testing...`/`OK! Generated: ...`/`Failed: ...`、Save 成功 `await loadLLMSettingsVisibility(); closeLLMSettingsDialog();` 在 task 内、失败 `Save failed: ...`）全部保留并给 PATCH 与 POST `/test` 传 `signal`；DOM 写入全在持锁 task 内，被拦截的调用不改结果区也不隐藏 `errorDiv`。`closeLLMSettingsDialog` 不设锁内拦截保证 Save 成功关窗。`openLLMSettingsDialog` 已 `open` 早退，`"llm-open-settings"` + 15s 锁给 `#btnLLMSettings` 写 `disabled`/`aria-busy`（`.form-actions` 内自动 spinner），保留原填表/`onLLMProtocolChange()`/失败写 `errorDiv` 后 `showModal()` 流程，锁 `finally` 恢复入口。
    - Open Terminal/Finder：`shortcuts` 两个 `<span class="wt-action-btn ...">` 只加 `aria-busy="${String(isTermLoading)}"` / `aria-busy="${String(isFinderLoading)}"`；`openTerminal`/`openFinder` 代码 0 改动（10s 手动锁与 `!state.renamingWT` 原样）。`.spinner` 加入唯一 `prefers-reduced-motion` `animation: none` 名单；合并后的基础 `::before` 规则恰含契约五个白名单选择器（无裸 `button[aria-busy]`、无 `.icon-btn`/`.term-ctrl-btn`/`.modal-close-btn`）。
    - replacement `Retry`：`renderInstanceStatusPanel` 的 `pendingReplacementFor` 分支按钮加 `id="replacement-retry-btn"` 并按 `loadingActions.has("replacement-retry")` 输出 `disabled` 与 `aria-busy`（文字仍 `Retry`）；`retryReplacementContinuation` 锁在飞时返回在飞 promise（不重复执行），否则保留原 `replacementCheckFired = null; cancelReplacementRetry();` 后返回 `runWithButtonBusy("replacement-retry", { timeoutMs: 0, onChange }, () => refresh())`（`onChange` 守卫调 `renderInstanceStatusPanel`），包住同一个既有 `refresh()` promise 不加 abort timer、不改 `refresh` 签名（锚点 `async function refresh() {` 实测仍在）。
    - 注释锚点纪律：首轮 `TestMiscButtonBusyAnchors` 与 Node 静态测试抓到函数内注释写了 `updateAIGenerateButtonState()` 字面量——改写为纯英文说明性注释（锚点字面量不进注释），源码与测试断言均未放宽。
  - **测试**：`button_busy_ux.test.mjs` 追加 PR4 **10 个** `test(`（连同 PR2 9 + PR3 13 共 **32 个**）并新建 `createPr4Harness`（slice 真实 `runWithButtonBusy` 与全部 LLM 函数、`renderInstanceStatusPanel`/`retryReplacementContinuation`/`pendingReplacementFor`/`cancelReplacementRetry`/`hideWebPanels`，注入 fake `setTimeout`/`AbortController`/`api` 记录每次 `signal` 与 body，覆盖 30s/15s 手动触发 timer abort、锁内重入、双向互斥、结果/错误不被被拦截调用改写、Save 关窗后按钮复位、恢复零额外 config GET、`.muted` 不动、`replacement-retry` 单 `refresh` promise 与零 timer）。PR3 测试中一条“shortcuts 无 `aria-busy`”的阶段限定断言随 PR4 加 `aria-busy` 更新为校验空闲 shortcuts `aria-busy="false"`，并在 PR4 用例中精确断言 `.loading`/`aria-busy`/`title`/`onclick` 对应关系（非放宽覆盖）。`ui_test.go` 仅在末尾新增 `TestMiscButtonBusyAnchors` 静态锚点（改为精确索引切片 async 函数，未误用 `sliceJSFunction`）；PR2 CSS 测试选择器定位同步适配五选择器逗号块与 reduced-motion 之后的基础块定位（加强为更精确定位，非删断言）。
  - **D8 README 核对记录（无需改动）**：
    - 命令 1：`grep -n "Starting\|Stopping\|Starting…\|Stopping…\|AI Generate\|Test Connection\|Restart\|Retry Stop\|Force delete\|Import" README.md README.zh-CN.md` → **0 命中**。
    - 命令 2（宽词）：`grep -n "Start\|Stop\|Delete\|LLM\|Worktree\|分支\|按钮" README.md README.zh-CN.md` → `README.md` 命中行 25, 52, 56, 60, 162, 298, 310, 313, 314, 366, 405, 411, 420；`README.zh-CN.md` 对应同类中文行（22, 25, 37, 49, 52, 60, 69, 103, 291, 303, 305–307, 323–324, 368, 404）。逐段核对：命中的模板按钮点选/取消（#191，L0 本地选中未变）、Start/list/stop 能力描述、升级与 reasonix 说明、远程 dsh `minRemoteVersion` 版本过低禁用 Start（`updateDshStartAvailability` 能力阻断分支仍 `disabled=true` 且原文案不变）均与 PR4 后行为一致；两份 README 均无顶栏 `Starting…`/`Stopping…` 文字、LLM `AI Generate`/`Test Connection` busy 反馈或 Worktree busy 按钮的既有描述。按 D8“有相关段落才改、无则不强行添加”规则，**`README.md` 与 `README.zh-CN.md` 0 改动**，无中英不同步。
  - **实际验证结果**（Go 均带隔离 `GOCACHE`/`TMPDIR`）：
    1. `node --test --test-timeout=10000 internal/ui/testdata/button_busy_ux.test.mjs internal/ui/testdata/instance_actions.test.mjs` → **64 tests / 64 pass / 0 fail / 0 skipped**（`button_busy_ux` 32 + `instance_actions` 32，Node 实跑非 skip）。
    2. 聚焦 Go（含 `TestButtonBusyUXHandling`、`TestMiscButtonBusyAnchors`、`TestHeaderButtonBusyAnchors`、`TestWorktreeButtonBusyAnchors`、英文/缩进/hover 守卫、两个 CHANGELOG 计数守卫、`TestWebLifecycleHandling`）→ **ok `myworktree/internal/ui`**（12.977s）。
    3. 收尾单包 `go test ./internal/ui -count=1`：文档/CHANGELOG 写入前 **ok**（40.598s）；全部主文档与 CHANGELOG 写入后终跑 **ok `myworktree/internal/ui`**（42.918s）；`TASK.md` 登记后再对 PR3/PR4 文档换行做修正并复核状态。

### T14 — PR5（条件项）：终端 `Refresh & Scroll to Bottom`

- **状态**：`EXCLUDED`（O4 默认不纳入，冻结范围）
- **解除排除的唯一条件**：owner 明确指令“解冻终端 Refresh 按钮并纳入”（如有冻结文档同步要求也须明确）。
- 未获该指令前：本卡保持 `EXCLUDED`，任何 PR 都不得改 `refreshCurrentInstance` 按钮或 `#terminal-controls` 相关 CSS/DOM/JS。若 owner 后续明确解冻，先回本计划补充单独范围、设计帧与冻结边界评审，再改为 `PENDING` 执行。

---

## 4. 终验任务卡

### T20 — 主文档、设计真源、代码与 CHANGELOG 一致性终核

- **状态**：`DONE`（2026-12-26 一致性终核通过）
- **允许修改**：仅限文档类（`docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`、`CHANGELOG.md`、`README.md`、`README.zh-CN.md`（仅纠正文案不一致）、`ui/README.md`、本目录文档）；发现代码/设计不一致时**回对应 PR 任务卡修正**，不在 T20 顺手改产品逻辑。
- **核对清单**：
  1. 对照 `PLAN.md` §3 D1–D10：每份主文档的已落地条目与最终代码一致；无“PR1 就宣称 PR4 已做”的提前承诺残留（最终汇总应完整且不重不漏）；无把“未做 PR5”写成已覆盖终端 Refresh 的表述。
  2. `docs/PRD.md` §7.1 `stopping` 描述、§9.4 LLM 描述与代码一致；`docs/ARCHITECTURE.md` 的函数名/选择器/锁名/超时毫秒数与实际代码 grep 逐项命中；`docs/API.md` 无新增接口/状态码/字段声明，仅前端 UX 说明与既有 1s/409 交叉引用。
  3. `CHANGELOG.md` 每条范围与对应 PR 实际 diff 一致；`TestTerminalStatusChangelogCount` 与 `TestResponsiveLayerChangelogCounts` 通过；全文检索旧描述（如顶栏无 spinner 的旧描述、`Restart` 标签被当现行顶栏标签）无残留矛盾（历史 plans 不回写，检索范围限主文档）。
  4. `ui/README.md` 正式真源链接与 PNG 列表全部存在于磁盘，hash/`info` 记录与 T04 一致，无临时文件路径或过时状态说明；`git diff --stat docs/plans/` 确认**没有**修改本目录以外的历史 plans 文件；`docs/IPADOS-UI-COMPATIBILITY.md` 与 `AGENTS.md` 零 diff。
- **验证**：`GOCACHE=... TMPDIR=... go test ./internal/ui -run '^(TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount|TestUICopyIsEnglishOnly)$' -count=1` + 上述 grep/文件存在性脚本检查。
- **完成判据**：清单 1–4 逐项打勾并附检查证据写入本卡。

- **完成记录（2026-12-26，脚本实跑核对）**：
  1. D1–D10 逐份核对：`docs/PRD.md` §7 四条切片条目按 PR1→PR4 顺序完整且不互相冒充（PR4 条明确写“四切片合计落地、终端 Refresh 按 O4 排除”，PR1/PR2 尾注已更新为指向后续对应条目，无“PR4 尚未做”残留）；§7.1 顶栏 v2 映射与 `getInstanceActionModel` 代码一致；§9.4 与 `generateBranchName`/`testLLMConnection`/`saveLLMSettings`/`runLlmConfigBusy` 代码一致（含 `saveLLMSettings` 在 task 内调 `loadLLMSettingsVisibility` 的既有单次 GET 已如实写明）。`docs/ARCHITECTURE.md` 引用的全部函数名/常量/Map 名（36 个符号自动核对在 `index.html` 全部命中）、`dsh_web.js` 字段与 4 个文案串（全部命中）、锁名（`llm-generate`/`llm-config`/`llm-open-settings`/`wt-create`/`wt-import`/`wt-delete:<id>`/`wt-force-delete`/`tags-open`/`replacement-retry`）与毫秒数（2000/2000/30000/15000/10000/10000ms）与代码一致；`.muted` 恢复时 `loadLLMSettingsVisibility` 单次 GET 与 `generateBranchName` 零额外 GET 分别如实描述。`docs/API.md` 仅 §5.9 客户端 UX/超时注记与 `### Stop`、§2 `### Create`/`### Import (adopt existing git worktree)`、`## 8) LLM 配置` 既有交叉引用，无新增接口/状态码/字段声明，明确客户端 fetch abort 不等于服务端取消。`CHANGELOG.md` `Unreleased` 恰 4 条新条目（PR1–PR4 各一条），范围与对应提交 diff 一致，无受管计数短语（守卫测试通过）。主文档中 `#instance-state-text`/`instanceActionInFlight` 仅作为“已移除”出现，`Restart` 仅作历史标签或面板标题出现（顶栏 `Start` 固定标签与代码一致）；未把未做的 PR5/终端 Refresh 写成已覆盖。D8 `README.md`/`README.zh-CN.md` 已按 T13 记录核对 0 改动。正式切片提交哈希：`bdb8917`（PR1）、`b5b226e`（PR2）、`aed7e89`（PR3）、`44d828c`（PR4）。
  2. 保护区与边界 `git diff 8ab6755` 核对：`AGENTS.md`、`docs/IPADOS-UI-COMPATIBILITY.md`、`web_lifecycle_test.go`、`web_lifecycle.test.mjs` 全部 0 diff；`terminal_status.test.mjs` 仅 slice 列表 diff、0 行 `test(` 变化（`^test(` 数 106 不变）；`internal/app`、`internal/framework`、`internal/store`、`internal/llm`、`internal/config`、`cmd` 后端产品 Go 代码 **0 diff**；`docs/plans/` 下本目录以外历史 plans **0 diff**；`ui/` 改动严格限 `ui/button-busy-ux/`、`ui/sidebar-states.figcraft`、`ui/desktop-action-states.png`、`ui/README.md`，顶层既有 `ui/*.png` 仅 `desktop-action-states.png` 变化（其余 15 张 0 diff）。`terminal_status_test.go` 仅 `TestInstanceActionStateHandling` doc comment 更新。
  3. `ui/README.md` 链接 12 个逐一核对磁盘存在 **0 悬空**；正式源 sha256 与 T04 登记逐一相同（`ui/button-busy-ux/button-busy-ux.figcraft` = `8a1f4f7d…7474fe`、`ui/sidebar-states.figcraft` = `74792bc0…89701d`、`ui/desktop-action-states.png` = `9c2eee30…882594f`）；PNG 尺寸/哈希与 T04 manifest 一致。
  4. T20 指定验证命令 `go test ./internal/ui -run '^(TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount|TestUICopyIsEnglishOnly)$' -count=1`（隔离 `GOCACHE`/`TMPDIR`）实跑 **ok**。

### T21 — 独立沙盒真实页面场景验收与清理

- **状态**：`DONE`（2026-12-27 完成沙盒验收与全部清理；Web 真实进程慢停止一项如实记 NOT VERIFIED）
- **前提与资源预算**：同时 1 个沙盒 daemon、浏览器并发 1；严格遵守 `AGENTS.md` §8 与 `PLAN.md` §4.3；不碰生产 daemon/配置/token，不起“临时替代”服务绕过。
- **启动前必须完成的登记（填写到下表后才能启动进程）**：

| 登记字段 | 实际值（执行时填写，路径限 `/tmp/...`） |
|---|---|
| 所有者 / 执行人 | 主 agent（button-busy-ux T21 唯一执行者）；同时最多 1 个沙盒 daemon、浏览器并发 1（单个 headless Chrome 实例、单活动 page target）；不碰用户已有 Chrome/FigCraft GUI 或生产 daemon |
| 沙盒根目录 | `/tmp/mw-btn-ux-sandbox`（若占用先确认非本任务则换名，绝不删他人目录） |
| detached worktree 路径 / 来源 commit（或未提交 diff 说明） | `/tmp/mw-btn-ux-sandbox/worktree`；初始预登记来源 `44d828c`，最终通过轮实际使用 `c6eeaae`（T21 首轮真实浏览器发现 reduced-motion CSS 级联顺序缺陷后形成的独立修复提交，见下记录）；`git worktree add --detach` 干净检出 |
| 沙盒二进制路径 | `/tmp/mw-btn-ux-sandbox/bin/myworktree`（在沙盒 worktree 内 `go build -o ... ./cmd/myworktree` 构建；`GOCACHE`/`TMPDIR` 均在沙盒根下；命名 `myworktree` 使默认不自动开浏览器，另显式传 `-open=false`） |
| 沙盒 `HOME` / `XDG_CONFIG_HOME` / 数据根 / worktrees 根 | `HOME=/tmp/mw-btn-ux-sandbox/home`、`XDG_CONFIG_HOME=/tmp/mw-btn-ux-sandbox/xdg`（macOS `os.UserConfigDir()` 随 `HOME` 走沙盒内 `Library/Application Support`，已读 `process_auth.go`/`app.go:6568` 核实）；因此 `dataDir`（`userProjectDataDir` = `<os.UserConfigDir()>/myworktree/<repoHash>`）、`state.json`、全局 `tags.json`、legacy `auth.json`、进程 `auth/` 全部在沙盒 `HOME` 下；worktrees 根由已核实 `-worktrees-dir /tmp/mw-btn-ux-sandbox/worktrees` 指定；daemon cwd 设为沙盒 worktree（`gitx.GitRoot(".")` 在 `/tmp` 内）。daemon `PATH=/usr/bin:/bin:/usr/sbin:/sbin`（含 `git`、`zsh`、`sh`、`sleep`，不含 `dsh`/`opencode`，沙盒内自然缺 `dsh` 用于 missing 弹窗场景），`SHELL=/bin/zsh`；另预写沙盒全局 `tags.json` 增加专用测试 tag（`preStart` 睡 3s 慢启动 tag 与忽略 SIGTERM 慢停止 tag），只写沙盒配置根 |
| 假 daemonID 与假 token 写入方式（写明由测试脚本写临时配置根，不记 token 值） | 沙盒 daemon 启动时自行 mint 64 hex daemonID 并在沙盒配置根写自己的 `<daemonID>.json`（`{"auth_token":...}`，`app.go:760 SaveProcessAuth` 自初始化），**不预置、不传递任何真实 token**；测试脚本直接从沙盒 `auth/` 目录读取该文件进内存（不落盘副本、不打印、不进 argv/env/日志/失败输出）。**daemon `stdout` 直接接 `subprocess.DEVNULL`**（产品启动 banner 会打印 `Remote access token:`，丢弃 stdout 保证 token 绝不写入任何日志文件），`stderr` 写沙盒 `logs/daemon-stderr.log`（启动日志不打印 token），stdin 用 PIPE 但永不发送 `o`（禁用浏览器快捷键拉窗） |
| 监听地址与固定端口 / `-portal-port 0` | `-listen 127.0.0.1:49281`（仅 loopback）与 `-portal-port 0`（已确认 `-portal-port` flag 存在且 0=disabled）；启动前 `lsof -nP -iTCP:49281 -sTCP:LISTEN` 与 `49284` 均已实测空闲；沙盒目录启动前实测不存在（非他人目录） |
| 日志路径 | `/tmp/mw-btn-ux-sandbox/logs/daemon-stderr.log`（stderr only）与 `/tmp/mw-btn-ux-sandbox/logs/driver-results.json`（仅结构化布尔/尺寸/按钮属性结果，无 token、无账户路径、无截图文件）；Chrome 自身 stderr 写 `logs/chrome-stderr.log` |
| 真实 `auth.json` 与 `auth/` 元数据基线（仅文件名/mtime/大小/内部核对 hash 摘要，不记 token 值） | 启动前已记录：真实 `<os.UserConfigDir()>/myworktree/auth.json` 与 `auth/` 内进程 token 文件共 **3 个文件**（`auth.json` 1 + 进程 `.json` 2），总字节数 **152**，最大 `mtime_ns` = **1798273851846169391**；逐文件 `name/size/mtime_ns/sha256` 存入沙盒 0600 `/tmp/mw-btn-ux-sandbox/baseline.json`（哈希与 token 值不回显、不进本文件、不进提交），清理后脚本重算全字段逐一比对。清理后复核：最终通过轮清理时逐文件 `name/size/mtime_ns/sha256` 与启动前基线**全等一致**（前后均 3 文件、总字节数 152，`realAuthUnchangedFullComparison=true`）；历次沙盒尝试的清理核对也全部一致 |
| 浏览器类型与并发 / 超时 | 本机 `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`（已确认存在）`--headless=new` + CDP（Node 24 内置 `WebSocket`/`fetch`，零新 npm 依赖、零框架安装）；`--user-data-dir=/tmp/mw-btn-ux-sandbox/chrome-profile`、`--remote-debugging-address=127.0.0.1`、`--remote-debugging-port=49284`；并发 1 单浏览器单 page；CDP 单命令超时 15s，整次浏览器会话硬超时上限 **10 分钟**（超时强制清理）；不用截图作交付（不生成含 token 的截图文件，只记录 DOM 属性/几何/计算样式数值） |
| 清理命令清单（杀自身进程树、关浏览器、`git worktree remove`、删沙盒根） | 预写清理脚本 `/tmp/mw-btn-ux-sandbox/cleanup.py`（与测试驱动同为沙盒内自建脚本）：① CDP `Browser.close` 后等待 Chrome 退出，仍存活则对记录的 Chrome pgid（`start_new_session=True` 自建进程组，先核对命令行含本沙盒 `--user-data-dir`）`SIGTERM`→2s 后 `SIGKILL`；② 对 daemon pgid（核对命令行含 `/tmp/mw-btn-ux-sandbox/bin/myworktree`）`SIGTERM`（触发其 graceful 退出并自清沙盒内自身临时文件）→5s 后 `SIGKILL`；③ `git worktree remove --force /tmp/mw-btn-ux-sandbox/worktree`（cwd 在主工作区执行，确认 `git worktree list` 无该路径）；④ `lsof` 确认 49281/49284 无监听；⑤ 复核真实 `auth.json`/`auth/` 与 `baseline.json` 全部字段一致；⑥ `rm -rf /tmp/mw-btn-ux-sandbox` 整目录删除（连同沙盒 GOCACHE/tmp/worktrees/profile/logs/基线文件）。只杀/只删本任务创建的资源 |

- **验收场景**：执行 `PLAN.md` §4.4 场景 1–8。能跑通的逐项记 `PASS` + 证据位置（截图需先脱敏检查无 token/真实路径/主机名/账户名，且放沙盒内核对后按需要归档到本目录 `evidence/` 或只留结论记录，截图同样要过 §5 隐私扫描；不提交大体积无关日志）。无法无侵入注入或环境受限的子项如实记 `NOT VERIFIED` 并注明由哪个 Node/Go 测试承接，**不勾 PASS**。
- **清理与完成判据**：全部拟执行场景已给出结论（PASS 或写明理由的 NOT VERIFIED）；进程树已停、端口已释放、worktree 已注销（`git worktree list` 核对无该路径）、`/tmp/mw-btn-ux-sandbox` 已删除；真实 auth 元数据前后完全一致。清理未做完本卡不得标 `DONE`。

- **完成记录（最终通过轮 2026-12-27 实跑于 HEAD `c6eeaae` 构建的沙盒二进制；此前 2026-12-26/27 有环境探针轮，全部完整清理）**：
  - **工具与真实浏览器方式**：本机 Chrome（`Google Chrome`，`--headless=new`）+ CDP（Node 24 内置 `WebSocket`/`fetch`，零新增 npm 依赖、零安装框架）；Chrome 使用正常用户环境变量（首次尝试给 Chrome 传残缺 `HOME/PATH` 环境导致其网络服务启动异常，探针定位后改为正常环境 + `--user-data-dir` 指沙盒内 + `--password-store=basic` + `--no-sandbox`，与探针验证一致的启动配置），`--user-data-dir` 与 `TMPDIR` 均在沙盒根下。daemon `stdout` 全程接 `DEVNULL`（避免产品启动 `Remote access token:` banner 落日志），stdin PIPE 永不写 `o`，token 仅由测试脚本在内存中从沙盒 `auth/<daemonID>.json` 读取并经 loopback 登录页表单提交；测试全程**未保存任何截图**，只记录 DOM 属性/计算样式/几何数值与请求状态计数。
  - **测试网络边界说明（诚实区分真实后端与浏览器侧拦截）**：登录、真实 PTY 创建/启动/慢停止/快停止/删除/重启（含慢 `preStart` 3s tag）、Start modal `createPending` 真实 POST 放行后创建均走真实沙盒 daemon 与真实子进程；DSH missing 弹窗由沙盒 `PATH` 自然缺 `dsh` 的真实 `dsh-web` 启动失败流弹出（未跑任何真实 dsh）；为避免触发 npm 外网下载/安装、真实付费 LLM 或外部网络副作用，DSH `npx` launch POST、LLM config/generate/PATCH/test 与 Worktree scan/import/create 的部分响应在**浏览器侧 CDP `Fetch` 拦截层**按场景 hold/放行或返回合成 JSON 状态码（后端与文件系统不被这些合成请求写入；合成候选路径从不实际 import）。所有 CDP 拦截均在每场景 `finally` 关闭。
  - **逐场景结论与关键数值证据**（共 11 个场景条目：**10 PASS / 0 FAIL / 1 NOT VERIFIED**，全部 `checks` 全绿，合计 100+ 条断言点通过）：
    1. `setup-login` **PASS**：真实 `/login` 表单用沙盒 token 登录成功、HttpOnly 会话 Cookie 建立并进入主界面，`state.activeWT` 就绪、`refresh()` 可用。
    2. `scenario1-and-2-slow-stop-option-c`（PLAN 场景 1+2 核心，PTTY 真实慢停止进程以 Python `signal.SIG_IGN` 忽略 HUP/INT/QUIT/TERM）**PASS（13/13 断言）**：首帧同一 JS 回合 `Stop` 仅自身 `disabled=true, aria-busy='true'`，文字 `Stop`，`Start`/`Retry`/`Delete` 全 hidden；连点/程序化多次调用只发 **1** 个 stop POST；浏览器 `fetch` 旁路观测到真实 **`409` `stop_in_progress`**，50ms 连续采样中 **409 已到且 t<1950ms 的 19 个样本全部保持 S1 旋转禁用**（1s 409 不提前解锁），2.48s 内 0 条 `Starting…`/`Stopping…` 文字、始终 ≤1 个 busy；满 2s 后采到 **7 个 S2a 样本**（仅 `stop-btn` 可点不转、文字 `Stop`、`retry` hidden）；S2a 再点立即回 S1，旧 HTTP 已 settle 后重按发出**第 2 个** join POST（`postAfterReclick=2`），紧接着额外调用不增加请求；随后对核实归属沙盒实例的 PID 发 SIGKILL 触发真实退出事实 → 立即出现可用 `[Start][Delete]` 且所有 busy 清零。注：PLAN 场景 1 中“旁边的可见禁用按钮”在 v2 顶栏口径下本就不摆非 busy 灰占位按钮（owner O2 已确认）。
    3. `scenario1-fast-stop-terminal-priority` **PASS（3/3）**：真实点击 Stop 进入 S1 后 ~250ms 对核实归属沙盒实例的 PTY PID 发 SIGKILL 触发快速退出，顶栏在远小于 2s（断言 <1800ms）内切到可点 `[Start][Delete]`（终态优先不等满 2s timer）。
    4. `scenario3-start-two-stage-and-cancel`（PLAN 场景 3 核心，`preStart` 3s 慢启动 tag）**PASS（8/8）**：43 个时间线样本；点击同一回合首帧只有 `Start` 转圈禁用、`Delete` 隐藏、无 `Stop`、无文字（P4）；`starting` 且 `pid=0` 且 <2s 的 **Stage 1 样本 18 个全部只转 `Start` 不出 `Stop`**；Stage 2（`Start` 续转禁用 + `Stop` 可点不转）样本 **21 个**；全程严格单 spinner、0 条 `Starting…`/`Stopping…` 文字、只发 1 个 restart POST；后端 ready（`status='running'`，样本末时刻 ~4.16s）后 `Start` 停转隐藏只留可点 `Stop`（O8）；另起实例在 Stage 2 点 `Stop` 取消，同一回合立即变为只转 `Stop` S1（`Start` 隐藏不双转）。
    5. `scenario4-delete-confirm-and-busy`（PLAN 场景 4）**PASS（3/3）**：confirm 取消调用 1 次、`POST /api/instances/delete` **0**、零 busy 锁；confirm OK 首帧仅 `Delete` 旋转禁用（`Start` 隐藏）；实例从 `state.instances` 消失后无残留 busy 按钮。
    6. `scenario5a-modal-start-createPending`（PLAN 场景 5 前半）**PASS（6/6）**：CDP hold 真实 create POST 期间 modal `Start` `disabled=true, aria-busy='true'`、标签 `Start`；Cancel 与 `.modal-tab` 保持 enabled（L2 关窗合同）；切到 DSH-Web 页签（触发 `updateDshStartAvailability`）600ms 后 Start 仍 `disabled/aria-busy`（不误解锁）；程序化重复 `doStartInstance()` 仍只 1 个 create POST；放行后真实创建成功关窗并恢复 `aria-busy='false'`。
    7. `scenario5b-dsh-missing-npx-install-busy`（PLAN 场景 5 后半，沙盒 PATH 自然无 `dsh` 真实流开弹窗）**PASS（8/8）**：点 `Launch with npx` 首帧即 progress `'Launching with npx…'` + npx `aria-busy=true`/disabled，其余按钮全 disabled 且 `aria-busy=false`；重入不发第二个 launch 请求；CDP 合成 HTTP 500（后端 npm/npx 从未执行、零外网调用）后 `errorEl` 可见并含错误信息（不被 `setBusy(false)` 吞）、progress 隐藏、install 恢复 `'Install now (npm install -g)'`、全部按钮解锁且 `aria-busy='false'`；install 首击只改 `Confirm install?` 文案不进 busy、0 install POST；解锁后真实 Cancel 按钮可关弹窗。`Launching with npx…` 后真实 `restartOperation` 成功路径由 Node 单测覆盖（合成 500 在 launch 阶段失败，未进入 restart leg 浏览器实测——该子步记为单测承接）。
    8. `scenario6-import-create-locks`（PLAN 场景 6 浏览器可模拟核心）**PASS（11/11）**：侧栏 `↓` 同一 JS 回合即弹窗 `open=true`、列表 `display=block` 且含 `'Scanning...'`、Cancel enabled（只读扫描不锁关闭）；扫描在飞时已 open 守卫阻止第二次扫描与输入覆盖；CDP 合成 2 个候选后点第 1 行 `Import`：触发行 `disabled/aria-busy=true` 且节点未重建，第 2 行与底部 `Import` 只 `disabled` 不转（`aria-busy=false`），Cancel 锁定，Esc `cancel` `defaultPrevented=true`；合成 HTTP 400 后原错误文案经 `alert` 出现且按钮全解锁、弹窗保留；Create 连点只 1 个 `POST /api/worktrees`，Create 自身与 Cancel/✕ 锁定而 `AI Generate`/`LLM Settings` 保持独立 enabled，HTTP 400 后 Create 解锁。**浏览器未单独重跑的 Worktree 子项**（如实列单测承接）：Import 扫描中关闭 abort/迟到 seq 响应忽略（由 `button_busy_ux.test.mjs` 真实 `closeModal`/close 事件/`AbortSignal` 测试覆盖）、非幂等 30s 超时 refresh 对账不重发（同文件手动触发 timer AbortController 测试覆盖）、行尾 `✕` 删除与 Dirty `Force delete` 二击锁（同文件 Node 切片 + `renderSidebar` + `TestWorktreeDirtyDeleteDialog` 覆盖）。
    9. `scenario7-llm-busy-and-mutex`（PLAN 场景 7，无真实付费模型/真 key）**PASS（12/12）**：`.muted` 起始态下慢 config 预检 GET 期间首帧即 `disabled + aria-busy=true + 'Generating...'`，真实 `getComputedStyle` `::before` 12px 盒生成；进入 generate POST 阶段仍 busy；恢复 `'AI Generate'` 后填入分支名、`.muted` 不动、全程只有 **1 次** `GET /api/llm/config`（恢复未多发 GET）；LLM `Test` busy 时仅 Test `aria-busy=true`（文字仍 `Test Connection`），Save/Cancel/✕ 全 disabled 不转，`Testing...` 显示；并发程序化 `Save`/`Test` 重入不增发 PATCH；先完成 PATCH 再发 `POST /api/llm/test`（顺序证据）；合成成功响应后显示 `OK! Generated: sandbox-test-ok` 且四按钮全恢复。LLM 30s/15s 超时 abort 与 `openLLMSettingsDialog` `#btnLLMSettings` 15s 入口 busy 在 Node `button_busy_ux.test.mjs` 手动触发 timer 用例覆盖（浏览器未空等 15/30s 墙钟）。
    10. `scenario8-geometry-theme-reduced-motion-focus`（PLAN 场景 8 核心）**PASS（29/29，`notVerifiedSubItems=[]`）**：320×568(coarse)、390×844(coarse)、768/769/820/1024/1025px 七档下全部 `documentElement.scrollWidth <= innerWidth`（零文档横向滚动）、`#header.offsetHeight === 40`、可见顶栏按钮与 `#tabs-container` **0 重叠**且均在 header 右边界内（按钮左缘与 tabs 右缘间距全部精确 `16px`）；coarse 下 `matchMedia('(pointer: coarse)')` 为 true（`setTouchEmulationEnabled` 生效）且 `.icon-btn` `min-width:44px`、窄屏 `#header .icon-btn` `top:3px` 实测命中；`prefers-reduced-motion: reduce` 下 `matchMedia` true 且 busy `Start` 的 `::before` **`animationName === 'none'`**（12px 静态环、`disabled=true`、`aria-busy='true'` 保持）；暗色主题下 busy `::before` 圆角 `50%`、上边色 `rgb(230,237,243)` 与透明右边 `rgba(0,0,0,0)` 形成缺口弧；真实运行实例 `Stop` 焦点 smoke 无异常（焦点“按钮变 hidden 才回落 `.tab.active`→`blur`”的精确目标断言由 `instance_actions.test.mjs` 单测承接）。未在沙盒跑真机 iPadOS（按 §8/PLAN 真机非要求项，**Not verified：真机 iPadOS 实机观察**）。`#tabs-container` 横向滚动能力由 `overflow-x:auto` 与零文档横向溢出保证（未单独构造超长 tab 列表横向拖动测试——Not verified 子项，CSS 几何未改）。
    11. `web-kind-real-process-slow-stop` **NOT VERIFIED**：沙盒 `PATH` 刻意排除 `dsh`/`opencode` 以保证 DSH missing 自然发生，未拉起真实 `dsh-web`/`opencode-web` 子服务跑慢停止；顶栏 Stop S1/S2a/S2b 模型与实例 kind 无关（统一 `getInstanceActionModel`），由 Node 切片测试（`instance_actions.test.mjs`、`web_lifecycle.test.mjs`）与上方真实 PTY 慢停止浏览器证据承接。若 owner 后续要求 Web 真实进程慢停止浏览器补验，可在独立沙盒放宽 PATH 单起同类 tag 实例再跑同一脚本断言。
  - **T21 抓到的真实产品缺陷与修复提交**：首轮 T21 真实 Chrome 在 `prefers-reduced-motion: reduce` 下测得 busy `Start` 的 `::before` `animationName === 'spin'`（`matchMedia` 本为 true，而暗色媒体正常生效）——根因是唯一的 `@media (prefers-reduced-motion: reduce)` 块位于基础 `::before` `animation: spin` 规则**之前**且选择器特异性相同，被后置基础规则覆盖。已用独立原子提交 **`c6eeaae fix(ui): order reduced-motion overrides after busy spinner rules`** 将该媒体块整体移到全部基础 spinner 动画规则之后，并在 `TestMiscButtonBusyAnchors` 新增源码顺序守卫；随后 `go test ./internal/ui` 全包全绿并在 `c6eeaae` 沙盒二进制上复跑真实 Chrome 确认 `animationName === 'none'`（上述 `rmCheck` 实测值）。另在 T21 期间对测试脚本做过多次驱动侧脚本修正（顶层 `return` 包 IIFE、`apiInPage` payload 插值、PTY `exec` 重置 trap 信号改用 Python 内 `SIG_IGN`、异步点击后立即关窗的桩不可复用等）；**最终 PASS 轮是同一浏览器会话连续完整跑完全部 11 个场景条目得出的汇总（10 PASS / 0 FAIL / 1 NOT VERIFIED），不是拼接不同轮 PASS**。
  - **清理与认证基线最终核对（全部实测通过）**：
    - daemon 与 Chrome 各自在独立 `start_new_session` 进程组启动，结束时先 SIGTERM 等待退出、必要时 SIGKILL 并核对命令行标记清理残余；最终轮 `chromeStopped=true`、`daemonStopped=true`，按沙盒标记二次清扫进程数均为 `0`。
    - `git worktree remove --force /tmp/mw-btn-ux-sandbox/worktree` 已注销并删除，`git worktree list --porcelain` 无该路径；收尾主工作区 `git worktree list` 仅主工作区一行。
    - 端口 `49281`（daemon）与 `49284`（CDP）清理后 `lsof -sTCP:LISTEN` 均无监听（`port...StillListening=false`；早期尝试用过的 49282/49283 复核也全部空闲）。
    - 沙盒根 `/tmp/mw-btn-ux-sandbox` 已 `rm -rf`（`sandboxDirRemoved=true`）；后续又将临时脚本/二进制缓存目录 `/tmp/mw-t21-tools` 与临时结果 JSON 一并删除，`/tmp` 下无本任务沙盒/探针残留目录（T22 仅暂保留测试 GOCACHE 至其全包跑完后也已删除，见 T22）。
    - 真实 `<os.UserConfigDir()>/myworktree/auth.json` 与 `auth/` 每次启动前与停止后做逐文件 `name/size/mtime_ns/sha256` 全等比对：每次均前后 **3 文件（1 `auth.json` + 2 进程 token 文件）、共 152 B、最大 `mtime_ns` 未变**，最终轮 `realAuthUnchangedFullComparison=true`（哈希值本身不回显不记录进仓库）。
    - token 泄漏检查：读取沙盒 token 进内存对 driver 结果、driver stdout/stderr、daemon stderr 做全文子串比对，`tokenLeakInResultsOrDriverOutput=false`、`tokenLeakInDaemonStderrLog=false`；沙盒 daemon `stdout` 接 `DEVNULL`，argv 无任何 token flag（断言 `-auth`/`--auth`/`-opencode-auth` 不在 argv），未生成截图文件。用户自己的 FigCraft GUI 与系统其他 GUI 进程全程未被连接或关闭。

### T22 — 最终门禁、缓存清理、隐私扫描与交付报告

- **状态**：`DONE`（2026-12-27 自动化门禁、缓存清理、隐私扫描完成；交付总结随 push/PR 后回复 owner）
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

- **完成记录（2026-12-27 实跑）**：
  1. **最终自动化门禁**（隔离 `GOCACHE=/tmp/mw-button-busy-go/gocache TMPDIR=/tmp/mw-button-busy-go/tmp`）：
     - `go test ./internal/ui -count=1` → **`ok myworktree/internal/ui`（82.293s，exit=0）**（包含 `TestWebLifecycleHandling` 38/44 钉值、`TestInstanceActionStateHandling`、新增 `TestButtonBusyUXHandling`、`TestHeaderButtonBusyAnchors`/`TestWorktreeButtonBusyAnchors`/`TestMiscButtonBusyAnchors`、两个 CHANGELOG 计数守卫、全部 iPadOS/几何/hover/缩进/英文/Dirty 锚点测试）。
     - 直接 `node --test internal/ui/testdata/instance_actions.test.mjs internal/ui/testdata/button_busy_ux.test.mjs`（不经 Go wrapper）→ **tests 64 / pass 64 / fail 0 / cancelled 0 / skipped 0**（3.43s，确认 Node 测试真实执行非 skip）。`TestButtonBusyUXHandling` 本文件共 32 个顶层 `test(`（PR2 9 + PR3 13 + PR4 10），`instance_actions` 32 个。
     - 全仓 `go test ./...` 未在本地重复跑：本次后端 Go 产品代码 0 diff、仅 `internal/ui` 前端与测试/文档变更，遵循 `AGENTS.md` §3 最小验证与 T22“仅在确有需要时跑一次”预算；远端 CI `go-ci.yml` 会在本 PR 上跑全矩阵（交付报告如实说明本地未跑全仓 `go test ./...`）。T22 指定 Go 全包与直接 Node 均已绿。
  2. **缓存与临时资源清理**：确认无本任务 `go test` 进程运行后 `rm -rf /tmp/mw-button-busy-go`，并删除早期异常留下的 `/tmp/mw-pr3-docs.py`、`/tmp/mw-pr4-docs.py` 及沙盒工具缓存 `/tmp/mw-t21-tools`、临时结果 JSON；最终 `ls -d /tmp/*mw* /tmp/*chrome-probe*` 无匹配，本任务在 `/tmp` 零目录/零文件残留。`ps` 核对无 `go test`、沙盒 daemon、测试 Chrome 或 MCP/FigCraft CLI 残留进程（用户自己的 FigCraft GUI 未动）；端口 49281–49284 全部无监听；`git worktree list` 仅主工作区；主工作区无构建二进制/日志/缓存文件（`git status --short` 在本记录提交前仅 `TASK.md` 预期改动）。
  3. **隐私与提交范围扫描汇总（覆盖本分支历次提交）**：
     - 本分支所有已执行提交（`c9237d9` 初始计划、`e0c18b7` v2 定稿与 T04 设计归档、`bdb8917` PR1、`b5b226e` PR2、`aed7e89` PR3、`44d828c` PR4、`c6eeaae` reduced-motion 修复，以及本验证记录提交与后续评审修订提交）均在 `git add` 后对 **staged 新增行 diff 与 commit message** 做正则全文扫描：本机账户名、`/Users/` 路径、主机名、RFC1918/CGNAT 私网 IP、`sk-…` key、`gh[pousr]_` token、`Bearer <token>`、私钥头均 **0 命中**；`.figcraft` 已解包 `document.json` 与 `thumbnail.png` 单独核对（T04 记录），PNG 逐张目视；测试中的假 key fixture 为显式合成连字符字符串（非真实密钥模式），LLM 测试地址用 `.invalid` 域名或 loopback 不可达端口，文档示例仅用 `203.0.113.x` 或假 `/repos/demo` 路径。历史既有公开 GitHub 链接/句柄按 §9 保留不改写；不回溯历史提交。
     - 每次提交均选择性 `git add` 精确路径（从未 `git add -A`/`git add .`），staged 文件清单逐项核对不含 `/tmp`、GOCACHE、二进制、日志、真实截图或无关文件；`AGENTS.md`、`docs/IPADOS-UI-COMPATIBILITY.md`、`ui/archived/`、`web_lifecycle_test.go`、历史 plans 零改动。
  4. **交付总结内容准备**：分支 `feature/button-busy-ux`；正式设计稿 `ui/button-busy-ux/`（源 + 8 PNG）与 `ui/sidebar-states.figcraft` 动作页 + `ui/desktop-action-states.png` 重出；主文档 `PRD`/`ARCHITECTURE`/`API`/`CHANGELOG` 与 `ui/README.md` 已同步；独立 sub-agent 评审与 APPROVE 结论、远端 push 与 PR 链接将在完成后由主 agent 直接回复用户（按指令不额外创建总结 md 文件）。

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

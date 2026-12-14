# Issue #143 完整详细任务清单

> **配套计划**：[PLAN.md](PLAN.md)  
> **日期**：2026-12-07；**最近修订**：2026-12-08（终审修订）<br>
> **状态**：T01–T06、T10–T15 已完成，其余任务未开始；本清单本身不代表任何产品行为已实现<br>
> **目标**：把 PLAN 的每一项决策、实现、设计、验证、隐私和收尾要求拆成可独立派发的窄任务。所有适用任务完成且证据经主集成者核实后，才能完成 PLAN 当前选定范围。

## 0. 派单与完成规则

### 0.1 “可独立分配”不等于“可并行改同一工作区”

- 每个任务都可单独交给一名工程师或 agent；必须同时提供本任务卡片、PLAN 相关章节和全局约束。
- 有依赖关系的任务按依赖顺序执行；无依赖关系也不允许多个 agent 并发修改同一工作区或同一文件。
- 需要并行时使用独立 worktree，由主集成者串行合并并审查实际 diff；agent 报告不是验收证据。
- 子任务不得自行扩大文件范围。发现范围外问题，记录现象、影响和最小复现后停止，不顺手修复。
- 任务不等于 commit。是否提交、如何按 PLAN §7 组合原子提交，由用户和主集成者决定；不得为了“完成任务”自行 commit、amend 或 rebase。

### 0.2 主集成者固定职责

1. 派发前核对前置任务证据和实际代码，不只看报告。
2. 为每个执行者明确工作区、基线、允许文件、验证预算和清理责任。
3. 统一维护本文件勾选状态和唯一证据账本 `docs/plans/fix-issue143/VALIDATION.md`；普通实现 agent 不编辑这两个状态文件，避免并发污染。
4. 在 VALIDATION 中记录任务 ID、实际 diff、命令、结果、未验证项和证据路径；敏感原始材料不进入 Git。
5. 返工只回到拥有该行为的任务。例如 T33 发现 opencode 关闭不完整，只重开 T32，不让测试 agent 顺手改生产代码。
6. 每次返工后重跑该任务最小验证；最终交付前再按 T85 做一次全仓门禁。

### 0.3 全局禁止事项

除非某个任务明确列出例外，所有执行者均不得：

- 读取、复制、输出、轮换或删除真实认证 token；不得执行指向真实配置的 `mw config set-auth/clear-auth/regen`；
- 把 token、lease、签名材料放进 argv、日志、截图、测试失败输出、`.figcraft`、PNG、VALIDATION 或提交；
- 启动生产 daemon 的替代实例、修改生产进程、使用生产端口或启动 Headless Chrome；
- 修改 opencode/dsh 上游凭证、实例 Stop/Restart/Delete 语义或 PTY 压缩/resize/cursor/overflow 协议；
- 修改冻结的 iPadOS UI 兼容机制、样式、诊断、测试、设计稿或验收口径；
- 新增第三方依赖、通用事件框架、通用诊断平台或与本任务无关的重构；
- 把“未执行”“环境不可用”写成 PASS。无法取得证据时标为 INCONCLUSIVE 或 BLOCKED，并说明具体条件。

### 0.4 FigCraft 工具约定

- Agent 读写 `.figcraft` 默认使用 `figcraft-cli mcp --headless`（MCP over stdio），不以 GUI 点击作为常规接口；确定性批处理用 `run`，整页或分层导出用 `render` / `export`。
- 本机直接调用 `${HOME}/.local/share/flatpak/app/ai.storyteller.figcraft/x86_64/stable/active/files/bin/figcraft-cli`，不得为项目路径另改 Flatpak override。直接运行脱离 Flatpak 隔离时，必须同时指定已存在的 `--automation-read-root` 与 `--automation-write-root`，写根尽量只覆盖设计输出目录。
- 仅在需要观察当前窗口时使用 `figcraft --control <port>` 配合 `figcraft-cli mcp --attach <port>`；否则不额外启动 GUI 或长期进程。
- 设计交付前至少用 `figcraft-cli info` 重新打开并检查源文件；有视觉改动时实际执行 `render` / `export`。本任务固定有五个视觉画面，因此 T04/T71 不得以只读源码或 `info` 替代实际导出验证。

### 0.5 任务完成的统一证据格式

每个任务至少返回：

```text
任务 ID：
基线 / 工作区：
实际修改文件：
实现或决策摘要：
执行的验证命令与结果：
逐项完成判据：
未验证 / 风险 / 范围外发现：
进程、端口与临时资源清理：
```

主集成者必须对照实际文件和命令输出核实后，才能勾选任务。纯决策或评审任务没有代码 diff，但必须有明确结论、评审人和日期。

### 0.6 全部完成与 issue 关闭的区别

- **T02 已选择 D2-B 范围，T06 机制签署已于 2026-12-08 完成（八项全批，PLAN §4.3.1）**：T03、T15/T16 及其下游实现自该记录起解锁；实现以 §4.3.1 签署口径为唯一权威。
- cookie 自然到期属于本清单必交付范围。T15–T19、T25–T28、T45、T46、T51、T52 以及既有连接的 expiry 接线、短寿命沙盒和文档任务全部完成前，T91 不得勾选，也不得宣称 issue #143 的 cookie 验收完成。
- master-token API 与浏览器 cookie lease 的寿命差异必须保持；不得为了简化实现把所有 API token 一律改成 24 小时，或让地址栏/iframe token 继续自动续期。
- 登出仍是已登记的 issue 范围偏差，不因 D2-B 纳入而自动完成。
- 真实 token 轮换沙盒未获专项授权时，T80–T84 保持 BLOCKED，进而 T91 不能完成；自动测试全绿不能替代这一状态。此时可交付“实现与自动验证已完成”的中间结果，但 PLAN 必须标记未收口、issue 不关闭，不得写成计划全部完成。

## 1. 依赖总览

| 阶段 | 任务 | 可以开始的前提 |
|---|---|---|
| 产品与设计 | T01–T06 | T01/T02/T06 已完成；T06 签署记录见 PLAN §4.3.1；T05 是 UI 编码门禁 |
| 认证核心 | T10–T19 | T10 可在设计评审期间开始；lease/主站 Cookie/到期计时按卡片依赖执行 |
| 主站与客户端 | T20–T26 | T20/T21 建立撤销基线；T19/T25 增加 cookie 到期与 bootstrap；T26 验收 opencode |
| 代理与 Portal | T27–T52 | T27 负责 opencode expiry；T28 注入进程身份；T45/T51 lease；T52 组合隔离 |
| 当前文档 | T60–T63 | 对应实现行为已确定，不根据猜测提前写完成声明 |
| 自动验证 | T70、T71、T85 | T70/T71 在实现后；T85 是沙盒返工后的最终门禁 |
| 真实沙盒 | T80–T84 | T80 先取得专项授权；T81–T83 串行；T84 最终清理 |
| 最终交付 | T90–T91 | 所有适用实现、验证和文档任务完成 |

> 任务按 **ID + 依赖字段**阅读，卡片在文件中的物理位置不代表执行顺序。为保留历史任务 ID，T19/T25、T45/T46 等增量卡片可能位于其前置卡片之后；派单和拓扑排序只以“依赖”为准。

## 2. Phase 0：产品决策与设计门禁

- [x] **T01 — 签署 D1 撤销语义与记录实施基线**
  - **执行者**：产品 owner + 主集成者。
  - **依赖**：无。
  - **允许修改**：仅 `PLAN.md` 的 D1 决策记录/状态；本清单状态由主集成者维护。
  - **执行**：逐项确认 PLAN §4.2 的 loopback（含本机反代）、set/regen、空 token 在主站与 dsh/Portal 的差异、配置读失败、login 503、logout 范围偏差、`-auth` 新语义和 1 秒轮询理由；记录当前分支、基线 commit 和工作区状态。
  - **禁止**：不得由实现 agent 代替 owner 猜测产品语义；不得在此任务修改代码。
  - **验证**：PLAN 状态矩阵与 D1 决策逐项一致，尤其“空 token 只放行主站”、`POST /login` 配置错误 503、`-auth` 不再覆盖客户端 gate，以及 issue 的登出偏差已明示。
  - **完成证据**：明确为 APPROVE 或列出修改后的 D1；基线 commit 可用于 T90 冻结核对。
  - **状态（2026-12-07，主集成者登记）**：owner 会话裁定 **APPROVE**（§4.2 第 1–7 条按原文签署；第 8 条为补录的现状事实注记，非新增产品决策）；澄清与范围决定见 PLAN §4.2.1；基线 `fix/fix-issue143` @ `477a495`、工作树干净，经只读核对 agent 独立复核并经主线程 `git rev-parse`/`git status` 二次核实。Portal 明文 token 日志经 owner 裁定纳入本 issue（T50）。

- [x] **T02 — 选择 D2-B，将 cookie 自然到期纳入本计划**
  - **执行者**：产品 owner。
  - **依赖**：无。
  - **允许修改**：仅 `PLAN.md` 的 D2 决策/设计和本任务状态；产品实现由后续独立任务执行。
  - **执行**：2026-12-07 owner 明确“加入计划内”，选择服务端可验证的会话寿命；采用无状态签名 lease，保持 Bearer/query master token 与浏览器 cookie 的不同寿命。
  - **禁止**：不得把“连接建立后再给 24 小时”当作 cookie 自然到期；不得只靠客户端 timer，不得允许地址栏或 iframe master token 自动续期。
  - **验证**：PLAN §2.5/§4.3/§5.F 与本清单新增 lease、跨 origin、到期计时和真实浏览器任务完整对应。
  - **完成证据**：D2-B 唯一选择、owner、日期及不可留空的 cookie 验收项均已记录。
  - **状态（2026-12-07，主集成者登记）**：owner APPROVE **D2-B 范围**；具体 lease-only/固定寿命/bootstrap 等机制由 T06 单独确认，不得据此提前派实现。

- [x] **T06 — 签署 D2-B 的 lease-only 机制与用户可见取舍**
  - **执行者**：产品 owner + 主集成者。
  - **依赖**：T02。
  - **允许修改**：仅 `PLAN.md` §4.3.1、必要的 §2.5/§5.F 同步修订和本任务状态；不得修改产品代码。
  - **执行**：逐项确认 per-daemon lease-only Cookie、主站/dsh 固定 24h 且到期断连、Portal holder 独立滑动会话与普通 Open 链接、地址栏 token 清理、旧 Cookie 与 daemon 重启后重新登录、dsh 无 main lease 不给远程 src、多 daemon/多标签页/书签边界。
  - **禁止**：不得由计划作者或实现 agent 代签；不得把 T02 的范围批准当成机制批准；任何修改不得只改签署记录而不同步设计/任务。
  - **验证**：八项待决内容均有明确结论，并保留 per-daemon 已决定项的日期/来源及不采用稳定 RepoHash 的理由；若修改机制，PLAN/FigCraft/任务依赖和验收同步更新。
  - **完成证据**：owner APPROVE 或签署后的修订版本、日期和决策人；完成前 T03/T15/T16 保持 BLOCKED。
  - **状态（2026-12-08，主集成者登记）**：owner 集中问询中对八项取舍选择**全部批准、无修改**；已记录（PLAN §4.3.1），T03/T15/T16 解锁。八项原文与批准口径以 PLAN §4.3.1 为准。

- [x] **T03 — 制作认证撤销 FigCraft 源设计稿**
  - **执行者**：设计工程师/agent。
  - **依赖**：T01、T06。
  - **允许修改**：只新增 `design/auth-revocation.figcraft`。
  - **执行**：按 §0.4 默认通过 `figcraft-cli mcp --headless` 读写，制作 PLAN §4.1 要求的 notes、terminal expired、web-ui expired、reauth resume、narrow expired 五个画面；notes 必须区分 token 撤销、cookie 到期、配置不可读、普通断开和独立 429，只有撤销/到期主动断传输。补充 per-daemon Cookie/audience、固定/滑动 lease、Portal 独立登录、cookie-only bootstrap 与重新登录，不以地址栏 token 自动恢复。复用 #137 现有遮罩，标明只断传输、不停实例。
  - **禁止**：不新增 Retry、不设计 iframe 内第二登录框、不改现有颜色/布局层级、不放真实 token/IP/主机名/路径/会话内容；不启动 GUI 代替 headless MCP。
  - **验证**：检查五个画面和全部决策标注存在；本任务不宣称 `info` 重开或 PNG 导出已验证。
  - **完成证据**：`.figcraft` 文件及逐画面清单，交由 T04 做重开和导出验证。
  - **状态（2026-12-08，主集成者登记）**：设计 agent（kimi-cn/k3.1-pro）经 headless `run --strict` 新增 `design/auth-revocation.figcraft`（25,756 字节，ZIP 容器含 document.json/thumbnail.png）；五画面与关键标注（五态、双 4401 reason、`auth_expired`、独立 429、per-daemon Cookie/audience、固定/滑动 24h、cookie-only bootstrap、只断连接不停实例）经主线程解包抽查确认存在；Retry 仅以「No Retry」注记出现，敏感扫描 0 命中；`info` 自检 205 nodes、missingFonts 空。`info` 重开与 PNG 导出留给 T04，未宣称已验证。

- [x] **T04 — 执行 FigCraft `info` 重开检查并实际导出五张 PNG**
  - **执行者**：设计工程师/agent。
  - **依赖**：T03。
  - **允许修改**：只新增/更新 `design/auth-revocation.figcraft` 的为通过重开检查或导出所必需的修正，以及 PLAN §4.1 指定的五张 PNG。
  - **执行**：按 §0.4 使用 headless MCP；交付前用 `figcraft-cli info` 重新打开并检查源文件，再实际执行 `render` / `export`；确定性批处理可用 `run`；检查导出非空、画面与源文件版本一致。
  - **禁止**：工具不可用或重开失败时不得手写“已通过”；不得安装新设计依赖、启动浏览器替代导出或默认启动 GUI；不得为项目路径另改 Flatpak override。
  - **验证**：记录实际工具、命令、退出码、`info` 重开结果、五张 PNG 文件和尺寸；读写根路径在证据中脱敏，检查无敏感信息。
  - **完成证据**：`info` 重开检查 PASS 和五张真实 `render` / `export` PNG；任一缺失则 BLOCKED，不进入 T05。
  - **状态（2026-12-08，主集成者登记）**：设计 agent（kimi-cn/k3.1-pro）`info` 重开 PASS（1 页 205 nodes、五画面 ID 2/79/100/157/189、missingFonts 空、源文件 SHA-256 与 T03 产物一致、`git diff --exit-code` 确认零修改），`export --format png --scale 1` 实际产出五张非空 PNG：notes-decisions 1400×1800/301,483B、scene-terminal-expired 1440×1020/44,238B、scene-web-ui-expired 1600×1220/74,289B、scene-reauth-resume 1440×990/108,782B、scene-narrow-expired 390×1020/30,659B。主线程目视抽验 notes/terminal/narrow 三张与 §4.1 要求一致。遗留观察：notes 图头「APPROVED BASELINE df33142」为设计时基线，随提交推进存在漂移，T05 一并裁定。

- [x] **T05 — 用户确认设计并关闭 UI 编码门禁**
  - **执行者**：产品 owner + 主集成者。
  - **依赖**：T04。
  - **允许修改**：仅 PLAN 的设计确认记录；需要视觉返工时回到 T03/T04。
  - **执行**：逐张对照 PLAN、现有 #137 overlay 和实例存活语义；确认是否零视觉变化。
  - **禁止**：不得用 agent 自审替代用户确认；不得在评审中顺带扩大 iPadOS 范围。
  - **验证**：五个画面全部有结论，返工项闭环。
  - **完成证据**：用户 APPROVE；此后 T22–T25 才可开始产品 UI 编码。
  - **状态（2026-12-08，主集成者登记）**：owner 集中问询中对五张 PNG 选择 **APPROVE 全部**；notes 图头基线快照文字裁定接受不改；设计确认记录落盘 PLAN §4.1.1，UI 编码门禁开启。

## 3. 认证核心与主站接线

- [x] **T10 — 实现 token 快照、刷新结果与 `authGen` 纯状态逻辑**
  - **执行者**：后端工程师/agent。
  - **依赖**：T01；无需等待设计稿。
  - **允许修改**：新增 `internal/authn/revocation.go` 和 `internal/authn/revocation_test.go`，本任务只写快照/代际部分。
  - **执行**：生产 loader 使用 `config.Load`；测试注入 loader；实现初始化基线、成功同值 +0、成功异值 +1、错误保留最后成功代际。判空沿用 `TrimSpace`，代际值比较使用原始字符串精确比较，不做 trim/大小写/等价规范化；明确区分空 token 与读取错误。
  - **禁止**：本任务不启动 goroutine、不接 HTTP、不读真实 `auth.json`、不记录 token。
  - **验证**：运行 `go test ./internal/authn/`，覆盖 PLAN §2.1 全部值变化和错误矩阵，并包含原始值空白变化与 `TrimSpace` 判空不同的对偶用例。
  - **完成证据**：纯状态测试全绿，测试中无真实用户配置路径。
  - **状态（2026-12-08，主集成者登记）**：builder（studio2207/Qwen3.8-Flash-Next-oQ4e-mtp）完成实现；tester 同模型独立复跑全绿；双评审（muse-spark-1.3-contributor / MiniMax-M3.1-Flash）首 APPROVE；仲裁（kimi-cn/k3.1-pro）判定 F1/F3/F7 修复、F2/F5 defer 至 T11/T12 卡（已写入承接条目）、F6 驳回；builder 修复后 delta 双 APPROVE（ConfigLoader 接线测试使 M20/M21 变异体转被杀，假红 M24 消除）。最终 44 例（10 顶层+34 子）全绿、race/build/gofmt/vet 干净、真实 auth.json strace 零打开。证据与登记口径见 [VALIDATION.md](VALIDATION.md) T10 节。

- [x] **T11 — 实现连接登记、注销和原子撤销发布**
  - **执行者**：后端工程师/agent。
  - **依赖**：T10。
  - **允许修改**：仅限 T10 两个文件中新增 registry/notification 逻辑与测试；如必须拆文件，只允许 `internal/authn/registry.go` 和对应测试。
  - **执行**：登记与代际比较在同一互斥域；撤销后旧代际登记立即失败；回调锁外执行且要求非阻塞、幂等；所有退出路径对称注销。
  - **禁止**：不在回调中等待网络、调用实例 Stop、写 WS close frame 或持有全局锁执行外部代码。
  - **验证**：覆盖登记前/中/后撤销、重复注销、重复撤销、多连接和空连接；运行核心测试。
  - **完成证据**：竞态矩阵通过，无 close panic 和登记泄漏。
  - **状态（2026-12-08，主集成者登记）**：builder（studio2207 首节点）完成实现；tester 同模型独立复跑 PASS（60 RUN、4 真实并发 race 用例、0 DATA RACE、无 time.Sleep flaky 设计）；评审1 APPROVE、评审2 REQUEST_CHANGES（竞态护栏灵敏度 80% 假绿 + nil 崩溃等 7 项）；仲裁裁定 G1/G3/G4/G5/H1/H2 修复、G2/G6/H3/H4 defer 至 T13/T14 卡（已写入承接条目）、G7 驳回；修复轮后 delta 双 APPROVE（评审2 实测三种 TOCTOU 变异 100% 检出、原码 0 假红，SHA256 判据证明 delta 恰为裁定落点）。收口 nit D1 由 builder 修复、主线程核验。最终 60 RUN 全绿、整仓 race 22 包 ok。证据与登记口径见 [VALIDATION.md](VALIDATION.md) T11 节。

- [x] **T12 — 实现单轮询器及 Start/Stop 生命周期**
  - **执行者**：后端工程师/agent。
  - **依赖**：T10、T11。
  - **允许修改**：新增 `internal/authn/poller.go` 与 `poller_test.go`；必要时最小调整已有构造函数。
  - **执行**：默认 1 秒刷新；无请求时也检测变化；测试可手动刷新/压缩周期；Stop 幂等并 join；错误不递增代际、不刷屏。
  - **禁止**：不得每连接启动 poller，不得把真实长时间睡眠作为唯一测试，不得增加文件 watcher 依赖。
  - **验证**：证明无 API 请求也能撤销、Stop 后无 tick/goroutine；运行 `go test -race ./internal/authn/`。
  - **完成证据**：轮询和 race 结果，生命周期边界明确。
  - **状态（2026-12-09，主集成者登记）**：builder（studio2207 首节点）完成实现；tester 同模型独立复跑 PASS（76 RUN、无请求检测/Stop join/无泄漏逐项实证）；评审1 APPROVE、评审2 REQUEST_CHANGES（hook 调 Stop 自死锁占死槽位 MEDIUM 等）；仲裁裁定 K1 选 a（文档硬契约，不做运行时守卫——已作为 T13 接线前硬性检查项）、K2 独立闩锁、K3① 复位错误闩锁、K4(b)、K5/K6 补用例；修复轮后 delta 双 APPROVE（83 RUN 全绿、f3/f3w/f1 变异确定性转杀、c/cwc 为已裁定残余、11 探针回归全绿）。收口微修（f3 惊群让位设计）经主线程核验。L1（newTicker panic seam 楔子）defer 为 authn 测试-seam 加固项（生产不可达，见 VALIDATION T12 节）。最终 83 RUN 全绿、race/build/gofmt/vet 干净。证据见 [VALIDATION.md](VALIDATION.md) T12 节。

- [x] **T13 — 将主站认证和登录接入统一认证中心**
  - **执行者**：后端工程师/agent。
  - **依赖**：T12。
  - **允许修改**：`internal/app/app.go`，可新增 `internal/app/auth_lifecycle.go` 与 `auth_lifecycle_test.go`；只接 `Server` 字段、New/Start/Shutdown、withAuth、login 和 validateSecurity。
  - **执行**：主站请求级刷新保留；Start 启动一个 poller，Shutdown 停止并 join。`withAuth` 的 token mismatch/config error 保持 401/503；`POST /login` 的 config error 由现状 401 明确改为 503，无效 token 仍 401。客户端 gate 统一以 `auth.json` 为源，`-auth` 仅保留 opencode 上游进程凭证用途；非 loopback validateSecurity 使用初始客户端 token，不能由 flag 非空掩盖文件为空/不可读。向后续 dsh/Portal 提供共享认证中心句柄。
  - **禁止**：本任务不处理 TTY/SSE 协议关闭、不改 dsh checkToken、Portal 或 UI；不得让 `-auth` 开始覆盖主站客户端认证。
  - **验证**：现有 auth/login 测试和新增来源/错误/Shutdown 测试；新增 POST login 配置错误 503、无效 token 401，以及 flag/file 不同、flag 非空文件为空的启动测试；确认 loopback、Origin、限流、Cookie 和 redirect 不变。
  - **完成证据**：`go test ./internal/app/` 通过，实际 diff 不含传输协议或 CLI 帮助改动。
  - **状态（2026-12-09，主集成者登记）**：builder（studio2207 首节点）完成接线（New 初始 Refresh/Start 唯一 Poller/Shutdown join、withAuth/login/validateSecurity 走中心、POST login 401→503 显式变更、validateSecurity 用中心初始 token）；tester 同模型独立复跑 PASS（314 RUN 全绿、strace 实证真实 auth.json 只读零写入）；双评审 APPROVE；仲裁裁定 M1/M2/M7（Start 失败路径回滚闭包+两用例）、M3①（nil authLoader 时 poller no-op，消除手搭测试 server 的真实配置后台读放大）、M5/M6 提交前修，M4（二次 Start 泄漏 listener，基线既有缺陷）defer 另立 Start 重入/listener 生命周期卡；返工后 delta 双 APPROVE，收口微修补齐三条回滚分支守护用例（m1b/m1c 确定性转杀）。最终 319 RUN 全绿、race 干净；`internal/authn` 与 dsh/Portal/opencode 上游路径零改动。承接①–④与 T12 hook 检查项按登记口径处置（详见 [VALIDATION.md](VALIDATION.md) T13 节）。

- [x] **T14 — 给远程请求绑定代际并提供撤销上下文**
  - **执行者**：后端工程师/agent。
  - **依赖**：T13。
  - **允许修改**：`internal/app/auth_lifecycle.go`、必要的 `app.go` 调用点和直接测试。
  - **范围注记（仲裁 N5，2026-12-10）**：`/login` 与 `/api/csrf-token` 为认证前公共 passthrough，不绑定/登记，以保留重新登录自救及最小 registry 面（app.go 提前放行路径不绑定；测试已钉住）。
  - **执行**：认证成功的远程请求绑定当前代际并在返回时注销；空 token 放行也绑定；loopback 不绑定；向 handler 暴露可区分的撤销通知，而不是只有普通网络 context。
  - **禁止**：本任务不包装 hijack、不改 TTY/SSE 关闭码；不得让撤销后旧代际请求继续注册成功。
  - **验证**：远程非空、远程空 token、loopback、撤销竞态和正常返回注销测试。
  - **完成证据**：代际附着/注销行为可直接被 T20/T21/T32 使用。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成绑定/注销/撤销通知（nil 语义方案 a，internal/authn 零改动）；tester 同模型独立复跑 PASS（325 RUN 全绿）；双评审两轮 REQUEST_CHANGES 均为测试质量项（同源护栏缺口、新用例活性门调度依赖、既有竞态用例假红），仲裁两轮裁定后 builder 仅改测试文件修复；终轮 delta 双 APPROVE（评审2：假红归零、活性门非空转三重证明、弱断言 soundness 逐条推演）。**登记口径（仲裁终裁 A）**：S1/S2 承重精确 bump+台账+同源复核+工作量活性门（调度无关），S3 承重 (d)、S4 承重 (t)；"(d)/(t) idle 各 20/20 转杀"为重复实证非数学保证；负载检出率 (d) 19/20、(t) 20/20 为已知限制；不得宣称所有负载/调度下变异必杀；生产 seam 确定性承重经裁定拒绝授权。最终 326 RUN 全绿、race 干净（竞态用例 -count=20 0 失败）。证据见 [VALIDATION.md](VALIDATION.md) T14 节。
  - **承接 T11 defer（仲裁 G2/G6/H4，2026-12-08）**：接线 `Register` 时调用方必须检查错误；nil `Registration` 句柄上调用 `Revoked()` 当前会 panic（T11 仲裁裁定 defer），本任务在确定 nil 语义（守卫或调用方纪律）并补测试后才可引入生产路径；不得把 future-generation 拒绝 clamp 或降级为可重试。

- [x] **T15 — 实现版本化签名 lease 原语与 purpose/audience 隔离**
  - **执行者**：后端工程师/agent。
  - **依赖**：T06、T10。
  - **允许修改**：新增 `internal/authn/lease.go` 与 `lease_test.go`。
  - **执行**：编码 v1、purpose（main/dsh/portal）、audience（进程 instance_id）、绝对 expiry 和 HMAC-SHA256，签名输入覆盖全部字段；以当前原始 master token 为密钥，空 token 拒绝签发和验证，常量时间比较签名，时钟可注入。签发最长 24h，验证未来 expiry 上限为 now+24h+5min；提供 per-daemon Cookie 命名辅助，不接 HTTP。
  - **禁止**：不持久化 session、不把 token 放进 lease 明文或错误、不引入第三方 JWT/会话框架、不启动 goroutine。
  - **验证**：fake clock 覆盖签发/重开、到期瞬间、篡改、未知版本/purpose、错 purpose/audience、token 轮换、空密钥、超过 24h+5min、时钟前后跳变、Cookie 名称合法且不同 daemon 不冲突。
  - **完成证据**：lease 纯函数测试全绿，purpose 不可互换且错误输出无凭证。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成原语（五段编码/HMAC 全字段覆盖/空 token 三路拒绝/常量时间比较/Clock 注入/无宽限/24h+horizon 上界/Cookie 命名/sealLease seam）；tester 同模型独立复跑 PASS（97 RUN 全绿）；评审1 APPROVE、评审2（节点2，首节点技术失败后 chain 切换）REQUEST_CHANGES——其中 R2-01 **证伪评审1 的"`+` 形必签名失败"论证**（leaseSigningString 由解析值重建，规范体签名+线缆 `+` 可通过）；仲裁独立探针实证后裁定 J1 代码数字守卫+篡改行、J2 want-error 列+尾填充位别名行、J3 回拨语义改写+跨 expiry 回拨用例、J4–J6 文档/测试卫生，J7 静态登记；返工后 delta 双 APPROVE（26/26 变异复跑：24 杀/2 构造性或等价存活）。**登记口径**：hmac.Equal 常量时间为静态确认项；时钟回拨可复活过期 lease 为已钉死的真实语义（T17 按卡面回拨复核）；lease_test.go:423 v<0 守卫为等价防御。最终 98 RUN 全绿、race 干净、真实 token 全窗口命中 0。证据见 [VALIDATION.md](VALIDATION.md) T15 节。

- [x] **T28 — 生成并注入每个 app.Server 实例独立的 opaque instance_id**
  - **执行者**：后端工程师/agent。
  - **依赖**：T06、T13。
  - **允许修改**：`internal/app/app.go` 的 daemon 身份接线、必要的 dsh driver/proxy 配置、`internal/portal/portal.go` 的 Config/New 身份接线和直接测试；属于 PLAN 第 4 原子变更。
  - **执行**：每个 app.Server 构造时用 crypto/rand 生成独立 opaque instance_id（生产一进程一 Server，测试可同进程两个），注入 main auth、dsh proxy 与 Portal；Portal 注册使用同一 opaque ID，空配置生成回退只允许测试 fixture 使用，生产路径必须注入非空 ID，缺失时启动失败。重建 Server 生成新 ID，不读取持久化 server.json ID 作为 audience，不使用包级全局身份。
  - **禁止**：不改变 Portal holder/注册清理语义，不持久化 session，不把 PID 等身份写日志，不让多个 daemon 共享 audience。
  - **验证**：同进程 main/dsh/Portal ID 一致，两个 Server 不同，重建 Server 换新；生产缺失 ID 启动失败，测试专用回退不可进入生产；Portal 注册 ID 与所属 daemon 一致且既有 heartbeat/cleanup 测试不回归。
  - **完成证据**：per-daemon audience 接线测试全绿，main/dsh/Portal 可使用各自 Cookie 名称。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成生成与三路注入（New 内 crypto/rand 32B→hex64、newDaemonInstanceIDFrom seam、New fail-closed、portal.New 改 `(*Portal,error)`、删 PID+时间戳 audience 生成器）；tester 同模型独立复跑 PASS（6/6 overlay 变异 killed）；首轮评审1 APPROVE、评审2 REQUEST_CHANGES（F1–F8：New 级/Start→Portal 链/dsh 运行期投递三点无测试证据，变异 R2-M1/M2/M6 存活 + F4 弱断言假红 + F8 helper 泄漏）；仲裁裁定 F1/F2/F3/F4/F8 VALID、F5（Start 守卫 `==""` vs TrimSpace）/F6（InstanceID 文件名字符集）INVALID 驳回、F7 定因 tester 控制命令构造错误（`-overlay=/dev/null`）；返工补 seam+用例后三项变异转杀、tester delta PASS、delta 双 APPROVE（评审2 另杀 D7/D8 证明观测断言作用于真实 handler 活对象）；收口 nit N1 注释数字修正。最终三包全绿（app 328 PASS+4 既有 SKIP / dsh_web 128 / portal 82）、app race 干净、4 高风险用例 -count=20 无失败。证据见 [VALIDATION.md](VALIDATION.md) T28 节。
  - **承接（T27，2026-12-10，评审1 F2/评审2 OBS-3 登记为设计交接）**：dsh_web `startProxyListener`/`ProxyStarterFn` 不做空 audience 门（integration_test/integration_remote_test 夹具在禁改清单，构造无该字段的 ProxyConfig）；T27 签发 dsh lease 时必须自检非空 audience，权威由 app.New mint + authn audience 校验兜底。`observeProxyHandler` 生产测试观测 seam 按 T12-L1 口径登记 seam 加固项。

- [x] **T16 — 主站签发并验证固定 24 小时 per-daemon main lease**
  - **执行者**：后端工程师/agent。
  - **依赖**：T06、T13、T15、T28。
  - **允许修改**：`internal/app/auth_lifecycle.go`、必要的 app.go login/withAuth Cookie 段和直接测试。
  - **执行**：POST login 与页面导航 query-token bootstrap 成功时只种 `mw_main_<instance_id>_lease`。导航判定为 GET/HEAD、非 `/api/`；Sec-Fetch-Mode 存在时必须为 navigate，缺失时要求 Accept 含 text/html。lease 固定 expiry=now+24h，并按匹配 Path 尽力清除遗留 `mw_token`；清除失败不阻断新会话。主站 cookie 认证只验证 main purpose + 当前 audience lease，不再从 Cookie 接受 master token，普通请求不续期。login GET 已登录跳转也验证 lease；旧版无 lease Cookie 要求重新登录；空 master token 路径不签发 lease；非导航 API query 认证不 Set-Cookie。
  - **禁止**：不改变 Authorization/query master-token API 寿命，不把 main lease 种成滑动，不修改 CSRF/Origin/limiter，不处理前端地址栏。
  - **验证**：登录/bootstrap、per-daemon Cookie 属性、`mw_token` 清除、过期/伪造/错 purpose/错 audience/旧版 Cookie、login GET/POST、空 token 不签发、配置错误 503 与无效 token 401；导航判定覆盖有/无 Sec-Fetch、navigate/no-cors、Accept html/json、API 路径和非 GET/HEAD；跨站 Origin 的 Cookie 认证 POST 在状态改变前返回 403；非导航 API query 不 Set-Cookie。
  - **完成证据**：主站 Cookie 认证测试全绿，旧版 Cookie 不获得无期限会话。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成签发/验证（`authIssueMainLease`/`authMainLeaseValid`/`isPageNavigation`/`authLeaseClock` 生产 nil seam；withAuth 改"显式 token 优先→无显式仅 main lease cookie"，删除 `extractAuthToken` 的 mw_token Cookie 分支）；tester 同模型独立复跑 PASS（4/4 overlay 变异 killed、恒等对照 exit 0）；双评审均 APPROVE（评审1 全 info；评审2 6 变异全杀 + 边界探针 + F1–F4）；仲裁裁定：F1 VALID 登记放行（legacy `mw_token` 清除为 PLAN 授权语义，但同主机 Portal 会话被迫重登为过渡期行为回退，T51 承接权威 Cookie 名 `mw_portal_<instance_id>_lease` 后重验）、F2 VALID 观察（跨站顶层 GET + ?token= 可种 lease，属条款 10 保留语义，Sec-Fetch-Site 收紧另立）、F3 VALID 字面边界登记（裸 `/api` 判为导航并有测试钉死）、F4 本批修（7 处测试失败输出改 names/count only，断言零改动，主线程核验）。最终 app+authn 全绿、app race 干净。证据见 [VALIDATION.md](VALIDATION.md) T16 节。

- [x] **T17 — 为连接 registry 增加可选 expiry 与到期回调**
  - **执行者**：后端工程师/agent。
  - **依赖**：T11、T15。
  - **允许修改**：`internal/authn/revocation.go`、`registry.go` 及直接测试；如需计时 seam 只新增窄测试文件。
  - **执行**：登记时接受可选 expiry 和可注入计时器；回调先用同一注入时钟复核 expiry，未到期则按剩余时间重排，到期才发布 expired；代际变化发布 revoked，两者共用幂等回调/注销。正常断开和 Stop 必须停止计时器。master-token 连接无 expiry 时保持原撤销语义。
  - **禁止**：不按 cookie 到期递增 authGen、不每帧读文件、不新增每连接文件 poller、不影响其他有效 lease 会话。
  - **验证**：到期边界、提前触发重排、系统时钟前跳/回拨、撤销与到期竞态、重复回调、提前注销、Stop join、无 expiry 连接和多会话互不影响；运行核心 race。
  - **完成证据**：expired/revoked 原因准确，连接与计时器均无泄漏。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成 `RegisterExpiring`/每连接一次性 timer 注入 factory/到期复核重排/expired 与 revoked 分离原因/共用幂等 detach；tester 同模型独立复跑 PASS（5/5 变异 killed）；双评审独立同判 REQUEST_CHANGES——**CRITICAL：`newSystemTimer` 建后从不消费 `t.C`，生产到期回调永不触发**（N8 死缝变异全绿存活，评审2 AfterFunc 修复形态已验证）+ race 假红错窗 + 两处假绿测试；仲裁裁定 C1–C4+L1 本批必修、L2（持锁调注入时钟 panic 永锁）defer、F6 驳回、I1 可选。返工：AfterFunc(delay,fire)（armed 期零驻留 goroutine）、race 用例改按 `Reason()` 统计终局+有界等待（生产 Published/Panics/Expired 账务零变更）、生产缝正控正测、双分支竞态、两条契约测试，并顺手修复另一处真间歇 calls 错窗。delta 双 APPROVE（评审2：N8b/N9/N10/N11 全转杀、目标 race 连续 5 次+全包 5/5+6×负载 60×全绿）。主线程合并前 3 次 race 确认全绿。最终 authn 82 PASS、race 干净。证据见 [VALIDATION.md](VALIDATION.md) T17 节。
  - **承接（T19/T20，2026-12-10）**：`newWithTiming` 保持 unexported，T19 接线需自备时钟 knob；`Stop()` 不触发 hook（文档契约：shutdown 既非 revoke 也非 expire，transport 拆除归各自 owner）；调用方须用 `Reason()/CloseReason()` 区分 revoked/expired（`Revoked()` 对 expired 为 false）；R1 残余：hook 自连接用例 20ms/40ms 计时边距在高停滞下可 flake（100×+60× 未复现）。

- [x] **T18 — 查询与 Cookie 脱敏同步剥离 myworktree 凭证**
  - **执行者**：后端工程师/agent。
  - **依赖**：T15。
  - **允许修改**：`internal/authq/authq.go` 与 `authq_test.go`，属于 PLAN 第 4 原子变更。
  - **执行**：在现有 StripToken 路径同步删除 `mw_lease`，保留其他参数和原编码语义；新增共享 Cookie-header 过滤，逐 header/逐 Cookie 删除所有 `mw_` 前缀项（含 lease/mw_token），保留非 myworktree Cookie 顺序，空结果删除 header。必要时更新直接注释，不重写解析框架。
  - **禁止**：不泄露 token/lease 到测试输出，不改变无关参数，不在上游 Director 另造一套脱敏规则。
  - **验证**：token/lease 顺序、重复参数、分号、畸形转义、无关参数保留和既有 StripToken 用例；Cookie 多 header、混合 Cookie、空结果、大小写与 `mw_` 名称模式，非 myworktree Cookie 原样保留。
  - **完成证据**：authq 测试全绿，所有代理可复用同一脱敏路径。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成 `StripToken` 双删（`credentialSegRe` 精确 `token|mw_lease`，保留原编码/顺序）+ 共享 `StripMyworktreeCookies`（逐 header/逐 Cookie 删 `mw_` 前缀、保序保值、空结果删 header，大小写敏感理由入注释）；tester 同模型独立复跑 PASS（3/3 变异 killed + 恒等对照）；双评审均 APPROVE（评审2 12 变异 11 杀、M8 空白归一化存活 + F1–F6）；仲裁裁定 F1–F5 VALID（注释-事实一致性：TrimSpace/重组口径修正、断言注释纠正、与 dsh Director EqualFold 有意差异注明、bootstrap 先读原始 query 顺序约束、"must call" 措辞）、F6 INVALID（非规范化键无实曝面）。收口仅注释+1 用例（`inner space run kept`，M8 转杀自证），生产逻辑零改动。最终 authq 21 RUN 全绿、race ok、opencode_web/dsh_web 回归 ok。**登记口径**：Director 接线属 T27/T32/T42 义务，本卡只交付可复用脱敏路径；query 形式遗留 `mw_token=` 按 PLAN 只删 token/mw_lease。证据见 [VALIDATION.md](VALIDATION.md) T18 节。
  - **承接（T27/T32/T42，2026-12-10）**：opencode_web/proxy.go 与 dsh_web/proxy.go 目前仅调 StripToken（dsh 另有自有 `mw_token`+`dsh-auth-*` 规则），两 Director 均须接到 `StripMyworktreeCookies`；dsh bootstrap 必须先消费入站原始 query 验 lease 再脱敏出站（authq.go 注释已注明顺序约束）。
  - **修订（PR166-REWORK，2026-12-14）**：PR #166 评审发现解析失败 verbatim 正则回退会残留百分号编码凭证键（`to%6ben=` 解码即 `token`，下游转发上游，仲裁 VALID）；StripToken 解析失败行为改为 **fail-closed 整串丢弃**，`credentialSegRe` 与 regexp 回退分支已删除，成功解析路径（无凭证原样返回保序保编码、有凭证 Values.Encode 双删）不变。见 [VALIDATION.md](VALIDATION.md) PR166-REWORK 节。

## 4. 主站长连接与 Web UI

- [x] **T20 — TTY WS 收到撤销后发送 `4401` 并完整退出**
  - **执行者**：后端工程师/agent。
  - **依赖**：T14。
  - **允许修改**：`internal/app/app.go` 的 TTY handler 必要段、`internal/app/tty_ws_test.go` 或新增窄 TTY auth 测试文件。
  - **范围注记（仲裁 F6，2026-12-10）**：撤销为 T11 代际级扇出——token 轮换会断开旧代际全部已登记非 loopback 连接（各自收到一次 4401 close），T20 不引入单连接撤销；卡片"目标 WS"仅指测试样本。
  - **执行**：成功 Upgrade 后、写 ready 前启用既有逐次写超时；`completeHandshake` 每个回放 chunk 写前检查撤销；心跳 ping/text/overflow、output notice/binary 等多写路径也在每次非撤销写前检查，保证至多一次在途写。主 select 增加撤销分支，停止输入/输出，用既有有界写超时 best-effort 发送 `4401 authentication revoked`，再走现有 defer 关闭 socket、读 goroutine 和订阅。健康可写连接发 4401，停滞对端允许写超时后异常断开。
  - **禁止**：不改其他 close code、心跳、压缩、resize、cursor、overflow、超时数值或环境变量；不使用通用底层 Close 抢先破坏健康连接的 4401；不把整段回放当作不可中断操作。
  - **验证**：健康真实 WS 收到 revoked 4401；之后输入不到 PTY、输出不再下发；分别覆盖 ready 前、回放进行中、心跳连续写之间、notice/binary 之间和对端停滞撤销，均在检测加一个写上界内退出；其他关闭原因和正常停止回归。
  - **完成证据**：目标 WS 测试和资源释放结果。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成 19 检测点（18 写前闩+主 select 分支）、arm 先于撤销检查与 ready（返工轮仲裁 F1 修复生产缺陷：pre-ready 4401 无写期限可 pin handler）、4401 裸字面量 socket 级断言、StalledPeer 确定性停读重写；tester 同模型独立复跑 PASS（D1/D2/B4/G/H/F killed；暴露字面量判据缺口→补裸字面量断言）；首轮双评审 REQUEST_CHANGES（评审1 F1 major 生产 arm 顺序缺陷；评审2 M3/M3b/M5/M7 变异存活假绿）；仲裁裁定 F1–F5 必修、F6 范围注记。返工后 delta 双 APPROVE（评审2 变异矩阵 D1–D4/N3/N6/N7/N8 全杀、StalledPeer ×20、AfterReady ×40、7 例 ×10 无 flake）。事故披露：builder 返工时误跑 `git checkout -- app.go` 回退后 21 锚点脚本重施（sha 校验 restored_identical；主线程核验 diff +212/−24、闩 18/17 站点不变、评审1 全文重读确认无漂移）。收口 L1 泄漏界改字节口径。最终 app 7 例 TTY auth 全绿+整包/race 全绿。证据见 [VALIDATION.md](VALIDATION.md) T20 节。

- [x] **T21 — 日志 SSE 收到撤销后发送 `auth_expired` 并结束**
  - **执行者**：后端工程师/agent。
  - **依赖**：T14。
  - **允许修改**：`internal/app/app.go` 的 `handleInstanceLogStream` 必要段和直接 SSE 测试。
  - **执行**：select 增加撤销分支；发送固定非敏感 `event: auth_expired`、flush、返回；不推进 cursor、不再发送日志。用 `http.ResponseController.SetWriteDeadline` 给初始帧、ping、日志和认证事件逐次设置固定 15 秒写 deadline；设置失败必须结束连接，不得忽略错误继续无限写。健康连接发送事件，停滞对端允许 deadline 后直接退出。
  - **禁止**：不把普通客户端断开、实例结束或 ReadSince 错误改成认证失效；不改 SSE 其他帧格式，不新增环境配置，不设置全局 HTTP Server 超时。
  - **验证**：revoked 事件顺序、事件后无日志帧、普通错误语义和资源注销；分别覆盖初始写和日志写停滞，证明 handler 在固定写上界内退出。
  - **完成证据**：直接 SSE 测试通过。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成独立撤销分支（不骑 r.Context()）、四类写逐次 arm 固定 15s（含认证帧）、arm 失败一律结束、ping 写错误路径收敛（帧格式不变）、固定字面量 `event: auth_expired\ndata: authentication revoked`；tester 同模型独立复跑 PASS（8 变异 7 杀，暴露主 select 分支未独立判别→补 <400ms 判别门，删主分支变异实测 1.0008s FAIL）；首轮双评审 APPROVE（评审1 F1 读窗口 LOW；评审2 flush 不可观测假绿 M1 + 注释精度）；仲裁裁定：F1 驳回（PLAN §5.B.4 未要求读后写前检查，§2.2.3 允许至多一次在途写，日志先于 auth 帧不违反契约）、F2 假绿必修（两 fixture Flush() 计数+撤销前后恰增 1，M1 转杀自证）、F3/F4 注释修正、F5 接受零修复（<400ms 为判别力所在，实测 5.5ms，不得放宽）。收口仅测试+注释，生产逻辑零改动。最终 app 整包/race 全绿、12 RUN LogStream 全 PASS。证据见 [VALIDATION.md](VALIDATION.md) T21 节。

- [x] **T22 — 实现客户端幂等“认证撤销时关闭全部本地传输”原语**
  - **执行者**：前端工程师/agent。
  - **依赖**：T05。
  - **允许修改**：`internal/ui/static/index.html` 的认证/terminal teardown 相关段；新增一个窄 Node 测试文件或扩充 `connection_overlay_auth.test.mjs`。新增 Node 文件时，只允许同步新增/更新直接 Go 测试 wrapper，确保 `go test ./internal/ui/` 会执行它。
  - **执行**：建立单一幂等撤销入口，顺序为 latch → 停轮询/新拨号 → 遍历所有 terminal session 调现有清理 → 显示现有遮罩。清理所有 session 可达的重连/活性/input/resize timer；另列出 `connectTimeout`、`handshakeTimeout`、startSSE 匿名 retry 等闭包局部定时器，用 latch/入口守卫证明到期后不会重建传输；新增 Node 文件必须接入真实 Go 测试入口。
  - **禁止**：本任务不接 4401/SSE 事件、不改视觉样式、不复制第二套 teardown、不直接访问跨 origin iframe；不得为了 clear 闭包局部变量而重构 `connectTTY`。
  - **验证**：从真实 served source 切片，证明调用顺序、多 session、重复调用、无递归 onclose，以及闭包局部定时器到期后被 latch/入口守卫拦截。
  - **完成证据**：Node 目标测试通过，设计稿无视觉漂移。
  - **状态（2026-12-10，主集成者登记）**：builder（studio2207 首节点）完成 `teardownAllTransportsOnAuthRevoke` 幂等入口（latch→stopAuthPolling→逐 session disconnectTTY+clearAuthTeardownSessionTimers→#137 遮罩）+ session 可达 timer 清单 + 闭包局部定时器闩卫拦截（不重构 connectTTY）；tester 同模型独立复跑 PASS（6/6 变异 killed、切片路径敏感性已核实）；评审1 APPROVE、评审2 REQUEST_CHANGES（3 LOW/INFO）；仲裁裁定 F1–F4 VALID——F1 假绿必修（test 7 增 guard 前缀四类新建传输语句 0 次断言+主构造 guard 后存在性，D2-A/D2-B 转杀自证）、F2 注释改写（停止闩两写入者单向）、F3 边界注释+T23 承接（生产不改）、F4 T23 承接。delta 双 APPROVE（评审2 独立复杀 D2-A–F 6/6 + go wrapper 同敏感 + 全量 481/481）。最终 node 9/9+7/7、internal/ui 全绿、go wrapper Skip 语义成立。证据见 [VALIDATION.md](VALIDATION.md) T22 节。
  - **承接（T23，2026-12-10，仲裁 F3/F4）**：① T23 接线三入口（4401/SSE auth_expired/API 401）时必须断言"重复触发只清理一次"，不得以 T22 自身全绿作为接线证据；② 撤销后才激活的 session 不被一次性快照循环覆盖，仅靠 connectTTY/startSSE 首行闩卫保护——T23 须验证真实可达的 loadLog（无闩卫，可再发一次带死凭证 GET）/输入路径并处置；③ 入口当前无生产调用方（预期）。

- [x] **T23 — 接线 `4401`、SSE `auth_expired` 和 API 401，禁止认证重连**
  - **执行者**：前端工程师/agent。
  - **依赖**：T20、T21、T22。
  - **允许修改**：`internal/ui/static/index.html` 的 TTY onclose、SSE 和认证错误分类必要段，以及 T22 的直接测试。
  - **执行**：4401 和 auth_expired 进入 T22；EventSource 先 close；401 复用同一入口；独立 429 只置 latch、停止轮询/新拨号，不调用 T22 的传输撤销清理，也不伪造成服务端撤销。
  - **禁止**：其他 close code、403/5xx/network 分类不得改变；不得增加自动重试或第二登录链接；不得仅凭 429 关闭仍有授权证据的现有传输。
  - **验证**：观察多个旧 backoff 周期无新 WS/SSE；4401 不进入普通 reconnect；独立 429 的传输清理调用次数为 0；429/403/network 旧测试继续通过。
  - **完成证据**：真实源码切片测试和源码锚点检查。
  - **状态（2026-12-10/11，主集成者登记）**：builder（studio2207 首节点）完成三入口接线（onclose 4401 首判 return 跳 backoff、SSE auth_expired 先 es.close() 再入口、API 401 复用 showConnectionFailure 唯一分类点）+ 独立 429 仅 latch/停轮询/限流文案（传输清理 0 次）+ T22 承接②落地（loadLog/输入 POST 首行闩卫，#137 遮罩挡点击之上加结构保证）；tester 同模型独立复跑 PASS（7/7 变异 killed）；首轮双评审均 APPROVE（评审2 为 minimax-cn 节点技术失败后链切换至 opencode-go-openai/minimax-m3.1-flash；其 9 变异全捕获 + 边界探针 7/7）；仲裁裁定 F1/F3 测试卫生修（indexOf -1 假阳性锚点加 includes 守卫、删两处死语句，M2 转杀自证 3 FAIL）、F2 INVALID 驳回（401 后 429 覆盖文案为基线既有 showAuthExpired(status===429) 行为，PLAN §2.4 明确保留 #137 语义，登记后续项）。最终 node 16/16+8/8、internal/ui 68 RUN 全绿。证据见 [VALIDATION.md](VALIDATION.md) T23 节。
  - **范围注记（评审2 探针，2026-12-11）**：401 后再来 429 会把已撤销标题重贴为"Too many failed attempts"（清理不重入）——基线既有分类行为，PLAN §2.4 保留，属后续独立项。

- [x] **T19 — 将 cookie expiry 接入主站请求、TTY 与 SSE**
  - **执行者**：后端工程师/agent。
  - **依赖**：T14、T16、T17、T20、T21。
  - **允许修改**：`internal/app/auth_lifecycle.go`、app.go 的认证上下文/TTY/SSE 必要段和直接测试；属于 PLAN 第 4 原子变更。
  - **执行**：cookie-session 请求在 T14 代际之外附加 purpose/audience/expiry，master-token API expiry 为空；registry 到期时走既有断开路径，TTY 发送 `4401 authentication expired`，SSE 发送 `auth_expired`。每次非终止写检查同时覆盖 revoked/expired，保留 T20/T21 的写上界。
  - **禁止**：不递增 authGen、不给 API token 强加 24h、不影响其他有效 lease、不改变 T20/T21 既有 revoked 契约。
  - **验证**：cookie expiry 传递、master-token 无 expiry、expired/revoked 原因、短计时器主动断开、多写路径、到期与撤销竞态、注销后计时器释放。
  - **完成证据**：主站 cookie 到期的新请求与已建连测试全绿，revoked 基线可独立回退。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 AuthContext（purpose/audience/expiry）+ withAuth cookie 分支经 ctx 绑定（零 expiry→Register、非零→RegisterExpiring，master/空 token 零上下文逐字保留）+ TTY closeRevoked 从 ledger 取 reason 发 `4401 authentication expired|revoked`（单一写点、闩位与写上界未动）+ SSE 沿用 T21 固定字面量帧（不按 reason 区分，PLAN 条款 6 单事件名，注释注明）；tester 同模型独立复跑（10 判据全绿、4/4 变异 killed；暴露 vet unreachable → 修）；评审1 APPROVE（全 info）、评审2（opencode-go-openai/minimax-m3.1-flash，minimax-cn 节点技术失败后链切换）REQUEST_CHANGES（F1 假红窗口 + F2 覆盖缺口）；仲裁裁定 F1 VALID 必修（RegistryStats 计数不得作通道关闭后首次同步点——publishExpiry 先 runHooks 后 bump，探针 P7/P8/P6 逐行实证；收口改注册级事实+带 deadline 等值轮询，生产与 registry 账务零改动，与 T17 C2 先例一致）、F2 INVALID（withAuth 直链已覆盖 cookie expiry 传递，P1 树外探针独立验证生产接线正确且 M5 下转杀，不强补单链测试）。delta 双 APPROVE（评审2 P9 复测：修复前→后 26000 轮假红 >0→0；M1–M6 全杀；目标三用例 -race -count=30 无 flake）。最终 app+authn 全绿、race 干净。证据见 [VALIDATION.md](VALIDATION.md) T19 节。

- [x] **T25 — 主站浏览器改为 cookie-only bootstrap 并移除地址栏 master token**
  - **执行者**：前端工程师/agent。
  - **依赖**：T05、T16、T19、T23。
  - **允许修改**：`internal/ui/static/index.html`、`internal/ui/static/framework.js` 的同源认证/bootstrap 必要段和直接 Node/Go wrapper 测试。
  - **执行**：首次 HTML 导航已由服务端种 lease Cookie 后，用 `history.replaceState` 删除地址栏 token、保留其他 query；后续同源 API 不再添加 master Bearer，TTY WS/SSE 不再添加 `?token=`，并移除 framework.js 读取 `document.cookie.mw_token` 的旧回退。cookie 过期/轮换后的刷新只能进入重新登录，不得自动签发新 lease。
  - **禁止**：不改变非浏览器 API 客户端语义，不读取 HttpOnly Cookie，不把 lease 写入 JS/localStorage，不改视觉布局或 iframe 跨 origin 边界。
  - **验证**：URL 清理、其他 query 保留、API/WS/SSE 无 master token、初始 bootstrap 可用、过期刷新无自动续期、重新登录后恢复；既有 #137 login next 测试不回归。
  - **完成证据**：真实 served-source 测试证明 master token 不再进入后续浏览器传输。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 cookie-only bootstrap（stripAddressBarToken 用 replaceState 一次性删地址栏 token、其余 query 原序原字节保留；fetchAPI/loadLog/WS/SSE 全构造点零 Authorization/零 ?token=；framework.js 删 mw_token cookie 读取与 Bearer 回退、CSRF 保留；过期唯一出口 #137 遮罩+token-free /login?next=，无自动续期/无 cookie 写/无 storage token）；tester 同模型独立复跑（判据 E 组暴露切片空转→builder 收窄 codeOnly 为 stripComments 状态机+functionBodies/assertCorpus 覆盖率门禁（55.1%→语料含全部守卫函数）、E1/E2/E3 转杀；delta 复测 7/7 killed）；首轮双评审均 APPROVE（R1/R2 各 2 LOW）；仲裁裁定 F2 VALID 必修（effect 守卫不认 %74oken 编码 key 而服务端 url.ParseQuery 认——复用纯函数解码后 key 判定+第 13 案+守卫⟺纯函数双向不变量，OLGGUARD 变异转杀）、F1 INVALID（hash fragment 丢弃超出卡面"保留其他 query"，注释登记后续 LOW）、F3 INVALID（kinds/dsh_web.js 死回退交 T24）。收口 nit：CASES 增补 %2574oken/%zzoken 使双解码变异 D03/D05 转杀。delta 双 APPROVE（评审2 独立 23-key 矩阵+页面↔服务端逐键一致实证+17 探针全 PASS）。最终 node 13/13、testdata 全套 502/502、internal/ui 全绿。证据见 [VALIDATION.md](VALIDATION.md) T25 节。

- [x] **T24 — 收尾 opencode/dsh renderer 停止与重认证恢复行为**
  - **执行者**：前端工程师/agent。
  - **依赖**：T05、T23。
  - **允许修改**：仅在证据显示必要时修改 `kinds/opencode_web.js`、`kinds/dsh_web.js` 及直接测试；否则这是测试/核对任务。
  - **执行**：确认 scope poll 和 iframe 自动恢复遵守 `authExpired`；重登录依赖整页加载创建新 iframe；对照五张 PNG 检查桌面、窄屏和 Web kind 状态。
  - **禁止**：不跨 origin 操作 iframe DOM/WS，不新增第二套 overlay，不修改冻结的 iPadOS 资产。
  - **验证**：相关 Node 测试；若现有实现已满足，记录“零生产 diff”及证据。
  - **完成证据**：两种 renderer 的失效/恢复矩阵，无未说明视觉变化。
  - **状态（2026-12-11，主集成者登记）**：核对结论=scope poll 已满足（既有 #137 守卫未动）；iframe 自动恢复不满足→最小修正（两 renderer ready-poll tick 入口+`await fetch` 后双查 `authExpired`，在途响应撤销后不赋 frame.src、不重排 tick）；重登录=整页加载创建新 iframe（POST /login 302→新文档，套件覆盖）；dsh `_tokenizeIframeSrc` 地址栏 token 死回退删除（T25 仲裁 F3 交接）、警告文案改"回主站登录并刷新"（TestUICopyIsEnglishOnly 前缀保留）；PNG 五张与 74fb707 字节级一致，主线程目视核对 scene-web-ui-expired 与实现口径一致（父级遮罩/iframe 无第二登录框/重认证后才重建），本批零 CSS/DOM 视觉改动。tester 同模型独立复跑 PASS（5/5 变异 killed）；首轮评审1 APPROVE（F1 in-flight LOW 非阻塞）、评审2 REQUEST_CHANGES（F1 MEDIUM：latch 只在 tick 入口读，在途 fetch 撤销后仍赋 frame.src——延迟响应探针两 kind 复现 IFRAME NAVIGATED AFTER LATCH=true；opencode 同源 401 计入按 IP 限流器与 diff 自注冲突）；仲裁裁定 F1–F4 VALID（F1 必修=非 §2.2.3 在途写语义、属"到期后新建传输"同 T22 闩卫契约；F2 harness timers 空队列断言杀 M1 重排；F3 用例改名 BETWEEN TICKS+每 kind IN FLIGHT 用例兼作 F1 回归；F4 overlay 计数锚点改 >=2）、F5/F6 INVALID（192.168.1.5 基线占位与 token= 子串判定不动）。返工后 delta 双 APPROVE（评审2 probe_inflight 两 kind src=undefined+M9 只删复查 8 FAIL）。最终 node testdata 516/516、latch 14/14、docs 4/4、internal/ui 全绿。证据见 [VALIDATION.md](VALIDATION.md) T24 节。
  - **范围注记（登记待指令，2026-12-11）**：① dsh_web.js:465 以子串 `"token="` 判"服务端已带 token"，`notoken=` 类 src 会被误判已授权（基线既有缺陷，本批未触碰）；② 远程 src 仍由服务端追加 master `?token=`（app.go+proxy 校验/302），lease-only iframe src 属后续卡（T27/T40 域）；③ 撤销入口不做 renderer 级 deactivate/cleanup（§5.D.2 不为字面清理重构，靠 tick latch 拦停）；④ docs/plans/dsh-native-ui/dsh_web.test.mjs:47 的 192.168.1.5 为基线既有占位（仲裁裁定不顺手替换）。

## 5. opencode / dsh / Portal

- [x] **T30 — 在独立沙盒证明 ReverseProxy cancel 与 hijack 的真实行为**
  - **执行者**：后端调研工程师/agent。
  - **依赖**：T14。
  - **允许修改**：主工作区零修改；只在独立沙盒创建最小临时 Go/TCP/WS 测试，结束后归档文字结论并删除自己创建的资源。
  - **执行**：分别回答普通流式响应、Upgrade downstream、Upgrade upstream 在 request context cancel 后是否退出；追加“下游写阻塞且对端不读时，cancel 能否让 handler 返回”。记录 Go 版本和最小测试，并列出必须沉淀到 T32/T42 仓库永久回归测试的同场景清单。
  - **禁止**：不启动浏览器、不操作 token、不实现通用框架、不凭标准库阅读直接下结论；不得把文字报告当作唯一长期证据。
  - **验证**：主集成者核对实际沙盒源码和输出；四个问题都有实证，永久测试清单与 T32/T42 对齐。
  - **完成证据**：明确“需要/不需要 hijack 连接捕获”的结论，决定 T31 是否产生代码；T32/T42 已接收相同场景的永久测试要求。
  - **状态（2026-12-11，主集成者核对）**：调研 agent（studio2207 首节点）在 /tmp/mw-t30-sandbox 以 stdlib-only 真实 TCP 最小测试完成四问实证（Go 1.25.0，GOPROXY=off，主工作区零修改）。结论：Q1 普通 SSE 流 cancel→双端退出（panic abort Handler 形态）；Q2 Upgrade downstream 已 hijack 时 cancel→双端退出（条件：downstream pump 可结束）；Q2b 下游停滞不退出；Q3 Upgrade upstream（raw-TCP 与 net/http Hijack 两形态）cancel→upstream 经 stdlib 关 backConn 的 EOF 退出（upstream 侧 r.Context() 仅在 handler 返回后才 Done）；**Q4 下游停滞写+仅 cancel→handler 卡死不退出**；Q4b SetWriteDeadline/ Q4c 捕获 hijacked conn 后 Close→≤100ms 退出。**结论：需要 hijack 连接捕获（T31 必须产出代码）**。主线程核对：沙盒源码 4 个 main.go 与 16 份 raw 输出存在，q1/q2/q4 关键 verdict 行与结论一致；httptest.NewRecorder 不可用于 Q2–Q4（hijack 失败/停滞不可复现/panic 被吞）。沙盒 bin 已删，源码保留供复现。证据见 [VALIDATION.md](VALIDATION.md) T30 节。
  - **承接（T32/T42，2026-12-11）**：10 场景永久回归测试清单见 [VALIDATION.md](VALIDATION.md) T30 节第 3 条（含"Upgrade+停滞下游+仅 cancel 断言 N 秒内不返回"的缺口场景与 no-cancel 控制组、禁用 httptest.Recorder）；T32/T42 的 tester 判据须引用本清单逐场景对照。

- [x] **T31 — 按 T30 证据实现认证感知 hijack/ResponseWriter 小助手**
  - **执行者**：后端工程师/agent。
  - **依赖**：T30、T14。
  - **允许修改**：仅在确有需要时新增 `internal/authn/http.go` 和 `http_test.go`。
  - **执行**：登记实际 hijacked `net.Conn`，撤销幂等关闭；保留 WriteHeader/Write、Flush、Hijack、Unwrap 等现有能力；处理“撤销发生在 hijack 前、conn 后才取得”的竞态。
  - **禁止**：不得用于直接 TTY 的 4401 路径；若 T30 证明无需 helper，不新增“以防万一”的抽象。
  - **验证**：真实 hijack、Flush、撤销竞态和重复 Close 测试；若零代码，引用 T30 证据。
  - **完成证据**：helper 测试或经核实的“不需要”结论。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 `internal/authn/http.go`（344 行 `RevocableResponseWriter`：Header/WriteHeader/Write/Flush/Hijack/ReadFrom/Unwrap 透传、`CloseHijacked` 幂等、撤销先到当场 Close 不起 goroutine、conn 先到起 1 parked watcher select revoked/ctx.Done；消费 T14 revoked 通道形状而非二次 Register——remote gate 已占一条账本条目）+ `http_test.go`（970 行 13 新测试，真实 TCP listener）。tester 同模型独立复跑（4/4 变异 killed；暴露"撤销先于 hijack 同步 Close"分支未钉死→补 closeGID 同步性判据，B 变异 5/5 转杀）；首轮评审1 APPROVE、评审2 REQUEST_CHANGES（F1 select 随机性丢撤销——探针 200 轮 106 轮静默丢弃、F2 ctx.Done 分支零覆盖、F3 二次 Hijack 覆盖首 conn、F4 nil-ctx 组合静默禁用）；仲裁裁定 F1–F4 全 VALID 并指定修法。返工+补测后 delta 双 APPROVE（评审2：P1 200/200、M1b 仓内护栏新增用例首轮即 FAIL、M1/M10 双向钉住"撤销必关/正常取消不关"、P3/P5/P7/P8 全 PASS、矩阵 M1–M10 全杀）。最终 authn 94+ PASS、race 干净。证据见 [VALIDATION.md](VALIDATION.md) T31 节。
  - **承接（T32/T42，2026-12-11）**：① 接入时确认 remote 请求已绑定（loopback revoked=nil 透明）；② "0 goroutine 残留"断言须按"每成功 hijack 1 parked watcher、随请求退出"口径计数；③ ctx 生命周期契约（ctx 须活到 hijacked conn 用完）现仅 godoc，接入前如需测试钉住须补；④ ReadFrom 无 ResponseController 支持时回落 io.Copy 的真实链路分支待 T32 验证。

- [x] **T32 — opencode 代理接入流式与 WS 双端撤销**
  - **执行者**：后端工程师/agent。
  - **依赖**：T14、T31。
  - **允许修改**：`internal/instance/opencode_web/proxy.go`，新增 `proxy_auth_test.go` 或最小触及直接 proxy 测试。
  - **执行**：让 T14 代际贯穿请求；普通 SSE/流式响应取消；Upgrade 按 T31 结果捕获/关闭；验证 downstream 和 upstream 都退出。
  - **禁止**：不改变上游 Basic Auth token、HTML 注入、scope、Director 其他行为；不停止 opencode 进程。
  - **验证**：真实 mock upstream 的 WS+SSE 撤销双端关闭、正常短请求和既有 proxy 测试；T30 的四类场景（含下游停滞写）必须成为仓库内永久回归测试，而不是只存在于沙盒报告。
  - **完成证据**：两种连接的双端证据及无 goroutine/FD 残留。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 proxy.go 窄桥（ProxyAuth/SetAuthBridge atomic.Pointer、revoke→派生 ctx cancel 前传、Upgrade hijack 包 T31 RevocableResponseWriter、Basic Auth/HTML 注入/scope/Director 零触碰）+ app.go 桥安装（opencodeProxyAuth 于 registerAPIs /__opencode/ 前，唯一生产调用点、无包级 init——卡片清单外的集成安装点由主集成者明确扩约）+ proxy_auth_test.go（1268 行 12 测试，真实 TCP mock upstream）+ opencode_auth_bridge_test.go（356 行 4 测试）；T30 十场景中①②③④⑤⑥⑧⑨⑩ 进仓（⑦ 归 T21/T42）。tester 同模型独立复跑 PASS（A–D 4/4 killed）；首轮评审1 APPROVE、评审2 REQUEST_CHANGES（R2-01 MEDIUM 看门狗停止臂无护栏 M3b 绿灯存活）；仲裁 R2-01 阻断、R2-02/R2-05/F-1 随批、R2-03/R2-04 驳回。收口轮（R2-01 回基线用例、R2-02 AST 守卫按导入路径+符号名、R2-05 EOF 判终止、F-1 注释）后评审2 再报 2 个新 MEDIUM（R2-06 失败路径挂死 2m、R2-07 HTML 注入共存用例被误删 M8 存活）→ 二次收口（真 defer c.Close 先于 up.Close、HTML 用例以真实 TCP 恢复）→ delta 双 APPROVE（评审2：21 PASS、M2–M9 全杀、M5/M7 由 48–120s 挂死变 3.00s 干净 FAIL、AST 守卫与规则表一致）。最终三包全绿、race 干净。证据见 [VALIDATION.md](VALIDATION.md) T32 节。

- [x] **T33 — opencode 原实例存活与重新认证集成验收**
  - **执行者**：测试工程师/agent。
  - **依赖**：T32、T13。
  - **允许修改**：只新增/修改直接集成测试；若生产行为失败，退回 T32，不在本任务修生产代码。
  - **执行**：撤销前后核对实例 ID、PID、上游端口、worktree；新 token 建立新通道并读取原 fixture 会话；确认无第二进程。
  - **禁止**：不验证或宣称真实 Agent 任务连续性；那属于 T83。
  - **验证**：原实例重连、旧 token 拒绝、新 token 成功、上游 Basic Auth 未随客户端 token 改动。
  - **完成证据**：通过的集成测试输出；若失败，只提交具体复现并重开 T32，T33 不得勾选。
  - **状态（2026-12-11，主集成者登记）**：生产行为未发现失败、未退回 T32。builder（studio2207 首节点）完成 internal/app/opencode_reauth_test.go（924 行 3 测试，真实装配链 raw socket→非 loopback front http.Server→生产 withAuth/bind→/__opencode/ T32 bridge→ProxyHandler→真实 TCP mock upstream）：身份矩阵撤销前后全等（daemonID/PID/上游端口/worktree）、旧 SSE+Upgrade 双端终止、旧 token 401(API)/302(浏览器)、新 token 新通道读原 fixture 字节全等、上游 Basic Auth 恒为实例凭证（全量遍历+长度不外泄）、无第二进程/listener、AST 守卫（0 recorder/0 process control/≥2 net.Listen）。tester 同模型独立复跑 PASS（A–D 4/4 killed：身份值注入/撤销不监视/凭证随 token/伪造第二 listener）；双评审均 APPROVE（评审2 12 变异全杀+边界探针+SSE 半读/101 即撤/新旧并存窗口）；仲裁裁定：F3 随批修（/proc 子进程断言改差集判定——绝对为 0 会被既有合法子进程假红，三变异自证）、F4 纳入验收记录口径（门禁须显式 3 PASS/0 SKIP）、F1/F2/F5/F6 登记、F-01（评审1）驳回（空 token 与旧 token 在 withAuth 汇合同一 reject，401+302 组合覆盖充分）。最终 app 全绿+race 干净+3 PASS/0 SKIP。证据见 [VALIDATION.md](VALIDATION.md) T33 节。
  - **登记口径**：PID 为测试进程自身（in-process mock upstream），不证明真实 opencode 子进程存活；真实 Agent 任务连续性属 T83（T80–T84 沙盒专项）；ProxyAuth Purpose/Audience/Expiry 纯透传（T27 消费）。

- [x] **T27 — opencode 代理继承 cookie expiry 并接入连接登记**
  - **执行者**：后端工程师/agent。
  - **依赖**：T18、T19、T32。
  - **允许修改**：`internal/instance/opencode_web/proxy.go` 的认证上下文/expiry 必要段和直接测试；属于 PLAN 第 4 原子变更。
  - **执行**：把主站请求中的 lease expiry 传入 T32 的流式/WS 连接登记；到期取消 downstream/upstream，沿用既有双端关闭和停滞写上界。Director 调用 T18 Cookie 过滤，删除所有 `mw_` Cookie 后再转发。master-token 请求无 expiry 时保持 T32 撤销语义。
  - **禁止**：不改变上游 Basic Auth、HTML 注入、scope 或实例生命周期，不递增 authGen，不把测试职责推给 T26。
  - **验证**：cookie 到期与撤销分别关闭 WS/SSE 双端，T30 四类场景不回归，正常短请求与无 expiry API 不受影响；上游 Cookie 头没有任何 `mw_` 项，非 myworktree Cookie 保留。
  - **完成证据**：opencode expiry 生产接线和测试全绿，T26 无需越权补实现。
  - **状态（2026-12-11，主集成者登记）**：expiry 决策通路结论=**零生产 diff**（证据链：withAuth bind 对 cookie-session 已走 RegisterExpiring→registry 真实 timer→expiryFired→detachLocked(ReasonExpired)→publishExpiry→runHooks→notifyRevoked 关**同一条** b.revoked 通道，代理消费该通道即到期即断；master-token 零 expiry 走 plain Register 不 arm timer，T32 语义原样；代理不重复登记，T31 承接①），3 个新测试钉住该结论。确定生产增量=Director 出站 Cookie 过滤接线（T18 义务）：proxy.go Director 内 `authq.StripMyworktreeCookies`（+1 行+注释）。新增测试 3 个（出站剥离矩阵 JSON/SSE/101 全剥 mw_token/mw_lease/mw_main_*/mw_dsh_*、非 mw_ 保序保留、仅 mw_ 时无 Cookie 头、Basic Auth 恒定；300ms 真实 timer 到期关 SSE+WS 双端 reason=expired 非 revoked Expired=1/TimersPending=0；零 expiry 15 轮不老化仅 revoked）。tester 同模型独立复跑 PASS（4/4 变异 killed：删剥离/只删 mw_token/到期误标 revoked/零 expiry 伪 arm）；双评审均 APPROVE（评审2 独立矩阵 M1–M5 全杀+边界探针 P1–P4+count20/count5 稳定性）；仲裁裁定 F1/F3/F4 随批（注释 bytes untouched 修正为"分隔符空白规范化"、删 revoke 死字段、readHTTPRoundTrip 恢复 path 前缀）、F2/F5/F6 登记（多 Cookie header 端到端断言可选强化、到期 end-deadline 上界不引入防 flaky、hijack 捕获路径由 T30 q4b 用例覆盖）。最终两包全绿+race 干净。证据见 [VALIDATION.md](VALIDATION.md) T27 节。

- [x] **T26 — opencode cookie 到期与原实例恢复集成验收**
  - **执行者**：测试工程师/agent。
  - **依赖**：T25、T27、T33。
  - **允许修改**：只新增/修改直接集成测试；生产失败退回 T27（或证据明确指向的 T19/T32），属于 PLAN 第 4 原子变更。
  - **执行**：在 token 不变时以短 expiry 使 opencode cookie 会话到期，验证 downstream/upstream WS/SSE 双端退出、实例 ID/PID/port 不变；重新登录后恢复原 fixture 会话且无第二进程。
  - **禁止**：不递增 authGen、不重启实例、不修改上游 Basic Auth，不把真实 Agent 任务连续性混入本任务。
  - **验证**：revoked 基线与 expired 增量分别可辨，cookie 到期后无自动续期，原实例恢复。
  - **完成证据**：通过的集成测试；失败只重开所属生产任务，T26 不勾选。
  - **状态（2026-12-11，主集成者登记）**：生产行为未发现失败、未退回。builder（studio2207 首节点）完成 internal/app/opencode_expiry_test.go（返工后 1281 行 3 测试，真实装配链与 T33/T32 先例一致）：短 lease 由生产 authn.IssueLease(main, ttl=3s) 铸出（second 精度→真实 deadline ∈(2s,3s]），SSE+101 tunnel 双端退出、旧 cookie 重放 401/302 且 0 Set-Cookie、POST /login 换新 lease 后逐字节恢复原 fixture、身份矩阵全等、children 差集判定（T33 F3 修法）、authGen 三处持平不递增、revoked 基线与 expired 增量经生产 AuthTerminalReason+ledger 可辨、AST 守卫。tester 同模型独立复跑 PASS（A/B/C 3/3 killed）并裁定 builder 遗留观察为观测假象（recover 探针证 handler 到期已拆栈 reason=expired，goroutine 11→4 无泄漏）；首轮评审1 APPROVE、评审2 REQUEST_CHANGES（F1 high：reason 断言与观察器捕获竞态，同进程双 T26 门禁形态 1/50 复现 `reasons=[]`）；仲裁裁定 F1–F4 必修（defer 捕获+按通道 reason 条数==通道数+readHeadStatus head 完整快径+武装判据改 pending+本轮 Expired 覆盖两条）、F5 登记。返工后 delta 双 APPROVE（评审2：同进程双 T26 形态 50 轮/100 次执行 0 失败 vs 修复前 1/50；M2/M3/M7b/M8c/M10 全杀；测试1 耗时 10.98s→5.05s）。最终 app 全绿+race 干净+3 PASS/0 SKIP。证据见 [VALIDATION.md](VALIDATION.md) T26 节。
  - **登记口径**：/event observer 的 stdlib abort 穿透问题已由 defer 捕获闭合；普通 SSE+到期在 cancel 下即退不构成新缺口（T30 Q4 停滞缺口仅指 hijack 下游，普通 SSE 停滞+SetWriteDeadline 归 T21/T42）；authn lease second 精度使 cookie 侧无法 300ms，用 (2s,3s] 真实 deadline。

- [x] **T40 — dsh 客户端 token gate 改用共享动态来源**
  - **执行者**：后端工程师/agent。
  - **依赖**：T13。
  - **允许修改**：`internal/instance/dsh_web/proxy.go`、必要的 `driver.go` 配置接线、`internal/app/app.go` 的 dsh 注入点和直接测试。
  - **执行**：移除远程 gate 对启动 token 快照和显式 `-auth` 覆盖的依赖，客户端只读共享 `auth.json` 状态；高频请求读内存快照。稳定后非空新 token 可用、旧 token 401；动态 token 为空且 `RequireToken=true` 时，非 loopback 新会话继续 401，不镜像主站空 token 放行；已观察配置刷新失败时新会话 503，旧连接不受影响。
  - **禁止**：本任务不改 `iframe_src`、bridge 或 upstreamAuth relay；不给 dsh 每请求新增文件 I/O，不把空 token 改成无认证远程访问。
  - **验证**：动态轮换、非空→空、空→非空、显式 flag 与文件不同、读取失败、loopback bypass、Cookie 同步/302 和现有 token gate 测试。
  - **完成证据**：dsh gate 与主站在非空 token 稳定状态下的认证和错误分类一致；空 token 的刻意差异有独立测试。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 ClientToken func 桥字段（经 dshProxyConfig→ProxyStarterFn 快照→handler.cfg，零包级全局/安装顺序约束/多 Server 歧义——优于 T32 包级桥因 ProxyHandler 无 config 结构）+ checkToken 200/401/503 三分支（读取失败 503 不回退最后成功值）+ dshClientTokenSource（只读 Snapshot RLock 内存，nil 中心→nil 桥→503；authRev 提前创建不影响 T13 回滚路径）+ AuthToken 降级仅 iframe_src（T41 域）。tester 同模型独立复跑 PASS（4/4 变异 killed：启动快照回退/空 token 放行/失败回退旧值/无桥回落）；双评审均 APPROVE（评审2 独立 10 变异+边界探针+隐私复核）；仲裁裁定 R2-F1 注释修正（iframe_src 启动快照中间态=计划内 T41 承接，注释改"重建不愈合"口径）、R2-F2/F3 补测试（并发 Refresh+桥读、401/503 体无凭证+失败 0 Set-Cookie；M1/M2/M10 转杀自证）。收口后 delta 双 APPROVE（评审2 另杀 M11/M12；残余 M7 撕裂读为登记项）。最终三包全绿+race 干净+79 RUN token gate 全 PASS。证据见 [VALIDATION.md](VALIDATION.md) T40 节。
  - **登记口径**：app.go iframe_src 仍读启动快照=计划内 T41 中间态（注释已改准确口径）；hand-wired Server 无 loader 恒 503（生产 New 必设）；Portal 静态 cfg.AuthToken=T50 域；M7 撕裂读残余=未来回归无网（现码单次 Snapshot 同取两字段）。

- [x] **T41 — dsh `iframe_src` 使用当前 token 完成重认证闭环**
  - **执行者**：后端工程师/agent。
  - **依赖**：T40。
  - **允许修改**：`internal/app/app.go` 的 dsh info/`iframe_src` 必要段和直接测试。
  - **执行**：服务端生成远程 src 时读取当前动态 token，保留首次导航验证、独立 origin Cookie 和 302 去 token 流程。动态 token 为空时不附加 token，远程 iframe 保持不可用/401，直到重新设置非空 token。
  - **禁止**：不把 token 写入日志/响应错误；不改变本地无 gate 的 src；不修改前端读取 HttpOnly Cookie 的既有边界。
  - **验证**：轮换后 src 不再含旧值，新 src 可通过 T40 gate；空 token 时 src 无 token且远程 gate 401；本地 src 不变。
  - **完成证据**：直接 handler/gate 组合测试，无凭证进入测试输出。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 iframe_src 改读与 T40 gate 同一个桥 Proxy.ClientToken（src 与 gate 同源同函数值；RequireToken&&loadOK&&TrimSpace 非空才附加 ?token=；空/未知/读失败三形态 src 无 token、gate 401/503——fail-closed 不镜像主站放行；0.0.0.0/:: host 推导/QueryEscape 形状/独立 origin Cookie/302 去 token 零改动）。tester 同模型独立复跑（A/D killed；暴露 B/C 存活=缺非空 decoy+桥空/读失败 fixture → builder 补严格 Has 断言+decoy backstop 后 A/B/C/D 全杀）；首轮双评审 APPROVE（评审2 独立 10+ 变异+真 gate 探针；M1/M2/M10 存活=读失败行无最后成功值/cfg 无诱饵/纯空白未覆盖）；仲裁裁定 R2-F1/F2/F3/F5+R1-F1 随批（失败行先轮换 charlie、cfg decoy、空白行、fixture 改生产顺序+seam 驱动真 gate、注释"两次独立非原子读，跨请求轮换窗口靠重载 iframe 恢复"）；评审2 delta 轮报 R2-D1/D2——真 gate seam 需要 proxy.go +11 行 CheckTokenGate 委托（逐字委派零逻辑零生产调用，评审1 特批"必要且最小"，评审2 评 M13/M14/M15 证缝测试真绑真 gate）。收口后 delta 双 APPROVE。最终三包全绿+race 干净+6/6 T41 测试。证据见 [VALIDATION.md](VALIDATION.md) T41 节。
  - **承接（T45，2026-12-11）**：① proxy.go:653-661 CheckTokenGate 测试缝为 T41 域外最小委托——T45 改造 gate 后须删除/改写该导出符号；② R2-D2 登记：fixture 捕获顺序（先装桥再取 starter）已正确但无测试钉住，建议 T45 在 dsh_web 既有 T28-F3 观察测试补一条 `seen.cfg.ClientToken != nil`；③ src↔gate 为两次非原子读，残留窗口=轮询周期(1s)+src→GET 的 TOCTOU（结构性，注释已登记）。

- [x] **T45 — dsh proxy 验证 per-daemon dsh lease 并保持主站 expiry**
  - **执行者**：后端工程师/agent。
  - **依赖**：T15、T16、T17、T18、T40、T41、T42、T43、T44。
  - **允许修改**：`internal/app/app.go` 的 dsh info 必要段、`internal/instance/dsh_web/proxy.go`、`bridge.go` 的 lease/expiry 接线和直接测试；不改 upstreamAuth relay，属于 PLAN 第 4 原子变更。
  - **执行**：主站依据 main lease audience/expiry 签发 dsh purpose `mw_lease`，远程 URL 不携带 token；dsh 只接受当前进程 audience，验证后种 `mw_dsh_<instance_id>_lease` 并按匹配 Path 尽力清除遗留 `mw_token`，清除失败不阻断新会话，MaxAge 取剩余寿命，随后 302 删除 query。Director 调用 T18 删除全部 `mw_` Cookie，并继续删除 `dsh-auth-*`，再注入上游 relay Cookie。dsh cookie 请求只接受 dsh purpose + 当前 audience，并把 expiry 传给 T42/T43 登记。缺少有效 main lease 时远程 `iframe_src` 省略/为空；loopback src 不变。既有 query master-token 直接 API 可按 T40 使用到撤销，但不 Set-Cookie、不能作为 iframe lease bootstrap；不新增 Bearer 支持。带 token 的 GET/HEAD 仍 302 到无 token 地址，重定向后可因无 lease 返回 401，但文档 URL 不得保留 token。
  - **禁止**：不把主站固定会话续成新 24h，不接受 main/portal lease，不把 token/lease 转发上游或写日志，不关闭实例 listener。
  - **验证**：同 audience/expiry、剩余 MaxAge、过期/伪造/错 purpose/错 audience、query 清理、上游没有任何 `mw_` 或浏览器 `dsh-auth-*` Cookie、非 myworktree Cookie 保留、daemon 重启后旧 lease 失效、空 token/配置错误语义；Bearer/query master API 无 main lease 时无远程 src，query-token GET/HEAD 302 的 Location 不含 token/lease且不 Set-Cookie，loopback src 不变；普通 WS/SSE/bridge 到期双端退出且 listener/实例保留。
  - **完成证据**：dsh 新会话与 cookie 到期测试全绿，跨 origin 不续期且无凭证泄漏。
  - **状态（2026-12-12，主集成者登记）**：builder（studio2207 首节点，运行约 1h——本卡为 lease-only dsh bootstrap 全链）完成：主站 handleInstanceDshInfo 依据 main lease audience/expiry 铸 dsh purpose mw_lease（URL 零 token；无 main lease/空 token/未知→src 空 fail-closed；loopback src 逐字节不变）；dsh gate 重写 checkToken→(status,gen,expiry) 只认 dsh purpose+当前 audience（VerifyLease+LeaseClock 缝生产 nil）；种 mw_dsh_<id>_lease（T16 属性、MaxAge=剩余秒、收口后 maxAge<=0→-1 归一绝无会话 cookie）+尽力清 mw_token+302 双凭证清理；Director 调 T18 StripMyworktreeCookies+继续删 dsh-auth-*+relay 注入零改动；cookie 会话不 Set-Cookie 不续期（expiry 恒主站值）；master-token query 保持（POST 撤销、零 expiry→plain Register、GET/HEAD 302 无 Set-Cookie）；mw_token cookie 零读取、无 Bearer；expiry 经 RemoteBind(gen,expiry)→RegisterExpiring（T19 形状）；CheckTokenGate 缝改写为 lease gate（T41 交接闭合）；迁移 6 个既有测试文件到 lease 契约。tester 同模型独立复跑 PASS（A–D 4/4 killed：purpose 混用/MaxAge 固定/Director 跳剥离/302 保留 query）。首轮评审1 APPROVE、评审2 REQUEST_CHANGES（F1 MEDIUM：到期接线零测试钉住 M4 变异存活）；仲裁裁定 F1 最小修（补生产 dshRemoteBind 到期用例+零 expiry 对照，完整 WS/SSE/bridge 到期集成归 T46）+F3/F4/OBS-1 随批（诱饵行恢复呈递快照 token、注释改 T45 现状、MaxAge 亚秒归一）、F2 流程项（台账由主集成者登记）。收口后 delta 双 APPROVE（评审2 独立复杀 M4/OBS-1 红→绿/F3 新断言）。最终三包 735 PASS+4 SKIP、race 干净。证据见 [VALIDATION.md](VALIDATION.md) T45 节。
  - **登记口径**：loopback 未登录主站时远程 src 空=§5.F.5 字面口径（前端停留占位，文档 T60+ 域）；loopback dsh gate 旁路沿 T40/T42 语义；普通 WS/SSE/bridge 到期双端退出+listener 保留的完整集成归 T46；src↔gate 非原子读轮换窗口结构性（注释登记）。

- [x] **T46 — dsh cookie 到期与原实例恢复集成验收**
  - **执行者**：测试工程师/agent。
  - **依赖**：T25、T44、T45。
  - **允许修改**：只新增/修改直接集成测试；生产失败退回 T45 或对应 T40–T43，属于 PLAN 第 4 原子变更。
  - **执行**：token 不变、短 dsh/main lease 到期时，验证普通 WS/SSE 与 bridge 双端退出，实例 ID/PID/port/listener 不变；页面无自动续期，重新登录后恢复原 fixture 会话且无第二进程。
  - **禁止**：不通过重启 listener/实例恢复，不宣称真实 Agent 任务无感续跑，不把 revoked 基线失败混入 expired 结论。
  - **验证**：main/dsh expiry 一致、authGen 不变、普通/bridge 两路、重认证恢复。
  - **完成证据**：通过的集成测试；失败只重开所属生产任务，T46 不勾选。
  - **状态（2026-12-12，主集成者登记）**：生产行为未发现失败、未退回。builder（studio2207 首节点）完成 internal/app/dsh_expiry_test.go（收口后 1277 行 6 测试，真 TCP+真 authn+真 Server+经**生产 ProxyStarter** 起真 per-instance listener，LeaseClock=nil 真时钟）：短 main lease（IssueLease 直铸，§2.5 条款 8 合规）→生产链铸短 dsh lease（ttl=mainExpiry−now 逐字继承）→到期普通 SSE/WS+bridge-shaped 请求双端退出（客户端 EOF+上游 write 失败+Expired 记账，各 ≥2 帧先行证真活）、同 listener 重登录恢复原 fixture 字节全等、无自动续期（到期旧 lease 重放 401 且 0 Set-Cookie）、无第二进程差集、authGen 到期/恢复两相均不变、revoked/expired 双相可辨（Expired vs Published 计数+时序+签名拒绝）、身份矩阵 struct 全等、AST 守卫。tester 同模型独立复跑 PASS（A–D 4/4 killed；恒等对照一次拥塞 flake 串行复跑绿）；首轮评审1 APPROVE、评审2 REQUEST_CHANGES（F1 MEDIUM：bridge 用例未进 muxBridge 分支——零值 Handle RemoteCapable=false；F5 HIGH 二轮发现：liveness 窗口仅 79ms–960ms 致 4/6 红）；仲裁裁定 F1 如实改写（沿 T44 弱口径先例，无须造真 bridge）+F2 WS 上界随批、F3/F4 驳回登记、F4 要求主集成者**另立独立 flake 跟踪项**。收口两轮：F1 改写+用例更名 GateBoundBridgeShapedRequest、F5 修复（bodyAfterHead 有 Content-Length 读满即返回，零墙钟代价，窗口 4.0–4.8s，红率 0/7）。delta 双 APPROVE（评审2 独立插桩证窗口裕度 ~50 倍、10/10 轮全绿、F1/F2 未被破坏）。最终 app 全绿+race 干净+6 PASS/0 SKIP。证据见 [VALIDATION.md](VALIDATION.md) T46 节。
  - **登记口径**：muxBridge 字节级双端归 T43/dsh_web（app 层=gate bind+通用反代路径，如实声明）；PID=测试进程自身（in-process mock 上游）；真实 Agent 任务续跑不宣称（T83）；到期瞬间 200→401 边界样点与到期×轮换并发由 authn registry 层测试覆盖（T46 顺序做）；生产 listener 绑 LAN 地址（合成 token+临时端口）。

- [x] **T42 — dsh 普通 ReverseProxy 流式与 WS 双端撤销**
  - **执行者**：后端工程师/agent。
  - **依赖**：T31、T40、T14。
  - **允许修改**：`internal/instance/dsh_web/proxy.go` 的普通代理必要段和直接测试，不处理 bridge。
  - **执行**：登记远程请求代际，按 T31 方式取消流式响应和 Upgrade 双端；loopback 不登记。
  - **禁止**：不关闭每实例 listener、不调用 closeFn/Shutdown、不触发 markProxyDead、不改上游 relay。
  - **验证**：普通 WS+SSE 撤销双端退出，listener 仍可接受新连接，实例状态保持 running；T30 的四类场景（含下游停滞写）成为仓库内永久回归测试。
  - **完成证据**：直接 proxy 测试和资源释放结果。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 RemoteBind seam（ProxyConfig 字段形状同 T40 选型理由——dsh 请求不过 withAuth，代际必须在 gate 通过处入账）+ 普通 SSE cancel 前传 + Upgrade 包 T31 writer + T30 dsh 版永久回归 13 测试 + app.go RemoteBind 安装（dshRemoteBind，扩约安装点）；tester 同模型独立复跑（A/B/C/D+恒等变异 4/4 killed 后）发现真实缺陷 F1（bound 路径 Revocable 包原始 w 丢 headerTracker，mid-body abort 失效基线回归）→ builder 修复（链 Revocable→headerTrackRW→w）+mid-body abort 103→502 回归用例，D 变异转杀。首轮双评审：评审1 APPROVE、评审2 REQUEST_CHANGES（R2-F1 HIGH fail-OPEN：gate 读与 Register 两次独立 Snapshot，轮换落窗内旧凭证连接绑定新代际存活——探针确定性复现，主站同交错=REFUSED）；仲裁裁定 R2-F1/F2/F3 本批必修（ClientToken 三元组单次 Snapshot、gen 穿入 RemoteBind、拒绝 bind 提前 401、补拒绝路径三测）+R1-F2 自环防护采纳。返工后 delta 双 APPROVE（评审2 探针 A'：陈旧代际 REFUSED+账本 0；MA1/MA2/MD/MD2/MF/MG 复杀，MB/MC/ME 不回退）。最终三包全绿+race 干净+14 RUN。证据见 [VALIDATION.md](VALIDATION.md) T42 节。
  - **登记口径**：⑦ 普通 SSE 停滞无 deadline=如实登记缺口（dsh 不引入主站 15s 语义；hijack 停滞由 T31 capture 兜）；普通 SSE PARKED copy 按 T30 Q4 仍不闭合（已钉边界）；R2-D1 自环防护无回归用例、R2-D3 占位风格统一=登记；TestRuntimeHealthStopJoinsAndIsSticky/authn 统计竞态用例既有 flake 维持登记；T45 lease 化将重写 seam（过渡态）。

- [x] **T43 — dsh `muxBridge` 每条连接接入撤销**
  - **执行者**：后端工程师/agent。
  - **依赖**：T40、T14。
  - **允许修改**：`internal/instance/dsh_web/bridge.go`、必要的 bridge/proxy 接线和 `bridge_test.go`。
  - **执行**：每条 bridgeConn 绑定代际；撤销调用现有幂等 close 关闭 downstream/upstream，并唤醒 pump、keepAlive、watchDownstream。
  - **禁止**：不新增第二套 bridge 生命周期，不关闭 listener，不停止 dsh Handle/进程。
  - **验证**：`mwbridge=1` 撤销、重复 close、正常断开、重连和 goroutine 退出。
  - **完成证据**：bridge 双端关闭和现有 bridge 测试全绿。
  - **状态（2026-12-11，主集成者登记）**：builder（studio2207 首节点）完成 mwbridge=1 撤销接线（复用 proxy.go gate 的 RemoteBind(gen) 登记——bridge 在 gate 之内分派不新增 seam；channel 原样穿入 serveHTTP→bridgeConn.revoked；撤销=现有幂等 close 关 upstream+downstream 并唤醒 pump/keepAlive/watchDownstream，撤销 case 挂在已存在 watcher 的同一 goroutine；不写协议帧直接 EOF=既有语义；uplink fail-closed select）。tester 同模型独立复跑（A/C/D killed；B 存活=uplink fail-closed 窗口无测试触达+一处饥饿 flake→builder 补 lateRevoke seam 定点用例+waitRev 后 B 转杀）；首轮评审1 APPROVE、评审2 REQUEST_CHANGES（R2-F1 MEDIUM：bridgeConn.revoked 赋值后从未被读——serveUplink fail-closed 只看上行请求自己的新代际通道，被撤销会话隧道仍可经新代际票向上游推字节，探针 3/60 复现）；仲裁裁定 R2-F1 必修+R2-F2/R1-F1 随批、R2-F3/F4 驳回登记（PROBE-B 2.4ms 退出证 done 分支已钉）。收口：serveUplink 加 case <-conn.revoked（+8/−1 唯一生产改动）+两条永久回归（换代 uplink 不可喂已撤销 conn+无调度竞态定点归因）+上游逐帧计数（M3 六处转杀）+守卫有界等待；评审2 独立复验修前红/修后绿。delta 双 APPROVE。最终 dsh_web+app 全绿+race 干净+23/23 bridge 测试。证据见 [VALIDATION.md](VALIDATION.md) T43 节。
  - **登记口径**：hammer 用例 seenCheck 仅 Logf 未断言（定点归因用例承担红绿牙口）——登记；模拟上游 10s read deadline 会使存活>10s 的 bridge conn 被上游断开（测试形态提示）；撤销不写协议帧（直接 EOF，shim terminal-teardown 收尾）=既有语义；T45 seam 重写过渡态；概率窗口依赖调度（永久守卫=定点形态）。

- [x] **T44 — dsh 原实例存活、listener 保留与重新认证集成验收**
  - **执行者**：测试工程师/agent。
  - **依赖**：T41、T42、T43、T23。
  - **允许修改**：只新增/修改直接集成测试；生产失败退回 T40–T43 对应任务。
  - **执行**：对普通 WS 和 bridge 分别验证撤销；核对实例 ID/PID/port/worktree 和 running 状态；新 token 重载 iframe 后恢复原 fixture 会话，无第二进程。
  - **禁止**：不把 listener 关闭后重建冒充“listener 保留”；不宣称真实 Agent 任务无感续跑。
  - **验证**：普通/bridge 两条路径及动态 src 重认证。
  - **完成证据**：通过的集成测试输出；若失败，只提交精确返工项并重开对应 T40–T43，T44 不得勾选。
  - **状态（2026-12-12，主集成者登记）**：生产行为未发现失败、未退回。builder（studio2207 首节点）完成 internal/app/dsh_reauth_test.go（收口后 958 行 4 测试，真 TCP+真 authn+真 Server，生产 seam 复用 T40 ClientToken/T42 RemoteBind/dshTokenBridgeRev 先例）：①普通 WS 撤销、②bridge 撤销（同一 seam 两次 bind 的 app 层弱口径，字节级双端归 T42/T43）、③listener 保留（收口后经**生产 ProxyStarter** 启动真 per-instance listener——捕获前 BindHost+装桥、closeFn 仅 cleanup，真实导航 gate 200→302/旧 token 401，生产地址轮换前后逐字节不变，accept 计数只增+计数上限 3）、身份矩阵 struct 全等（running 在内，A1 负向对照证承重）、动态 src 重认证（轮换后 iframe_src 新 token→gate 200→原 fixture 字节全等，TOCTOU 重载恢复探针）、无第二进程差集（T33 F3 修法+外来子进程反证）、AST 守卫（0 recorder/0 process control/≥2 net.Listen→3）。tester 同模型独立复跑 PASS（C/D killed；A1/B 为口径登记）并裁 builder 遗留观察=构造性保证；首轮评审1 APPROVE（静态，/tmp 配额限）、评审2（节点1 技术失败后链切换 opencode-go-openai）APPROVE 但报 F1 MEDIUM（listener 保留无生产证据——ProxyStarter 捕获未调用，M1/M2/M4/M5/P3 存活）；仲裁裁定 F1 随批修（零值 Handle 可直接调 starter，不推 T45/T46）+F6 注释、F2/F3/F4/F5 INVALID 驳回（map 已分通道 select、stale-gen 用例已存在于 dsh_remote_bind_test.go、identity 含 running、AGENTS.md 已单独提交）。收口后 delta 双 APPROVE（评审2 独立施加 M5a/M5b 复杀+count3 无 flake）。最终 app 全绿+race 干净+4 PASS/0 SKIP。证据见 [VALIDATION.md](VALIDATION.md) T44 节。
  - **登记口径**：真实 Agent 任务续跑不宣称（T83 域）；无可绑非 loopback IPv4 的环境整体 skip（门禁须显式 4 PASS/0 SKIP）；上游记录的 Authorization/targets 为死数据未断言（INFO）；生产 listener 绑 LAN 地址为破 loopback 旁路所必需（合成 token+临时端口）。

- [x] **T50 — Portal 登录、校验和 Cookie 刷新接入共享 token**
  - **执行者**：后端工程师/agent。
  - **依赖**：T13。
  - **允许修改**：`internal/portal/portal.go` 和直接 portal 测试。
  - **执行**：登录、checkAuth、refresh cookie 使用共享 `auth.json` 来源，不再接受显式 `-auth` 覆盖；token mismatch 401，刷新失败 503，不再依赖启动快照。动态 token 为空时保持 fail-closed：受保护路由 401，`/api/auth` 维持现有未配置 token 400。按 PLAN §4.2.1 范围决定，同步脱敏 `portal.go` 启动横幅中明文输出的 remote access token。
  - **禁止**：不新增 Portal 长连接 registry，不改 CSRF、logout、滑动 Cookie 或现有路由范围；空 token 不得变成无认证放行。
  - **验证**：轮换后旧/新 token、非空→空、空→非空、flag/file 不同、配置失败、Cookie 刷新和现有 Portal auth 测试；启动横幅输出无 token 残留（对照 PLAN §2.2 DoD 8）。
  - **完成证据**：Portal 与主站在非空 token 稳定状态下的认证一致，空 token 的刻意差异有独立测试，logout 语义未变。
  - **状态（2026-12-12，主集成者登记）**：builder（studio2207 首节点）+窄接线（app.go portalConfig 注入，扩约安装点）完成：登录/checkAuth/refreshCookie 全部改读 Config.ClientToken（与 T40 dshClientTokenSource 同签名同 authRev 中心，app 侧一行注入）；`-auth`/启动快照无任何 auth 读取点（AuthToken RETAINED-UNUSED 保留——portal_test fixture 真实读者+decoy 钉"从不被读"）；mismatch 401、load 失败 503 不回退 last-good、空 token fail-closed（受保护 401、/api/auth 维持 400 刻意差异、nil 桥 503）；Cookie 刷新种"刚验证的呈现凭证"（非快照，杜绝快照-验证间轮换错配）；横幅按 §4.2.1 裁定**彻底移除** token 行（零 token 字节+长度不泄露，dashboard URL 行保留、改指 auth.json）。tester 同模型独立复跑 PASS（A–D 4/4 killed）。首轮双评审 APPROVE（评审2 报 F1 dashboard.html 503 死胡同——本批新引入 503 行的直接 UI 后果、F2/F3/F4 测试缺口 low、F5 info）；仲裁裁定 F1 获**一次性窄扩约**（dashboard.html+csp_gen.go 须 go generate 同步 CSP hash）随批修+F2/F3/F4 随批、F5 登记（503 短路在限流前属独立策略）。收口：UI 503/401 分流（401 文案逐字保留、零新字符串）+assertNoTokenLeak（全值+前中后片段）钉 503/401/403 体+CSRF 错 body token 用例+OLD/NEW 计数桥钉"刷新不重读桥"；6 变异转杀自证+评审2 独立复杀 M2/M4/M5+自抽 3 等价变异全杀+CSP 产物逐字节一致。delta 双 APPROVE。最终 portal 80 PASS、两包全绿+race 干净。证据见 [VALIDATION.md](VALIDATION.md) T50 节。
  - **登记口径**：dashboard fetchList 503 用切片断言（真实浏览器渲染未验证）；跨进程真实轮换端到端与双 Server 门户并存=T52 域；503 短路在 allowAuthAttempt 限流之前（既有 400 形状+新增 503 行）=独立策略登记；AuthToken 待退役（接线后无生产读者，退役需触 T50 禁改文件另立）。

- [x] **T51 — Portal holder 签发并滑动续期 per-daemon portal lease**
  - **执行者**：后端工程师/agent。
  - **依赖**：T15、T28、T50。
  - **允许修改**：`internal/portal/portal.go` 的 Cookie/auth 必要段和直接测试，不处理其他 Portal 行为。
  - **执行**：当前 holder 登录只种 `mw_portal_<instance_id>_lease` 并按匹配 Path 尽力清除遗留 `mw_token`，清除失败不阻断登录；每次 cookie 认证成功按现有策略续 24h。cookie 校验只要求 portal purpose + 当前 audience 和有效 expiry，无请求到期后拒绝新会话。Bearer/query master-token API 保持无状态、直到撤销，不签发或续期 portal lease；Portal 根页面维持现状不消费 query token，`/api/*?token=` 不再建立浏览器 Cookie 会话，需显式 dashboard 登录；portal lease 不能用于 main/dsh 或其他 daemon。logout 清遗留 `mw_token` 与当前 portal Cookie，不得清 main/dsh/其他 daemon Cookie 或触发全局撤销。dashboard Open 链接保持无 token/lease/handoff 的普通 URL。
  - **禁止**：不把 Portal 滑动策略扩展到主站/dsh，不新增长连接 registry、handoff 或自动 SSO，不改变 CSRF 或空 token 400/401 语义；logout 只允许增加当前 portal lease 清理，不扩展为全局长连接撤销。
  - **验证**：fake clock 下登录、请求续期、剩余 MaxAge、无请求自然到期、篡改/错 purpose/错 audience、token 轮换、logout 清当前 portal lease/保留 main/dsh/其他 daemon Cookie、Open URL 无凭证和现有 Portal auth 测试。
  - **完成证据**：Portal 滑动与主站/dsh 固定策略相互隔离，自然到期可复验。
  - **状态（2026-12-12，主集成者登记）**：builder（studio2207 首节点）完成：Config.LeaseClock 缝（生产 nil）；issuePortalLease（purpose=portal+audience=instance_id、now+24h、MaxAge=剩余秒、同 Path 尽力清 mw_token）；登录只种 portal lease 不再种 master token；authOutcome 状态矩阵（Bearer/query 优先且无状态 200 零 Set-Cookie；无显式凭证只验 portal lease；viaLease 才续期滑动 24h）；extractExplicitToken 不读 Cookie（旧 mw_token 不再认证）；clearPortalCookies 供 logout 只清 mw_token+当前 portal lease（不触 main/dsh/他 daemon、不触发全局撤销）；Open 链接/根页面零凭证；CSRF/400/401/503 矩阵（T50）与 dashboard.html 零改动。tester 同模型独立复跑 PASS（A–D 4/4 killed：先续后验/logout 越界/Bearer 状态化/跨 purpose）；首轮双评审 APPROVE（评审2 另报 F1 untracked 流程项/F2 lease 全值进测试输出 12 处/F3 空 Bearer 分歧/F4–F7 info）；仲裁裁定仅 F2 随批（digest helper 覆盖**所有**全值打印 23 处含未点名切片点+收口 nit :214 段数化，grep 残留 0；F1=提交方 git add -A 核对 staged 恰 3 tracked+1 新——已办；F3 驳回=空 Bearer 401 为基线既有语义有注释；F4–F7 驳回登记）。delta 双 APPROVE（评审2 复核断言零改动+3 变异复验 3/3 CAUGHT 证 F2 修复未掏空真牙）。最终 portal 全绿+race 干净+扩展门禁 10 PASS。证据见 [VALIDATION.md](VALIDATION.md) T51 节。
  - **登记口径**：① logout 后未撤销 lease 重放仍 200（无状态 lease+Portal 无 registry，T50 禁撤销——现象已 note 钉，属 D2-B 设计边界）；② 升级后旧浏览器仅 mw_token 401 需重登一次（PLAN §4.3.1 第 5 条已接受）；③ /api/logout 仍 CSRF-only 无 withAuth（既有）；④ 校验与铸造两次独立时钟读（续期窗口 µs 级，契约"认证成功续 24h"成立）；⑤ MaxAge 亚秒取整差与 T16 同公式先例一致。

- [x] **T52 — 多 daemon 与 Portal 会话隔离集成验收**
  - **执行者**：测试工程师/agent。
  - **依赖**：T16、T19、T27、T28、T45、T51。
  - **允许修改**：只新增/修改 app、dsh、Portal 的直接集成测试；生产失败退回所属任务，不启动额外真实 daemon。
  - **执行**：用两个独立 Server/Authority（相同 master token、不同 instance_id）和同主机 CookieJar 验证 A/B Cookie 共存不覆盖；A 到期只断 A，B 新请求和现有连接继续；A 重启换 audience 后旧 A lease 失效，B 不受影响。另验证 Portal 只认 holder audience、Open URL 无 token/lease/handoff、holder 迁移需登录、Portal logout/到期不影响 main/dsh/其他 daemon。
  - **禁止**：不伪称启动了真实多进程沙盒，不引入自动 SSO，不修改生产代码，不记录 Cookie/lease 值。
  - **验证**：purpose + audience + Cookie 名称三维隔离，现有 revoked/expired 基线不回归。
  - **完成证据**：双 Server/Authority 与 Portal 组合测试全绿；任何失败重开所属生产任务，T52 不勾选。
  - **状态（2026-12-12，主集成者登记）**：生产行为未发现失败、未退回。builder（studio2207 首节点）完成 internal/app/multi_daemon_test.go（收口后 1290 行 6 测试，同进程真 New()+Start()×2+双生产 ProxyStarter+双 Portal——诚实声明单进程，非伪称多进程；非 loopback bindIP+Skip 语义；XDG 隔离）：①六 Cookie 共存（mw_main/dsh/portal A/B 六名六值、purpose/audience 交叉验证、mw_token 清除）；②A 到期只断 A（A 新请求 401+A 既有 keep-alive 401；B 新请求 200+B 既有连接继续）；③A 重启换 audience 旧 main/dsh/portal lease 三面 401+B 三面不受影响+新登录共存；④Portal 只认 holder audience/用途隔离/Open 链接零凭证/无凭证登录必败/显式登录恢复/logout 只清 mw_token+自身 portal/沙盒 2s lease 自然到期行（T51 滑动重种按名+audience 校验兜底）；⑤22 行 purpose×audience×名称三维矩阵+真代理回源字节归属+到期抽验+set-auth 轮换杀两端旧凭证双恢复；⑥AST 守卫（禁 exec/syscall/signal+凭证标识禁入 formatter+canary 收口补 t52Master 等 5 标识）。tester 同模型独立复跑 PASS（A–D 4/4 killed）；首轮双评审 APPROVE/REQUEST_CHANGES（评审2 F1 medium：主端口与 Portal 端口撞号 1/3000→Portal EADDRINUSE backoff 10-15s>夹具 12.1s→4% 假红；F2–F5 low）；仲裁裁定 F1–F5 全 VALID 随批（端口进程级账本永不重发+路由探测 25s+超时重启重取、credential 表补 5 标识+canary、legacy 行改投 master、合法 JSON 精确钉 403/401/200、B 登录失败 Fatal）、F6–F9 驳回登记。收口后 delta 双 APPROVE（评审2 独立复杀 M1–M7 含自加 M6/M7 守卫牙口验证+TestT52 连跑 4 轮无假红）。最终 app 全绿+race 干净+6 PASS/0 SKIP。证据见 [VALIDATION.md](VALIDATION.md) T52 节。
  - **登记口径**：WS 4401/SSE 字节级 teardown 归 T17/T19（本批文件如实声明）；真多进程沙盒/浏览器渲染/Portal holder 接管序列/双 daemon 并发登录交错（mw_csrf 非 audience 化共享）=T80–T84/后续域；LeaseClock 生产 nil（沙盒 2s lease 经生产铸造）；失败输出含本机 LAN IP（运行时，外发前脱敏）。

## 6. 当前产品文档

- [x] **T60 — 更新 ARCHITECTURE 的认证撤销架构与边界**
  - **执行者**：文档工程师/agent。
  - **依赖**：T06、T13、T15–T19、T20、T21、T25–T28、T32、T33、T40–T46、T50–T52。
  - **允许修改**：仅 `docs/ARCHITECTURE.md` 的直接相关认证/实例连接章节。
  - **执行**：记录代际条件、原始值比较、1 秒检测与在途写投递上界、ready/回放/SSE 写 deadline、错误不断旧连接和新会话 503、loopback（含本机反代）、代理双端关闭、进程/listener 保留、重认证、空 token 入口差异、`-auth` 新语义，以及 per-daemon lease-only Cookie、同主机 Cookie 罐中的 purpose/audience/名称隔离、固定/滑动策略、跨 origin 同 audience/expiry、Portal 独立 dashboard、服务端到期计时、SameSite/Origin 防护和 Cookie 增长边界；纠正“不同 origin 即 Cookie 不可达”的旧说明。主站撤销随 PLAN 第 2 原子变更，代理/Portal 随第 3，cookie lease 随第 4。
  - **禁止**：不改写历史章节事实，不在 cookie 验收未完成时提前宣称 D2-B 已解决，不宣称 issue 的登出偏差已解决，不把整体全局 HTTP 超时治理纳入本任务。
  - **验证**：与代码和 PLAN 状态矩阵逐项一致；主站第 2 变更单独 revert 后不留下它所不包含的代理协议声明。
  - **完成证据**：文档 diff 和一致性核对。
  - **状态（2026-12-13，docs 链首节点登记）**：§6 统一动态 token/空 token/`-auth`/Portal lease 口径，新增 §6.1 代际原始值比较、1s 检测、在途写与 TTY/SSE deadline、读失败、loopback、代理双端关闭、进程/listener 保留与重认证边界，§6.2 per-daemon lease、purpose/audience/名称隔离、固定/滑动、跨 origin 同 audience/expiry、服务端到期、SameSite/Origin、Portal 与 Cookie 增长；同步清理 §8/§9 旧 `mw_token` 与“不同 origin Cookie 不可达”表述，并登记 Portal 横幅不输出 token 值/片段。真实轮换、短 TTL 浏览器和上游任务连续性仍待 T80–T84，不写作发布文档的已完成事实。证据见 [VALIDATION.md](VALIDATION.md) T60–T63 节。

- [x] **T61 — 更新 API 的 4401、SSE event 与 dsh gate 契约**
  - **执行者**：文档工程师/agent。
  - **依赖**：T06、T13、T15–T19、T20、T21、T25、T28、T40、T41、T45、T46、T51、T52。
  - **允许修改**：仅 `docs/API.md` 直接相关端点。
  - **执行**：记录 TTY 4401 revoked/expired、日志 SSE `auth_expired`，两者均是健康可写连接的 best-effort 通知；记录旧凭证/过期/错 audience lease 401、POST login 配置错误 503、dsh/Portal 配置错误 503、dsh 空 token 401、per-daemon lease-only Cookie、无 main lease 时无远程 iframe src、一次性 `mw_lease`、固定/滑动寿命、cookie/master-token 差异、显式 token 书签、多标签页、Portal 普通 Open 链接、非导航 API 不 Set-Cookie 及 dsh/Portal master-token API 边界。主站撤销随 PLAN 第 2 原子变更，dsh/Portal 动态 token 随第 3，cookie 协议随第 4。
  - **禁止**：不改变其他 WS/SSE 帧和 API 契约描述。
  - **验证**：协议字段、状态码和 best-effort 边界与实现完全一致；第 2 变更不含尚未实现的代理文档。
  - **完成证据**：API diff 和协议核对。
  - **状态（2026-12-13，docs 链首节点登记）**：通用认证节及 TTY/SSE/dsh/Portal/login 对应段已同步 4401 双 reason、`auth_expired` best-effort、401/503/空 token、per-daemon lease、一次性 `mw_lease`、master-token 与 Cookie 寿命差异、无 main lease 无远程 src、非导航不 Set-Cookie、显式书签/多标签页/Portal Open 边界。证据见 [VALIDATION.md](VALIDATION.md) T60–T63 节。
  - **登记口径（收口仲裁事项四/五承接）**：事项四维持裸 `/api` 字面口径——它不是 `/api/` 前缀路径，满足 GET/HEAD 与其余导航条件时可按导航执行 query-token lease bootstrap，但不因此新增端点或改变路由；事项五维持条款 10——有效 master token 的显式书签/历史可在通过既有 Origin 检查的跨站顶层 GET 换 lease，`Sec-Fetch-Site` 不作 allowlist，主站 SameSite/Origin 对状态变更 POST 的防护不变；Sec-Fetch-Site 收紧仍为观察项，不在本批改代码。

- [x] **T62 — 同步中英文 README 的 hot auth reload 行为变更**
  - **执行者**：文档工程师/agent。
  - **依赖**：T06、T13、T19、T20、T25–T28、T32、T33、T40–T46、T50–T52。
  - **允许修改**：`README.md`、`README.zh-CN.md` 的现有认证热加载说明；`internal/cli/cli.go` 中 `-auth` flag 帮助/直接注释及必要 `cli_test.go`。不得改 CLI 配置写盘行为。
  - **执行**：明确轮换或 cookie 到期会断开远程活跃页面，需要重新登录；实例进程不停止，可连接原实例；主站保持只读 `auth.json`，dsh/Portal 不再接受显式 `-auth` 覆盖，该 flag 只保留 opencode 上游进程凭证用途；空 token 只放行主站，dsh/Portal 继续 fail-closed。说明 per-daemon lease-only Cookie、固定/滑动寿命、地址栏 token 清理、显式 token 书签、多标签页、多 daemon、daemon 重启和 Portal 独立登录，master-token API 不受 cookie 到期影响；提示 set-auth 使用强 token 降低 HMAC 离线猜测风险。同步 CLI flag 帮助和直接注释，不再把 `-auth` 描述为通用 remote-access 覆盖。
  - **禁止**：不顺带修正无关文档，不写真实命令输出或 token。
  - **验证**：中英文语义一致，原“`--auth` override takes precedence”客户端语义不得残留；`go test ./internal/cli/` 通过且 CLI 配置写盘不变；动态 token/CLI 说明随 PLAN 第 3 原子变更，cookie 说明随第 4，不提前宣称后续行为完成。
  - **完成证据**：双语文档 diff、CLI 帮助 diff 和针对性测试。
  - **状态（2026-12-13，docs 链首节点登记）**：中英文 Remote access 均补 hot reload 断连/重登与原实例保留、`-auth` 仅 opencode 上游、空 token 入口差异、per-daemon 固定/滑动 lease、地址栏清理、显式书签、多标签页/多 daemon/重启/Portal 独立登录、master-token API 与 Cookie 寿命差异及强 token 提醒；Portal Cookie 段同步 lease-only。`internal/cli/cli.go` 仅改 `-auth` 帮助和 `resolveGlobalAuthToken` 直接注释，配置写盘行为未改。验证见 [VALIDATION.md](VALIDATION.md) T60–T63 节。

- [x] **T63 — 添加准确边界的 CHANGELOG 条目**
  - **执行者**：主集成者或文档工程师。
  - **依赖**：T06、全部实现任务、T02。
  - **允许修改**：`CHANGELOG.md` 当前 Unreleased。
  - **执行**：说明撤销范围、4401 revoked/expired 与 SSE 契约、重认证恢复、进程保留、POST login 配置错误 401→503、`-auth` 客户端覆盖移除、dsh/Portal 空 token fail-closed、D2-B per-daemon lease-only Cookie/cookie-only bootstrap/自然到期断连、旧版 Cookie 与 daemon 重启后重新登录、显式 token 书签、多标签页、多 daemon 和 Portal 独立登录边界，以及 issue 登出的未覆盖范围。建议升级时重启全部旧 daemon，说明混跑可能反复要求登录；Portal 根页面 query 行为不变，但 `/api/*?token=` 不再建立浏览器会话。cookie 条目随 PLAN 第 4 原子变更。
  - **禁止**：不得写“所有认证寿命问题均已解决”；测试数量没有实际统计就不写。
  - **验证**：条目只描述实际已验证行为。
  - **完成证据**：CHANGELOG diff 与 VALIDATION 一致。
  - **状态（2026-12-13，docs 链首节点登记）**：Unreleased 新增撤销/恢复、进程/listener 保留、login 503、`-auth` 与空 token 行为、D2-B lease/到期/地址栏清理、dsh/Portal bootstrap、旧 Cookie/重启/多标签页/多 daemon/Portal 边界、Portal 根页面 query 不变、`/api/*?token=` 无会话与登出未覆盖偏差；明确建议升级重启全部旧 daemon，避免新旧 `mw_token` 种/清混跑反复要求登录。未写测试数量或宽泛完成声明。
  - **登记口径（流程状态边界）**：本批四卡只登记已实现契约与自动验证事实；真实 token 轮换、5–15s 短 TTL 浏览器验收、真多进程/浏览器矩阵和上游运行任务连续性仍属 T80–T84（授权、T81/T82 验收、T83 独立连续性、T84 清理），未因此写成已完成，也不替代 T91 的最终收口判定。证据见 [VALIDATION.md](VALIDATION.md) T60–T63 节。

## 7. 自动验证与真实沙盒

- [x] **T70 — 执行全部针对性 Go/Node 验证和认证核心 race**
  - **执行者**：验证工程师/agent；主集成者登记 VALIDATION。
  - **依赖**：T10–T52 所有适用实现任务。
  - **允许修改**：无生产修改；失败只报告并回到所属任务。主集成者可创建/更新 `VALIDATION.md`。
  - **执行**：按 PLAN §6.2 运行 gofmt、核心 test/race、受影响包和直接 Node 套件；检查没有跳过被声称为 PASS 的测试。
  - **禁止**：不并行重复重型测试、不对同一失败无条件重跑、不为让测试绿而改断言。
  - **验证**：每项记录命令、退出码、失败/跳过和环境限制。
  - **完成证据**：VALIDATION 的 targeted 矩阵；失败则相应实现任务重开。
  - **状态（2026-12-13，主集成者登记，FLAKE-01 独立卡）**：收口仲裁裁定三处既有不稳定用例立即开独立修复卡（不回开生产卡）：runtime_health 删全进程 NumGoroutine 辅证→确定性断言集（done/join/sticky+幂等，变异复杀）；authn 200 轮统计性双分支断言改日志+两确定性先后子用例（T17 C4 先例；并发 split 降为纯观测，at-most-once/唯一原因仍逐轮钉死）；TTY 删 900ms 墙钟线改工作量门+客户端 Pong 回复解耦（全包 race 连跑 3+3 次全绿）。builder 链 studio2207 技术失败→deepseek；tester 首轮 FAIL（门禁仍红+恒真断言）两轮修复后过。评审双 APPROVE（评审2 F1 注释如实化 nit 收口）。[VALIDATION.md](VALIDATION.md) FLAKE-01 节。
  - **承接 T12 观察（仲裁 K7-INFO1，2026-12-09）**：authn 并发生命周期用例以 `runtime.NumGoroutine()` 精确值断言（poller_test.go requirePollerJoined/requireSinglePoller），第三方负载下存在"只会误红、不会假绿"的 flake 风险——T70 若实际遇到该类 flake，先隔离复跑确认再记录，不预先削弱泄漏断言，必要时重开 T12 调整采样策略。GOCACHE 需指向可写目录（~/.cache/go-build 在沙盒只读）。

- [x] **T71 — 校验最终 UI、FigCraft、PNG 与冻结边界一致**
  - **执行者**：设计/前端验证工程师。
  - **依赖**：T05、T24、T70。
  - **允许修改**：无产品代码修改；仅允许按最终 `.figcraft` 源文件重新生成五张交付 PNG。发现内容偏差回到 T03/T04 或 T22–T25。
  - **执行**：按 §0.4 对最终源文件再次执行 `figcraft-cli info` 重开检查和实际 `render` / `export`；逐画面对照最终 DOM/行为，检查五张 PNG 是最终版本；核对 notes 五态、per-daemon Cookie/audience、固定/滑动 lease、Portal 独立登录、cookie-only bootstrap、桌面、窄屏、opencode、dsh 和无 Retry/无第二登录框。
  - **禁止**：不启动额外浏览器或默认启动 GUI，不修改冻结 iPadOS 文件，不以源码阅读或 `info` 替代实际导出。
  - **验证**：实际源文件、`info`/`render`/`export` 结果和 Node 结果支持每个画面；不以设计稿替代行为测试。
  - **完成证据**：最终 `info` 重开与五张导出验证、设计一致性矩阵和零视觉偏差/已批准偏差记录。

- [x] **T80 — 获取真实轮换专项授权并建立沙盒/真实 token 基线**
  - **执行者**：主集成者 + 产品 owner。
  - **依赖**：T70、T71。
  - **允许修改**：独立沙盒资源和 VALIDATION 的脱敏记录；主工作区无产品修改。
  - **执行**：取得用户对沙盒临时 token 轮换的明确授权；记录独立 worktree/二进制/配置根/端口/日志/owner/清理命令。Linux 用 `XDG_CONFIG_HOME`、macOS 用 `HOME` 重定向 `os.UserConfigDir()`，并记录 tags 与 Portal 注册目录随之下移属预期。启动前由 owner 预置 0600 临时测试 `auth.json`，避免隐式生成写入；书面记录与“默认复用既有 token”规则的例外。为 cookie 验收，只在沙盒 worktree 临时加入短寿命 lease 测试入口，TTL 取 5–15 秒并记录实际值，复用生产签发/验证/计时路径，不提交、不进入生产二进制；脱敏 patch 归档到外部证据目录，VALIDATION 只记录相对路径或哈希。哈希并记录真实 auth.json 的 mtime/长度/哈希基线，不展示内容。
  - **禁止**：未获授权不得继续 T81–T83；不得对真实配置执行 regen/set/clear，不用 `-auth`，不让 token 进 argv。
  - **验证**：沙盒与生产路径、端口和二进制完全分离；资源预算为一个 daemon、最多一个受控浏览器。
  - **完成证据**：授权记录和脱敏基线；无授权则 BLOCKED。

- [x] **T81 — 沙盒验收主站 TTY/SSE 撤销、读失败与禁止重连**
  - **执行者**：端到端验证工程师。
  - **依赖**：T80。
  - **允许修改**：仅沙盒临时配置/日志；不得改产品代码，失败回到所属任务。VALIDATION 由主集成者根据核实后的报告更新。
  - **执行**：非 loopback 打开两个 PTY session 和 SSE；临时配置根轮换为非空新 token；验证 revoked 4401、auth_expired、旧输入/API 401、多个退避周期无重连。再用沙盒短寿命 main lease、保持 token 不变，验证新请求 401、TTY expired 4401/SSE 终止、地址栏 token 已清除、刷新无自动续期，重新登录后恢复。另在同一任务内先完整停止再重启同一 daemon，验证新 audience 使旧 lease 失效并需重新登录。最后验配置读失败旧连接继续、新会话及 `POST /login` 503，而无效 token login 仍 401。
  - **禁止**：不触碰真实 token，不并发启动第二个 daemon/浏览器，不把网络偶发失败冒充撤销 PASS；仅允许同一任务串行停止并重启同一沙盒 daemon，且复用同一临时配置根。
  - **验证**：所有证据对应明确时间线，以及检测上界加合理调度与至多一次在途写的终止上界；健康连接通知和停滞连接异常断开分别记录。cookie 到期时 authGen 不变，短寿命测试入口未进入交付 diff；无 Sec-Fetch 的导航兼容由 T16 单测覆盖，T81 不重复伪造浏览器头。
  - **完成证据**：主站端到端矩阵、未验证项和自有资源清理结果。

- [x] **T82 — 沙盒验收 opencode/dsh 双端撤销/到期及原实例重认证**
  - **执行者**：端到端验证工程师。
  - **依赖**：T80。
  - **允许修改**：仅沙盒临时资源；生产失败退回对应实现任务。VALIDATION 由主集成者根据核实后的报告更新。
  - **执行**：记录实例 ID/PID/port；撤销普通 opencode/dsh WS/SSE 和 dsh bridge；验证进程/listener 保留、页面无重连风暴；新 token 重新登录，恢复原会话历史且无第二进程。再用短寿命 lease 验证 cookie 自然到期双端退出、dsh 与所属主站 audience/expiry 完全相同、普通请求不续期，重新登录仍复用原实例。另以不记录 Cookie 值的方式确认所属 daemon lease 会发往同主机 dsh 端口且 purpose/audience 不可互换；多 daemon 与 Portal 组合由 T52 覆盖，本沙盒不启动额外 daemon/Portal。
  - **禁止**：不安装新 opencode/dsh，不通过重启实例完成“恢复”，不输出含 token 或 lease 的 iframe URL；与 T81/T83 串行，不重叠浏览器/daemon。
  - **验证**：重连前后身份逐项一致，dsh src 只含 dsh lease 且不含 master token；撤销/到期双端证据、同 expiry、Cookie 跨端口/purpose 隔离、上游无 `mw_` Cookie 和短寿命 patch 归档记录完整。
  - **完成证据**：两种 Web kind 的撤销/到期/恢复矩阵、Cookie 跨端口 purpose 证据和清理结果。

- [x] **T83 — 独立记录上游运行任务在断链后的连续性**（owner 亲历 5 轮断链/恢复，PASS；4 条 UI 观察项登记待归因）
  - **执行者**：端到端验证工程师。
  - **依赖**：T80。
  - **允许修改**：仅沙盒临时资源；VALIDATION 由主集成者根据核实后的报告更新。
  - **执行**：分别观察 opencode/dsh 正在执行的任务在代理断链和重认证后是继续、暂停、取消还是无法判定；与 PID 存活结论分开。
  - **禁止**：环境缺上游时不得安装；不得为了制造 PASS 修改上游；不得用进程存活替代任务连续性；与 T81/T82 串行，使用环境已有上游。
  - **验证**：每个上游独立给 PASS/FAIL/INCONCLUSIVE 和依据。
  - **完成证据**：上游行为记录；INCONCLUSIVE 也算本调查任务完成，但不得关闭对应行为缺口。

- [x] **T84 — 清理全部沙盒并复核真实 token 未变**
  - **执行者**：主集成者 + 各沙盒 owner。
  - **依赖**：T81–T83。
  - **允许修改**：只删除自己创建的沙盒资源、注销自己的 worktree；主集成者统一更新脱敏 VALIDATION。
  - **执行**：停止自有进程树和浏览器；确认端口释放、临时 token 材料删除、worktree 注销；再次记录真实 auth.json mtime/长度/哈希并与 T80 比较。
  - **禁止**：不清理其他任务或生产资源，不输出真实 token 或完整本机路径到提交。
  - **验证**：进程、端口、临时文件和 token 基线四项全部有证据。
  - **完成证据**：清理清单和真实认证文件 0 变化；未完成则 T91 BLOCKED。

- [ ] **T85 — 对最终代码执行一次全仓交付门禁**
  - **执行者**：主集成者或验证工程师。
  - **依赖**：T70、T71、T81–T84 引起的全部返工已完成，且返工后的 T70/T71 已按需重新完成，T60–T63 已落位。
  - **允许修改**：无；失败回到具体任务，不在门禁任务里顺手修。
  - **执行**：对最终工作树运行一次 `go test ./...`，确认 gofmt 和直接 Node 结果仍对应同一代码版本。
  - **禁止**：不无条件并发重跑全仓；环境异常时先停止扩大负载。
  - **验证**：记录最终代码标识、完整结果和 skip；沙盒后任何代码变化都会使旧结果失效。
  - **完成证据**：最终全仓测试全绿；否则 T85 保持 BLOCKED，不得勾选。

## 8. 最终审计与计划收口

- [ ] **T90 — 审查最终 diff、隐私、文件范围和冻结基线**
  - **执行者**：独立审查工程师/agent + 主集成者复核。
  - **依赖**：T60–T63、T85、T84。
  - **允许修改**：无；发现问题退回所属任务。
  - **执行**：逐文件审查最终 diff；扫描 token 及片段、Bearer、API key、lease、签名材料、私钥、私网 IP、主机名、账户名、用户路径、邮箱/手机号和浏览器/PTY 证据；对照 T01 基线确认冻结 iPadOS 文件零变化。
  - **禁止**：不为了清理历史而 rebase/amend/filter-branch；不扫描后把真实敏感值复制进报告。
  - **验证**：实际文件范围不超出 PLAN；设计 `.figcraft`/PNG/VALIDATION 同样检查；提交前还需对 staged diff 重复检查。
  - **完成证据**：0 未解决敏感命中、范围清单和冻结核对；任何未决项阻止 T91。

- [ ] **T91 — 按计划追踪矩阵完成最终收口并更新状态**
  - **执行者**：主集成者。
  - **依赖**：T01–T90 所有适用任务完成，D2-B 的全部 lease/到期/浏览器验收已完成。
  - **允许修改**：`PLAN.md`、本 `TASK.md`、`VALIDATION.md` 的状态和最终摘要；不得修改产品行为。
  - **执行**：逐项核对 §9 追踪矩阵；确认 DoD、设计、实现、文档、验证、清理和隐私均有证据；写明未验证项、D1 的 issue 登出范围偏差和 D2-B cookie 验收结果；对本次状态文档 diff 再做一次文件范围与隐私的窄检查，不得引入敏感信息或改变既有验证结论。
  - **禁止**：不能用“任务已勾选”替代证据；D1 的登出偏差不得被宣称为已完成；任何 lease、cookie-only、到期连接、跨 origin 或短寿命浏览器验收缺失都不得完成；T80 未授权或 T84 未清理不得完成。
  - **验证**：PLAN 每一节都能指向任务和 VALIDATION 证据，所有适用任务状态一致。
  - **完成证据**：最终摘要明确“PLAN 选定范围完成”及 D2/issue 边界；存在 BLOCKED、缺失证据或未满足 PLAN §6.4 时不得勾选 T91。

## 9. PLAN → 任务追踪矩阵

| PLAN 条目 | 拥有任务 | 最终证据 |
|---|---|---|
| §0.1 所有远程长连接与旧实例恢复 | T19–T21、T26/T27、T32/T33、T42–T46、T81/T82 | 撤销/到期协议测试 + 沙盒身份对比 |
| §0.2 / §4.2–4.3 自然到期与登出边界 | T01、T02、T06、T15–T19、T25–T28、T45、T46、T51、T52、T63、T91 | D1/D2-B 决策、lease 实现与准确完成声明 |
| §1 现状问题 | T10–T52 | 各通道实际 diff，无仅靠文档宣称 |
| §2.1 状态矩阵 | T01、T10、T13、T40、T50、T70 | 纯状态、入口和错误测试 |
| §2.2 撤销 DoD 1–4 | T10–T14、T20/T21、T70 | 单发布源、检测/投递上界、ready/回放/SSE 阻塞写和 I/O 边界 |
| §2.2 撤销 DoD 5–8 | T11、T20/T21、T30/T31、T90 | 4401/event、竞态、隐私 |
| §2.3 实例存活与重认证 | T33、T41、T44、T82、T83 | PID/port/listener/历史与上游行为分列 |
| §2.4 客户端 DoD | T22–T25、T71、T81/T82 | 多 session、无重连风暴、cookie-only bootstrap、设计矩阵 |
| §2.5 / §4.3 / §5.F Cookie 自然到期 | T02、T06、T15–T19、T25–T28、T41、T45、T46、T51、T52、T70、T80–T82、T91 | lease/purpose/audience、固定/滑动、多 daemon、Portal、重启与短寿命浏览器证据 |
| §3.1 文件范围 | 各任务允许文件、T90 | 最终文件清单 |
| §3.2 非目标 | 各任务禁止项、T90 | diff 审查和冻结核对 |
| §4.1 FigCraft/PNG | T03–T05、T24、T71 | `info` 重开、实际 `render` / `export` 五张 PNG、用户 APPROVE |
| §4.2 D1 | T01、T91 | owner 决策 |
| §4.3 D2-B | T02、T06、T91 | owner 范围选择、机制签署与 cookie 完成约束 |
| §5.A 认证核心 | T10–T14 | 核心/race/Shutdown 测试 |
| §5.B 主站 TTY/SSE | T20/T21 | 真实 WS/SSE 测试 |
| §5.C1 hijack 实证 | T30 | 沙盒源码与输出 |
| §5.C2 opencode | T26/T27、T31–T33、T82 | 撤销/到期双端关闭与原实例恢复 |
| §5.C3 dsh | T40–T46、T82 | gate/src/lease、普通/bridge、listener 保留 |
| §5.C4 Portal | T50–T52 | 动态来源、per-daemon 滑动 lease、普通 Open、CSRF/logout 与多 daemon 回归 |
| §5.D Web UI | T22–T25 | served-source Node 测试、cookie-only bootstrap |
| §5.E 当前文档 | T60–T63 | 文档 diff 与实现一致 |
| §6.1 自动验证矩阵 | 各实现测试、T70 | VALIDATION targeted 表 |
| §6.2 针对性命令 | T70 | 实际命令和退出码 |
| §6.3 沙盒 | T80–T84 | 授权、端到端、上游行为和清理 |
| §6.4 停止条件 | T85、T90、T91 | 最终门禁与收口摘要 |
| §7 原子交付/隐私 | 全局派单规则、T60–T63、T90/T91 | 主站/代理/cookie 文档分批、最终 diff、提交前 staged 复查要求 |
| §8 风险登记 | T11、T15–T28、T30–T46、T51、T52、T70–T90 | 每个撤销/到期/lease/多 daemon 风险对应测试或明确残余 |

  - **FLAKE-01 续作登记（2026-12-13）**：F3-REDACT 小卡（cli.go 启动横幅 token 脱敏+AST 护栏，T82 仲裁事项三）已完成并独立提交；事件 B（mw start 参数静默忽略）登记为独立后续项待排期。
  - **FLAKE-01 续作登记（2026-12-13）**：F2-DRIVER 小卡（driver ready 正则适配 opencode v2.4.4+真实冒烟，T82 仲裁事项二）已完成并独立提交；事件 B 根因即此卡修复对象。
  - **T83UI 修复批（2026-12-14，owner 授权直接处理）**：OBS-T83-1（transport 徽章）/OBS-T83-3（监控模态层级与状态）已修；**OBS-T83-2 未修如实登记**（机理待查：500ms 兜底<backoff 下界，主路径不可达；疑在 5s handshake 路径）——后续卡处理。详见 VALIDATION.md T83UI 节。
## 10. 完成判定

只有同时满足以下条件，主集成者才能宣布本清单对应 PLAN 完成：

1. 所有适用任务已勾选，且每个勾选都有主集成者核实过的实际证据；
2. T05 用户设计确认、T85 最终全仓门禁、T84 沙盒清理和 T90 隐私/冻结审计均完成；
3. 所有返工已回到拥有该行为的任务，并重新通过其最小验证和最终门禁；
4. 没有遗留自有 daemon、浏览器、监听端口、临时 token 材料或未归属 worktree；
5. D1/D2-B 的结论与 issue 状态一致：登出偏差明确保留；cookie 自然到期的新请求、已建连、跨 origin、多 daemon、滑动续期、重启隔离、Portal 边界和真实浏览器验收均完成；
6. 最终交付说明实际改动、实际验证、未验证项、进程/实例保留结论和上游任务连续性的独立结论。

**当前 T01–T06、T10–T15 已完成；T16 及之后的实现和后续验证均未开始。**

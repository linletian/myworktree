# Issue #167 完整工程任务清单

> **配套计划**：[PLAN.md](PLAN.md)（APPROVED v4）<br>
> **日期**：2026-12-23<br>
> **基线**：`25fcc53`（`develop`）<br>
> **状态**：T01–T32 已全部执行交付；T26/T27/T29 中少数外部不可无侵入注入的子项按规则标 Not verified、在看板与明细中保留未勾并由已绿 `-race`/Node 直接测试承接（绝不勾假完成），T30 最终自动门禁全绿，T31 主文档/CHANGELOG/证据账本已同步，T32 沙盒清理与隐私核对已完成；`cmd.Start` 后句柄注册前 daemon 崩溃的 OS 残留窗口始终标为未覆盖风险<br>
> **目标**：把 PLAN 的设计、状态机、进程回收、Restart alias、前端接续、真实验收、文档、隐私与清理要求拆成可独立派发、可验证、可返工的任务

## 0. 执行规则

### 0.1 范围与完成定义

- 正式产品修改仍受 PLAN §0.4–§0.5 限制；本清单中的新文件只是建议落点，执行者不得借此扩大到其他模块。
- 每张任务卡必须同时给出：实际 diff、验证命令与退出码、逐项完成判据、未验证项、清理结果。执行者报告不是证据，主集成者必须对照实际文件和输出核实。
- A0 的合同测试允许在旧实现上按预期失败；只有夹具控制测试全绿、失败确由目标行为差异导致，才能把对应 A0 任务标为完成。不得以编译错误、超时、假 DOM 错误或任意 `sleep` 代替有效失败证据。
- 产品任务完成时，本任务负责的 A0 用例必须转绿；其他尚未实现任务的用例可继续保持预期 RED，但要在交接中明确区分。
- 每个实现任务收尾时检查所触及函数、接口和文件的旧注释/docstrings，使其描述新行为；不顺手改写无关注释。
- Phase A/B/C 的集成门禁不允许执行者顺手修代码。失败只退回拥有该行为的任务，返工后先跑该任务最小验证，再跑阶段门禁。
- 任一纳入范围的同一 daemon 路径无法证明“进程归属唯一、终态可信、迟到事件无效”时，停止该阶段并回到 PLAN 评审。`cmd.Start` 成功后、句柄注册前 daemon 崩溃的 OS 残留窗口始终标为未覆盖风险。

### 0.2 派单、工作区与提交

- 默认在任务专用独立 worktree 中串行实现和测试；不允许多个 agent 并发修改同一工作区或同一文件。主集成者负责实际 diff 评审、任务状态和证据登记。
- 派单时必须提供 PLAN、本任务卡、当前基线 commit、worktree 路径、允许文件、禁止事项、验证预算与清理责任。
- 所有自动测试使用独立临时目录和任务自有 `GOCACHE`/`TMPDIR`；不得读取真实用户配置或认证文件。任务结束删除本任务构建缓存、二进制和临时日志，证据目录除外。
- 任务不等于 commit。未经用户要求不得 commit、push、amend、rebase 或改写历史。
- 若用户要求提交，默认按三个产品原子提交组织：T06–T15（迁移仲裁/启动取消/停止回收）、T16–T20（Restart alias/API）、T21–T25（前端展示与接续）；对应直接测试和主文档随行为提交。设计与计划文档如何组合由主集成者按实际 diff 决定，不夹带其他 issue。

### 0.3 全局禁止事项

除非任务卡明确授权，所有执行者均不得：

- 新增依赖、迁移前端框架、建立通用诊断系统、调整启动速度/ready 超时/健康阈值，或实现 running/unhealthy 的“先停再启”Restart；
- 修改 Portal、认证、scope、daemon reconcile 的总体策略，或改变 PTY input/log/WS/SSE、ring/replay、压缩、resize、heartbeat 和现有终端分类；
- 修改冻结的 iPadOS UI 兼容机制、样式、诊断、测试、设计稿或验收口径；窄屏仅验证实例状态区域无溢出；
- 用生产 daemon、生产端口、真实配置根或真实 token 做验证；不得执行作用于真实实例的 `set-auth`/`clear-auth`/`regen`/`get-auth --reveal`；
- 把 token、lease、API key、真实路径、主机名、账户名、真实会话正文放进 argv、日志、截图、测试失败输出、设计稿或证据；
- 为取得通过而删除负向用例、放宽断言、隐藏 Skip、无条件反复重跑，或把未执行/环境缺失写成 PASS；
- 默认启动浏览器或长期 daemon。只有 Phase D 可以启动一个沙盒 daemon 和一个浏览器，且必须按 T26 的登记与 T32 的清理执行。

### 0.4 统一交接格式

```text
任务 ID：
基线 / worktree：
实际修改文件：
实现或测试摘要：
执行的命令、退出码与关键结果：
逐项完成判据：
未验证事项 / 范围外发现：
隐私与敏感信息检查：
进程、端口、缓存和临时资源清理：
```

主集成者统一维护本文件状态、PLAN 的最终记录和 `docs/plans/fix-issue167/VALIDATION.md`（T26 开始建立）。普通实现 agent 不编辑这三个状态/证据文件。

## 1. 看板与依赖总览

| ID | 任务 | 阶段 | 依赖 | 状态 |
|---|---|---|---|---|
| T01 | 制作七态与关键流程 UI 设计源文件及导出图 | Phase 0 | 无 | 已完成 |
| T02 | owner 设计评审并解除视觉实现门禁 | Phase 0 | T01 | 已完成 |
| T03 | 建立启动/停止/失败回收的确定性后端夹具与合同测试 | Phase A0 | 无 | 已完成 |
| T04 | 建立 Restart、Store、单快照和 API 的合同测试 | Phase A0 | T03 | 已完成 |
| T05 | 建立真实前端源码 harness、Node 合同测试与 Go wrapper | Phase A0 | 无 | 已完成 |
| T06 | 定义持久化生命周期字段与七态迁移纯规则 | Phase A | T03 | 已完成 |
| T07 | 实现代际绑定的单一迁移仲裁器与短锁边界 | Phase A | T06 | 已完成 |
| T08 | 实现普通 Start 的 startOperation 与完整取消窗口 | Phase A | T07 | 已完成 |
| T09 | 实现 stopOperation、stopAttempt/retry 与有界停止 | Phase A | T08 | 已完成 |
| T10 | 实现失败 teardown、自然退出仲裁与唯一落盘重试 owner | Phase A | T09 | 已完成 |
| T11 | dsh-web 接入启动上下文、有界 Stop 和退出事实 | Phase A | T10 | 已完成 |
| T12 | opencode-web 接入启动上下文、有界 Stop 和退出事实 | Phase A | T10 | 已完成 |
| T13 | daemon 启动恢复 stopping、termination_intent 与未确认诊断 | Phase A | T10 | 已完成 |
| T14 | PTY 最小适配新 Kind 合同并完成共享回归 | Phase A | T10 | 已完成 |
| T15 | Phase A 集成门禁及 ARCHITECTURE/API 同步 | 门禁 | T03、T04、T11–T14 | 已完成 |
| T16 | 实现 replacements 存储模型、单跳改写和删除回收原语 | Phase B | T15 | 已完成 |
| T17 | 实现 Spawn 前 Restart 原子替换与操作串行化 | Phase B | T16 | 已完成 |
| T18 | 实现 Manager.Snapshot、409/410 与全入口 alias 矩阵 | Phase B | T17 | 已完成 |
| T19 | 实现 Web info 就绪门与 exited=0 API 表示 | Phase B | T18 | 已完成 |
| T20 | Phase B 集成门禁及 ARCHITECTURE/API 同步 | 门禁 | T16–T19 | 已完成 |
| T21 | 建立共享七态 presentation/action 映射和完整重绘 | Phase C | T02、T05、T20 | 已完成 |
| T22 | 实现 refresh 内 replacements 先接续与元数据回收 | Phase C | T21 | 已完成 |
| T23 | 实现统一操作 helper、pendingAction 与 createPending | Phase C | T22 | 已完成 |
| T24 | 实现 iframe 导航代际、超时归属和全量 Web 清理 | Phase C | T23 | 已完成 |
| T25 | Phase C 前端集成回归及 PRD/ARCHITECTURE 同步 | 门禁 | T21–T24 | 已完成 |
| T26 | 登记沙盒并验收 dsh 慢启动、取消、重复操作和 Restart | Phase D | T15、T20、T25 | 已验收（含 Not verified 子项） |
| T27 | 验收停止重试、失败回收、健康、退出和 daemon 恢复 | Phase D | T26 | 已验收（含 Not verified 子项） |
| T28 | 验收 opencode 共享路径、真实启停与 PTY 回归 | Phase D | T27 | 已完成 |
| T29 | 真实页面设计对照、明暗主题、减少动态效果与窄屏验收 | Phase D | T28 | 已完成（owner 已确认视觉） |
| T30 | 最终自动门禁、实际 diff 评审与 PLAN 复审清单核对 | 门禁 | T29 | 已完成（4 条门禁 exit 0） |
| T31 | 完成主文档、CHANGELOG 与验证证据账本 | 交付 | T30 | 已完成 |
| T32 | 沙盒清理、隐私检查、交付登记与停止 | 交付 | T31 | 已完成 |

T01/T02 与 T03–T20 可在不同 worktree 按依赖推进；T21 之前必须取得 T02 的明确 owner APPROVE。默认同一工作区仍按拓扑序串行执行。

---

## 2. Phase 0：UI 设计正式交付与门禁

### T01 — 制作七态与关键流程 UI 设计源文件及导出图

- **执行者**：设计工程师/agent。
- **目标**：把 PLAN §4.2 与 §5.2 变成可评审的视觉合同，覆盖 dsh-web/opencode-web 共用规则。

**允许修改**：

- `docs/plans/fix-issue167/design/instance-lifecycle.figcraft`
- `docs/plans/fix-issue167/design/instance-lifecycle.png`
- `docs/plans/fix-issue167/design/starting-slow.png`
- `docs/plans/fix-issue167/design/stopping-retry.png`
- `docs/plans/fix-issue167/design/failure-exit.png`
- `docs/plans/fix-issue167/design/replacement-continuation.png`

**不做**：不改产品 HTML/CSS/JS，不改冻结的 iPadOS 资产，不用真实项目名、路径、主机名、账户名、token 或会话正文。

**执行步骤**：

- [x] 用当前 FigCraft 工作流（`figcraft-cli mcp --headless` / `run`，按 AGENTS.md 的受限读写根约定）制作可编辑 `.figcraft`；总览逐项画出七态 tab 图形、英文文本、颜色、主面板标题、说明、`last_error`/`exit_code` 层级和按钮 enabled/disabled。
- [x] 画出 stopped → Start → 约 20 秒 Starting（经过时间）→ Running + frame Loading → Ready，以及 Starting 的 Stop 取消入口。
- [x] 画出 starting/running/unhealthy → Stopping → Stopped、停止失败原因和 Retry Stop；明确旧 iframe 在 stopping 不可交互。
- [x] 区分 Unhealthy、Failed、Exited，包含退出码 0；Restart 来源可显示 Restarting，但不得新增后端持久化状态。
- [x] 画出旧页面通过 replacement alias 接续到 new starting，同屏不得残留旧 stopped 标题或旧 frame。
- [x] 覆盖明/暗主题、非颜色提示、ARIA 文本、disabled、减少动态效果和窄屏状态区域；drawer/safe-area/软键盘只作既有布局背景。
- [x] 重新打开源文件检查，再实际导出总览和四张局部 PNG；逐张确认非空、内容与源文件一致、无敏感信息。

**最小验证 / 预算**：一轮 `figcraft-cli info` 源文件重开检查 + 一轮实际 `render` / `export` 导出和目视检查；无需浏览器或 daemon。工具不可用时标 BLOCKED，不以文本说明代替设计产物。

**完成证据**：六个设计文件齐全；七态和 PLAN §5.2 的七类画面均可从导出图逐项核对；源文件与 PNG 同步。

**完成记录（2026-12-23）**：六个设计文件已交付。源文件重开 `figcraft-cli info` 为 5 页 / 1216 节点 / `missingFonts=[]`；总览用 `render`、四张局部图用 `export --node` 实际导出并逐张目视核对；未改动画面重新导出后逐字节一致，源文件与 PNG 同步。未验证：真实页面对照、明暗主题与窄屏实测属 T29。

### T02 — owner 设计评审并解除视觉实现门禁

- **执行者**：产品 owner + 主集成者。
- **依赖**：T01。
- **允许修改**：仅 `docs/plans/fix-issue167/PLAN.md` 的设计链接、评审结论和日期；视觉返工退回 T01。

**执行步骤**：

- [x] 对照 PLAN §4.2、§5.2 和 §10 逐张评审，不以 agent 自审代替 owner 决定。
- [x] 核对 Start/Stop/Delete/Retry 操作矩阵、Restarting 文案、frame loading 与进程 running 的区别、恢复未确认诊断。
- [x] 若设计与状态/并发协议冲突，先修订设计或 PLAN 并记录原因，不让实现者自行解释。
- [x] owner 明确 APPROVE 后，在 PLAN 记录最终设计链接、评审人、日期和任何接受偏差。

**完成证据**：owner 明确 APPROVE；PLAN 链接指向 T01 实际产物。未完成前 T21–T29 保持 BLOCKED。

**完成记录（2026-12-23）**：owner 确认评审通过；临时评审稿结论为 PASS、无必须返工项，两条非阻断澄清已退回 T01 修复并复验。最终设计链接、评审人、日期与接受偏差记录在 PLAN §5.1，视觉实现门禁解除。临时评审稿按 owner 指示在记录完成后删除，不作为验收账本。

---

## 3. Phase A0：确定性竞争夹具与真实源码合同测试

### T03 — 建立启动/停止/失败回收的确定性后端夹具与合同测试

- **执行者**：后端测试工程师/agent。
- **目标**：用可控事件而不是延时碰运气，证明旧 Manager 无法覆盖 PLAN §1–§2 的竞争窗口。

**允许修改**：

- 新增 `internal/framework/issue167_lifecycle_fixture_test.go`
- 新增 `internal/framework/issue167_start_stop_test.go`
- 新增 `internal/framework/issue167_failure_test.go`
- `internal/framework/manager.go` 仅允许增加 ready timeout/timer 的未导出、生产默认值不变的测试 seam，以及对应既有测试的必要适配

**不做**：除上述默认行为不变的测试 seam 外不改产品语义，不启动 daemon/浏览器，不等待真实 60 秒，不复制一套预期 Manager 实现到测试中。

**执行步骤**：

- [x] 实现测试专用 fake kind：分别控制 pre-Spawn、Spawn return、注册前、ready、Status、publisher callback、进程退出、Kind.Stop return；记录每次调用、句柄身份和事件顺序。
- [x] 实现 fake store：控制 Load/SaveWithVersion 的版本冲突与连续错误，记录每次提交快照，支持在提交前后释放事件，不输出敏感值。
- [x] 若现有硬编码 ready timeout 使竞争分支无法确定到达，只增加未导出 timer/timeout seam：生产默认仍为 60 秒，既有行为测试不变且全绿；不得借 seam 实现新迁移/回收逻辑。
- [x] 所有等待使用 channel + 短测试 deadline；先写夹具自检测试，证明事件可释放、调用可计数、阻塞可解除、清理可执行。
- [x] 添加 pre-Spawn 取消、Spawn 返回后注册前取消、ready-vs-Stop、取消后 Spawn 仍卡住的合同用例；断言 Stop 有界返回、原 Start owner 保留、迟到句柄最终回收。
- [x] 添加 Stop 等待期间同步 Publisher 回调、第一次 Kind.Stop 失败第二次成功、并发加入/Retry 合入、整体 done 与资源清理次数用例。
- [x] 添加初始 stopping 落盘失败、最终落盘连续失败、Store 版本冲突、唯一后台 owner/persistence owner 和退避次数用例。
- [x] 添加 ready timeout、迟到 ready、failure teardown、reap timeout、自然退出提前结束 ready 等待用例；通过上述 seam 快速触发旧 timeout 分支，证明旧实现会先 failed/丢句柄而未完成回收。
- [x] 在旧产品代码上运行一轮，保存“控制测试 PASS / 合同测试按预期 RED”的摘要；若合同测试意外 PASS，检查是否 vacuous pass。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework -run '^TestIssue167'
go test -count=1 ./internal/framework -run '^(TestStartAndStatusTransition|TestStopCallsKindStop|TestRestartCreatesNewID|TestReconcileRunning)$'
```

两组各一轮；第一组用于区分控制 PASS 与合同 RED，第二组证明 seam 不改变既有默认行为。失败后按用例归因，不重复整组。无真实进程、浏览器和 daemon 预算。

**完成证据**：夹具能确定控制 PLAN §6 Phase A0 的启动/停止/失败事件；至少各有一条真实旧行为失败证据证明“visible starting no-op Stop”“Kind.Stop 错误被吞”“失败可提前释放句柄”；生产默认 timeout 不变，所有 Phase A0 竞争分支均有可执行合同测试并明确分配到 T07–T10。

**完成记录（2026-12-23）**：已交付 5 个夹具控制测试（`TestIssue167Fixture...`）与 19 个合同测试（全部 `TestIssue167...`、无 `t.Run` 子测试、0 Skip），详见 §9 T03 执行记录。控制测试普通与 `-race` 均 5 PASS / 0 SKIP / exit 0；指定 4 个既有行为测试 PASS / exit 0；`manager.go` 仅新增未导出 `readyTimeoutOverride` / `readyTimerAfter` 及 `readyTimeoutDuration()` / `readyTimeoutChan()`（零值默认仍为 60s 与 `time.After`，生产行为不变，未借 seam 实现任何迁移/回收逻辑）。整组 `go test -count=1 ./internal/framework -run '^TestIssue167'` 退出码 1：控制 5 PASS、合同 19 FAIL、0 意外 PASS、0 SKIP，所有合同失败均为目标行为差异断言（逐用例核对无 panic / test timed out / DATA RACE / deadline / 编译或 fixture 假 DOM 类错误；整组 `-race` 亦 0 DATA RACE；除设计内观察窗用例：落盘退避恢复窗 11.54s、自然退出观察窗 0.60s、请求断开观察窗 0.40s 外，其余 16 个合同均 ≤0.01s），且断言不使用 `time.Sleep`，通过共享事件日志广播通知与单调 seq marker 会合。未验证：T07–T10 实现后合同转绿、真实进程/driver/daemon/浏览器验收（后者属 Phase A–D）。

### T04 — 建立 Restart、Store、单快照和 API 的合同测试

- **执行者**：后端测试工程师/agent。
- **依赖**：T03 的 fake kind/store。
- **目标**：在实现 alias 前固定原子替换、快照一致性和入口行为，防止测试只验证顺序 happy path。

**允许修改**：

- 新增 `internal/framework/issue167_restart_test.go`
- 新增 `internal/store/issue167_state_test.go`
- 新增 `internal/app/issue167_instance_api_test.go`
- 必要时复用 T03 的测试 helper，但不修改产品文件

**执行步骤**：

- [x] 用当前公开 Manager/API 和通用 JSON 解码编写合同测试，避免在 A0 直接引用尚不存在的 Go 字段/方法导致“编译失败即证据”。
- [x] 覆盖同一 oldID 并发 Restart、Restart/Delete、Restart/Stop、替换提交失败、提交后 Spawn 失败、提交前/后崩溃恢复；记录 Spawn 次数、实例记录和 tab_order。
- [x] 覆盖普通 Start 首次保存失败和反复 pre-commit 失败后的 operation/context/done/waiter 清理；可见 starting 的 post-commit preStart/校验失败必须落 stopped/failed 后 complete。
- [x] 覆盖 replacements 与 instances 分离、历史 alias 单跳直达、连续 Restart、删除当前实例回收整条 alias 集合、旧二进制忽略未知 replacements 且不生成假实例。
- [x] 覆盖 `GET /api/instances` 的 instances/replacements/version 来自同一快照、Load 错误传播，禁止 List 后再次 Load 拼混合代际。
- [x] 覆盖 409 `invalid_instance_state`、410 `instance_replaced` 的精确 JSON 字段；真正未知 ID 保持 not-found。
- [x] 为 §3.3 每个控制/Web/CLI/MCP/reorder/stats/PTY stream 入口建立矩阵锚点；明确 PTY input/log/WS/SSE 旧 ID 继续 unknown-ID，不期待 410。
- [x] 覆盖首份列表 alias 目标缺失、下一份一致快照恢复所需的 API 观察能力；前端无自等待由 T05 负责。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'
```

一轮收集基线 RED；不启动浏览器或真实 Web 子进程。

**完成证据**：矩阵覆盖 PLAN §3.2–§3.3 的每个入口和失败窗口；至少一条基线失败证明旧 Restart 在 Spawn 后才迁移记录、旧列表存在双 Store.Load；所有测试均可在后续实现中转绿而无需更换断言语义。

**完成记录（2026-12-23）**：在 T03 提交 `76f428a` 之上仅新增 3 个测试文件（`internal/framework/issue167_restart_test.go`、`internal/store/issue167_state_test.go`、`internal/app/issue167_instance_api_test.go`），产品文件零改动（也未改 T03 测试文件）。新增 3 个控制测试（`TestIssue167Fixture...`）与 14 个合同测试（全部 `TestIssue167...`、无 `t.Run` 子测试、0 Skip、无 `time.Sleep`），详见 §9 T04 执行记录。T04 控制测试连同 T03 控制共 8 PASS / 0 SKIP / exit 0（`-race` 同组亦 exit 0）；T04 卡原文命令 `go test -count=1 ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'` 退出码 1（预期 RED）：三包合计 T03+T04 共 8 控制 PASS、33 合同 FAIL（T03 19 + T04 14）、0 意外 PASS、0 SKIP；逐用例 JSON 复核 T04 14 个合同全部有本文件行为断言失败，`panic|test timed out|DATA RACE|deadline exceeded|timed out|context deadline|TempDir|was not observable` 命中 0，T04 单个测试耗时均 ≤0.03s（无安全 timer 充当失败证据）。未验证：T08/T10/T13/T16–T19/T22 实现后转绿（前端自等待部分属 T05/T22）、真实 daemon/浏览器/子进程验收（Phase D）。

### T05 — 建立真实前端源码 harness、Node 合同测试与 Go wrapper

- **执行者**：前端测试工程师/agent。
- **目标**：从 shipped `index.html` 和两个 renderer 切片/整载真实代码，固定 PLAN §3.4、§4 和 §8.1 的前端行为。

**允许修改**：

- 新增 `internal/ui/testdata/web_lifecycle.test.mjs`
- 新增 `internal/ui/web_lifecycle_test.go`

**不做**：不改产品文件，不新增 JS 依赖，不启动浏览器，不复制预期实现作为被测对象。

**执行步骤**：

- [x] 复用现有 `web_status_sync`/`web_ghost_select` 的 source-slice 与 fake DOM 风格，建立可控 deferred fetch、refresh 序号、timer、iframe identity、load/error 事件和 renderer 调用日志。
- [x] 添加七态文案、class、图形/文本、ARIA、按钮、iframe 可见性和完整重绘用例；包含 exited 0、恢复未确认诊断、非颜色提示。
- [x] 添加 pending 的 id/action/generation、迟到响应、状态驱动释放、有界确认超时；普通新建在首个 await 前建立 createPending，deferred 响应双击仅一次 POST。
- [x] 添加 createPending 响应后映射服务器 ID、错误/网络不确定/超时释放且不自动重发；模拟两个浏览器页的独立 create 不得被误合并。
- [x] 添加 created_at 计时在 reload/切 tab 后不归零，frame loading 不另造进程启动失败。
- [x] 添加 replacements 在自动选择前接续、last-known kind 停用/销毁旧 frame、唯一/多实例、连续替换、迟到 410 与用户已切换的保护。
- [x] 添加 alias 目标首份缺失时下一份恢复、复核在 finally 后调度一次、无 `await refresh()` 自等待、无重叠 refresh、手动 Retry 和取消 replacementRetry。
- [x] 添加同 ID 连续导航、旧 load/error、初始空文档、Reload/Retry 导航代际；后台终态清理、unknown/not-found/replaced 文案与 PTY 分类不变。
- [x] 添加 dsh 缺失依赖恢复也走统一 operation helper、active-only info/scope 请求预算不扩大、lastKnownByID 在替换/not-found/delete 后回收。
- [x] 新建 Go wrapper 直接执行该 Node 文件；Node 不存在可 Skip，但交付门禁必须直接运行 Node 并证明 0 Skip。

**最小验证 / 预算**：

```sh
node --test internal/ui/testdata/web_lifecycle.test.mjs
go test -count=1 ./internal/ui -run '^TestWebLifecycleHandling$'
```

各一轮；A0 只要求 harness 自检绿、旧行为合同红。无浏览器预算。

**完成证据**：被测源码确为 shipped 文件；PLAN §8.1 前端十条均有对应用例；Go wrapper 指向同一文件，后续不会只跑 wrapper 却遗漏 Node 直接证据。

**完成记录（2026-12-24）**：仅新增 `internal/ui/testdata/web_lifecycle.test.mjs` 与 `internal/ui/web_lifecycle_test.go`，产品文件与既有测试零改动（冻结 iPadOS 机制未触碰）。harness 在同一 `vm` context 按生产 `<script>` 顺序整载 shipped `framework.js`、`kinds/renderer.js`、真实 `opencode_web.js`、`dsh_web.js` 和 `index.html` 完整 inline `<script>`（PTY 用契约 spy 替代以避免加载 xterm，不影响被测 Web/框架代码原文），从 shipped 静态 `<body>` 解析真实 DOM 树；self-check 用字符串全等 + SHA-256 证明被测脚本与磁盘原文完全一致。共 **6 个 self-check + 20 个 contract**（全部顶层扁平 `test()`，无 `t.test`/`describe` 子测试，0 Skip、0 todo）；`ISSUE167_LIFECYCLE_SELF_CHECK=1` 时只注册 self-check，使其单独运行即为 0 skipped / 0 todo 全绿。

独立验证结果（Node v24.19.0，go 命令用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`）：
- `ISSUE167_LIFECYCLE_SELF_CHECK=1 node --test internal/ui/testdata/web_lifecycle.test.mjs` → exit **0**（6 pass / 0 fail / 0 skipped / 0 todo）。
- `ISSUE167_LIFECYCLE_SELF_CHECK=1 go test -count=1 -v ./internal/ui -run '^TestWebLifecycleHandling$'` → exit **0**，`--- PASS` 非 SKIP，日志内嵌 Node `6 pass / 0 fail / 0 skipped`。
- `node --test internal/ui/testdata/web_lifecycle.test.mjs`（T05 卡原文命令）→ exit **1（A0 预期 RED）**：`tests 26 / pass 6 / fail 20 / skipped 0 / todo 0 / cancelled 0`；`--test-reporter=tap` 下 20 个 `not ok` 块 **20/20** 均为 `code: 'ERR_ASSERTION'` / `name: 'AssertionError'`，`TypeError`/`ReferenceError`/`ERR_TEST_FAILURE`/`uncaughtException`/`unhandledRejection` 命中 **0**，`precondition` 失败 **0**，最大单合同 `duration_ms` 在主集成者两轮独立运行中分别约 **644.8ms** 与 **656.4ms**（14 个独立 harness 的 iframe 矩阵；这是实测值而非上限，其余合同均 <200ms）。
- `go test -count=1 ./internal/ui -run '^TestWebLifecycleHandling$'`（T05 卡原文 Go wrapper 命令）→ A0 退出码 **1**（wrapper 直接执行同一 Node 文件含 20 个预期 RED 合同，未放宽断言凑绿；`-v` 日志内嵌同一 `pass 6 / fail 20 / skipped 0 / todo 0` 汇总），self-check 模式下同一 wrapper `--- PASS` 且 exit 0。详见 §9 T05 执行记录。

---

## 4. Phase A：迁移仲裁、启动取消、停止与失败回收

### T06 — 定义持久化生命周期字段与七态迁移纯规则

- **执行者**：后端工程师/agent。
- **依赖**：T03。
- **目标**：先把状态、停止意图和恢复诊断变成明确数据合同，再改 Manager 控制流。

**允许修改**：

- `internal/store/state.go`、`internal/store/state_test.go`、T04 的 Store 测试
- `internal/framework/status.go`
- 可新增 `internal/framework/lifecycle.go` 与 `lifecycle_test.go`

**不做**：本任务不接 Start/Stop/Spawn，不实现 replacements，不改变现有 API JSON。

**执行步骤**：

- [x] 保留七态字符串与旧 state 兼容；为 `ManagedInstance` 增加 `termination_intent` 持久化字段，取值严格限定 `user_stop/start_cancel/failure_teardown`。
- [ ] 增加最小 `recovery_unconfirmed` 布尔诊断字段并在后续 API/UI 使用固定文案；不得用 `last_error` 猜测停止意图或把恢复诊断冒充进程回收证明。
- [x] 定义纯迁移规则：仅 stopped/failed/exited 可 Start；starting/running/unhealthy 可 Stop；unhealthy ⇄ running；终态拒绝迟到 ready/健康写入。
- [x] 定义停止中退出仲裁：user_stop/start_cancel → stopped，failure_teardown → failed；无停止意图的自行退出 → exited。
- [x] 明确“进程从未创建”与“可能已经创建”的失败分类入口；后者只能进入 stopping + failure_teardown，不能直接成为可 Start 的 failed。
- [x] 覆盖合法/非法迁移、源状态检查、未知/空 intent、历史记录缺字段和 round-trip；同步修正本任务触及的旧注释。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/store -run '^(TestIssue167|TestStatus|TestManagedInstance|TestFileStore)'
```

**完成证据**：纯规则表与 PLAN §1.1 一致；旧 JSON 无新字段可加载；新字段不保存 Env/路径/凭证；T07 可直接消费而无需再决定状态语义。

### T07 — 实现代际绑定的单一迁移仲裁器与短锁边界

- **执行者**：后端工程师/agent。
- **依赖**：T06。
- **目标**：所有 ready、Publisher、健康轮询、进程 wait、timeout、Stop 和 reconcile 的状态提交都经同一代际感知入口。

**允许修改**：

- `internal/framework/manager.go`、`methods.go`、`kind.go`
- T06 可新增的 `lifecycle.go` 及直接测试
- T03/T04 直接相关测试

**不做**：不实现完整 startOperation/stopOperation（分别归 T08/T09），不跨锁等待进程或 HTTP，不改 driver。

**执行步骤**：

- [x] 每次 Start 分配内存 `lifecycleGeneration`；`runningInstance`、`kindPublisher` 和后续启动操作都绑定 `{id,generation}`，Restart 通过 new ID 隔离旧代际。
- [x] 仲裁写入同时核对 ID、代际、当前状态和允许的源状态；MarkRunning 只接受当前代际 starting → running，stopping/终态后的 ready 仅记录非敏感诊断。
- [x] MarkFailed/MarkExited/Status 对账读取同一 termination_intent；旧回调不得清新错误、删新句柄、复活实例或把停止中退出先暴露成 exited。
- [x] Publisher 的 SetPID/UpdateKindBlob 也按代际隔离；绑定前事件通过 ReadySignal、退出事实和下一次 Status 对账，不假设一次性推送必达。
- [x] 任一终态事实结束对应 ready 等待和 watcher；`runLifecycle` 只发布事件，不调用会等待自身 `wg` 的 Stop。
- [x] 将全局/按实例锁收窄到 claim、代际检查、所有权提交和注册表变更；锁内禁止 cancel、信号、Kind.Stop、Spawn、HTTP、进程等待、启动完成等待和 `wg.Wait()`。
- [x] 状态保存错误返回操作所有者；最终状态保存失败保留退出事实且禁止 Start，具体唯一 retry owner 由 T10 完成。
- [x] 用同步 Publisher、timeout-vs-ready、failure-vs-Stop 和旧代际回调测试证明无死锁、无自等待、无迟到覆盖。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework -run '^(TestIssue167|TestStartAndStatusTransition|TestReconcileRunning)'
go test -race -count=1 ./internal/framework -run '^TestIssue167'
```

**完成证据**：所有状态写入点已列入仲裁清单并实际接入；T03 的代际/锁竞争用例转绿；没有“持有锁调用外部代码”的新增路径。

### T08 — 实现普通 Start 的 startOperation 与完整取消窗口

- **执行者**：后端工程师/agent。
- **依赖**：T07。
- **目标**：从记录可见前到 Spawn 返回后句柄注册，visible starting 始终有可取消、可回收的唯一操作 owner。

**允许修改**：

- `internal/framework/manager.go`、必要的 `lifecycle.go`/`kind.go`
- T03/T04 的 Start/取消测试
- `internal/app/app.go` 仅允许把 HTTP/MCP Start 的请求 context 改为 Manager 拥有的操作 context 的必要接线及直接测试

**不做**：不实现 Restart 原子替换，不改 driver 内部 preStart（T11/T12/T14），不增加前端 createPending。

**执行步骤**：

- [x] 在 `starting` 记录可见前注册按 ID 可查的 startOperation，包含独立 context/cancel、generation、done、完成状态和迟到句柄归属。
- [x] 操作 context 不直接使用浏览器断开即取消的 HTTP request context；启动清理/完成不得意外杀掉已经成功运行且已移交的进程。
- [x] 将普通 Start 明确拆为 prepare → pre-commit persist → Spawn → post-Spawn register/complete；全链路使用同一 ID/generation。
- [x] Spawn 返回后、句柄注册前再次检查取消；已取消的句柄只进入唯一回收路径，不发布 running、不注册可导航 proxy。
- [x] 若取消后 Spawn 仍阻塞，Stop 可有界返回，但原 Start owner 在后台继续等待并回收最终迟到句柄；不得由 Stop 创建第二回收 owner。
- [x] 实现唯一幂等 `abortBeforeCommit/complete`：普通 Start 首次保存失败和其他 pre-commit 返回取消 context、关闭 done、唤醒 waiter、移除注册项；此时尚未 Spawn。
- [x] 记录提交后的 preStart/版本/overlay/cmd.Start 等失败不得 abort 可见记录；按退出/取消事实经仲裁落 failed 或 stopped 后再 complete。
- [x] 重试 Stop 在 startOperation 阶段只重新 cancel 并等待同一 done；后续操作不得认领旧 generation。
- [x] 反复 pre-commit 失败后断言 operation map、goroutine、context、done 和 waiter 无泄漏；post-commit 失败始终有可见终态 owner。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/app -run '^TestIssue167'
go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Start|Spawn|Cancel|PreCommit)'
```

**完成证据**：T03 的 pre-Spawn、注册前、卡住 Spawn、pre-commit/post-commit 用例转绿；每个 visible starting 阶段都有 owner；普通 Start 不依赖 request context 维持正确性。

### T09 — 实现 stopOperation、stopAttempt/retry 与有界停止

- **执行者**：后端工程师/agent。
- **依赖**：T08。
- **目标**：同一 generation 只有一个后台 teardown owner，同时支持并发 Stop 合入和失败后的真实再次 Kind.Stop。

**允许修改**：

- `internal/framework/manager.go`、必要的 `lifecycle.go`/`kind.go`
- T03/T04 的 Stop/retry 测试
- `internal/app/app.go` 的 Stop/MCP stop 错误传播必要段和直接测试

**不做**：不改两个 Web driver（T11/T12），不改 PTY Stop（T14），不新增无限后台重试。

**执行步骤**：

- [x] Stop 在短锁内通过 startOperation/running handle 联合注册表认领当前代际；visible starting 找不到操作时按 not-found/终态规则返回，不能 no-op 成功。
- [x] 发送任何信号前先持久化 `stopping + termination_intent`；初始保存失败不信号，当前 attempt 以错误结束并释放尚未生效的 owner，后续 Stop 可重新首次提交。
- [x] 句柄已注册时创建或加入唯一 stopOperation；其生命周期内包含顺序化 `stopAttempt{sequence,done,error}`，整体 done 只在可信终态关闭。
- [x] attempt 进行中并发 Stop 只等待当前 attempt；失败后保留 stopOperation 和句柄，显式 Retry 通过同一 owner 开启下一 sequence 并再次调用 Kind.Stop，并发 Retry 合入下一 attempt。
- [x] 每次 attempt 先核对进程退出事实；已退出只完成清理/落盘，不重复信号。user_stop/start_cancel 成功落 stopped，failure_teardown 成功落 failed。
- [x] 修改 Kind 合同注释为“Stop 成功后不再调用；返回错误允许同一存活句柄重试”，并确保 Manager 不再吞错后写 stopped。
- [x] HTTP 请求只做有界等待；超时返回结构化 409（至少 `error/id/status`），记录保持 stopping，后台 owner 不随单个请求返回而取消。
- [x] 操作锁在 Kind.Stop 前释放；进程 wait/Publisher 可报告事实，不需要获取 Stop 跨等待持有的锁；资源清理和最终状态提交各只执行一次。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/app -run '^TestIssue167'
go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Stop|Attempt|Retry|Publisher)'
```

**完成证据**：第一次 Kind.Stop 失败、第二次成功时实际调用恰为 2；并发加入不增加调用，Retry 不只返回旧错误；初始 stopping 保存失败可重新提交，整体 done/资源清理语义有直接断言。

### T10 — 实现失败 teardown、自然退出仲裁与唯一落盘重试 owner

- **执行者**：后端工程师/agent。
- **依赖**：T09。
- **目标**：所有“可能存活”的启动/运行失败都先回收再 failed，退出和最终落盘错误不会留下可误 Start 的记录。

**允许修改**：

- `internal/framework/manager.go`、必要的 `lifecycle.go`
- T03/T04 的 timeout/failure/persistence 测试

**不做**：不放宽 60 秒 ready timeout，不改健康阈值，不处理 daemon crash-after-cmd.Start 的 OS 残留识别。

**执行步骤**：

- [x] 复用并按需扩展 T03 的 ready timeout/timer seam（生产默认值不变），使 timeout、等待和 100ms–2s 退避都可确定验证，不等待真实墙钟。
- [x] ready timeout/proxy failure 等可能存活路径写入失败原因并进入 `stopping + failure_teardown`，由独立 teardown owner 复用 T09 的 stopAttempt/资源清理，完成后才 failed。
- [x] 只有明确在进程创建前失败的 Spawn 可直接 failed；部分启动结果不明一律按可能存活处理。
- [x] 自然退出发布进程事实并提前结束 ready 等待/watcher；无停止意图落 exited，停止中按 intent 落 stopped/failed，退出码包括 0 均保留。
- [x] 初始 stopping 保存失败不得信号；最终状态保存失败保留退出证据、保持 stopping + visible error 并禁止 Start。
- [x] 每代际最多一个 persistence retry owner，复用既有轮询或 100ms–2s 有界退避；其他回调只补充事实，不创建恢复循环，持续故障不热重试。
- [x] 进程已退出但落盘失败时，重试 Stop/Status 对账只清理和落盘，不再次 Spawn、不重复信号。
- [x] 验证 failure-vs-Stop、failure-vs-Restart、迟到 ready/Status、reap timeout 和唯一后台 owner，无 `runLifecycle` 自等待。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework -run '^TestIssue167'
go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Timeout|Failure|Exit|Persistence|Reap)'
```

**完成证据**：T03 所有 timeout/failure/persistence 用例已启用且转绿；可能存活路径在 failed 前有回收证据；连续保存失败只有一个 retry owner 和可计数的退避调用。

### T11 — dsh-web 接入启动上下文、有界 Stop 和退出事实

- **执行者**：后端工程师/agent。
- **依赖**：T10。
- **目标**：真实 dsh driver 遵守框架的启动取消、Stop 重试、进程事实和失败回收合同。

**允许修改**：

- `internal/instance/dsh_web/driver.go`
- 必要时 `version.go`、`bootstrap.go` 中启动阻塞步骤的 context 接线
- `driver_test.go`、`driver_health_test.go`、`version_test.go`、`bootstrap_test.go` 及 T03 相关集成测试

**不做**：不改 dsh 启动参数、版本门、ready 行、overlay 内容、健康阈值、认证/lease、scope 或代理协议。

**执行步骤**：

- [x] preStart、`probeAndGate`/版本探测、`verifyOverlay`/dump-config 和其他启动阻塞步骤响应传入 ctx，并保留原有 `preStartTimeout` 等超时；不得使用 `context.Background()` 绕过取消。
- [x] 区分启动操作 context 与进程运行 context；startOperation.complete 的清理不能成为已移交运行进程的隐式 kill。
- [x] `cmd.Start` 后若已取消，返回/报告句柄给原 Start owner 的迟到回收路径，不自行再创建一个竞争 owner。
- [x] Stop 可重入、重复信号安全，返回 SIGTERM/SIGKILL/reap/proxy close 的真实错误；SIGKILL 后等待仍有界，不忽略关键错误后返回 nil。
- [x] wait 先记录 OS 退出和 exit code，再向当前代际 Publisher 报告；`h.exited` 的关闭不得被最终 Store 持久化成功无限阻塞，停止意图由框架仲裁。
- [x] proxy listener death 走 failure_teardown，不先暴露可 Start 的 failed；旧 wait/ready/health 回调不得清除新状态或关闭新 proxy。
- [x] 保持 npx process-group kill 和 proxy cleanup exactly once；增加第一次 Stop 失败第二次成功、取消后迟到 ready、同步 wait/Publisher 和 reap timeout 测试。
- [x] 用测试 helper 进程覆盖取消、ready timeout/failure teardown、Stop retry 后再次 Start，记录 old/new PID 和进程树，证明 failed/stopped 前旧进程已回收且新旧进程不并存。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/instance/dsh_web
go test -race -count=1 ./internal/instance/dsh_web -run 'Issue167|Stop|Spawn|Wait'
```

**完成证据**：dsh 直接测试覆盖启动各阻塞步骤取消和 Stop retry；真实 driver 不再在 SIGKILL 后无限等待，不再由 wait 无条件把用户停止写成 exited。

### T12 — opencode-web 接入启动上下文、有界 Stop 和退出事实

- **执行者**：后端工程师/agent。
- **依赖**：T10。
- **目标**：opencode driver 与 dsh 遵守同一框架合同，同时保留版本健康和代理行为。

**允许修改**：

- `internal/instance/opencode_web/driver.go`
- 必要时 `version.go` 的启动 context 接线
- `driver_test.go`、`contract_test.go`、`integration_test.go` 及直接新增测试

**不做**：不改 opencode 命令、健康端点选择、版本白名单、Basic Auth、HTML 注入、scope 或 proxy 协议。

**执行步骤**：

- [x] preStart 使用可取消的命令上下文，版本探测和其他启动阻塞步骤响应传入 ctx；保留已有运行超时并区分启动/运行 context。
- [x] `cmd.Start` 后取消只由原 Start owner 回收迟到句柄；complete 不杀已移交进程，不发布 running/proxy。
- [x] Stop 可重入、重复信号安全，透传信号/reap 真实结果；SIGKILL 后等待有界，不以“SIGKILL 必然立即回收”替代实际退出证据。
- [x] wait 报告退出码和进程事实，用户停止/失败回收由框架按 intent 仲裁；`h.exited` 不被最终 Store 写入卡住。
- [x] pumpAndWatch、healthLoop、wait 的旧事件均经代际 Publisher；迟到 ready/Status 不覆盖 stopping/terminal，不删除新句柄。
- [x] 增加启动取消、第一次 Stop 失败第二次成功、自然退出 0/非 0、迟到 ready、同步 Publisher 和 reap timeout 测试。
- [x] 用测试 helper 进程覆盖取消、ready timeout/failure teardown、Stop retry 后再次 Start，记录 old/new PID 和进程树，证明 failed/stopped 前旧进程已回收且新旧进程不并存。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/instance/opencode_web
go test -race -count=1 ./internal/instance/opencode_web -run 'Issue167|Stop|Spawn|Wait'
```

**完成证据**：opencode 与 dsh 的框架合同一致；现有版本/健康/代理测试不回归；退出和停止不再竞争写不同的最终状态。

### T13 — daemon 启动恢复 stopping、termination_intent 与未确认诊断

- **执行者**：后端工程师/agent。
- **依赖**：T10。
- **目标**：daemon 重启后 stopping 不永久等待，同时明确恢复只收敛管理记录，不证明崩溃窗口 OS 进程已回收。

**允许修改**：

- `internal/framework/methods.go` 的 `ReconcileRunningOnStartup`
- 必要的 `manager.go` 仲裁接入
- `internal/framework/integration_test.go`、`manager_unhealthy_test.go`、T04 恢复测试
- `internal/app/app.go` 仅允许 `instanceView` 输出 `termination_intent/recovery_unconfirmed` 及直接测试

**不做**：不新增 RestartSurvivor 实现，不扫描 PID/进程树，不 reattach 或清理历史孤儿，不改变既有 running/starting/unhealthy 保守恢复策略。

**执行步骤**：

- [x] 把 persisted stopping 纳入 stale sweep；user_stop/start_cancel → stopped，failure_teardown → failed。
- [x] 缺少/损坏 intent 的 stopping 按现有保守恢复策略处理并写明原因，不根据 last_error 猜测。
- [x] 对 stale starting/running/unhealthy/stopping 的收敛记录设置 `recovery_unconfirmed=true`，保留原终止原因并附固定“daemon 重启前最终结果未确认”诊断。
- [x] 成功 reattach 的 RestartSurvivor 分支保持原语义；当前 shipped kinds 无实现，测试不得借此宣称真实 OS 回收。
- [x] API 输出新字段供 UI 显示，其他状态的 omitempty 规则不变；最终正常同 daemon Stop/Restart 清除不再适用的恢复标记。
- [ ] 覆盖三种 intent、缺失 intent、崩溃发生在 Restart 原子提交前/后、alias 保留（T17/T18 后补完整矩阵）和保存冲突。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/app -run 'Issue167|Reconcile'
```

**完成证据**：stopping 按 intent 恢复且不永久等待；恢复记录和 API 明确未确认；测试与注释均没有把该路径计入 OS 进程唯一性证明。

### T14 — PTY 最小适配新 Kind 合同并完成共享回归

- **执行者**：后端工程师/agent。
- **依赖**：T10。
- **目标**：只在共享 Start/Stop/Publisher 合同需要时适配 PTY，证明 Web 生命周期改造没有重写终端行为。

**允许修改**：

- `internal/instance/pty/driver.go`
- `internal/instance/pty/driver_test.go`
- `internal/framework` 的既有 PTY 集成测试
- `internal/app` 仅直接相关 PTY API 回归测试

**不做**：不改 PTY 终端、日志、传输、ring/replay、输入、resize、压缩、cursor 或 reconnect 设计。

**执行步骤**：

- [x] 审计 PTY Spawn/preStart/Stop/wait 与新 Kind 合同的差异；只接必要的启动取消、代际 Publisher 和 Stop 错误返回。
- [x] 保持 PTY ready-immediate、进程组终止、日志 ring 和现有 stopped/failed/exited 前端分类；若某差异由框架统一处理，避免 driver 双重实现。
- [x] 确保 Stop 成功后不再调用、失败可重试的合同不会破坏 PTY 现有异步 wait/资源清理。
- [x] 运行 PTY Start/Stop/Restart/Delete、自然退出、buffer cleanup、Tail/EndOffset/ReadSince、input/resize 的直接回归。
- [ ] 核对 `instanceView` 新字段不改变 PTY stream 协议；旧 alias 在 PTY input/log/WS/SSE 的行为留给 T18 矩阵验证。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/instance/pty ./internal/framework
```

若生产 PTY diff 为零，也须给出零修改结论和上述真实回归输出。

**完成证据**：最小适配或无修改结论有源码依据；直接相关 PTY 测试全绿；diff 不含终端/传输重写。

### T15 — Phase A 集成门禁及 ARCHITECTURE/API 同步

- **执行者**：主集成者。
- **依赖**：T03、T04、T11–T14。
- **目标**：一次核对同一 daemon 生命周期核心完整性，并把已实现协议写入主文档。

**允许修改**：

- `docs/ARCHITECTURE.md`、`docs/API.md`
- `docs/plans/fix-issue167/PLAN.md` 仅登记实际偏差
- 默认无产品修改；失败退回 T06–T14

**执行步骤**：

- [x] 审查 T06–T14 实际 diff，核对 PLAN §10 第 1–4、10 条；确认所有状态写入经过仲裁，锁不跨等待，Start/Stop/失败路径只有一个 owner。
- [x] 核对启动取消、卡住 Spawn、同步 Publisher、Stop retry、termination_intent、最终落盘失败、自然退出和 daemon 恢复都有直接测试，而非仅靠顺序 happy path。
- [x] 检查没有放宽 ready/health 阈值、没有 crash-after-cmd.Start 回收承诺、没有无关 PTY/认证/Portal 改动。
- [x] 在 ARCHITECTURE 写七态迁移、代际仲裁、启动取消全窗口、短锁、stopAttempt/retry、失败 teardown、持久化 intent、唯一 retry owner、恢复边界和未覆盖风险。
- [x] 在 API 写操作前置状态、Stop 有界等待/后台继续语义、结构化冲突、termination_intent/recovery_unconfirmed；本阶段不提前描述尚未完成的 replacements。

**验证命令 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty
go test -race -count=1 ./internal/framework -run '^TestIssue167'
git diff --check
```

默认只跑上述集合；失败单独归因并退回所属任务。

**完成证据**：命令真实全绿；T03 的 Phase A 合同用例无遗留预期 RED；文档与代码一致；Phase A 的直接 helper-process 测试已记录 old/new PID 和进程树，证明纳入范围路径无重复进程、无假 stopped/failed；Phase D 再用真实浏览器/驱动复核这些结论。

---

## 5. Phase B：Restart 原子替换、单快照与 API 合同

### T16 — 实现 replacements 存储模型、单跳改写和删除回收原语

- **执行者**：后端工程师/agent。
- **依赖**：T15。
- **目标**：把历史 ID 接续从实例记录中分离，提供可原子提交的最小 Store 原语。

**允许修改**：

- `internal/store/state.go`、`state_test.go`、T04 的 Store 测试
- `internal/framework/methods.go` 仅 Delete/reorder 所需的 replacements 回收/过滤及直接测试

**不做**：本任务不接完整 Restart，不改 HTTP 响应，不保存历史 Env/KindBlob/路径/错误。

**执行步骤**：

- [x] 在 `store.State` 增加 `Replacements map[string]string`（JSON tag `json:"replacements,omitempty"`），语义仅为 historical ID → current visible ID。
- [x] `instances` 永远只含当前可管理实例；alias 不生成实例行、状态、stats、tab_order 或可 Spawn/Stop/Delete 的伪记录。
- [x] 提供窄 helper：替换时把所有指向 old current ID 的 alias 与 oldID 本身直接改写到 newID，查询最多一跳，不链式跟随。
- [x] 新实例保留 `restarted_from=<immediateOldID>`；`restarted_to` 不再承担查询索引，独立 replacements 是唯一接续事实源。
- [x] 提供 `tab_order` 原位替换 helper，不追加重复项、不改变同 worktree 其他 tab 位置；reorder 只接受当前 ID。
- [x] Delete 当前实例时回收所有指向它的 alias 及该当前 ID 相关条目；旧 ID 此后按 not-found，不保留无用元数据。
- [x] 覆盖旧 JSON 无 replacements、空 map、连续替换、多 worktree、删除回收、版本冲突和旧二进制忽略未知字段；记录映射随历史 ID 线性增长且无固定上限的接受代价。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/store ./internal/framework -run 'Issue167|Reorder|Delete'
```

**完成证据**：T04 的存储/连续替换/删除/降级用例转绿；alias 查询单跳、tab 原位、删除全回收有直接断言；序列化不含敏感实例历史。

### T17 — 实现 Spawn 前 Restart 原子替换与操作串行化

- **执行者**：后端工程师/agent。
- **依赖**：T16。
- **目标**：Restart 与旧 ID 的其他生命周期操作串行，并在任何 Spawn 前一次提交 old removal + new starting + aliases + tab_order。

**允许修改**：

- `internal/framework/methods.go`、`manager.go`、必要的 `lifecycle.go`
- T03/T04 的 Restart、pre-commit、Spawn 失败测试
- `internal/app/app.go` 仅 Restart 成功后 old scope 清理的必要接线及直接测试

**不做**：不实现 running/unhealthy Restart，不改稳定 ID，不在 old alias 请求上再次 Restart。

**执行步骤**：

- [x] Restart 只接受当前可见 stopped/failed/exited；old alias 请求返回 typed replaced 错误，真正未知 ID 返回 ErrInstanceNotFound。
- [x] 以 old current ID 的操作锁与 Start/Stop/Delete 串行；锁内只做 claim、代际/状态复核和所有权提交，Store 乐观版本仍保证持久化原子性。
- [x] 分配 new ID 并按 T08 建立 new startOperation；复用 old 的完整启动配置，不仅保留 worktree/tag，还要保持现有 Restart 配置语义。
- [x] 用一次 `SaveWithVersion` 原子移除 old、加入带 `restarted_from=oldID` 的 new starting、单跳改写 alias 集合、原位替换 tab_order。
- [x] 原子提交失败时不 Spawn，旧记录和 tab_order 保持可用；立即 abortBeforeCommit 并唤醒所有 waiter，返回真实错误。
- [x] 提交成功后才进入 Spawn；失败只产生一个可见 new failed/stopped，old 不恢复成第二个可 Start tab，alias 始终有效。
- [x] Restart/Delete/Stop 交叉按锁和提交先后收敛：替换先提交则 old 410，Delete 先完成则 Restart not-found，任一侧失败不得产生无主进程。
- [x] old kind ResourceCleaner/scope 只在替换路径清理一次，new 不继承 old scope；锁外执行清理，不让 best-effort 清理反向改写原子记录。
- [x] 为提交前/后崩溃写恢复测试：提交前等价未开始，提交后由 stale new starting 恢复，alias 仍指向 new；不承诺 crash-after-cmd.Start OS 残留回收。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/app -run '^TestIssue167.*(Restart|Replace|PreCommit|Spawn|Delete|Stop)'
go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Restart|Replace|Delete|Stop)'
```

**完成证据**：并发 oldID Restart 最多一次原子提交/一个新进程；提交失败零 Spawn；T04 的 Restart/Delete/Stop/连续替换/崩溃恢复用例转绿；startOperation 无泄漏。

### T18 — 实现 Manager.Snapshot、409/410 与全入口 alias 矩阵

- **执行者**：后端工程师/agent。
- **依赖**：T17。
- **目标**：实例列表来自单一 Store.Load，所有控制/Web/CLI/MCP 入口对当前 ID、alias 和未知 ID 有一致且受限的行为。

**允许修改**：

- `internal/framework/manager.go`、`methods.go`、必要的 `lifecycle.go`
- `internal/app/app.go` 的实例 handlers、`instanceView`、MCP instance verbs 和直接测试
- T04 API/入口矩阵测试及受影响的既有 app/framework 测试

**不做**：不改变 PTY input/log/WS/SSE 的旧 ID unknown-ID 合同，不让 CLI/MCP 自动跟随 alias 执行 Restart，不修改 Portal。

**执行步骤**：

- [x] 新增 `Manager.Snapshot()`（或等价单 Store.Load 结果）一次返回 `instances/replacements/version`；读取错误完整传播。
- [x] `GET /api/instances` 只使用该快照，始终返回 `replacements` 对象（无条目为 `{}`）和同一 version；删除 List 后再次 Load 的混合代际逻辑。
- [x] 定义 typed `InstanceReplacedError{OldID,NewID}` 与状态冲突错误；HTTP 410 body 精确为 `error=instance_replaced/id/new_id`，409 body 至少为 `error=invalid_instance_state/id/status`。
- [x] Start/Restart/Stop/Delete 按七态前置条件执行或 409；old alias 一律 410，不自动以 old ID 发起新操作；未知 ID 保持既有 not-found。
- [x] dsh/opencode info、scope、launch/install 通过同一 resolver 返回 410，不返回旧地址；kind 不匹配和真正未知 ID 的既有分类保持。
- [x] rename/reorder/stats/普通列表消费者只接受当前 ID；alias 不占顺序、不统计、不生成资源操作，读取错误不能伪装为空 replacements。
- [x] MCP/同进程 CLI 可识别并返回明确 replaced/not-found 错误，但不自动接续执行有副作用的操作；跨进程 CLI 不新增自动 Restart。
- [x] PTY input/log/WS/SSE 等流入口保持原合同，Web UI 必须先完成替换再调用；用直接测试防止全局修改 `Get()` 后意外把这些入口改成 410。
- [x] scope cleanup 只在当前 ID 的真实 Stop/Delete/Restart 成功后执行，old alias 410/失败请求不得误清 new scope。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'
```

**完成证据**：T04 §3.3 全入口矩阵转绿；单快照错误和版本有一致性测试；409/410 精确 JSON、无过期地址、PTY 流不变均有直接证据。

### T19 — 实现 Web info 就绪门与 exited=0 API 表示

- **执行者**：后端工程师/agent。
- **依赖**：T18。
- **目标**：Web info 不再为 starting/stopping/terminal 返回旧可导航地址，exited 始终带退出码包括 0。

**允许修改**：

- `internal/app/app.go` 的 `instanceView`、`handleInstanceOpencodeInfo`、`handleInstanceDshInfo`
- 直接 app 测试与 T04 API 测试

**不做**：不改 KindBlob 持久化结构、认证 lease、proxy host 推导或 scope 内容，不让 running 但地址未就绪的实例提前可导航。

**执行步骤**：

- [x] 建立共享的就绪判定：starting 不就绪；running 仅当前地址/端口完整可导航时返回 `iframe_src` 和 kind 所需端口字段；unhealthy 保留当前地址供既有 iframe。
- [x] stopping/stopped/failed/exited 的 `iframe_src/api_base/host/port/proxy_*` 等可导航字段按 kind 置空，不泄露旧地址；其他版本/诊断元数据按现有合同保留。
- [x] running 地址不完整时不编造 `/__opencode/<id>/` 或 dsh proxy URL；alias 继续 410。
- [x] dsh failed 的 missing_dsh 结构化恢复信息仍可用，即使不就绪字段为空；远程无有效 main lease 的既有空 src 规则不回归。
- [x] `instanceView` 在 `status=exited` 时无条件写 `exit_code`，包括 0；其他状态继续现有 omitempty 行为。
- [x] 覆盖七态 × 两 kind、ready 地址完整/缺失、unhealthy、failed missing_dsh、alias、exited 0/非 0 和其他状态无 exit_code。

**最小验证 / 预算**：

```sh
go test -count=1 ./internal/app -run 'Issue167|OpencodeInfo|DshInfo|InstanceView'
```

**完成证据**：七态 Web info 表有精确 JSON 断言；前端不会再从终态 info 取得旧 src；exited=0 可从真实 API 响应观察到。

### T20 — Phase B 集成门禁及 ARCHITECTURE/API 同步

- **执行者**：主集成者。
- **依赖**：T16–T19。
- **目标**：核对原子替换、alias、单快照和 Web info 的完整链路，文档不再描述旧的双向 tombstone。

**允许修改**：

- `docs/ARCHITECTURE.md`、`docs/API.md`
- `docs/plans/fix-issue167/PLAN.md` 仅登记实际偏差
- 默认无产品修改；失败退回 T16–T19

**执行步骤**：

- [x] 审查实际 diff，核对 PLAN §10 第 5–6 条；任何 Spawn 前原子提交、操作串行化、startOperation 清理和删除回收均有直接测试。
- [x] 核对连续 Restart、Restart/Delete/Stop、提交/Spawn 失败、daemon 恢复、旧版本读取、单快照和全入口矩阵无遗漏。
- [x] 在 ARCHITECTURE 记录 replacements 独立模型、单跳直达、线性增长代价、tab_order/删除/降级、单快照、Web info 就绪门和 exited=0。
- [x] 在 API 更新 List/Stop/Restart/Delete、409/410、全入口矩阵、restarted_from/restarted_to 新边界、Web info 空值和退出码；按 `registerAPIs` 的实际路由修正旧文档路径/行为矛盾。
- [x] 明确 PTY input/log/WS/SSE 不新增 alias 协议，Web UI 必须先接续；CLI/MCP 不自动产生副作用。

**验证命令 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty
go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Restart|Replace|Stop|Delete|Snapshot)'
git diff --check
```

**完成证据**：所有命令真实全绿；T04 后端合同无预期 RED；主文档与实现一致；真实跨标签/浏览器接续仍留 Phase C/D，不提前宣称。

---

## 6. Phase C：共享展示、pending、替换接续与 iframe 代际

### T21 — 建立共享七态 presentation/action 映射和完整重绘

- **执行者**：前端工程师/agent。
- **依赖**：T02、T05、T20。
- **目标**：tab、主面板和操作按钮从同一状态矩阵渲染，dsh/opencode 不再各自残留 stopped 标题或独立按钮规则。

**允许修改**：

- `internal/ui/static/index.html`
- `internal/ui/static/kinds/dsh_web.js`、`opencode_web.js` 仅 presentation 接口所需段
- `internal/ui/testdata/web_lifecycle.test.mjs`
- 必要的 `web_status_sync.test.mjs`、`web_delete_autoselect.test.mjs`、`web_ghost_select.test.mjs` 和 `internal/ui` 直接 Go 测试

**不做**：本任务不接 operation pending、replacements 或 iframe 导航代际；不改 drawer/safe-area/键盘/Transport/PTY 样式。

**执行步骤**：

- [x] 建立单一 presentation/action 映射，七态均定义 tab 文本/图形/class/title/aria-label、主面板标题/说明/错误/计时和 Start/Stop/Delete/Retry 能力。
- [x] stopped/failed/exited 主操作统一 Start，running/unhealthy 不提供 Restart；starting/running/unhealthy 可 Stop；stopping 禁 Start/Delete，失败可 Retry Stop。
- [x] Starting 显示 `Starting <kind>…` 和基于 created_at 的经过时间，Restart 来源可显示 Restarting；Running 区分进程 ready 与文档 loading。
- [x] Unhealthy 保留 iframe 和健康错误；Stopping 禁止旧 iframe 交互；Failed 显示原因并保留 dsh missing recovery；Exited 显示包括 0 的退出码。
- [x] recovery_unconfirmed 的 stopped/failed 显示“重启前最终结果未确认”，不使用“进程已回收”措辞。
- [x] 每次渲染完整覆盖标题、图形、说明、计时、ARIA 和按钮，不依赖旧 DOM 残留；状态不能只靠颜色区分。
- [x] 按 T01/T02 设计实现明/暗主题、disabled 和 `prefers-reduced-motion`；新增动画在减少动态效果时停止，不修改冻结机制。
- [x] 更新 T05 七态/完整重绘用例转绿，并保留既有 web delete/ghost-select/auth-latch 行为；冲突旧断言须附 A0 基线和 PLAN 决策来源。

**最小验证 / 预算**：

```sh
node --test internal/ui/testdata/web_lifecycle.test.mjs
node --test internal/ui/testdata/web_status_sync.test.mjs internal/ui/testdata/web_delete_autoselect.test.mjs internal/ui/testdata/web_ghost_select.test.mjs
go test -count=1 ./internal/ui -run 'WebLifecycle|WebStatusSync|WebDeleteAutoSelect|WebGhostSelect|UICopyIsEnglishOnly'
```

无浏览器预算。

**完成证据**：七态 × 两 kind 的文案/class/ARIA/按钮/iframe 可见性直接测试全绿；设计逐项可映射到共享映射，无第二套操作矩阵。

### T22 — 实现 refresh 内 replacements 先接续与元数据回收

- **执行者**：前端工程师/agent。
- **依赖**：T21。
- **目标**：旧 ID 在自动选择修正前解析到当前 ID，首份目标缺失也不跳无关实例、不自等待。

**允许修改**：

- `internal/ui/static/index.html` 的 refresh、renderTabs、selectInstance 和 Web renderer dispatch 必要段
- 两 renderer 仅旧 renderer/frame 销毁接口所需段
- T05 及 T21 直接相关前端测试

**不做**：不新增跨标签幂等键，不用 alert 作为正常 409/410 反馈，不扩大 info/scope 全量轮询。

**执行步骤**：

- [x] 在同一 refresh 快照中读取 instances/replacements/version；维护 `lastKnownByID={id:{kind,worktree_id}}`，active ID 出现在映射中时优先于任何异常残留旧实例行。
- [x] 目标存在时，先用 last-known kind deactivate 旧 renderer、destroy 旧 frame，再原子选择 current ID；随后清理不再需要的旧 lastKnown 条目。
- [x] 接续发生在 renderTabs 的普通 invalid-selection/auto-select 之前；唯一实例、多实例、连续 Restart 和跨 kind 均不跳无关实例。
- [x] 目标缺失时保留本地占位和旧选择，不落入普通选择修正；显示“替换目标暂不可用”并提供手动 Retry。
- [x] 登记一次性 replacementRetry，受 active ID 和 refresh 序号保护；当前 refresh 内不得 `await refresh()`，复核只在 finally 清理 refreshInFlight 后调度一次或使用带序号的独立单次查询。
- [x] 下一份一致快照恢复目标后完成接续；用户手动切换后取消 retry，迟到响应不得强制跳回。
- [x] 提供统一 410 接续 helper 供 T23 操作响应复用，并核对操作 generation；确认 not-found/删除后才走普通选择修正。
- [x] alias 随当前实例删除而消失后按 not-found 清理；替换完成、not-found 和 renderer/frame 销毁后均回收 lastKnownByID。

**最小验证 / 预算**：

```sh
node --test internal/ui/testdata/web_lifecycle.test.mjs
node --test internal/ui/testdata/web_ghost_select.test.mjs internal/ui/testdata/web_delete_autoselect.test.mjs
```

**完成证据**：T05 的接续、目标缺失恢复、无自等待/无重叠、连续替换、手动切换和元数据回收用例转绿；普通 delete/ghost-select 不回归。

### T23 — 实现统一操作 helper、pendingAction 与 createPending

- **执行者**：前端工程师/agent。
- **依赖**：T22。
- **目标**：所有 Start/Restart/Stop 包括 dsh 缺失依赖恢复共用操作身份、即时反馈、迟到响应防护和有界确认。

**允许修改**：

- `internal/ui/static/index.html` 的 `doStartInstance/stopInstance/restartInstance`、相关按钮渲染和状态
- `internal/ui/static/kinds/dsh_web.js` 的 missing-dsh launch/install 后 Restart 调用点
- `opencode_web.js` 仅共享 helper 所需接线
- T05 直接相关测试和必要既有 UI 测试

**不做**：不自动重发网络不确定的普通创建，不为不同浏览器标签页增加创建幂等键，不伪造成功/失败。

**执行步骤**：

- [x] 建立统一 operation helper，已有实例 pending 为 `{id,action,generation}`；第一次点击同步建立并禁用对应提交入口，再进入任何 await。
- [x] 普通新建使用 `{createPending:true,worktreeID,action:"create",generation}`，必须早于 dsh capability 等首个 await；deferred 响应下双击只发送一次 POST。
- [x] 响应返回后把 createPending 映射到服务器 ID；随后 refresh/select 新 ID，不调用 `selectInstance(oldID)`，Restart 使用响应 new ID。
- [x] 响应、明确错误、轮询证明进入目标状态或有界确认超时均可释放 pending；超时只显示“结果未确认”，不推断成功/失败。
- [x] 网络不确定的普通创建只做有界确认和刷新，不自动重发 POST；log_buffer_budget 等既有专用错误仍保留。
- [x] 每个异步完成点核对 id/action/generation 和当前选择；迟到响应不得禁用/启用新操作、清新错误或强制切回旧实例。
- [x] 409 刷新收敛并保留可见状态，410 走 T22 helper；正常并发反馈不使用 alert。Delete 保持现有确认，但遵守七态按钮门。
- [x] dsh missing-dsh 的 launch/install 后续 Restart 走同一 helper；安装自身的长任务文案/确认保持，不能绕过 pending。
- [x] 两个独立浏览器页的普通 Start 是独立创建意图；测试不得用全局跨页锁把它们合并。

**最小验证 / 预算**：

```sh
node --test internal/ui/testdata/web_lifecycle.test.mjs
node --test internal/ui/testdata/web_renderer_auth_latch.test.mjs
go test -count=1 ./internal/ui -run 'WebLifecycle|WebRendererAuthLatch|UICopyIsEnglishOnly'
```

**完成证据**：T05 pending/createPending/double-click/迟到响应/独立标签页用例转绿；所有 Start/Restart/Stop 调用点清单无旁路；网络不确定无自动重发。

### T24 — 实现 iframe 导航代际、超时归属和全量 Web 清理

- **执行者**：前端工程师/agent。
- **依赖**：T23。
- **目标**：frameState 只描述当前 iframe 文档，旧导航事件无效；每次 refresh 清理所有已跟踪 Web ID 的终态资源。

**允许修改**：

- `internal/ui/static/kinds/dsh_web.js`、`opencode_web.js`
- `internal/ui/static/index.html` 的 refresh/Web reconcile 必要段
- T05、`web_status_sync.test.mjs`、`web_renderer_auth_latch.test.mjs` 和直接 Go 测试

**不做**：不把 iframe load 当作上游 WebSocket 健康，不宣称识别所有 HTTP 错误，不对所有实例新增 info/scope 周期请求，不改 PTY unknown-terminal 分类。

**执行步骤**：

- [x] 为每个 Web session 建立 `{id,navigationGeneration,state=idle/loading/ready/error}`；首次导航、Reload、Retry 均递增代际并在设置新 src 前同步复位 loading。
- [x] load/error 回调同时核对实例 ID、iframe 元素身份和 navigationGeneration；初始空文档及旧导航事件不得完成新一次加载。
- [x] ready 只表示当前导航 load；error 只来自实际可观察 iframe error 或明确父页代理错误，其他情况保持可解释的 loading/Retry 状态。
- [x] 长 loading 显示“界面加载时间较长”并提供 Reload；Reload 使旧代际失效，不改写后端进程状态。
- [x] 删除两个 renderer 的独立“实例启动 60 秒失败”结论；后端仍 starting 时持续 Starting/经过时间，可提示慢但无伪百分比/失败。
- [x] 后端 ready timeout 是唯一启动失败判定；running 后文档加载只属于 frameState，active-only info/scope 请求预算保持。
- [x] 每次 refresh 对所有已跟踪 Web ID 做一次轻量状态对账：进入 stopped/failed/exited 即 destroy frame、停止 ready/scope poll，不要求 active。
- [x] stopping 禁止旧 iframe 交互但按设计保留所需视觉；replacement/disappeared 走 T22；网络失败保留最后已知状态，不误判停止。
- [x] Web 展示明确区分 unknown/not-found/replaced，不复用 PTY “unknown 即 terminal”生成文案；PTY 现有分类与传输清理保持不变。
- [x] 保留 authExpired latch、scope、delete、ghost-select 和 missing-dsh 恢复；终态后无 500ms/1500ms 请求或监听器泄漏。

**最小验证 / 预算**：

```sh
node --test internal/ui/testdata/web_lifecycle.test.mjs
node --test internal/ui/testdata/web_status_sync.test.mjs internal/ui/testdata/web_renderer_auth_latch.test.mjs
go test -count=1 ./internal/ui
```

**完成证据**：T05 所有前端用例转绿；旧 load/error、初始空文档、Reload、后台终态、unknown 分支和 active-only 请求预算均有直接断言；无独立 60 秒进程失败文案残留。

### T25 — Phase C 前端集成回归及 PRD/ARCHITECTURE 同步

- **执行者**：主集成者。
- **依赖**：T21–T24。
- **目标**：核对前端完整链路和现有 UI 回归，主文档准确描述三个正交维度与超时归属。

**允许修改**：

- `docs/PRD.md`、`docs/ARCHITECTURE.md`
- `docs/plans/fix-issue167/PLAN.md` 仅登记实际偏差
- 默认无产品修改；失败退回 T21–T24

**执行步骤**：

- [x] 审查实际前端 diff，核对 PLAN §10 第 7–9 条；接续先于自动选择，pending 覆盖无服务器 ID 的 create，iframe 有导航代际。
- [x] 核对 dsh/opencode 共用矩阵、后台终态清理、lastKnown 回收、active-only 请求、missing-dsh helper 和无正常 alert。
- [x] 核对 auth-latch/scope/delete/ghost-select/PTY/focus/窄屏既有测试未通过删改断言来规避；旧行为变化必须有 PLAN 来源。
- [x] 在 PRD 写七态用户表现、启动取消、慢启动无需二次点击、running 与页面 loading 区别、跨标签接续、正常同 daemon 回收后可 Start 和 crash 恢复能力边界。
- [x] 在 ARCHITECTURE 写 status/pendingAction/frameState 三维、refresh 接续顺序、replacementRetry、lastKnown 生命周期、全量 Web 清理和超时归属；不改冻结 iPadOS 机制描述。

**验证命令 / 预算**：

```sh
node --test internal/ui/testdata/web_lifecycle.test.mjs
node --test internal/ui/testdata/web_status_sync.test.mjs internal/ui/testdata/web_delete_autoselect.test.mjs internal/ui/testdata/web_ghost_select.test.mjs internal/ui/testdata/web_renderer_auth_latch.test.mjs
go test -count=1 ./internal/ui
git diff --check
```

Node 直接输出必须显示实际执行且 0 Skip；Go wrapper 不能替代该证据。无浏览器预算。

**完成证据**：T05 无预期 RED；所有列出现有回归全绿；主文档与代码一致；真实浏览器和 OS PID 证据明确留 Phase D。

---

## 7. Phase D：单浏览器真实验收、设计对照与交付

### T26 — 登记沙盒并验收 dsh 慢启动、取消、重复操作和 Restart

- **执行者**：主集成者 + 测试工程师/agent。
- **依赖**：T15、T20、T25。
- **目标**：在独立沙盒用真实 daemon、真实 UI 和受控 dsh 子进程验证第一次操作即可收敛，并取得进程证据。

**允许修改**：

- 新建并由主集成者维护 `docs/plans/fix-issue167/VALIDATION.md`
- 沙盒内的测试 double、合成配置和证据；主产品源码默认零修改，发现缺陷退回对应实现任务

**沙盒登记**：启动前在 VALIDATION 记录所有者、独立 worktree、二进制、独立配置根、固定非生产端口、日志/证据目录、浏览器 profile、进程 PID 和清理命令；`-portal-port 0`，默认一个 daemon、一个浏览器。T26–T29 可显式交接同一组资源，但任何时刻不得重叠启动第二套。

**执行步骤**：

- [x] 记录真实 legacy `auth.json` 与真实 `auth/` 下文件的元数据基线（文件名、mtime、长度、哈希），不读取或输出 token；证据使用中性标签，不写本机绝对路径。
- [x] 确认独立配置根和端口不与生产冲突；无法满足则停止。沙盒只初始化自己的临时进程 token，fake token 不进 argv/日志/截图/失败输出。
- [x] 构建沙盒专用二进制和可控 dsh 测试 double；延迟/失败注入留在沙盒，不加入主产品默认调试开关。
- [x] 制造约 20 秒 Starting：一次 Start 后持续显示 Starting 和基于 created_at 的 elapsed，刷新不归零，无需第二次点击即自动进入 Running/frame loading/ready。
- [ ] 分别在 pre-Spawn、Spawn 返回后注册前、ready 竞争窗口执行 Stop；记录实际状态序列，最终 stopped，无迟到 running、无可导航旧 proxy。（部分完成：pre-`cmd.Start` 两窗口与 ready 竞态已实测通过；**精确“Spawn 返回后、注册前”纯内存指令子窗口 Not verified**，由 `-race` `TestIssue167StartCancelAfterSpawnBeforeRegister` 承接，不勾完成）
- [x] 对上述取消路径记录 old/new PID、端口或进程树，证明迟到句柄被回收；取消后卡住 Spawn 时先观察有界“结果未确认/仍在停止”，再释放 Spawn 并验证后台 owner 完成回收。
- [x] 在同一页面重复点击并在两个浏览器标签页并发操作受管实例；服务端最多一个新进程，409/410 无误导 alert，页面收敛到同一 current ID。
- [x] 执行单次、连续和多标签 Restart；旧页面先接续再选择，new 进入 Starting，不残留 stopped 标题，旧 frame/proxy 清理，不跳无关实例。
- [x] 若环境已安装真实 dsh，再用真实二进制完成一次普通 Start/ready/Stop；不可用时保留该子项 Not verified，不能用 double 冒充真实 dsh。
- [x] 将实际状态序列、请求次数、PID/端口/进程树、截图文件名和未验证项逐项写入 VALIDATION；资源若交给 T27，明确所有者和清理命令。

**验证预算**：一个沙盒 daemon、一个浏览器、串行场景；同一失败不无条件重跑整轮。真实 dsh 不可用或无法安全注入某窗口时标 Not verified/BLOCKED，不扩大进程负载。

**完成证据**：PLAN §8.2 的慢启动、启动取消、重复操作、单次/连续/多标签 Restart 和刷新项有真实观察；“无第二进程/已回收”结论均有 OS 证据且仅限同一 daemon 受管路径。

### T27 — 验收停止重试、失败回收、健康、退出和 daemon 恢复

- **执行者**：主集成者 + 测试工程师/agent。
- **依赖**：T26。
- **目标**：验证 stopping/terminal 的可信性、失败后可安全 Start，以及恢复记录不冒充 OS 回收证明。

**允许修改**：仅 VALIDATION 和沙盒测试资产；产品失败退回 T06–T24 所属任务。

**执行步骤**：

- [x] 正常 Stop 观察 starting/running/unhealthy → stopping → stopped；确认旧 iframe 在 stopping 禁止交互，资源回收完成后才 stopped。
- [ ] 制造可外部重复注入的 Stop 错误并 Retry，观察 stopping + last_error + Retry Stop，再收敛正确终态；无法无侵入制造第一次 Kind.Stop 错误时保留 Not verified，由 T09/T11/T12 直接测试承接，不新增生产探针。（**Not verified**：外部不可无侵入注入第一次 `Kind.Stop` 错误；由 `-race` `TestIssue167StopRetryAfterFailureCallsKindStopTwice`、driver 层 `TestIssue167RevStopRetryAfterFailure` 和前端 C3 合同 PASS 承接）
- [ ] 制造 ready timeout 和运行中 proxy failure；failed 出现前记录 PID/进程树已回收，随后 Start 不与旧进程并存。不得为缩短验收修改 ready 超时。（部分完成：真实 60s ready timeout 不缩短超时、超时前/超时后子进程回收与再 Start 不并存已实测 PASS；**运行中 proxy failure 真实端到端 Not verified**，由 `-race` `TestIssue167PublisherProxyFailureReclaimsBeforeFailed` PASS 承接）
- [x] 制造健康失败再恢复，观察 running ⇄ unhealthy，iframe 保留且不新建进程；unhealthy 上 Stop 仍落 stopped，不被历史 last_error 改判 failure_teardown。
- [x] 分别让进程自行退出 0 和非 0，观察 Exited 与 Stopped 可区分、exit_code 包括 0 均可见；运行中旧 ready/Status 不覆盖终态。
- [x] 验证 Running + frame Loading/Ready 的独立性、旧 load 不影响新导航、长 loading 只提供 Reload 而不伪造进程失败。
- [x] 在持久化 stopping 的三种 intent 下重启沙盒 daemon：user_stop/start_cancel → stopped，failure_teardown → failed；UI 显示“重启前最终结果未确认”。
- [x] 验证 Restart 提交后/daemon 重启的 alias 接续、tab_order 和删除回收；明确该恢复只证明记录收敛，不检查/承诺 crash-after-cmd.Start 残留窗口。
- [x] 每个场景记录实际状态序列、old/new PID/端口/进程树和结果；未执行项逐条标 Not verified。

**验证预算**：沿用同一沙盒串行执行；daemon 重启时先完全停止旧实例再启动新实例，任何时刻仍只有一个沙盒 daemon 和一个浏览器。

**完成证据**：PLAN §8.2 的正常停止/失败重试、ready timeout/运行失败、健康恢复、自行退出、frame loading、daemon 重启和删除项有真实记录；所有进程结论有 OS 证据，恢复例外边界写清。

### T28 — 验收 opencode 共享路径、真实启停与 PTY 回归

- **执行者**：主集成者 + 测试工程师/agent。
- **依赖**：T27。
- **目标**：证明共享前端/框架不是 dsh 专用实现，并对共享后端改动做真实 PTY 回归。

**允许修改**：仅 VALIDATION 和沙盒测试资产；产品失败退回所属任务。

**执行步骤**：

- [x] 用真实 opencode 二进制完成普通 Start/ready/frame load/Stop，记录实例 ID、PID、端口和状态序列；不可用时明确 Not verified，不安装新依赖绕过。
- [x] 验证 opencode 的 Starting/Running/Unhealthy（可安全注入时）/Stopping/Stopped/Failed/Exited 展示与 dsh 共用矩阵，Restart 后旧页面接续 current ID。
- [x] 验证 opencode running 地址未就绪时 info 不提前可导航，终态旧 src 清空；旧 iframe 和轮询清理，auth/scope 既有行为不回归。
- [x] 启动真实 PTY 实例，执行普通输入、输出、log replay、WS 或 SSE、resize、Stop、Restart、Delete；确认新生命周期字段没有改变现有流协议。
- [x] 对 PTY old/unknown ID 验证 input/log/WS/SSE 保持既有 unknown-ID 行为，不意外变成 Web replacement 410；PTY 前端 unknown/terminal 分类不变。
- [x] 记录所有真实进程和端口证据；结束后停止本任务 PTY/opencode 实例，不触碰生产或其他任务进程。

**验证预算**：一个浏览器串行操作；不为安装/升级上游 opencode 扩大任务范围，不重复跑已通过的 dsh 全矩阵。

**完成证据**：opencode 共享路径和真实启停有实际结果；PTY 的真实输入/输出/流/resize/启停回归有结果；不可用或未执行项没有由单测替代宣称。

### T29 — 真实页面设计对照、明暗主题、减少动态效果与窄屏验收

- **执行者**：主集成者 + 设计/测试工程师。
- **依赖**：T28。
- **目标**：以真实页面截图对照 T01/T02 设计，完成视觉门禁并收尾全部真实沙盒资源。

**允许修改**：

- `docs/plans/fix-issue167/design/` 中实际验收截图及必要索引
- VALIDATION；视觉产品缺陷退回 T21–T24，设计合同变化退回 T01/T02

**执行步骤**：

- [ ] 用合成实例名截取七态 tab/主面板/按钮矩阵、约 20 秒 Starting、Stopping 失败 Retry、Failed、Exited 0 和 replacement 接续。（部分完成：七态其余格、约 20s Starting、Failed、Exited 0、replacement 接续及 `t27-ready-timeout-failed.png` 均已真机实拍；**Stopping 失败 Retry 专用截图格 Not verified**（同 T27 `stop_attempt_failed` 注入限制），不伪造 DOM 截图）
- [x] 对照设计检查明/暗主题、非颜色提示、title/ARIA 可访问文本、disabled、完整重绘和旧 stopped 标题清除。
- [x] 启用 `prefers-reduced-motion` 验证进行中图形无不必要动画；不新增或修改冻结机制的诊断开关。
- [x] 在既定窄屏宽度验证状态区域和按钮无横向溢出、文本不重叠；只观察 drawer/safe-area/快捷控件不回归，不重新设计或扩展真机验收口径。
- [x] 截图不含 token、真实路径、主机名、账户名、浏览器真实 URL 或会话正文；公开前按仓库隐私规则处理。
- [x] 对照真实状态序列确认截图时机，不能用静态伪造 DOM 代替实际页面。
- [x] 完成 Phase D 后停止自己启动的浏览器和沙盒 daemon，确认进程树与端口释放；保留登记的证据，删除临时 profile、二进制和本任务缓存。
- [x] 再次记录真实 legacy `auth.json` 与真实 `auth/` 元数据，与 T26 基线比较；只陈述实际观察到的未改动/差异，不读取 token。

**验证预算**：一个浏览器、一轮设计对照；缺陷返工后只重拍受影响状态，不无条件重跑全部真实矩阵。

**完成证据**：设计与实现逐项对照有结论；截图和状态序列对应；沙盒进程/端口/临时资源已清理，真实认证文件元数据比较已记录。

### T30 — 最终自动门禁、实际 diff 评审与 PLAN 复审清单核对

- **执行者**：主集成者。
- **依赖**：T29。
- **目标**：在交付物本身上运行 PLAN 指定门禁，逐项核对实现、测试、证据和范围。

**允许修改**：默认无产品修改；任何失败退回所属任务，返工后只重跑直接验证和本门禁受影响项。

**执行步骤**：

- [x] 检查实际文件清单和完整 diff，确认仅 PLAN 允许模块；无新依赖、无关重构、生产诊断、临时探针、真实认证数据或冻结 iPadOS 改动。
- [x] 核对 T03–T05 的 A0 预期 RED 均已由所属实现转绿；无被删除/弱化/隐藏的负向用例，无仅靠延长等待通过的竞态测试。
- [x] 直接运行 Node suite并确认 0 Skip；Go wrapper 全绿不替代直接输出。
- [x] 核对 PLAN §10 的 12 条逐项有代码/测试/文档证据，尤其锁边界、stopAttempt 真重试、pre-commit 清理、单快照、refresh 不自等待、createPending 和 crash 未覆盖风险。
- [x] 核对真实验收的每个“无第二进程/已回收”结论都有 old/new PID、端口或进程树，且仅限同一 daemon 受管路径；未执行项保持 Not verified。
- [x] 检查运行测试后 `git status`，删除本任务产生且交付不需要的日志、测试输出、二进制和缓存；不删除他人或无法判断归属的文件。

**验证命令 / 预算**：

```sh
go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/ui ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty
go test -race -count=1 ./internal/framework -run '^TestIssue167'
node --test internal/ui/testdata/web_lifecycle.test.mjs
git diff --check
```

每个命令一轮；失败先归因，仅单独复跑失败项。全仓测试仅在项目交付门禁明确要求时增加。

**完成证据**：上述命令在最终交付物上真实全绿；实际 diff 与 32 张任务卡责任一致；PLAN 复审清单无未处置阻断项；测试后工作区无多余产物。

### T31 — 完成主文档、CHANGELOG 与验证证据账本

- **执行者**：主集成者。
- **依赖**：T30。
- **目标**：把所有已实现行为、验证和边界写成一致交付，不用文档提前宣布未验证能力。

**允许修改**：

- `docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`
- `CHANGELOG.md`
- `docs/plans/fix-issue167/PLAN.md`、`TASK.md`、`VALIDATION.md`
- 默认不改 README 双语或其他文档

**执行步骤**：

- [x] 复核 ARCHITECTURE 已覆盖七态、仲裁/代际、完整启动取消、短锁/唯一 owner、intent、失败 teardown、Stop retry、恢复边界、alias/单快照、三维前端、全量清理和超时归属。
- [x] 复核 API 已覆盖前置状态、Stop 有界语义、409/410、同快照响应、全入口矩阵、restarted_from/restarted_to 边界、Web info 空值和 exited=0。
- [x] 复核 PRD 已覆盖慢启动一次点击、启动取消、running/frame loading、跨标签接续、正常失败回收后可 Start 和 crash 恢复限制/验收入口。
- [x] CHANGELOG 只增加一条用户可理解的修复：Web 实例状态反馈、启停竞争与 Restart 接续；不得宣称缩短启动耗时或覆盖崩溃残留回收。
- [x] 在 PLAN 追加设计链接/评审结论、实际实现偏差和最终验证状态，不回溯改写历史评审事实。
- [x] 在 VALIDATION 汇总每个自动命令的退出码、Node 0 Skip、真实状态序列、PID/端口/进程树、截图、未验证项、沙盒清理和认证元数据比较。
- [x] 按主集成者核实结果更新 TASK 看板；BLOCKED/Not verified 不得勾成完成。若必需真实 dsh/opencode 或关键场景未验证，只能交付中间结果并保持 issue 未收口。（已执行：所有 Not verified 子项保留未勾；PR 正文使用 `Refs #167` 而非自动关单关键词，不在存在 Not verified 子项时自动关 issue）

**完成证据**：主文档、CHANGELOG、PLAN、TASK、VALIDATION 与实际代码和证据一致；明确列出已验证、未验证和未覆盖风险；无宣传性扩张。

### T32 — 沙盒清理、隐私检查、交付登记与停止

- **执行者**：主集成者。
- **依赖**：T31。
- **目标**：只清理本任务资源，对本次交付内容完成隐私检查，达到目标后停止。

**执行步骤**：

- [x] 确认本任务启动的 daemon、浏览器、测试子进程和进程树全部停止，监听端口释放；只清理本任务创建的 worktree、配置根、fake token、profile、二进制、日志和缓存。
- [x] 若 T29 已清理，本任务核对证据和现状，不重复删除其他任务资源；归档必要证据后再删除临时材料。
- [x] 最终 `git status` 核对新增/修改文件；测试生成且交付不需要的文件已删除，无法判断归属的文件保留并说明。
- [x] 若用户要求提交，先选择性暂存并逐文件审查 staged diff、新文件和 commit message；按三个产品原子提交组织，不夹带其他未完成改动，不改写稳定回退点。
- [x] 对本次交付/提交内容扫描 token 完整值与前缀/后缀、API key/`sk-…`/`Bearer …`、密码、私钥、私网/VPN/Tailscale IP、主机名、本机账户名、含用户名绝对路径、邮箱/手机号、终端/PTY/日志/截图/浏览器 URL 证据。
- [x] 已知敏感串用固定字符串全文搜索，不靠肉眼；需要脱敏时按仓库等长占位与校验清单规则处理。无法判定的内容剥离或先问，未解决命中不提交。
- [x] 只处理本次引入内容，不为历史隐私问题 amend/rebase/filter-branch；历史命中只记录位置和影响并等待指令。
- [x] 最终交付说明实际改动、验证命令与结果、真实验收、未验证项、crash-after-cmd.Start 未覆盖风险、清理和隐私扫描范围/命中；达到目标后停止，不继续优化或扩展任务。

**完成证据**：无本任务遗留进程/端口/临时认证资源；隐私扫描范围和结果明确；文件、文档、任务状态和验证证据一致；如有提交，每个提交只承载一个可独立解释和回退的行为变化。

---

## 8. PLAN 覆盖追踪

| PLAN 章节 | 承接任务 | 完成核对重点 |
|---|---|---|
| §0 目标、范围、非目标、停止条件 | 全局规则、T15/T20/T25/T30–T32 | 文件边界、未覆盖风险、未验证项、达到门禁即停止 |
| §1 状态机、统一仲裁、锁边界 | T03、T06–T10、T13–T15 | 七态、代际、源状态、短锁、无自等待、唯一 persistence owner |
| §2 启动取消、Stop/retry、失败回收、恢复 | T03、T07–T15、T26–T28 | visible starting 全窗口、卡住 Spawn、真实重试、有界 reap、intent 恢复 |
| §3 Restart alias、单快照、API、Web info | T04、T16–T20、T22、T26–T28 | Spawn 前原子提交、单跳 alias、409/410、全入口、先接续、地址清空 |
| §4 前端三维、矩阵、导航、清理、超时 | T05、T21–T25、T26–T29 | createPending、迟到响应、navigationGeneration、后台清理、无独立 60 秒失败 |
| §5 UI 设计与设计门禁 | T01、T02、T21、T29 | 可编辑源文件、真实导出、owner APPROVE、真实页面对照 |
| §6 分阶段实施与独立门禁 | T03–T30 | A0 可控 RED、A/B/C 阶段门禁、Phase D 单 daemon/单浏览器 |
| §7 主文档 | T15、T20、T25、T31 | ARCHITECTURE/API/PRD/CHANGELOG/PLAN 同步且不改写历史 |
| §8 自动测试与真实矩阵 | T03–T05、T15、T20、T25–T30 | 直接 Node 0 Skip、定向 Go、状态序列、PID/端口/进程树、Not verified |
| §9 沙盒、提交、回退、隐私 | 全局规则、T26–T32 | 独立配置根、token 禁令、资源清理、原子提交、逐文件隐私扫描 |
| §10 复审检查清单 | T15、T20、T25、T30 | 12 条逐项有实际代码/测试/文档证据 |

## 9. 执行记录

> 由主集成者在执行时追加。每条记录至少包含任务 ID、基线/worktree、实际 diff、验证证据、未验证项、返工归因和清理结果。

### T03 执行记录（2026-12-23）

- **任务 ID / 基线 / worktree**：T03；基线 `c7dce1e`（分支 `plan/issue167-web-ui-lifecycle`，含 T01/T02 提交）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现与验证，未新建其他 worktree。
- **实际修改文件**：新增 `internal/framework/issue167_lifecycle_fixture_test.go`、`issue167_start_stop_test.go`、`issue167_failure_test.go`；修改 `internal/framework/manager.go`（仅 1 个未导出 timeout 字段对 + 2 个私有 helper + `runLifecycle` 中 `<-time.After(60 * time.Second)` 改为 `<-m.readyTimeoutChan()`，生产零值走 60s `time.After`，文案与分支不变）；本文件（T03 状态与记录）。其余产品文件零改动。
- **实现与夹具摘要**：fake kind 实现 `Kind`/`PublisherBinder`/`BufferConsumer`/`ResourceCleaner`，支持 `NeedsOutputBuffer`（pre-Spawn）、`Spawn` gate 与返回/错误/部分启动存活模式、`SetPublishers` gate（用于在旧实现上确定复现注册前窗口）、`ReadySignal`、`Status`（默认随 `alive` 反映 `exited`/`starting`，可 override 模拟 stale Status）、进程退出事实、`Kind.Stop` 脚本/gate/同步 Publisher `onStop` 回调、`Cleanup` 计数；记录句柄指针身份与单调 seq 事件日志。fake store 实现 `InstanceStore`，精确复刻 `SaveWithVersion` 乐观版本语义（`expectedVersion>=0` 严格相等否则 `ErrVersionConflict`、`<0` 跳过、成功提交 `Version+1`），支持 Load 队列/持续错误与 hook/计数、Save 规则/连续错误/终态持续失败注入、提交前后 hook、深拷贝快照与提交列表、终态写并发度与最小相邻间隔统计、按 marker 无抢占广播会合 `waitSince`。所有测试使用合成 `/synthetic/wt` 路径与固定 `MemSampler`（不读系统内存、不设 token），`t.Cleanup` 统一释放全部 gate、取消 context 并回收生命周期 goroutine。
- **合同用例到承接实现任务映射**：
  - T08：`TestIssue167StartCancelBeforeSpawnVisibleStarting`、`TestIssue167StartCancelAfterSpawnBeforeRegister`、`TestIssue167StartCancelStuckSpawnBoundedStopAndLateReclaim`、`TestIssue167StartRequestContextDisconnectDoesNotCancelStartup`。
  - T09：`TestIssue167StopPersistsStoppingBeforeKindStopAndSurfacesError`、`TestIssue167StopRetryAfterFailureCallsKindStopTwice`、`TestIssue167ConcurrentStopJoinsSingleAttempt`、`TestIssue167ConcurrentRetryStopMergesNextAttempt`、`TestIssue167InitialStoppingPersistFailureNoSignalAndReleasesOwner`（含非冲突与 `ErrVersionConflict` 两类）、`TestIssue167ReapTimeoutStopFailureKeepsStoppingAndRetries`。
  - T07（含与 T09/T10 交叉标注）：`TestIssue167StopWithSyncPublisherAndReadyCallbacks`（T07 主，含 T09 stopping 顺序）、`TestIssue167LateReadyAfterTerminalRejected`、`TestIssue167FailureTeardownLateReadyIgnored`（T07 主，含 T10 failure teardown）。
  - T10：`TestIssue167ReadyTimeoutTeardownBeforeFailedAndHandleReclaim`、`TestIssue167ReadyTimeoutLateReadyIgnored`（timeout 后首次 ready 关闭与首次 `MarkRunning`，兼含 T07 仲裁）、`TestIssue167FailureTeardownVsUserStopKeepsFailureIntent`、`TestIssue167PublisherProxyFailureReclaimsBeforeFailed`、`TestIssue167NaturalExitEndsReadyWaitAndKeepsExitCode`（exit 0 与 7）、`TestIssue167FinalSaveFailureSingleRetryOwnerAndBackoff`（非冲突与 `ErrVersionConflict` 两类）。
- **执行的命令、退出码与关键结果**（均设置任务自有 `GOCACHE`/`TMPDIR` 与隔离 `HOME`/`XDG_CONFIG_HOME`，位于 `/var/tmp` 下独立任务目录、不在仓库内，且指向隔离配置根）：
  1. `go test -count=1 ./internal/framework -run '^TestIssue167Fixture'` → 退出码 0，`ok`（5 个控制测试 PASS，0 FAIL，0 SKIP；另用 `-v` 与 `-race` 各验证一轮，均 exit 0 无 data race）。
  2. `go test -count=1 ./internal/framework -run '^(TestStartAndStatusTransition|TestStopCallsKindStop|TestRestartCreatesNewID|TestReconcileRunning)$'` → 退出码 0，`ok`（4 个既有行为测试全 PASS）。
  3. `go test -count=1 ./internal/framework -run '^TestIssue167'`（T03 卡原文命令）→ 退出码 **1（A0 预期 RED）**：5 控制 PASS、19 合同 FAIL、0 合同意外 PASS、0 SKIP，package Elapsed 约 12.59s（设计内观察窗：B4 落盘退避恢复两场景 11.54s、B3 自然退出两退出码 0.60s、B5 请求断开 0.40s，其余 16 个合同 ≤0.01s）。另用 `-json` 导出逐测试解析复核：19 个合同各有明确行为断言失败输出，禁用模式 `panic|test timed out|DATA RACE|deadline exceeded|timed out|context deadline|TempDir|was not observable` 命中数为 0；另跑 `go test -race -count=1 -timeout 180s ./internal/framework -run '^TestIssue167'` 亦退出码 1（同样 19 预期 RED）且 `DATA RACE` 命中 0。
- **逐项完成判据核对**：
  - 三类要求的旧行为直接证据（真实输出摘录）：
    - visible starting no-op Stop（`TestIssue167StartCancelBeforeSpawnVisibleStarting`）：`visible starting Stop returned before cancellation commit: observation=stop_returned err=<nil>`、`visible starting status after Stop="starting", want stopping`、`pre-Spawn cancel: late handle reclaim observation=running kindStopCalls=0, want Kind.Stop on the returned handle`。
    - Kind.Stop 错误被吞（`TestIssue167StopPersistsStoppingBeforeKindStopAndSurfacesError`）：`Stop returned nil after Kind.Stop error; error was swallowed`、`stopped commits after failed Kind.Stop=1, want 0`、`status after failed Kind.Stop="stopped", want stopping`。
    - 失败可提前释放句柄/未回收即 failed（`TestIssue167ReadyTimeoutTeardownBeforeFailedAndHandleReclaim` 与 `TestIssue167PublisherProxyFailureReclaimsBeforeFailed`）：`first status after ready timeout="failed", want stopping`、`instance marked failed before process reclaim: kindStopCalls=0 processAlive=true`、`proxy failure marked failed with unreclaimed process: kindStopCalls=0 processAlive=true`。
  - 其余卡步骤（fake kind/store 各控制点、初始 stopping 保存失败两类错误零信号且可重新提交、第一次 Stop 失败 Retry 调用恰为 2 与并发 Retry 合入、同步 Publisher 不死锁、最终保存失败唯一 retry owner/退避间隔/禁止 Restart/自动恢复、ready timeout/迟到 ready/failure teardown/reap timeout/自然退出 0 与 7 提前结束 ready 等待）均有对应具名合同用例并在基线失败于上述差异断言；19 个合同均非 vacuous pass，亦覆盖 PLAN §6 Phase A0 的后端启动/停止/失败条目（Restart/单快照/前端条目由 T04/T05 承接）。
- **返工归因记录**：
  - 实现阶段主集成者初审返工（R1）：发现控制测试绑定旧 Manager 内部注册时序、部分合同断言 `m.running` 内部 map 归属、pre-Spawn 用例强制要求取消后仍进入 `Spawn`、多 helper 共享消费单一 channel 抢事件、fake `Status` 与 `alive` 不联动；已改为广播 `notify` + `waitSince` marker 过滤、公开行为断言、pre-Spawn 零 Spawn 合法分支、fake `Status` 联动 `alive`、控制测试改为直接夹具自检 + 通用 smoke，并补充 T04 复用辅助。
  - 提交前独立评审第 1 轮（`subagent_type=explore`、`model=kimi-code/k3.1-pro`，运行时 `profile.bind` 核实 `thinkingEffort=max`）结论 **REJECT**（无提交），提出 B1–B6 六项阻断：B1 注册前用例绑定 `SetPublishers` 与注册先后顺序；B2 缺 ready timeout 后**首次**迟到 ready 有效合同；B3 自然退出先注入 timeout 再等 watcher 退出无法证明提前结束且依赖内部字段；B4 终态落盘测试 `maxConcurrent` 不能证明唯一 owner、50ms 间隔口径松于 100ms–2s、750ms 观察窗排除 2s 合法退避；B5 request ctx 断开仅一次非阻塞检查且允许 Start 报错假绿；B6 并发 Stop 未证明调用者等待终态落盘。
  - 针对 B1–B6 完成 R2 范围内返工：B1 加 `Kind.Stop` gate 保持 teardown 在途，兼容两种合法注册顺序；B2 新增 `TestIssue167ReadyTimeoutLateReadyIgnored`（合同数 18→19）；B3 改为先 300ms 无 timer 观察窗记录 watcher 是否因自然退出结束、随后再释放测试 timer/首次 ready 并断言 `exited`/退出码；B4 改为自管 pre-commit gate 验证“1 个 owner 进入保存、≥7 个事实回调返回”，退避下限收紧为精确 100ms（Go timer 不提前触发），恢复观察窗放宽到 3s 以兼容最长 2s 退避且 timer 分支仅做值断言；B5 fake Spawn 增加 ctx-aware 中止分支并记录返回时 `ctx.Err()`，断言 `Start` 成功、`running` 且进程存活；B6 用 `stopped` pre-commit gate 证明终态落盘前无调用者返回，并断言 `stopping` 先于 `Kind.Stop`、`Kind.Stop` 与 `stopped` 各恰一次。R2 后已重跑上述全部命令并通过控制绿/合同 RED 检查。
  - 提交前独立评审第 2 轮（resume 原评审实例，保持 `k3.1-pro`/`max`）结论 **REJECT**：确认 B1、B2、B3、B6 已核销，指出 B4 残余两点（B4a 仅 `len>=2` 才查间隔且在首个 post-release entry 即快照，10ms 热重试可假绿，且未封闭 gate 后额外恢复循环；B4b 用瞬态 `current.Status != stopping` 进入 legacy 分支缩窗至 250ms 并 `ri.cancel()`，会误伤合法异步 owner）及 B5-residual（cancel 后立即放行 Spawn，handover 后发生的异步取消 relay 未被观察而假绿）。
  - 针对残余 3 项完成 R3 范围内返工：B4 所有实现统一预算与统一清理（删除一切 `current.Status` 分岔、`ri.cancel()` 与 `issue167RunningHandle`），gate 放行收满全部 8 个事实回调后建 anchor，在故障仍开启时等 anchor 后首个新 attempt（预算 2.5s），计算相邻两次终态写“前次失败 `FinishedAt` → 下次 `StartedAt`”的纯退避间隔并断言 `>=100ms`，同时复查累计 `maxTerminalConcurrent()==1`；`stopping` 先经事件日志确认再查 `stopping+last_error`；最后才清除故障并给 2.5s 自动恢复窗后无条件断言 `exited/7`（基线因 `ExitCode` 从未成功写入 7 必败，与旧 Status 轮询无关；测试中统一设 stale `starting` Status 隔离旧 2s 轮询写干扰）。B5 fake `spawnRespectCtx` 进程模型补全“ctx 取消即杀死进程”（模拟 `exec.CommandContext` watcher，`releaseCh` 兜底退出并在控制测试自检），合同在放行 Spawn gate 前加 200 次 unbuffered channel 往返调度屏障，running 后再加 400ms 稳定性观察窗，最后统一断言 `Start` 成功、`running` 保持且进程仍存活（handover 后不断言 `spawn.Ctx.Err()`）。R3 后已重跑上述全部命令通过控制绿/合同 RED 与 `-race` 检查。
- **未验证事项 / 范围外发现**：合同在 T07–T10 产品实现后转绿尚未验证（属后续实现任务责任）；未运行真实 Web driver、真实 OS 进程/PID 证据、daemon 或浏览器；`cmd.Start` 后 daemon 崩溃的 OS 残留窗口仍是 PLAN §2.5 明确未覆盖风险。本阶段 `TestIssue167` 整组非零为合同预期 RED，不得以放宽断言或实现 A0 外产品代码使其变绿。
- **隐私与敏感信息检查**：对全部新文件、`manager.go` diff、`TASK.md` diff 与 commit message 扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、主机名、本机账户名及 `/home/<user>` 绝对路径、邮箱/手机号、真实 PTY/会话/浏览器 URL 证据，均为 0 命中；并用本机已知敏感串做 `grep -F` 固定串复核 0 命中。测试仅使用合成路径与合成实例名，失败输出不含真实路径或凭证。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或外部测试子进程；测试完成后无 `framework.test` 残留进程。原始 `.json`/`.log` 临时证据已提取摘要后删除；T03 自建的 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 临时目录已删除（后续任务按需重建并在其收尾时清理）。

### T04 执行记录（2026-12-23）

- **任务 ID / 基线 / worktree**：T04；基线 `76f428a`（T03 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 串行实现与验证。
- **实际修改文件**：仅新增 `internal/framework/issue167_restart_test.go`、`internal/store/issue167_state_test.go`、`internal/app/issue167_instance_api_test.go` 并更新本文件（T04 状态与记录）。产品文件零改动，T03 已提交的测试文件与 `manager.go` 在 T04 中零改动。
- **实现与测试摘要**：framework 测试复用 T03 的 fake kind/store 与 `waitSince` 非抢占日志会合，新增本地深拷贝播种、buffered channel + WaitGroup 异步汇合（统一 timer 安全网且不直接报超时失败）与 JSON `replacements` 读取；store 测试用真实 `FileStore` 和原始磁盘 JSON map 验证 `replacements` round-trip、版本冲突、字符串值约束、旧 JSON 加载与模拟旧二进制（四字段旧 struct）降级；app 测试用三个本地可控 stub kind（`pty`/`opencode-web`/`dsh-web`，均无真实进程）+ 真实 `FileStore` + `srv.registerAPIs(srv.mux)` 生产路由（仅 `httptest.NewRecorder` 进程内调用，无 listener），用 `issue167APITrackingStore` 包装 `InstanceStore` 实现首次 `Load` 返回 G1 快照后改写磁盘为 G2 的确定性混合代际复现。`replacements`/`termination_intent`/`recovery_unconfirmed` 一律经 JSON map 读取，未引用任何尚不存在的 Go 字段/方法/类型。
- **合同用例与承接实现任务映射**：
  - framework（8 个合同）：
    - T17：`TestIssue167RestartConcurrentOldIDSingleCommit`、`TestIssue167RestartCommitsBeforeSpawnAndTabOrderInPlace`、`TestIssue167RestartDeleteAndStopSerialization`。
    - T17（with T08）：`TestIssue167RestartCommitFailureAbortsBeforeSpawnAndCleansUp`。
    - T17（with T08/T10）：`TestIssue167RestartPostCommitSpawnFailureSingleVisibleOutcome`（含 pre-process 失败与 partial-process 存活失败两类）。
    - T17（with T13）：`TestIssue167RestartCrashRecoveryBeforeAndAfterCommit`（提交前等价未开始 + 提交后 Spawn 前崩溃 stale 收敛与 `recovery_unconfirmed`）。
    - T08：`TestIssue167StartPreCommitCleanupAndPostCommitCancelTerminal`（同一 Manager 连续 5 轮 pre-commit Save gate 冻结（含 1 轮 `ErrVersionConflict`）+ 并发公开 `Stop` waiter：200 次 channel 交接屏障后要求 waiter 在 abort 前未提前返回、释放失败进入 abort 后要求 waiter 全部完成返回（验证 `done` 关闭唤醒行为效果）、abort 后 `Get` 与 `Stop` 均返回 `ErrInstanceNotFound`（不认领旧代际、不 no-op 成功）、全程零 Spawn 且 `instances`/`tab_order` 无残留，恢复后全新 `Start` 可达 `running`；可见 starting 取消后 post-commit preStart 失败落 `stopped` 再 complete、无取消落 `failed`）。注：通过公开 `Stop`/`Get`/`Start` 行为验证 operation/done/context 生命周期效果，不直接引用未来 `startOperation` 内部字段。
    - T16（with T18）：`TestIssue167ReplacementsSingleHopConsecutiveAndDeletionReclaim`（连续 Restart 单跳、reorder 保留 `replacements`、Delete 当前实例回收整条 alias 且保留无关 alias）。
  - store（2 个合同）：`TestIssue167StoreReplacementsRoundTripAndVersionConflict`（T16）、`TestIssue167StoreOldJSONLoadAndOldBinaryDowngrade`（T16）。
  - app（4 个合同）：`TestIssue167APISingleSnapshotConsistencyAndReplacements`（T18）、`TestIssue167APIConflictAndReplacedErrorJSON`（T18）、`TestIssue167APIEntryMatrixAliasCurrentUnknown`（T18）、`TestIssue167APIAliasTargetMissingThenNextSnapshotRecovery`（T18，API 观察能力部分 with T22；前端无自等待归 T05/T22）。
- **执行的命令、退出码与关键结果**（均设置任务自有 `/var/tmp` 下隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`）：
  1. `go test -count=1 -v ./internal/framework ./internal/store ./internal/app -run '^TestIssue167Fixture'` → 退出码 **0**；三包共 8 个控制测试 PASS（T03 5 + T04 3）、0 FAIL、0 SKIP。另 `go test -race -count=1 -timeout 90s ./internal/framework ./internal/store ./internal/app -run '^TestIssue167Fixture'` 退出码 **0**（0 data race）。
  2. `go test -count=1 ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'`（T04 卡原文命令）→ 退出码 **1（A0 预期 RED）**：framework 6 PASS / 27 FAIL（其中 T03 5 PASS/19 FAIL、T04 1 PASS/8 FAIL），store 1 PASS / 2 FAIL（全 T04），app 1 PASS / 4 FAIL（全 T04）；合计 8 控制 PASS、33 合同 FAIL、0 SKIP。
  3. `go test -count=1 -json -timeout 180s ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'` → 退出码 **1**。Python 按 `(Package, Test)` 对照 HEAD 中 T03 源码精确分离：T03 为 5 控制 PASS + 19 合同 FAIL；T04 为 3 控制 PASS + 14 合同 FAIL、0 意外 PASS、0 SKIP，14 个合同均有本文件断言输出；T04 输出禁用关键词（`panic|test timed out|DATA RACE|deadline exceeded|timed out|context deadline|TempDir|was not observable`）0 命中；T04 单测试 Elapsed 最大 0.03s（主集成者 R1 复跑；package Elapsed 约 framework 12.65s / store 0.02s / app 0.04s），无安全 timer 充当失败证据。另对 app 合同单独跑过 `-race` 验证为 0 DATA RACE（exit 1 仅为预期合同 RED）。
- **逐项完成判据与完成证据核对**：
  - 步骤 1–8 均由上述具名用例直接执行：Restart 覆盖替换先提交与 **Delete 先完成**（Delete 完整返回后再 Restart 必须 `errors.Is(err, ErrInstanceNotFound)`、零 Spawn、无新实例/alias 残留；未在目标持有实例操作锁的 `SaveWithVersion` 内人为阻塞，避免与 `Delete` 互等）两类交叉；矩阵表 41 行覆盖 14 个类别（`control` 含 Start 创建、Stop/Restart/Delete alias 与 unknown not-found、当前 ID 409 冲突；`info`/`scope`（dsh 与 opencode 的 alias 410 与 unknown 404）；`launch`/`install`；`reorder`；`stats`；`rename`；`mcp`（list/stop/delete/input/log_tail，含 Stop/Delete alias 与 unknown 均不得返回 `status:ok`）；`cli`（对应 `internal/cli/cli.go` 的 `instance list`/`stop` 子命令调用 `Manager.List`/`Stop` 的锚点及 `Stop(unknown)` 分类；CLI 无 `restart` 子命令，CLI `start` 的 Manager `Start` 由创建锚点承接）；`pty_input`/`pty_log`/`pty_sse`/`pty_ws`）。矩阵完整性核对使用显式字面量 `requiredRowNames`（41 个名称）与执行时 `executedNames[name]` 计数逐项核对（每个恰好 1 次且总数相等，并对 `requiredRowNames` 字面量自身做去重检查），配合实际执行行收集的 category 集合核对，不使用恒真的 `executed != len(rows)`。
  - unknown not-found 分类：HTTP 控制 Stop/Restart/Delete 的 unknown 要求 400 或 404 且非空非 replaced `error`（基线 unknown Stop/Delete 返回 200 已实测失败），info/scope/launch/install 的 unknown 要求 404 且不返回地址，MCP unknown Stop/Delete 要求 ≥400 且不 `status:ok`。
  - PTY stream 防误改 410 与真实句柄非 vacuity：log 比较 alias/unknown 的 status 与 body 完全相等，input 把 body 中各自 ID 归一化为 `<ID>` 后比较 body 与 status；SSE 用预取消 ctx 比较 `returned` 与 status；WS 非升级请求仅作路由 smoke 并明确标注（因 `ws.Upgrade` 在 ID 解析前失败）。WS/流的真实 ID 行为通过 Manager 层直接订阅与读取路径验证（`SubscribeOutput`、`SubscribeOutputWith`（WS 升级后 `app.go` 订阅路径使用的同一 Manager 方法）、`Tail`、`ReadSince`、`SendInput`）：测试先用 `mgr.Start` 建立真实运行句柄并做正向探针证明 `SendInput`/`Tail` marker/`SubscribeOutput`/`SubscribeOutputWith` 回调在当前 ID 上全部生效，再断言 alias 与 unknown 结果一致、无 current 日志 marker、且 stub kind 的 `inputCalls`/`readLogsCalls`/`subscribeCalls` 增量为 0（证明没有接续调用 current kind）；其中 `SubscribeOutput`/`SubscribeOutputWith` 除断言非 nil 错误、nil channel 与 callback 未调用外，还显式拒绝 alias 错误文本含 `instance_replaced` 并将各自 ID 归一化为 `<ID>` 后比较错误分类文本一致（防止被全局替换成 `instance_replaced` 类型错误而假绿）；纯结果比较器 `issue167APIStreamEqualityProblems` 在控制测试中做了负向自检（喂入 410/串到 current marker/非零调用增量时必须报出问题）。MCP `log_tail` 另比较 alias/unknown 完整 body 相等。
  - 两条指定基线实证（真实失败输出原文）：
    - 旧 Restart 在 Spawn 后才迁移记录：`atomic replacement commit seq=11 happened after Spawn entry seq=6; old Restart migrated records only after Spawn`（另有移除 old 提交中 `tab_order` 非原位与缺 `replacements` 断言失败）。
    - 旧列表存在双 Store.Load：`list response mixed Store.Load generations: old list performs List followed by a second Store.Load; got version=99, want snapshot version 10`（`instanceMgr.List()` 经 tracking Store 读到 G1 后又经 `s.store.Load()` 读到被改写为 G2 的磁盘 version=99，拼出 `version=99` + G1 `inst-A` 的混合响应且缺 `replacements`）。
  - 409/410 精确 JSON：410 断言 3 键精确值（`error=instance_replaced`、`id`、`new_id`），409 断言 `error=invalid_instance_state`、`id`、`status`（覆盖 `running`/`starting`/`unhealthy` Restart）；真正未知 ID 按上述 not-found 分类断言。所有断言语义对应 PLAN/T 卡目标，设计为后续实现后无需更换断言即可转绿（尚未实测）。
- **返工归因记录（评审轮次）**：
  - 提交前独立评审第 1 轮（新评审实例，`subagent_type=explore`，`model=kimi-code/k3.1-pro`，运行时 `profile.bind` 核实 `thinkingEffort=max`）结论 **REJECT**，提出 B1–B5 五项阻断及记录准确性问题：B1 pre-commit 未构造真实并发 waiter/done 验证；B2 漏 Delete 先完成分支；B3 unknown Stop/Delete/scope 被弱化为仅“非 410”允许 200 假成功；B4 非升级 WS 请求在 ID 解析前失败不能证明 WS ID 行为、`SubscribeOutput` nil 比较过弱、stub 无流调用计数、`executed != len(rows)` 恒真；B5 单快照测试用 tracking-only 错误与 Manager Load 次数绑死了 `Manager.Store` 路径，排斥 PLAN 允许的等价单次 `s.store.Load()` 实现。
  - 完成 R1 范围内返工：B1 改为同一 Manager 5 轮 pre-commit Save gate 冻结 + 公开 `Stop` waiter 会合与 `ErrInstanceNotFound` 后续断言；B2 追加 Delete 完整完成后 Restart 的 `ErrInstanceNotFound`/零 Spawn/无残留断言（避免与目标操作锁互等）；B3 统一 400/404 与 404 not-found 分类并补 MCP/CLI unknown 断言（新增基线失败：`unknown stop: status=200, want 400 or 404`、`unknown delete: status=200, want 400 or 404`、`MCP Stop(unknown) status=200 succeeded=true errorPresent=false, want >=400/false/true`）；B4 增加带计数与 marker 的活 PTY 句柄正探针 + Manager 订阅/读取路径强断言 + 控制内纯检查器负向自检 + 显式 `requiredRowNames` 名称计数核对（41 行）；B5 错误注入改为向共享 `state.json` 写损坏 JSON（对两条 Store 路径都生效），删除 Manager-specific Load 次数断言，保留 G1/G2 改写钩子证明基线双 Load。R1 前另做过两处主审小修（crash cleanup 改为单 timer 单次 select、补 HTTP Start 控制矩阵行）。R1 后已重跑上述全部验证命令。
  - 提交前独立评审第 2 轮（resume 原评审实例，保持 `k3.1-pro`/`max`）结论 **REJECT**：确认 B1、B2、B3、B5 与 B4 其余部分均已核销，仅剩阻断 B4-R1（`SubscribeOutput`/`SubscribeOutputWith` 只断言非 nil error，未排除 alias 返回 `instance_replaced` 错误分类而假绿）与三条非阻断小建议。
  - 完成 R2 小修：在 `pty_live_subscribe_unknown_contract` 中对两个订阅方法的 alias/unknown 错误文本分别做 ID→`<ID>` 归一化比较，并显式拒绝 alias 错误含 `instance_replaced`；同时落实两条纯测试自检建议（`requiredRowNames` 字面量自身去重检查、纯 stream 检查器的“日志 body 泄漏”与“kind 调用增量”负向自检拆成独立断言）。R2 后已由主集成者独立重跑全部验证命令确认结果。
- **未验证事项 / 范围外发现**：
  - T04 合同在 T08/T10/T13/T16–T19/T22 实现后的实际转绿未验证；未运行真实 daemon/浏览器/子进程/进程树，未宣称 crash-after-cmd.Start OS 残留已回收。
  - 前端在无目标首份列表时无自等待由 T05/T22 验证；T04 仅固定 API 观察面（首份带 `replacements`+`version` 且无伪实例行、下份恢复一致快照）。
  - 给后续门禁集成者的排程提示：T04 的 Phase B 合同（T16–T19 承接）在 Phase A 阶段按 §0.1 可继续保持预期 RED；T15 卡列出的未过滤全包 `go test` 若直接运行会同时执行这些仍 RED 的 Phase B 合同，主集成者应在 T15 按任务卡与 §0.1 区分所属阶段用例并如实登记，不得为凑 T15 门禁删改 T04 断言。本提示不修改 T15 任务卡。
  - 后续 fixture 适配提醒（非本任务改动）：T16 给 `store.State` 增加 `Replacements map[string]string` 字段时，`internal/framework/issue167_lifecycle_fixture_test.go` 中的 `issue167CloneState` 需同步深拷贝该 map，避免 fake store `Load`/`SaveWithVersion` 共享 map 别名导致提交前原地污染。T04 按边界未修改 T03 测试文件。
- **隐私与敏感信息检查**：对 3 个新文件、`TASK.md` diff 与 commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名及 `/home/<user>` 绝对路径、邮箱/手机号、真实 PTY/会话/浏览器 URL，均为 0 命中，并以本机已知敏感串做 `grep -F` 固定串复核 0 命中。测试只用合成 ID、`/synthetic/wt`、loopback `127.0.0.1` 与合成端口字符串，`AuthToken` 为空。
- **进程、端口、缓存与临时资源清理**：全程仅用进程内 `httptest.NewRecorder` + `ServeHTTP` 与内存/临时文件 store，未开 socket/listener、未启动 daemon/浏览器/npm/子进程；验证结束后无残留 `*.test` 进程。T04 临时缓存目录、原始 `.json`/`.log` 证据文件与 `/tmp` 下扫描临时文件均在提交前删除。

### T05 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T05；基线 `3b4a250`（T04 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 串行实现与验证。
- **实际修改文件**：仅新增 `internal/ui/testdata/web_lifecycle.test.mjs` 与 `internal/ui/web_lifecycle_test.go` 并更新本文件（顶部状态行、T05 看板/勾选/完成记录、§9 追加）。产品 HTML/CSS/JS、冻结 iPadOS 资产、既有测试、`PLAN.md` 全部零改动。
- **harness 设计摘要**：
  - 同一 `vm.createContext(sandbox)`（`window`/`self` 指向 sandbox 自身）按生产 script 顺序整载 `framework.js` → `kinds/renderer.js` → PTY 契约 spy（避免加载 xterm）→ 真实 `opencode_web.js` → 真实 `dsh_web.js` → `index.html` inline `<script>` 原文；T21–T24 在 `index.html` 新增顶层 helper/常量自动同域可见，不漏切。self-check 对全部脚本原文做字符串全等与 SHA-256 校验，证明被测源码确为 shipped 文件。
  - 从 shipped 静态 `<body>` 解析真实 DOM（栈式 HTML 解析，文本/元素节点、属性/class/dataset/hidden/disabled 双向同步、`isConnected`、dialog `HTMLDialogElement.prototype` 包装、`innerHTML` 解析、`onclick` 字符串沙盒内执行、`addEventListener` 与 `onload`/`onerror` 双支持）；选择器引擎支持 tag/`.class`/`#id`/`[attr]`/`[attr="val"]`/后代/子代/逗号；`buttonVisible` 沿祖先链检查 `hidden`/`display:none`（且主操作按钮排除 dialog 内按钮）。
  - 假时钟接管 timer/interval 与 `Date.now`（boot 排空后 `clock.clearAll()` 清除 `init()` 注册的周期轮询，再进入测试场景），测试侧 `settle()` 仅用微任务与真实 `setImmediate`（无真实 `setTimeout` 睡眠、无 `Promise.race` 超时）；fake `fetch` 提供 `holdNext`/`respondOnce`/默认按路径快照响应与深拷贝隔离、请求日志与并发统计，全部 promise 预挂旁路 catch 并监控 `unhandledRejection`；renderer 方法原地包装记录有序调用日志并执行原方法；iframe 记录 `src`/`contentWindow.location.reload()`/`location.href` 导航动作计数以验证真实 Reload 触发导航；`currentFrame` 每次导航后重新解析当前 iframe 元素。
  - 直接读取 PLAN/TASK 用反引号明确命名的合同状态字段（`pendingAction` 的 `{id, action, generation}` 与 `{createPending:true, worktreeID, action:"create", generation}`、`lastKnownByID={id:{kind,worktree_id}}`），在 `vm` 内用 `typeof` 安全读取词法绑定/`window`/`state` 并在宿主投影为纯标量（未定义时返回 `present:false`/`null`，基线不抛 `ReferenceError` 而走值断言失败；self-check 只校验读取器类型安全与纯投影函数对普通对象/Map-like 的映射，不断言基线空值）。
- **self-check（6 个，基线与目标实现均全绿）**：shipped 原文/hash 与静态 body/dialog/glyph 选择器解析；deferred fetch `holdNext`/`respondOnce`/默认快照与并发统计；假时钟与 `Date.now` 确定性；iframe 身份/`load`/`error` 事件/renderer 日志与旧回调捕获；核心入口 happy path 零 console error、零 alert；纯检查 helper（含按钮矩阵、`buttonVisible` 隐藏祖先、glyph 选择器、pending/lastKnown 投影普通对象与 Map-like）负向自检。
- **20 个合同用例全名 → Contract owner 与覆盖映射**（全部名称前缀 `contract:`，后缀如下）：
  1. `seven-state tab presentation matrix shared across dsh and opencode`（T21）：七态 × 两 kind tab 可见英文标签、`title`/`aria-label`、状态 class、glyph `aria-hidden="true"` 与非颜色提示；Restart 来源标签；两 kind 共用标签。
  2. `seven-state action button matrix and Retry Stop state`（T21）：七态 Start/Stop/Delete/Restart 按钮可见与 enabled/disabled 矩阵；`stopping` 禁 Start/Delete 且无 Restart，`Retry Stop` attempt 中 disabled、失败后 enabled（祖先可见性过滤）。
  3. `seven-state web iframe visibility and interaction matrix`（T21+T24）：七态 × 两 kind iframe 可见性/保留与交互门（running ready 可见、unhealthy 保留 iframe 且显示 `last_error`、starting 不就绪/不可交互、stopping 旧 iframe 不可交互、终态不作可交互主视图）。
  4. `complete repaint clears stale title reason elapsed aria and buttons`（T21）：同实例连续状态切换完整覆盖标题/原因/计时/ARIA（`title`/`aria-label` 自身含当前状态词且不含上一状态词，不由可见文本兜底）/按钮，不残留旧值；计时按 `created_at` 校验精确秒数。
  5. `exited exit code zero and nonzero and recovery unconfirmed diagnostics`（T21）：`Exited` 与 `Stopped` 区分、`exit_code` 0 与非 0 显示、`recovery_unconfirmed` 英文诊断且不冒充进程已回收，普通 stopped 不误显示。
  6. `pending Stop and Restart synchronously disable submit and merge duplicate calls`（T23）：直接读 `pendingAction` 断言 `{id,action,generation}`（含正确 `id`/`action`/非空 `generation` 且无 `createPending`）、动作自身提交按钮同步 disabled、重复调用合并 1 POST、响应后 pending 释放。
  7. `late operation response does not overwrite manual switch or newer pending generation`（T23）：手动切换后迟到响应不强制切回；同 ID 操作 1 超时释放后建立操作 2 pending，迟到操作 1 完成不得清除/替换操作 2 的 `{id,action,generation}` 或改变选择、不自动重发第 3 个 POST。
  8. `pending releases on status confirmation and bounded timeout shows unconfirmed only`（T23）：POST 仍挂起时轮询到明确 `stopped` 即直接断言 `pendingAction` 释放；有界确认超时窗（60s 假时钟分段观察）显示 unconfirmed 文案且不推断成功/失败、不重发 POST。
  9. `createPending before first await blocks double click during dsh capability check and maps server id`（T23）：首个 dsh capability await 前直接断言 `{createPending:true,worktreeID,action:"create",generation}` 且无服务器 `id`、Start 按钮 disabled；双击仅 1 创建 POST；响应后映射服务器 ID 并释放 pending。
  10. `createPending network ambiguity and explicit error never auto resend and release pending`（T23）：网络 reject 后确认刷新、不自动重发 POST、不弹误导确定失败 alert、释放 pending；网络不确定与显式 400 均断言 `pendingAction` 记录本身释放；显式错误后可由用户再次显式创建。
  11. `two browser pages have independent createPending and do not merge creates`（T23）：两个独立 `vm` 页各自同步建立 `createPending` 与禁用、各发 1 次 POST（总 2 不被误合并）、各自映射服务器 ID（注释与记录明确 realm-local 验证边界：两个隔离 `vm` 不共享 `localStorage`/跨页通道，跨页共享机制不在本 harness 观察面，且 PLAN 本就不设跨标签幂等键）。
  12. `starting elapsed from created_at survives switch and slow start never fabricates failure`（T21+T24）：基于 `created_at` 的经过时间切 tab 与模拟 reload 后不归零；>60s 仍 `Starting` 且无独立 60s 失败或伪百分比。
  13. `frame loading tracks iframe document load with navigation generation`（T24）：running 文档 `load` 前 loading 保持、初始空文档 load 不提前 ready、当前 `load` 后 ready；长 loading 出现 enabled `Reload` 后**真实点击 `Reload`**（断言导航动作计数实际增加、重新进入 loading、每次重取当前 iframe），旧导航捕获的 `load`/`error` 回调不完成新代际、当前 `load` 完成且进程保持 `Running`。
  14. `refresh resolves replacement before auto select using last known kind teardown`（T22）：唯一实例、异常残留旧行、旧行已消失三场景先于普通 auto-select 接续到 `newID`，先 `deactivate` 旧 renderer 与 `destroyFrame` 旧 frame 再 `activate` successor（日志顺序严格 `destroy/deactivate < activate`）。
  15. `replacement single hop consecutive and last known metadata reclaimed after notfound and delete`（T22）：连续替换单跳直达；直接断言 `lastKnownByID` 存在且含跟踪实例 `{kind:"dsh-web"}` 条目，随后在替换完成、当前目标删除（含 alias 回收）与确认 not-found 后对应键已被删除且后续不复活。
  16. `late 410 follows replacement only when generation and selection still current`（T22+T23）：当前选择下 410 接续到 `new_id` 且无 `alert`；用户手动切换后迟到 410 不切回且无 `alert`。
  17. `missing replacement target preserves placeholder schedules one retry after finally without overlap`（T22）：目标缺失保留本地占位不跳无关实例、首 `refresh` 无自等待完成且 `refreshInFlight` 清空、`maxActiveRefresh<=1` 与 `maxInFlightInstances<=1` 无重叠；`fireReplacementCheck` 按 100ms 步进假时钟（最多 30s）直到首个新列表 GET 即停（不以固定 N 批其他 timer 计数限制）；断言恰一次自动复核、60s 无自动重试风暴、手动 Retry 后接续、下一份一致快照恢复、手动切换取消 retry。
  18. `refresh cleans all tracked web terminal frames and keeps active-only request budget`（T24）：后台非 active stopped/failed Web iframe 同时从 DOM 断开且从 renderer `_frames` 移除、后续假时钟无其 info/scope 请求，cleanup 当次后台 info/scope 增量 0，active-only 预算不扩大，active 正例保留，网络失败保留最后已知状态。
  19. `web unknown not-found replaced branches distinct and PTY classification unchanged`（T24）：真实协议输入（中性 ID 避免实例名自含状态词）：Web `status:"unknown"` 显示 unknown 指示而非 Stopped/PTY；alias 回收且行消失的确认 not-found 经 renderer `destroyFrame` 清理、做普通选择修正且不复活旧元数据；`replacements` replaced 分支选 successor 且不画旧 Stopped；PTY `isInstanceTerminalStatus` 对 running/stopped/unknown 分类不变。
  20. `dsh missing dependency recovery uses unified operation pending and selects new server id`（T23）：真实 `_chooseMissingAction` 的 npx 与 install 两步路径，npx/install 后续 restart leg 直接断言统一 `{id,action,generation}` `pendingAction`（非仅私有 `setBusy`），restart 挂起时重复 `restartInstance` 合入使 restart POST 仍为 1，完成后选择响应 new ID 并激活 new ID、无 `alert`。
- **PLAN §8.1 前端 bullets 核对**：当前 `PLAN.md` §8.1 前端原文为 **10 条**（与 T05 卡“前端十条”一致），上述 20 个合同覆盖全部 10 条（第 10 条的 `auth-latch/scope/delete/ghost-select` 既有测试不回归由“既有测试文件零改动且当前全绿”直接佐证，T21–T24 后仍由 T25 门禁复核）。T05 卡 9 步亦逐步覆盖（步骤 1 由 6 个 self-check 与 harness 机制覆盖，步骤 2 由 1–5 号合同覆盖，步骤 3–4 由 6–11、20 号覆盖，步骤 5 由 12–13 号覆盖，步骤 6 由 14–16 号覆盖，步骤 7 由 17 号覆盖，步骤 8 由 13、18、19 号覆盖，步骤 9 由 15、18、20 号覆盖，Go wrapper 步骤由 `TestWebLifecycleHandling` 与下述运行证据覆盖）。
- **执行的命令、退出码与关键结果**（`go` 命令使用任务自有 `/var/tmp` 隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`；Node v24.19.0 在 PATH 上）：
  1. `ISSUE167_LIFECYCLE_SELF_CHECK=1 node --test internal/ui/testdata/web_lifecycle.test.mjs` → exit **0**（`tests 6 / pass 6 / fail 0 / cancelled 0 / skipped 0 / todo 0`）；加 `--test-reporter=tap` 复核同为 `# pass 6 / # fail 0 / # skipped 0 / # todo 0`。
  2. `ISSUE167_LIFECYCLE_SELF_CHECK=1 go test -count=1 -v ./internal/ui -run '^TestWebLifecycleHandling$'` → exit **0**：`--- PASS: TestWebLifecycleHandling`（非 SKIP），日志内嵌 Node `ℹ tests 6 / ℹ pass 6 / ℹ fail 0 / ℹ skipped 0 / ℹ todo 0`；不带 `-v` 自检 wrapper 亦 exit 0。
  3. `node --test internal/ui/testdata/web_lifecycle.test.mjs`（T05 卡原文命令）→ exit **1**（A0 预期 RED）：`tests 26 / pass 6 / fail 20 / skipped 0 / todo 0 / cancelled 0`。另跑 `node --test --test-reporter=tap internal/ui/testdata/web_lifecycle.test.mjs` → exit 1，`# tests 26 / # pass 6 / # fail 20 / # skipped 0 / # todo 0`；Python 逐块解析确认 20 个 `not ok` 块 **20/20** 含 `code: 'ERR_ASSERTION'` 与 `name: 'AssertionError'`，`TypeError`/`ReferenceError`/`ERR_TEST_FAILURE`/`uncaughtException`/`unhandledRejection` 命中 **0**，`error` 块内 `precondition` 失败 **0**，最大单合同 `duration_ms` 在主集成者两轮独立运行中分别约 **644.8ms** 与 **656.4ms**（14 个独立 harness 的七态 iframe 矩阵；实测值而非上限，其余合同均 <200ms，整组 TAP 约 3s）。
  4. `go test -count=1 ./internal/ui -run '^TestWebLifecycleHandling$'`（T05 卡原文 Go wrapper 命令）→ exit **1**（A0 预期 RED，非编译错误、非 SKIP）：`--- FAIL: TestWebLifecycleHandling`；`-v` 日志确认内嵌同一 Node 文件的 `ℹ tests 26 / ℹ pass 6 / ℹ fail 20 / ℹ skipped 0 / ℹ todo 0`——直接 Node 与 wrapper 运行同一文件均有直接证据，且 self-check 模式同一 wrapper 退出码 0 证明 harness 自身在 wrapper 下全绿。
  5. 既有回归：`node --test internal/ui/testdata/web_status_sync.test.mjs internal/ui/testdata/web_delete_autoselect.test.mjs internal/ui/testdata/web_ghost_select.test.mjs internal/ui/testdata/web_renderer_auth_latch.test.mjs` → exit 0（`pass 60 / fail 0 / skipped 0 / todo 0`）；`go test -count=1 ./internal/ui -run '^(TestWebStatusSyncHandling|TestWebDeleteAutoSelectHandling|TestWebGhostSelectHandling|TestWebRendererAuthLatch|TestUICopyIsEnglishOnly)$'` → exit 0（5 个既有 Go 测试全 PASS）。
- **返工归因记录**：
  - 主集成者准备与首轮后小修：先用 `/var/tmp` 一次性探针验证整脚本同域 `vm` 启动与 `<body>` 解析（探针已删除不进仓库）；sub-agent 首轮实现后，主集成者把 unknown/not-found/replaced 合同从不存在的 `status:"not-found"`/`"replaced"` 输入改为真实协议输入与中性 ID，再经一轮独立自审直接修 C18 使其三项都败于协议差异；之后送独立评审。
  - 提交前独立评审第 1 轮（新评审实例，`subagent_type=explore`，`model=kimi-code/k3.1-pro`，运行时 `profile.bind` 核实 `thinkingEffort=max`）结论 **REJECT**，提出 6 项阻断：(1) 完整重绘合同的 elapsed 把 3s 偏移 + 47s 算成 47 秒（应为 50s）且缺 ARIA 覆盖断言；(2) 导航代际合同把同 src 再 `activate` 当新导航、未点真实 Reload 或未重取新 iframe；(3) `fireReplacementCheck` 最多 5 批任意 timer 限制过窄；(4) 缺 `pendingAction`/`createPending` 的 `{id,action,generation}` 直接身份断言、同 ID 新代际迟到保护、POST 未返回前状态确认释放证据，missing-dsh 合同 install 旧 `setBusy` 可冒充统一 pending；(5) `lastKnownByID` 只测“不复活”未直接断言键回收（泄漏全保留可假绿）；(6) `stopping` 可见 Restart 未禁、`buttonVisible` 忽略隐藏祖先、七态 iframe 可见性/stopping 交互矩阵缺失、tab 矩阵未强制 glyph `aria-hidden`、重绘缺 ARIA 断言。另指出记录准确性细节（如 `127.0.0.1:9` 未实际出现在测试中、双页合同跨 realm 边界未写明）。
  - 完成 R1 针对性返工：全部按上述对应设计修正（完整重绘合同按 `created_at` 显式算 50s 并补逐步 ARIA 校验；导航代际合同用长 loading 真 `Reload` 点击 + 导航动作计数 + `currentFrame` 重取 + 旧回调快照；`fireReplacementCheck` 改 100ms×≤300 步至首个列表 GET；新增 `readPending`/`readLastKnown` 安全读取与投影断言覆盖 pending/createPending/代际/lastKnown/missing-dsh 各合同；新增第 20 个七态 iframe 矩阵合同；修 `buttonVisible` 祖先链、按钮矩阵 stopping 禁 Restart、tab 矩阵 glyph `aria-hidden`；双页合同注释与记录写清 realm 边界；后台清理合同改双条件与当次请求预算；删除记录中的 `127.0.0.1:9` 误述改为实际的相对路径与 `harness.invalid`）。R1 后已由主集成者独立重跑上述全部命令确认结果。
  - 提交前独立评审第 2 轮（resume 原评审实例，保持 `k3.1-pro`/`max`）结论 **REJECT**：确认其余 18 个合同及上轮 6 项主体修复核销，仅剩 2 项小阻断——完整重绘当前标签检查用 `title + aria-label + visibleText` 拼接，静态 `title`/`aria-label` 可靠可见文本兜底；install restart leg 只查了 `pending.id` 和 `generation` 未查 `action`（残留 `action:"install"` 的旧 pending 可冒充）。另有非阻断建议（耗时区间写法改为精确各轮实测值、网络/显式错误释放补 `readPending().present === false`）。
  - 完成 R2 小修：完整重绘当前状态词改为只匹配 `title + " " + aria-label` 本身（可见文本仍由 tab 矩阵独立检查）；install restart pending 补 `action` ∈ {`"restart"`, `"start"`} 与 `!createPending` 断言（与 npx 对齐）；网络不确定与显式 400 释放断言各补 `readPending().present === false`；耗时记录改为写明两轮独立实测值（644.8ms、656.4ms）非上限。R2 后已由主集成者独立重跑上述命令确认 6 绿、20/20 纯 `ERR_ASSERTION` RED。
- **未验证事项 / 范围外发现**：T21–T24 实现后 20 个合同转绿未验证（属 Phase C）；未运行真实浏览器/真实 daemon/真实子进程验收（属 Phase D）。C10 验证两个隔离 `vm` realm 的 `createPending` 独立与不合并，不声称覆盖 `localStorage`/`BroadcastChannel` 跨标签共享通道。恢复子场景在一次性 timer 未产生 fetch 时允许直接触发一次 `refresh()` 提供下一份一致快照（PLAN §3.4 恢复面向下一份一致快照），而一次性自动复核的存在与计数已由场景 A 严格断言。
- **隐私与敏感信息检查**：两个新文件与 `TASK.md` diff、commit message 扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、`/home/<user>` 绝对路径、邮箱/手机号、真实会话/PTY/URL，均 0 命中并以本机敏感串 `grep -F` 复核 0 命中（原始失败栈中的本机测试文件路径只存在于本地临时运行输出，提取不含路径的断言消息后临时日志全部删除，不进提交）。测试只用相对合成路径（`/synthetic/...`、`/api/...`）与 `harness.invalid`。
- **进程、端口、缓存与临时资源清理**：未启动浏览器、daemon、HTTP listener 或真实子进程；Node `--test` 测试子进程在数秒内自然退出（假时钟无真实句柄，dispose 释放全部挂起 deferred 与定时器）。验证后无残留 node/`*.test` 进程；本任务自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 与临时 TAP/日志均在提交前删除。

### T06/T07 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T06+T07；基线 `79c1b5a`（T05 提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现与验证，未新建其他 worktree；全部 `go test` 用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`，未使用生产配置根或真实认证文件。
- **实际修改文件**：新增 `internal/framework/lifecycle.go`、`lifecycle_test.go`、`lifecycle_arbitration_test.go`；修改 `internal/store/state.go`（`ManagedInstance` 增加 `termination_intent`、`recovery_unconfirmed` 两个 omitempty 字段）、`internal/framework/manager.go`（代际绑定、单一仲裁入口 `arbitrateStatus`/`arbitrateExit`/`arbitrateAux`/`enterStopping`/`finalizeTerminal`、短锁边界、注册前终态复核、ready timeout 用 `ri.generation`、轮询保存错误不吞、reconcile 不持 `stateMu` 跨 Reattach）、`internal/framework/methods.go`（Delete 仅在落盘成功后删代际；`ReconcileRunningOnStartup` 锁外 Reattach 且 stale 写入经仲裁）、`internal/framework/kind.go`（Stop 合同注释改为成功不重调、报错可重试）、`internal/framework/status.go`（修正“仅 stopped 可 Start”旧注释为 stopped/failed/exited 可 Start）；本文件（T06/T07 看板、状态行、§9 记录）。
- **实现摘要**：纯规则层 `CanStart/CanStop/IsTerminal/CanTransition/CanMarkRunning`、`ResolveStoppingExit`（user_stop/start_cancel→stopped、failure_teardown→failed）、`ResolveExitTarget`（非 stopping 活状态仅空 intent→exited，非空 intent 报错）、`FailureTarget`（未创建→failed、可能已创建→stopping+failure_teardown）、`ParseTerminationIntent` 严格三值校验；仲裁入口核对 ID/代际/当前状态/源状态，`MarkRunning` 只接受当前代际 starting→running，Publisher `SetPID/UpdateKindBlob` 代际隔离，终态事实关闭 `ri.done` 结束 ready 等待与 watcher，`runLifecycle` 只发布事件不调用会等待自身 `wg` 的 Stop，锁内禁止 cancel、信号、Kind.Stop、Spawn、HTTP、进程等待与 `wg.Wait()`。
- **执行的命令、退出码与关键结果**（最终冻结对象上由主集成者独立复核）：
  1. `go test -count=1 ./internal/framework -run '^TestLifecycle'` → 退出码 0（15 个 TestLifecycle 用例全 PASS，含仲裁/同状态 LastError 语义等新增测试）。
  2. `go test -count=1 ./internal/framework`（整包）→ 退出码 1：仅 `TestIssue167*` 预期 RED（T08–T14/T16–T19 尚未实现），非 `TestIssue167` 失败为 0。
  3. `go test -count=1 ./internal/framework ./internal/store -run '^(TestIssue167|TestStatus|TestManagedInstance|TestFileStore)'` → 退出码 1：framework 11 PASS / 22 FAIL、store 7 PASS / 2 FAIL，0 SKIP；22+2 个 FAIL 全部归属 T08（startOperation）/T09（stopOperation）/T10（failure teardown）/T16–T19（replacements），非本批缺陷。
  4. `go test -race -count=1 ./internal/framework -run '^TestIssue167'` → 退出码 1（同上预期 RED），10 PASS / 23 FAIL，`DATA RACE` 命中 0。
  5. `gofmt -l internal/framework internal/store` → 空；`git diff --check` → 退出码 0；`go vet ./internal/framework ./internal/store` → 退出码 0。
- **评审与返工归因**：双评审首轮均为 REQUEST_CHANGES；仲裁（kimi-cn/k3.1-pro）裁定 R1-01~R1-06、F1、F4 为 VALID 阻断，F3（T09 `TestIssue167ConcurrentStopJoinsSingleAttempt` 竞态性假绿）裁定为 T09 的 flaky-red/登记问题（本批不记绿，T09 落地后须以确定性会合证明 `Kind.Stop==1` 且所有调用者等待同一终态）、F8（`m.generations` 只增不减）交 T17、F5 台账由主集成者登记（本记录）、F6 死代码随批清理。修复轮后差量复审：评审1 APPROVE；评审2 差量复审提出 D1（`TestLifecycleReconcileReattachDoesNotHoldLocks` 因 watcher goroutine 未收尾而间歇性 TempDir cleanup 失败）与 D2（reattach running 记录每 2s 重复被拒写入），修复后 `-count=100/300` 与 8 并发 worker 压测 0 失败，评审2 最终 APPROVE（残留 E1/E2 为 LOW nit，随后以同状态 LastError 语义与注释修正闭合并由主集成者独立复核）。
- **未验证事项 / 范围外发现**：T08 startOperation、T09 stopOperation/stopAttempt/retry、T10 failure teardown 与唯一落盘 retry owner、T11/T12 driver、T13 stopping daemon 恢复（`recovery_unconfirmed` 写入点）、T14 PTY 适配均未实现，对应 A0 合同仍为预期 RED；未运行真实 daemon/浏览器/真实子进程验收，`cmd.Start` 后 daemon 崩溃的 OS 残留窗口仍按 PLAN §2.5 标为未覆盖风险。
- **隐私与敏感信息检查**：对 8 个产品/测试文件、`TASK.md` diff 与 commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中，并以本机已知敏感串 `grep -F` 固定串复核 0 命中；测试仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 已全部删除；评审阶段遗留的 `.gocache/`（含 528MB 评审缓存）已在提交前整树删除；自有进程 0。

### T08–T10 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T08+T09+T10；基线 `b9b993a`（T06/T07 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现与验证；全部 `go test` 用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`，未使用生产配置根或真实认证文件。
- **实际修改文件**：新增 `internal/framework/operations.go`、`lifecycle_batch2_test.go`、`lifecycle_batch3_test.go`、`lifecycle_batch4_test.go`、`internal/app/issue167_stop409_test.go`；修改 `internal/framework/manager.go`（Start 拆 prepare → pre-commit persist → Spawn → 注册/complete、startOperation 注册提前到 Publisher 绑定前、ready 超时与 poll `StatusFailed` 进 failure teardown、自然退出按 generation 注销 running）、`internal/framework/methods.go`（Restart 拒绝 stopping）、`internal/framework/kind.go`（Stop 合同注释：成功后不再调用、返回错误允许同存活句柄重试）、`internal/app/app.go`（HTTP/MCP Start 改传 `context.Background()` 由 Manager 拥有操作 ctx；Stop 错误经 `writeStopError` 传播，`ErrStopInProgress` → 结构化 409 `{error,id,status}`）、`internal/app/issue167_instance_api_test.go`（stub stop gate 夹具扩展，未削弱任何 RED 合同）、`internal/framework/lifecycle_arbitration_test.go`（注册前终态与句柄注销语义适配，基线实现上仍 FAIL 的有效 A0 合同用例，未弱化）；本文件（T08–T10 看板、状态行、§9 记录）。
- **实现摘要**：startOperation（记录可见前注册、operation-owned ctx、幂等 complete/abortBeforeCommit、Spawn 后注册前复查取消、迟到句柄唯一回收、pre-commit 失败取消 context/关闭 done/唤醒 waiter/移除注册项）；stopOperation + 顺序化 stopAttempt（信号前先持久化 stopping+termination_intent、初始保存失败不发信号、并发加入同一 attempt、失败后 Retry 同一 owner 再次调用 Kind.Stop、整体 done 只在可信终态关闭、HTTP 有界等待超时返回结构化 409）；失败 teardown 与唯一落盘重试 owner（ready timeout/poll 失败进 stopping+failure_teardown、可能存活才回收后 failed、每代际一个 persistence retry owner、100ms→2s 有界退避、终态落盘失败由唯一 owner 自动重试不重复信号）。
- **执行的命令、退出码与关键结果**（最终冻结对象上由双评审独立复算）：
  1. `go test -count=1 ./internal/framework ./internal/app -run '^TestIssue167'` → 退出码 1（预期）：54 PASS / 11 FAIL，11 条全部为 T16–T19（framework 7：Restart/replacements/crash-recovery；app 4：Snapshot/Conflict/EntryMatrix/AliasRecovery）；T08/T09/T10 本批合同全部转绿（基线 12 PASS/26 FAIL → 54 PASS/11 FAIL，15 条由 RED 转 GREEN，另 39 条本批新增/强化用例全绿）。
  2. `go test -race -count=1 ./internal/framework -run '^TestIssue167'` → 退出码 1 仅 7 条 T16/T17 预期 RED，`DATA RACE` 命中 0；`TestIssue167.*(Stop|Attempt|Retry|Publisher|Timeout|Failure|Exit|Persistence|Reap)` 同样 0 DATA RACE。
  3. `go test -count=1 ./internal/framework ./internal/app`（整包）→ 恰好 11 条约定 RED、非 `TestIssue167` 失败 0；`go test -count=40 -run '^TestManager_EndOffset' ./internal/framework` → exit 0；`go test -count=1 -run '^TestTeardownRefusalKeepsScopeState$' ./internal/app` → exit 0。
  4. `gofmt -l internal/framework internal/app` → 空；`git diff --check` → 退出码 0；`go vet` 干净。
- **评审与返工归因**：双评审首轮均为 REQUEST_CHANGES（评审1 R1–R10、评审2 F1–F11，含变异测试）；仲裁（kimi-cn/k3.1-pro，独立探针复现）裁定 R1–R10 全部 VALID、本批阻断，F1–F7 必须补测试，方向正确不升级。随后经历四轮差量修复与复审：第一轮修复 R1–R10 与 F1–F7 补测（终态落盘失败接入 persistence retry owner）；第二轮修复 D-R1（可见性为准先持久化再 cancel）、D-R2（lookupStop 只查一次）、D-R8（finishOnce 防二次 close panic）、D-R9（终态退出按 generation 注销）与 R8-P3（job 列表合并）；第三轮修复 R2-P3-A（最新优先执行 + 幂等补写 ExitCode）、R2-P3-B（owner 退出与追加同一同步协议）、R2-D-R9（去除 startOperation veto）；第四轮修复 R3-P3-A（反转算法双下标交换）与最终轮 F1（close(att.done) 前 join watcher）、F2/F3（顺序与 generation 守卫的钉住测试）。双评审最终均为 APPROVE；残留 INFO：`stopWaitBound`（1s）短于 driver 宽限（5s）的关系留给 T11/T12 合同，`manager.go` 中 `m.running` 注册与 `wg.Add(1)` 间极窄窗口属基线既有平价项。
- **未验证事项 / 范围外发现**：T11 dsh-web 与 T12 opencode-web driver 接入（启动上下文、有界 Stop、退出事实、helper-process PID/进程树证明）、T13 daemon stopping 恢复（`recovery_unconfirmed` 写入点）、T14 PTY 适配均未实现；T16–T19 replacements/Snapshot/410-409 全矩阵未实现，11 条 A0 合同继续预期 RED；未运行真实 daemon/浏览器/真实子进程验收，`cmd.Start` 后 daemon 崩溃的 OS 残留窗口仍按 PLAN §2.5 标为未覆盖风险。
- **隐私与敏感信息检查**：对全部产品/测试文件、`TASK.md` diff 与 commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中，并以本机已知敏感串 `grep -F` 固定串复核 0 命中；测试仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 与评审阶段的 ignored 证据目录已全部删除；自有进程 0。

### T11–T14 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T11+T12+T13+T14；基线 `36504a9`（T08–T10 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现与验证；全部 `go test` 用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`，未使用生产配置根或真实认证文件。
- **实际修改文件**：新增 `internal/instance/dsh_web/issue167_driver_test.go`、`issue167_rev_test.go`、`issue167_r2_test.go`、`internal/instance/opencode_web/issue167_driver_test.go`、`issue167_rev_test.go`、`issue167_r2_test.go`、`internal/instance/pty/issue167_rev_test.go`、`issue167_r2_test.go`、`internal/app/issue167_instanceview_test.go`；修改 `internal/instance/dsh_web/driver.go`、`proxy.go`（最小扩大已仲裁批准：closeFn 返回真实错误）、`internal/instance/opencode_web/driver.go`、`internal/instance/pty/driver.go`、`internal/framework/methods.go`（ReconcileRunningOnStartup 纳入 stopping 并在 mutation 内按当前 intent 重算）、`internal/framework/manager.go`、`internal/framework/manager_unhealthy_test.go`（T13 intent 矩阵与冲突注入）、`internal/app/app.go`（仅 instanceView：termination_intent/recovery_unconfirmed 输出、exited 恒输出 exit_code 含 0——该窄提前接入经仲裁裁定可接受保留，不代表 T19 已完成）；本文件（T11–T14 看板、状态行、§9 记录）。
- **实现摘要**：两个 Web driver 的启动阻塞步骤（preStart、版本探测、verifyOverlay/dump-config）响应传入 ctx 并保留原有超时；Stop 可重入、重复信号安全，返回 SIGTERM/SIGKILL/reap/proxy close 的真实错误（`errors.Join` 汇合），SIGKILL 后有界等待；wait 统一为 `cmd.Wait → 记录 reap/exit code/reapErr → close(h.exited) → Publisher 报告`，退出事实缓存并由 SetPublishers/Status 恰好一次补报；proxy 关闭拆为 closeStarted/closeFinished + starterInFlight 登记临界区仲裁；markProxyDead 只更新 blob 并报告 MarkFailed，不再自行发信号；PTY 最小适配（preStart ctx 化、Stop 有界、publisher atomic、wait 报告退出码）。T13：stopping 按 intent 收敛（user_stop/start_cancel→stopped、failure_teardown→failed），缺失/损坏 intent 保守 stopped 且不猜 last_error，stale 四态收敛记录 `recovery_unconfirmed=true` 并附固定诊断，正常同 daemon 终态清除该标记。
- **执行的命令、退出码与关键结果**（最终冻结对象上由双评审独立复算）：
  1. `go test -count=1 ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` → 三包均 exit 0；`go test -race -count=1 ./internal/instance/dsh_web -run 'Issue167|Stop|Spawn|Wait'` 与 opencode_web 同款、pty 整包 `-race` → 均 exit 0，0 DATA RACE。
  2. `go test -count=1 ./internal/framework ./internal/app -run 'Issue167|Reconcile'` → exit 1，仅 11 条 T16–T19 预期 RED（framework 7 + app 4）。
  3. 六包整包 `go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` → 失败集合恰为 13 条 T16–T19 合同（framework 7、store 2、app 4），无其他失败。
  4. `gofmt -l` 空；`git diff --check` 退出码 0；`go vet` 干净。
- **评审与返工归因**：双评审首轮均为 REQUEST_CHANGES（评审1 REV1-F01~F07、评审2 F-01~F-07，含变异测试）；仲裁（kimi-cn/k3.1-pro，独立探针复现）裁定 REV1-F01~F07 全部 VALID、评审2 F-01/F-02/F-03/F-05/F-06 VALID，批准最小扩大至 `dsh_web/proxy.go`，F-04（exited=0 提前）INVALID 驳回保留。随后经历七轮差量修复与复审：第一轮修复退出事实缓存与恰好一次补报、h.exited 顺序、proxy 交接、reconcile mutation 内重算 intent、错误汇合、markProxyDead 去信号与 driver 级测试补齐；第二轮修复 proxy closeStarted/closeFinished 与 starter 登记临界区、进程树证据、PTY Stop 契约与信号探测语义；第三轮修复 close/starter 临界区仲裁与非空后代集合证据；第四轮修复 PTY signalGroup 的 ESRCH 兜底与 hermetic cleanup；第五轮修复信号投递判定的有界缺席等待（独立 shell/marker）；双评审最终均为 APPROVE。剩余已知残余：`p.Signal` 自身失败返回真实错误的非特权构造限制（R5-04，记录为已知残余）；T18 合同 `TestIssue167APIConflictAndReplacedErrorJSON` 偶发通过的间歇假绿（Phase B 范围外，不掩盖）。
- **未验证事项 / 范围外发现**：T15（Phase A 集成门禁与 ARCHITECTURE/API 同步）未做；T16–T19 replacements/Snapshot/410-409 全入口矩阵/Web info 就绪门未实现，13 条 A0 合同继续预期 RED；未运行真实 daemon/浏览器端到端流程，`cmd.Start` 后 daemon 崩溃的 OS 残留窗口仍按 PLAN §2.5 标为未覆盖风险；真实 dsh/opencode 二进制与 npx 模式真实进程组回收未验证。
- **隐私与敏感信息检查**：对全部产品/测试文件、`TASK.md` diff 与 commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中，并以本机已知敏感串 `grep -F` 固定串复核 0 命中；测试仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 与评审阶段的 ignored 证据目录已全部删除；自有进程 0；真实认证文件元数据前后一致（`auth.json` mtime 2026-11-09 18:11:33、大小 54 字节，`auth/` 目录不存在，未读内容）。

### T15 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T15；基线 `be8b0eb`（T11–T14 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 内由主集成者执行集成门禁并同步主文档，未新建其他 worktree；全部 `go test` 用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`，未使用生产配置根或真实认证文件。
- **实际修改文件**：`docs/ARCHITECTURE.md`（新增“Managed lifecycle arbitration and teardown (Issue #167 Phase A)”节、修正启动恢复描述为 `starting`/`running`/`unhealthy`/`stopping` 四态收敛并附 `recovery_unconfirmed` 诊断、补充生命周期字段说明）、`docs/API.md`（补充 `termination_intent`、`recovery_unconfirmed`、`exited` 恒含 `exit_code` 含 0、Stop/Restart 前置状态与有界等待/后台进行语义、`409 stop_in_progress`、Kind Stop 合同；如实注明列表与 version 尚非原子快照、Restart 非法状态当前仍为 400，未虚构全入口 409/410 或 replacements）、本文件（T15 看板、状态行、§9 记录）。产品文件零改动；`docs/PRD.md` 与 `CHANGELOG.md` 按阶段归属未动（Phase C/D）。
- **集成门禁审查**：对照 PLAN §10 第 1–4、10 条逐项核实 T06–T14 实际 diff：全部状态写入经代际仲裁（ready/Publisher/健康轮询/进程 wait/timeout/Stop/reconcile），锁不跨等待（claim/代际检查/所有权提交/注册表变更），Start/Stop/失败路径各只有一个 owner（startOperation、stopOperation、唯一 persistence retry owner），ready 超时与健康阈值未放宽，`cmd.Start` 后 daemon 崩溃残留窗口始终标为未覆盖风险，无无关 PTY/认证/Portal 改动；`exited` 的 `exit_code` 含 0 已接入 API 表示（T19 的全矩阵仍未完成）。
- **执行的命令、退出码与关键结果**（隔离环境，主集成者独立复核）：
  1. `go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` → 退出码 1（预期）：失败集合恰为 13 条 T16–T19 合同（framework 7：Restart/replacements/crash-recovery；store 2：replacements round-trip/旧 JSON 降级；app 4：单快照/Conflict 与 Replaced 错误 JSON/入口矩阵/alias 目标恢复），无其他失败。
  2. `go test -race -count=1 ./internal/framework -run '^TestIssue167'` → 退出码 1 仅上述 7 条 T16/T17 预期 RED，`DATA RACE` 命中 0。
  3. `git diff --check` → 退出码 0。
- **完成证据与未验证项**：命令真实执行且失败集合已逐条归因到 T16–T19；T03 的 Phase A 合同用例（T06–T14 承接部分）已全部转绿；文档与代码一致（写入前对照 `lifecycle.go`、`manager.go`、`operations.go`、`methods.go`、`kind.go`、`app.go` 及三个实际 driver 核对口径）。未验证：T16–T19 的 replacements/Snapshot/409-410 全入口矩阵与 Web info 就绪门、Phase C 前端能力、Phase D 真实 daemon/浏览器/真实 dsh/opencode/npx 进程组验收；`cmd.Start` 后 daemon 崩溃残留窗口始终未覆盖。
- **隐私与敏感信息检查**：对两份文档与 `TASK.md` diff、commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中；测试与文档仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 已全部删除；自有进程 0。

### T16–T17 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T16+T17；基线 `126c3a5`（T15 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现与验证；全部 `go test` 用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`，未使用生产配置根或真实认证文件。
- **实际修改文件**：新增 `internal/framework/operations.go` 的 `InstanceReplacedError`/`ErrInstanceReplaced` 与 `lockInstance`/`replacementFor`/`replacedErrorFor`、Stop 的 replacement 判定、Start 拆出的共享 `spawnCommitted`；修改 `internal/store/state.go`（`Replacements map[string]string`（`json:"replacements,omitempty"`）、`LookupReplacement` 单跳查询、`ApplyReplacement` 单跳改写、`RemoveReplacementsFor` 删除回收、`ReplaceTabOrderID` 原位替换）、`internal/framework/methods.go`（新 Restart：claim → 一次 `SaveWithVersion` 原子移除 old、加入带 `restarted_from` 的 new starting、单跳改写 alias、原位替换 tab_order；提交失败 `abortBeforeCommit` 零 Spawn；提交后 `release()` 才 `spawnCommitted`；Delete 围 per-ID 锁并在 alias 时返回 replaced 错误、删除时 `RemoveReplacementsFor` 回收；`restartConfig`/`restartSpawnTagID`）、`internal/framework/manager.go`；`internal/app/app.go`（`handleInstanceRestart` 对 `RestartCommittedError` 恰好一次 `scopeDropHook(oldID)`）；测试 `internal/framework/issue167_restart_test.go`、`issue167_lifecycle_fixture_test.go`（`issue167CloneState` 深拷贝 Replacements、fake kind 记录 `SpawnParams` 快照）、`internal/app/scope_reset_test.go`、`internal/store/state_test.go`；本文件（T16/T17 看板、状态行、§9 记录）。
- **实现摘要**：`instances` 永远只含当前可管理实例，alias 不生成实例行/状态/stats/tab_order 或可 Spawn/Stop/Delete 的伪记录；替换时把所有指向 old current ID 的 alias 与 oldID 本身直接改写到 newID，查询最多一跳；新实例保留 `restarted_from=<immediateOldID>`，`restarted_to` 不再承担查询索引；Restart 只接受当前可见 stopped/failed/exited，old alias 请求返回 typed `*InstanceReplacedError`，真正未知 ID 返回 `ErrInstanceNotFound`；复用 old 的完整启动配置（Command/Env/Cwd，tag 重新解析）；old kind ResourceCleaner/scope 只在替换路径清理一次，new 不继承 old scope；`handleInstances` 二次 Load 问题按批界留给 T18，未在本批顺手改。
- **执行的命令、退出码与关键结果**（最终冻结对象上由双评审独立复算）：
  1. `go test -count=1 ./internal/store ./internal/framework -run 'Issue167|Reorder|Delete'` → 退出码 0（store 3 PASS、framework 63 PASS）。
  2. `go test -count=1 ./internal/framework ./internal/app -run '^TestIssue167.*(Restart|Replace|PreCommit|Spawn|Delete|Stop)'` → framework 全过；app 仅 2 条 T18 预期 RED（`TestIssue167APISingleSnapshotConsistencyAndReplacements`、`TestIssue167APIConflictAndReplacedErrorJSON`）。
  3. `go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Restart|Replace|Delete|Stop)'` → 退出码 0，`DATA RACE` 命中 0。
  4. `go test -count=1 ./internal/framework ./internal/store` → 退出码 0（117 PASS）。
  5. `go test -count=1 ./internal/app -run '^(TestHandleInstanceRestartClearsOldIdOnly|TestTeardownRefusalKeepsScopeState)$'` → 退出码 0（含新增 `TestHandleInstanceRestartPostCommitSpawnFailureDropsOldScopeOnly`）。
- **评审与返工归因**：双评审首轮均为 REQUEST_CHANGES；仲裁（kimi-cn/k3.1-pro，独立探针复现）裁定 R1（Stop 初始 claim 未用 opLocks，旧 startOperation 截获）、R2（已提交替换的 Spawn 失败时应用层 old scope 不回收）、R3（提交失败时锁内 cancel）与 F-01~F-05（测试缺口）全部 VALID，F-06（非法状态错误不携带 status、提交不做版本冲突重试）驳回归 T18。修复轮后差量复审：评审1 APPROVE；评审2 APPROVE 但指出 3 处锁边界/拷贝不变量仍无测试钉住（REV2-01/02/03），补强轮后主线程独立复核通过（`TestIssue167RestartCommitFailureReleasesLockBeforeAbort`、`TestIssue167StopDoesNotHoldInstanceLockAcrossStartWait`、`TestStateApplyReplacementDoesNotMutateOriginalMap` 均 PASS），双评审最终均为 APPROVE。
- **未验证事项 / 范围外发现**：T18（`Manager.Snapshot`、409/410 全入口矩阵、Web info 就绪门属 T19）未实现，13 条 A0 合同继续预期 RED；`handleInstances` 二次 Load 混合代际问题留给 T18；`cmd.Start` 后 daemon 崩溃残留窗口仍按 PLAN §2.5 标为未覆盖风险；replacements 随历史 ID 线性增长且无固定上限的代价按 PLAN 接受。
- **隐私与敏感信息检查**：对全部产品/测试文件、`TASK.md` diff 与 commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中，并以本机已知敏感串 `grep -F` 固定串复核 0 命中；测试仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 已全部删除；自有进程 0。

### T18–T19 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T18+T19；基线 `5380b04`（T16/T17 原子提交后的分支 `plan/issue167-web-ui-lifecycle`）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现与验证；全部 `go test` 用任务自有隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`，未使用生产配置根或真实认证文件。
- **实际修改文件**：新增 `internal/app/issue167_webinfo_matrix_test.go`、`internal/framework/issue167_snapshot_test.go`；修改 `internal/framework/manager.go`（`Manager.Snapshot()` 单次 `Store.Load` 返回 instances/replacements/version；`Manager.Resolve` alias resolver）、`internal/framework/methods.go`（Restart 非法态 typed 错误；Delete unknown→`ErrInstanceNotFound`、非终态→typed 冲突）、`internal/app/app.go`（Snapshot 列表、410/409/resolve 映射辅助、五处 handler 改 Resolve、双 info 就绪门、MCP delete 分类）、`internal/app/scope_reset_test.go`（Delete/Restart running 期望 400→409）；本文件（T18/T19 看板、状态行、§9 记录）。
- **实现摘要**：`GET /api/instances` 只使用快照，始终返回 `replacements` 对象（无条目为 `{}`）和同一 version，删除 List 后再次 Load 的混合代际逻辑；HTTP 410 body 精确为 `error=instance_replaced/id/new_id`，409 body 至少为 `error=invalid_instance_state/id/status`；Start/Restart/Stop/Delete 按七态前置条件执行或 409；old alias 一律 410，不自动以 old ID 发起新操作；未知 ID 保持既有 not-found（Delete 未知 ID 由历史幂等 200 统一为 404，偏差已登记 PLAN）；dsh/opencode info、scope、launch/install 通过同一 resolver 返回 410，不返回旧地址；PTY input/log/WS/SSE 流入口保持原合同（`Get()` 未被全局改为 410）。Web info 就绪门：starting 不就绪；running 仅当前地址/端口完整可导航时返回 `iframe_src` 和 kind 所需端口字段；unhealthy 保留当前地址；stopping/stopped/failed/exited 的可导航字段按 kind 置空；`instanceView` 在 `status=exited` 时无条件写 `exit_code`，包括 0。
- **执行的命令、退出码与关键结果**（最终冻结对象上由双评审独立复算）：
  1. `go test -count=1 ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'` → 退出码 0（97 PASS / 0 FAIL / 0 SKIP），T04 四条 app 合同全部转绿。
  2. `go test -count=1 ./internal/app -run 'Issue167|OpencodeInfo|DshInfo|InstanceView'` → 退出码 0（26 PASS / 0 FAIL / 0 SKIP），七态 × 两 kind 矩阵、running 地址不完整、failed missing_dsh 保留、alias 410、exited 0/非 0、远程无 main lease 空 src 均通过。
  3. `go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` → 退出码 0（735 PASS / 0 FAIL / 6 SKIP，6 个 SKIP 均为既有无关用例）。
  4. `go test -race -count=1 ./internal/framework ./internal/store ./internal/app -run '^TestIssue167'` → 退出码 0，`DATA RACE` 命中 0。
  5. `go test -count=1 ./internal/cli` → 退出码 0。
- **评审与返工归因**：双评审首轮均为 REQUEST_CHANGES（评审1 R1（Delete 双锁泄漏，阻断）、R2（清理先于校验/提交）、R3（Stop 未落实七态前置条件）、R4（T19 测试环境依赖与 API 证据缺口）；评审2 REV2-01（Delete 锁泄漏，CRITICAL）、REV2-02（Delete 侧 scope 覆盖缺口）、REV2-03/04/05（文案、字符串分类、未知 ID 行为变化））；仲裁（kimi-cn/k3.1-pro，独立探针复现）裁定 R1、R2、R3、R4、REV2-02、REV2-03、REV2-04、REV2-05 全部 VALID，REV2-06 为主集成者台账项。修复轮后差量复审：评审1 APPROVE；评审2 APPROVE 但指出 R3 的框架层 typed 409 击穿 7 条既有合同并引入 joiner 抖动，仲裁第二轮裁定改用门层 (a)（Manager.Stop 恢复幂等 nil，HTTP/MCP 门层在调用前读取当前状态并自行返回 409），经第二轮差量修复与复审后双评审最终均为 APPROVE。
- **未验证事项 / 范围外发现**：T20（Phase B 集成门禁与 ARCHITECTURE/API 同步）尚未完成，文档仍描述旧的双向 tombstone；`handleInstanceStats`/MCP `instance_list` 仍用 `List()`（仅 instances，天然无 alias）；`unhealthy` 且地址不完整时的输出形态计划未细化；真实 daemon/浏览器、真实 dsh/opencode/PTY 进程组行为未验证；`cmd.Start` 后 daemon 崩溃的 OS 残留窗口仍按 PLAN §2.5 标为未覆盖风险。
- **隐私与敏感信息检查**：对全部产品/测试文件、`TASK.md` diff 与 commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中，并以本机已知敏感串 `grep -F` 固定串复核 0 命中；测试仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 已全部删除；自有进程 0。

### T20 执行记录（2026-12-24）

- **任务 ID / 基线 / worktree**：T20；基线 `5380b04` + Batch2（T18/T19）未提交改动；主集成者执行集成门禁，docs 角色（`kimi-cn/k3.1-pro`）同步主文档。
- **实际修改文件**：`docs/ARCHITECTURE.md`（写入 replacements 独立模型、单跳直达、线性增长代价、`tab_order` 原位替换、删除回收、降级边界、Spawn 前原子 Restart、单快照、Web info 就绪门及 `exited=0`；保留 Phase C 与崩溃窗口边界）、`docs/API.md`（更新 List/Stop/Restart/Delete、409/410、全入口矩阵、`restarted_from`/`restarted_to` 新边界、Web info 空值和退出码；修正 opencode 实际路由为 `/api/instances/opencode?id=<id>`，删除旧 503 口径，写明七态空字段、running 地址完整性、unhealthy 与 `missing_dsh` 规则；如实记录 Stop 门层 409、`Manager.Stop` 幂等 nil、Delete 未知 ID 历史 200→本批 404）、`docs/plans/fix-issue167/PLAN.md`（仅追加 Delete 未知 ID 的实际偏差记录，未回溯改写历史事实）、本文件（T20 看板、状态行、§9 记录）。产品文件零改动。
- **集成门禁审查**：对照 PLAN §10 第 5–6 条逐项核实 T16–T19 实际 diff：Spawn 前原子提交、操作串行化、startOperation 清理和删除回收均有直接测试；连续 Restart、Restart/Delete/Stop、提交/Spawn 失败、daemon 恢复、旧版本读取、单快照和全入口矩阵无遗漏；文档与实现一致（写入前对照 `state.go`、`manager.go`、`methods.go`、`app.go`、`cli.go` 核对口径）。
- **执行的命令、退出码与关键结果**（隔离环境，主集成者独立复核）：
  1. `go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` → 退出码 0（六包全绿）。
  2. `go test -race -count=1 ./internal/framework -run '^TestIssue167.*(Restart|Replace|Stop|Delete|Snapshot)'` → 退出码 0，`DATA RACE` 命中 0。
  3. `git diff --check` → 退出码 0。
- **完成证据与未验证项**：所有命令真实全绿；T04 后端合同无预期 RED；主文档与实现一致。未验证：真实跨标签/浏览器接续仍留 Phase C/D，不提前宣称；`cmd.Start` 后 daemon 崩溃残留窗口始终未覆盖。
- **隐私与敏感信息检查**：对两份文档与 `TASK.md` diff、commit message 逐文件扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码、私钥、私网/VPN/Tailscale IP、本机主机名/账户名、含用户名的绝对路径、邮箱/手机号、真实会话/PTY/浏览器 URL 证据，均为 0 命中；测试与文档仅用合成 ID 与合成路径，不读真实认证文件。
- **进程、端口、缓存与临时资源清理**：全程未启动 daemon、浏览器、listener 或长期进程；验证用自建 `GOCACHE`/`TMPDIR`/隔离 `HOME`/`XDG_CONFIG_HOME` 已全部删除；自有进程 0。

### Phase C 执行记录（T21–T25，2026-12-24）

- **基线 / worktree**：基线 `6e75efa`（Phase B 已提交）；在当前专用 worktree `issue167-web-ui-lifecycle` 内串行实现（T21→T22→T23→T24，含切片回归修复与 seq 补强），随后 T25 文档同步。未新建 worktree，未启动浏览器或 daemon（Phase C 门禁为 Node/Go UI 测试；真实浏览器/沙盒 daemon 属 Phase D/T26–T29）。
- **实际修改文件（21 个）**：`internal/ui/static/index.html`、`internal/ui/static/kinds/{dsh_web,opencode_web}.js`；`internal/ui/testdata/{sidebar_default_worktree,sidebar_wt_rename,terminal_status,web_status_sync,web_lifecycle}.test.mjs`、`internal/ui/{ui_test,web_lifecycle_test}.go`；C3 差量：`internal/store/state.go`（新增 `stop_attempt_failed`）、`internal/framework/{operations,manager,methods}.go`、`internal/framework/issue167_stop_attempt_failed_test.go`（新增）、`internal/app/app.go`、`internal/app/issue167_instanceview_test.go`、`internal/store/state_test.go`；文档：`docs/{PRD,ARCHITECTURE,API}.md`。无后端驱动、PTY、Portal、认证改动。
- **实现摘要**：T21 单一 `lifecyclePresentation` 七态映射驱动 tab/面板/按钮完整重绘；T22 refresh 同快照 replacements 先接续 + `lastKnownByID`/`replacementRetry`（seq 保护）；T23 统一 operation helper + `pendingAction`/`createPending`；T24 iframe `navigationGeneration`/`frameState` + 全量 Web 终态对账、删除独立 60 秒启动失败结论；C3 `stop_attempt_failed` 持久化标志驱动 Retry Stop（`recordStopFailure`/`parkExitPersistFailure` 置真，`enterStoppingOnce`/终态/恢复清除，retry attempt 信号前清除）。
- **验证**：独立 tester（隔离沙盒）PASS：`node --test web_lifecycle.test.mjs` 32 pass/0 fail/0 skip（修复轮后 26 合同 + 6 自检）、其余四套 60/0/0、`go test -count=1 ./internal/ui` exit 0。主线程最终门禁：`go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/ui ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` 七包 exit 0；Node 生命周期 32/0/0、回归四套 60/0/0；`git diff --check` exit 0。
- **评审**：双评审首轮评审1 REQUEST_CHANGES（C1–C5）、评审2 APPROVE；仲裁 7 项全部 VALID、方向 SOUND。修复轮 1–3 后 delta 复审双 APPROVE（D1/D2/R2-01/R2-02/R3-01 已闭合，评审2 以定点变异证实断言承重）。未做五轮方向检查（未达 5 轮）。
- **未验证**：真实浏览器、沙盒 daemon、约 20 秒慢启动、OS PID/端口/进程树、明暗主题与窄屏实测——全部留 Phase D（T26–T29）；`cmd.Start` 后 daemon 崩溃的 OS 残留窗口仍为 PLAN §2.5 未覆盖风险。
- **清理**：各轮自建 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME` 缓存已删除，仅保留 `/var/tmp/issue167-*` evidence 日志；自有进程 0，未触碰生产 daemon 与真实认证文件。

# Issue #150 工程任务清单

> **配套计划**：[PLAN.md](PLAN.md)  
> **日期**：2026-12-16  
> **实现日期**：2026-12-17  
> **状态**：T01–T07 完成（自动验证、双评审与 owner 真机验收；实现提交 `505cf7d`、`f97c894`）；PR [#169](https://github.com/linletian/myworktree/pull/169) 已开往 `develop`（含评审返工 `c7e0aca`）；issue 待合并关闭  
> **目标**：把“TTY 断线置灰、禁止输入、不排队，READY 后恢复”拆成可独立派发、独立验证的窄任务

## 0. 执行规则

### 0.1 看板

| ID | 任务 | 优先级 | 依赖 | 建议执行者 | 状态 |
|---|---|---:|---|---|---|
| T01 | 建立旧行为失败证据与新契约测试 | P0 | 无 | 前端测试工程师/agent | 完成 |
| T02 | 实现共享输入可用判定与局部阻塞层 | P0 | T01 | 前端工程师/agent | 完成 |
| T03 | 双工厂硬门禁、未发送输入与 IME 状态清理 | P0 | T02 | 前端工程师/agent | 完成 |
| T04 | 核对恢复顺序、焦点与实例边界 | P0 | T03 | 前端工程师/agent | 完成 |
| T05 | 相关回归、实际 diff 评审与返工归因 | 门禁 | T04 | 主集成者 | 完成 |
| T06 | 独立沙盒真机验收 | 门禁 | T05 | owner + 主集成者 | 完成（owner 验收） |
| T07 | 隐私检查、交付与完成登记 | 门禁 | T05；真机项按 PLAN 边界 | 主集成者 | 完成 |

任务按依赖串行执行。T01 允许测试在旧实现上失败；T02 完成时 T01 的输入门禁用例仍可持续失败，直到 T03 接通，不能把中间状态写成全部通过。

### 0.2 工作区与提交

- 所有任务默认在同一个 `fix/fix-issue150` 工作区串行执行；不允许多个 agent 并发改同一文件。
- 派发任务时必须同时提供 PLAN、本任务卡、当前基线 commit、允许文件和禁止事项。
- 子任务不得自行扩大范围；发现其他缺陷只记录，不顺手修复。
- 任务不等于 commit。T02–T04 共同构成一个完整用户行为；若用户要求提交，建议在 T05 审核后形成一个原子产品提交，而不是分别交付“只置灰”或“只禁输入”的半成品。
- 未经用户要求不得 commit、amend、rebase 或改写历史。
- 主集成者负责实际 diff 评审、测试证据核实、本文件状态登记与返工决定；执行者报告本身不是证据。

### 0.3 全局禁止事项

所有执行者均不得：

- 新增离线输入队列、恢复后重放、输入 ACK 或服务端去重；
- 修改 Go 产品代码、WS/SSE 协议、PTY ring/replay、压缩、resize、heartbeat 阈值或 backoff；
- 修改 vendored xterm、`focusTerminalIfPossible()` 内部规则、`windowHasFocus` 或冻结的 iPadOS 视口/键盘避让；断线时既有 blur、helper disabled 和 IME 待发送状态复位只按 T03/T04 的明确授权执行；
- 改变全屏认证遮罩、Transport 位置/层级、实例停止界面或 Web UI renderer；
- 新增依赖、通用状态机、通用 overlay 框架或默认开启的诊断；
- 为取得通过而删除负向用例、放宽断言、无条件重跑或把未执行写成 PASS；
- 读取或输出真实终端内容、token、私网地址、主机名、账户名；不得设置、清除、生成或轮换认证 token；
- 启动生产替代服务、额外线程/浏览器或无关长期进程。

### 0.4 通用交接格式

```text
任务 ID：
基线 / 工作区：
实际修改文件：
实现或测试摘要：
执行的命令、退出码与关键结果：
逐项完成判据：
未验证事项 / 范围外发现：
隐私与敏感信息检查：
进程、端口和临时资源清理：
```

只有主集成者对照实际文件和输出核实后，才能把任务标为完成。

---

## T01 — 建立旧行为失败证据与新契约测试

- **优先级**：P0
- **依赖**：无
- **目标**：用现有真实源码切片 harness 证明旧实现不符合“不可用时不发送、不排队”的新契约，为后续修复提供可失败的测试。

### 允许修改

- `internal/ui/testdata/terminal_status.test.mjs`
- `internal/ui/testdata/quick_keys.test.mjs`
- `internal/ui/testdata/ios_ime_direct_input.test.mjs`

### 不做

- 不改产品代码、CSS、DOM 或 PLAN；
- 不新增 harness 框架，不启动浏览器或 daemon；
- 不修改既有用例来掩盖新行为与旧行为的冲突。若既有断言代表已被 owner 明确替换的“断线 HTTP 兜底”，应保留修复前失败证据后再更新，并注明决策来源。

### 执行步骤

- [x] 记录基线 commit 和干净工作区；确认两个现有 harness 分别执行真实 legacy `onData` 与 renderer `onData`。
- [x] 为两个工厂添加 running 实例、无可用 WS/SSE 的输入用例，目标断言为零 WS send、零 HTTP POST、零新增输入缓冲/timer。
- [x] 添加 half-open（READY + OPEN + stale）且 SSE 非 OPEN 的用例，目标断言为不写旧 socket、不走 HTTP。
- [x] 为 quick keys 添加 composition 中遇到不可用状态的用例，目标断言为不进入 `quickKeysQueue`，恢复后也不补发。
- [x] 给现有 IME harness 注入默认 true 的共享 `isTTYInputReady`，确保旧用例语义不变；新增 false 时 229 flush 的用例，目标断言为零 `term.input` 且模型 UNKNOWN。旧桥接会忽略该判定并继续发送，由此取得修复前失败证据。
- [x] 为“当前活动 PTY 断线有局部遮罩、READY 后消失”预留行为测试锚点；若旧代码缺少被测函数，记录为缺失能力，不以复制一套预期实现代替。
- [x] 在旧产品代码上运行最小 Node 测试并保存失败摘要；区分新测试失败与 harness 自身错误。

### 最小验证 / 预算

```sh
node --test internal/ui/testdata/terminal_status.test.mjs
node --test internal/ui/testdata/quick_keys.test.mjs
node --test internal/ui/testdata/ios_ime_direct_input.test.mjs
```

每个文件最多执行一轮；单文件失败后不得反复重跑该文件，可继续其他独立 suite 收集不同路径的失败证据。无浏览器预算。

### 完成证据

- 至少一个真实 legacy 用例和一个真实 renderer 用例能推翻旧的断线 HTTP 兜底；
- quick-keys 用例能识别“最终发送被挡住但 composition 队列仍积累”的差异；
- IME 用例在旧实现上确实发送、在新契约下必须拒绝且模型 UNKNOWN，证明注入判定真实参与而非 vacuous pass；
- 失败来自预期产品行为差异，不是语法错误、切片漂移或假 DOM 缺失；
- 产品文件零修改。

---

## T02 — 实现共享输入可用判定与局部阻塞层

- **优先级**：P0
- **依赖**：T01
- **目标**：建立唯一输入可用判定，并把当前活动 PTY 的不可用状态投影为 TTY 局部遮挡层；Transport 保持可见。

### 允许修改

- `internal/ui/static/index.html`
- `internal/ui/static/kinds/pty.js`（仅在现有统一 render 无法覆盖时，接 activate/deactivate 的必要遮罩同步；不得在本任务接输入门禁）
- `internal/ui/testdata/terminal_status.test.mjs`

### 不做

- 本任务不接双工厂硬门禁，留给 T03；不得因此宣称 issue 已完成；
- 不复用或改写全屏 `#connection-overlay`；
- 不改 Transport、iPadOS 避让、quick-keys 几何、焦点函数或重连算法；
- 不新增轮询、timer 或第二个传输状态机。

### 执行步骤

- [x] 按 PLAN §2.1 实现只读 `isTTYInputReady(session)`：`wsInputReady || sseInputReady`；WS READY + OPEN + fresh，或 SSE 确实 OPEN；不得读成“存在 socket/EventSource 即可用”。
- [x] SSE OPEN 只作为浏览器观察到的近似可用条件；onerror 后转为不可用，POST 失败保留现有可见错误。不得新增 named heartbeat、freshness 阈值或 Go 改动。
- [x] 以现有 window export 方式向 renderer 提供生产判定，并用测试钉住导出；不在 pty.js 复制另一套规则，读取不到生产判定时必须 fail closed。
- [x] 在 `#workspace` 内增加 PTY 专用阻塞层及最小样式，覆盖终端与终端控制区；阻塞层与既有 controls/Transport 同为 z-index 20，DOM 顺序固定为 controls → blocker → status-bar，blocker 自身 `pointer-events: auto`，从而盖住快捷控件而不盖住最后绘制的 Transport。
- [x] 使用与 #137/#143 认证失效遮罩一致的深色遮罩样式与英文文案；不给 `#app` / `#workspace` / Transport 祖先添加 filter 或 transform。
- [x] 实现 `syncTTYInputBlocker()`，只依据当前活动实例和共享判定写遮罩，不发送网络请求、不拨号、不调用 focus。
- [x] 覆盖新会话、activate/deactivate、实例切换、CONNECTING、HANDSHAKING、READY、onclose、stale teardown、SSE onopen/onerror、stopped 和 authExpired 的必要同步点；优先挂在现有统一入口。
- [x] 添加总函数真值表测试：WS READY + OPEN + fresh 时无论 SSE 状态都只走 WS；WS CONNECTING/HANDSHAKING/stale/CLOSED 与 SSE OPEN 的重叠态都允许 HTTP；只有 WS 不可用且 SSE 非 OPEN 时才显示遮罩。
- [x] 添加停止、认证失效、非 PTY 不显示本次遮罩的测试。
- [x] 添加实例切换测试：A 断线、B 健康时，激活 B 不显示 A 的遮罩，切回 A 后恢复 A 的阻塞状态。

### 最小验证 / 预算

```sh
node --test internal/ui/testdata/terminal_status.test.mjs
```

只运行该 suite；T03 尚未完成时，T01 的硬门禁用例允许保持预期失败，但 T02 新增的判定与遮罩用例必须全绿。无浏览器预算。

### 完成证据

- 共享判定对 WS/SSE 各状态有直接真值表测试；
- 遮罩是当前活动 PTY 的 DOM 投影，不是独立连接状态；
- controls、blocker、Transport 的 z-index 20 与 DOM 顺序有直接测试，指针拦截和 Transport 不被覆盖同时成立；
- 未修改 controls/Transport 的既有 CSS 或 fixed 包含块；
- 没有新增后台循环或协议变化。

---

## T03 — 双工厂硬门禁、未发送输入与 IME 状态清理

- **优先级**：P0
- **依赖**：T02
- **目标**：从代码上保证不可用状态零新输入、零离线缓冲，并取消断线前尚未发出的应用层防抖输入。

### 允许修改

- `internal/ui/static/index.html`
- `internal/ui/static/kinds/pty.js`
- `internal/ui/testdata/terminal_status.test.mjs`
- `internal/ui/testdata/quick_keys.test.mjs`
- `internal/ui/testdata/ios_ime_direct_input.test.mjs`
- `CHANGELOG.md`（只同步本任务实际新增测试造成的计数变化）

### 不做

- 不合并两个终端工厂，不重写 HTTP 输入通道；
- 不改正常 WS 输入、正常 SSE HTTP 输入、IME 差分算法或 quick-keys 布局；
- 不处理已经发出且无法召回的 WS/HTTP 网络请求；
- 不添加重连重放或发送确认。

### 执行步骤

- [x] 在两个 `onData` 工厂的任何 WS send、HTTP buffer/timer 之前调用同一 `isTTYInputReady(session)`；不可用时直接返回。
- [x] 按总函数执行发送选择：WS 可用时只走 WS；WS 不可用但 SSE OPEN 时只走 HTTP；两者皆不可用时直接丢弃。覆盖 WS CONNECTING/HANDSHAKING/stale 与 SSE OPEN 的重叠态。
- [x] 实现窄清理职责，取消并清空 legacy `termSendTimer` / `termInputBuffer` 与 renderer `_inputFlushTimer` / `_inputBuffer`。
- [x] 快捷按键在写入 `quickKeysQueue` 前检查可用性；进入不可用状态时清空既有待发送 queue。
- [x] 给 `iosImeSendPayload` 增加发送前共享判定，不可用时返回 false；验证 flush、composition reconcile 和删除 reconcile 的既有调用方都会因此把 `iosImeTermText` 置为 UNKNOWN。
- [x] 给 IME watermark 增加不可用守卫：被共同 onData 门禁拒绝的数据不得推进 `iosImeTermText`，模型保持 UNKNOWN。
- [x] 当前活动终端进入不可用状态时，按“硬门禁已生效 → term.blur() → helper textarea.disabled=true → 清理/复位”的固定顺序执行；后台实例不 blur，不操作其 DOM 焦点。
- [x] 复位 `iosImeFailsafeTimer`、`iosImeReconcileTimer`、pending、emissions、failsafe armed、composition prefix/base、composing/line-key 标志，并令模型 UNKNOWN；未保存 handle 的 keyup-defer 在稍后触发时必须因 pending 为空而退出。
- [x] 利用既有 blur 清空 textarea 的行为覆盖 xterm 已排队 composition；不得修改 vendored xterm。测试旧 composition 回调在 blur 后只能看到清空值，READY 后也不能补发阻塞期间的内容。
- [x] 每次进入不可用状态的清理必须幂等，不得发起 POST；可用状态恢复正常 IME 算法、750ms/0ms 时序和终端行模型规则。
- [x] 添加两个工厂在 WS 不可用且 SSE 非 OPEN 时零发送/零新缓冲的测试，以及 pending timer 取消后 READY 不补发的测试。
- [x] 添加 IME 229 pending、keyup-defer、failsafe、composition、watermark 和删除 reconcile 的阻断/模型一致性测试，并验证恢复后的第一次全新 IME 输入不携带旧状态。
- [x] 统计 terminal_status、quick_keys、ios_ime_direct_input 三个文件的实际顶层 `test(...)` 总数，同步 CHANGELOG 中每一处对应旧计数及 ios_ime suite 顶部的固定场景数注释；不改计数守护本身，不通过子测试隐藏新增场景。

### 最小验证 / 预算

```sh
node --test internal/ui/testdata/terminal_status.test.mjs
node --test internal/ui/testdata/quick_keys.test.mjs
node --test internal/ui/testdata/ios_ime_direct_input.test.mjs
```

每个文件一轮；失败先归因并只返工本任务。无浏览器预算。

### 完成证据

- T01 新增的双工厂失败用例全部转为通过；
- 遮罩存在与否不再决定输入是否被接受，直接调用 onData 也被阻断；
- 断线时无应用层待发送队列或 IME pending/composition 遗留，正常 SSE 输入未被误删；
- 所有被拒绝的 IME 发送都保持 UNKNOWN 模型，旧 timer 跨越 READY 也不会补发；
- CHANGELOG 的三个受影响 suite 计数与实际顶层测试数一致；
- 实际 diff 不含工厂合并、正常 IME 算法改写或协议修改。

---

## T04 — 核对恢复顺序、焦点与实例边界

- **优先级**：P0
- **依赖**：T03
- **目标**：证明 READY 后先解锁再进入既有焦点恢复，旧连接、后台实例和特殊界面不会误解锁。

### 允许修改

- `internal/ui/static/index.html`
- `internal/ui/testdata/terminal_status.test.mjs`

仅当实际测试发现本 issue 范围内的接线缺失时修改生产文件；若需要修改焦点函数内部或其他文件，停止并回到计划评审。

### 不做

- 不新增 pageshow/visibility 焦点策略，不调整 `windowHasFocus`；
- 不改变现有 focus guard 的通过/拒绝集合；
- 不处理 SSE 的新焦点策略；
- 不顺手修复测试发现的范围外旧问题。

### 执行步骤

- [x] 核对当前 WS `ready` 顺序：READY → helper textarea.disabled=false → 输入可用性/遮罩同步 → 既有 watchdog/resize 流程 → 既有 0ms focus 回调。
- [x] 如顺序不满足，只移动本 issue 新增同步/disabled 调用，不重排既有 resize/watchdog 语义。
- [x] 测试当前活动 socket READY 后 textarea 已启用、遮罩消失、输入恢复，随后现有 `focusTerminalIfPossible()` 仍被调用。
- [x] 测试旧 socket 的迟到 READY、非活动实例 READY 不启用当前 textarea、不解除当前实例阻塞、不抢焦点。
- [x] 测试断线顺序为硬门禁先生效 → 当前活动终端 blur → helper disabled → pending/IME 复位；后台实例不 blur、不操作 DOM 焦点。
- [x] 测试 stopped/failed/exited、authExpired 和非 PTY 激活不被本次遮罩覆盖。
- [x] 核对没有为焦点增加新 timer；既有 READY 的 0ms timer 仍是 WS 的唯一恢复焦点入口，SSE 不新增焦点策略。

### 最小验证 / 预算

```sh
node --test internal/ui/testdata/terminal_status.test.mjs
node --test internal/ui/testdata/focus_terminal_guard.test.mjs
```

前者验证恢复，后者只作既有焦点守卫回归。无浏览器预算。

### 完成证据

- READY 的 textarea 启用、解锁与既有焦点调用顺序有行为断言；
- 断线时 blur → disabled → IME 复位的顺序有行为断言，阻塞期间既有窗口 focus 不能重新启用输入；
- 旧 socket、后台实例、停止、认证和非 PTY 边界均有测试；
- `focus_terminal_guard` 在零修改的前提下通过；若未通过，不得自行改写其口径。

---

## T05 — 相关回归、实际 diff 评审与返工归因

- **优先级**：门禁
- **依赖**：T04
- **执行者**：主集成者
- **目标**：对相关行为做一次集成验证，确认产品改动完整且只承载 issue150 的一个行为变化。

### 允许修改

默认无产品修改。发现问题时记录并退回 T02、T03 或 T04；本任务不得由测试/评审者顺手修代码。

### 执行步骤

- [x] 审查实际 diff 和文件清单，确认只有 PLAN 批准的文件。
- [x] 检查遮罩与输入门禁同时存在，没有只交付视觉或只交付硬阻断。
- [x] 检查 WS/SSE 重叠态、双工厂、quick keys、IME 延迟状态、helper disabled、焦点、认证、停止和实例切换矩阵均有直接证据。
- [x] 核对三个受影响 Node suite 的顶层测试总数与 CHANGELOG 每一处对应计数；不得通过新增子测试、删除计数或修改守护来规避。
- [x] 执行相关 Node suite 和既有 Go wrapper，包括 `TestResponsiveLayerChangelogCounts` 与 `TestTerminalStatusChangelogCount`。
- [x] 检查没有新依赖、无关格式化、诊断开关、生产调试日志或协议变化。
- [x] 对失败项先归因；需要复跑时只复跑失败项，禁止无条件整组重跑。
- [x] 明确自动验证覆盖与真机尚未覆盖的边界。

### 验证命令 / 预算

```sh
node --test internal/ui/testdata/terminal_status.test.mjs
node --test internal/ui/testdata/quick_keys.test.mjs
node --test internal/ui/testdata/ios_ime_direct_input.test.mjs
node --test internal/ui/testdata/focus_terminal_guard.test.mjs
node --test internal/ui/testdata/connection_overlay_auth.test.mjs
node --test internal/ui/testdata/auth_revoke_teardown.test.mjs

go test ./internal/ui -run '^(TestTerminalStatusHandling|TestQuickKeysHandling|TestConnectionOverlayAuthHandling|TestAuthRevokeTeardown|TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount)$' -count=1
```

默认只跑上述相关集合，不跑全仓测试，不启动浏览器。若 T02–T04 已返工，只允许最终集成复跑这一轮。

### 完成证据

- 所有列出的命令有真实退出码和结果；
- 主集成者已逐文件审查实际 diff，而非只接受执行者摘要；
- 未验证项明确，范围外发现单独登记；
- 若用户要求提交，此时尚未夹带计划状态、其他 issue 或无关文档。

---

## T06 — 独立沙盒真机验收

> **实际结果（2026-12-17）**：**完成（owner 验收）** — owner 在独立沙盒真机测试中反馈三项问题（英文文案；遮罩可读性/认证遮罩风格；Transport 状态栏 warning/error 样式），均已修正；owner 在最终版本上测试完成并明确表示无其他意见。设备/OS/浏览器与逐项检查明细未补录。

- **优先级**：门禁
- **依赖**：T05
- **执行者**：owner + 主集成者
- **目标**：在原始问题所属的移动设备环境中验证强视觉反馈、输入闭锁和恢复，不用桌面模拟替代。

### 允许修改

默认只登记 PLAN/TASK 的真实验收结果。发现产品缺陷时退回对应实现任务，不在验收中热改生产实例或夹带修复。

### 沙盒约束

- 独立 worktree、独立二进制、固定独立端口，`-portal-port 0`；默认最多一个沙盒 daemon；
- 复用既有 token，不传 `-auth`，不执行 set-auth/clear-auth/regen，不让空 auth 文件触发隐式生成；
- 启动前与清理后分别记录 auth.json 的 mtime、长度和哈希，证明未改动，但不输出 token；
- token 不进 argv、日志、截图或证据；测试字符串使用无意义固定占位内容；
- 不使用生产 daemon、不启动额外 Headless Chrome，不让多个 agent 同时跑浏览器；
- 结束只清理本任务创建的进程树、端口、worktree 和缓存。

### 执行步骤

- [ ] 记录设备、OS、浏览器、沙盒基线和端口；证据公开前按仓库规则脱敏。
- [ ] 选择一种可重复且保留原实例的方式制造 1005；若重启方式销毁 PTY，停止该方法并更换，不把实例消失当验收。
- [ ] 断线后目视确认 TTY 工作区整体置灰、提示明确、Transport 可见且位置不变；活动终端完成 blur 且 helper textarea disabled，后台实例不被操作焦点。
- [ ] 在遮罩期间分别尝试键盘、快捷按键、中文 IME 直提交和 composition，使用固定测试字符串，确认不会形成待补发状态。
- [ ] 分别覆盖 229 pending 和 composition 中途断线；让旧延迟回调跨越 READY，确认旧内容不补发，恢复后的第一次新 IME 输入不误删、不错发。
- [ ] READY 后确认 textarea 已重新启用、遮罩消失，输入不同测试字符串并验证其到达 PTY；断线期间字符串不得出现。
- [ ] 核对既有焦点调用正常；若 iOS 不自动弹软键盘，记录平台边界，再点按终端验证输入恢复，不虚称系统自动弹起已验证。
- [ ] 验证切换健康实例、停止实例和 Paste 外部输入框焦点不回归。
- [ ] 清理进程、端口和临时资源，复核 auth.json 基线未变。

### 验证预算

一个沙盒 daemon、一次真机串行操作；不为同一失败无条件重复整轮。环境拥塞或无法稳定制造 1005 时停止并记录 Not verified / 具体阻塞条件。

### 完成证据

- 断线、阻塞、恢复、无重放及 IME 恢复后从新状态开始均有真实设备观察；
- Transport、既有焦点、快捷控件和 helper disabled 的恢复没有回归；
- 资源与 token 基线清理记录完整；
- 若未执行，明确写 Not verified，不得用 Node 结果代替。

---

## T07 — 隐私检查、交付与完成登记

- **优先级**：门禁
- **依赖**：T05；T06 未完成时只能交付中间结果，并按 PLAN 决定是否保持 issue 打开
- **执行者**：主集成者

### 执行步骤

- [x] 汇总实际修改文件、行为变化、验证命令、结果、未验证项和回退方式。
- [x] 若用户要求提交，逐项检查 staged diff、新增文件和 commit message，不默认把工作区全部内容纳入。
- [x] 扫描 token 及片段、API key、Bearer、密码、私钥、私网 IP、主机名、本机账户名、含用户名路径、邮箱/手机号、终端与浏览器原始证据。
- [x] 对已知敏感串使用固定字符串全文搜索，不靠肉眼；无法判定的内容剥离或先问，未解决命中不提交。
- [x] 只处理本次引入内容，不为清理历史而 amend/rebase/filter-branch 或改写稳定回退点。
- [x] 确认没有本任务遗留的 daemon、浏览器、监听端口、可执行文件、临时 profile、日志或构建缓存。
- [x] 按实际证据更新 PLAN/TASK 状态；真机未执行时保留 Not verified，不写“全部通过”。
- [x] 交付明确列出“实际改了什么、验证了什么、尚未验证什么”，达到目标后停止。

### 完成证据

- 文件清单、验证和未验证项一致；
- 本次提交内容（如有）隐私扫描结论明确，历史问题只登记不回溯；
- 回退方式明确，且不覆盖既有稳定回退点；
- 所有任务状态都有主集成者核实过的证据。

---

## 执行记录（2026-12-17）

- **原子提交**：`505cf7d`（初版实现，只含 PLAN §4.1 允许的 6 个文件）与 `f97c894`（T06 反馈返工：英文 overlay-style blocker + Transport warning/error 胶囊；测试 pin 于 terminal_status / monitor_alerts）；分支 `fix/fix-issue150` 已推送，PR [#169](https://github.com/linletian/myworktree/pull/169) 指向 `develop`（Closes #150）；PLAN/TASK 状态登记随文档提交。
- **验证与评审**：见 [PLAN.md](PLAN.md) §8。自动验证全绿（`terminal_status` 顶层 `^test(`=106、`quick_keys` 28、`ios_ime` 24；Go 定向守护通过）；双评审与返工后差量复审均 APPROVE。
- **T06**：**完成（owner 验收）** — owner 在最终沙盒版本上测试完成并明确表示无其他意见；三项反馈均已返工并通过自动验证。设备/OS/浏览器与逐项检查明细未补录。
- **F4 后续项**：`CHANGELOG` L29/L86 的散文计数数值正确但不受现有 Go 守护覆盖；不阻塞本任务，未修改守护。
- **过程偏差登记**：T04 builder 自测超出名义 2 轮（均为测试侧接线/假语义）；T04 按 PLAN §4.1 同步了 `CHANGELOG.md` 的 terminal_status 计数；#143 源码锚点以“保留原 `es.onerror` 行 + 追加 error 监听”兼容，未修改 `auth_revoke_teardown.test.mjs`。
- **隐私与清理**：提交前对 staged diff 扫描 token/API key/Bearer/密码/私钥/私网 IP/主机名/账户名/含用户名路径/邮箱/电话/原始证据，0 命中；T06 沙盒使用独立 worktree、独立二进制与端口 41850，未触碰现有 mw daemon/Portal，验证结束后已停止沙盒进程、注销 worktree、删除沙盒数据目录并确认端口释放；auth.json 基线未变；证据在任务专用目录 `/tmp/fix-issue150-evidence/`。
- **验证遗漏登记**：上一轮 T05 未运行 `TestUICopyIsEnglishOnly`，导致 T06 真机发现中文 UI 文案；本轮已补跑并纳入 T06 反馈返工的验证（`go test ./internal/ui` 全包通过）。后续 UI 改动应默认将其纳入回归。
- **PR #169 评审返工**：P1（认证失效 gate/blur）VALID、P2（首次 activate 的 drop/helper 同步）部分成立；修复提交 `c7e0aca`；`terminal_status` 108/108（顶层 `^test(`=106）、`quick_keys` 28/28、`go test ./internal/ui` 全包通过；两条行内评审回复已发布。

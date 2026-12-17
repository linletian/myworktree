# Issue #150 开发计划：TTY 断线置灰并禁止输入

> **日期**：2026-12-16  
> **实现日期**：2026-12-17  
> **状态**：T01–T07 实现、自动验证与 owner 真机验收完成（实现提交 `505cf7d`、`f97c894`）；PR [#169](https://github.com/linletian/myworktree/pull/169) 已开往 `develop`（含评审返工 `c7e0aca`）；issue 待合并关闭  
> **来源**：[issue #150](https://github.com/linletian/myworktree/issues/150)  
> **分支 / 起草基线**：`fix/fix-issue150` / `cc3a11b`  
> **配套任务**：[TASK.md](TASK.md)  
> **本文效力**：只约束实施与后续验收；T06 已由 owner 真机验收完成，逐项检查明细未补录

## 0. 目标与已确定的产品口径

### 0.1 用户结果

当一个正在使用的 PTY 终端失去可用输入传输时：

1. 当前 TTY 实例工作区立即显示强烈的高对比阻塞层（与认证失效遮罩一致的深色覆盖层），明确提示连接不可用、恢复前不能输入；
2. 底部 Transport 状态栏不被遮罩，继续展示连接、断开和重连状态；
3. 物理键盘、软键盘、IME、Paste 和快捷按键都不能再向 PTY 发送输入；
4. 不建立离线输入队列，不在重连后重放断线期间的字符；
5. 当前新 WS 收到 `ready` 后解除阻塞，沿用既有焦点恢复处理；
6. 切换实例后，每个实例只呈现自己的传输状态，不向后台实例发送输入或抢焦点。

### 0.2 owner 已明确的取舍

本方案选择 **“断线即禁止输入并强提示”**，不选择 issue 原文中的另一种选项“缓冲后重放”。因此：

- 断线期间不再进入 HTTP 输入兜底；
- 不新增离线队列、重连重放、输入确认或幂等协议；
- 恢复后的焦点只复用现有 `ready → focusTerminalIfPossible()`，不顺带重设 `windowHasFocus` 或其他焦点策略；
- 视觉范围是当前 TTY 实例工作区，不是全页面遮罩。

### 0.3 一句话方案

以一个共享、只读的 **TTY 输入可用判定** 同时驱动局部阻塞遮罩和两个终端工厂的输入硬门禁；连接状态迁移时取消尚未发送的应用层输入缓冲，READY 后解除遮罩并复用既有聚焦入口。

## 1. 已核实的现状与证据边界

### 1.1 issue 证据能证明什么

- 2026-10-17 曾观察到 `tty ws closed: 1005` 附近一段输入未到达 PTY；原始记录见 [#115 plan §5.2](../fix-issue115/plan.md)。
- 2026-11-09 S3 轮在关页重开后输入 `abc123` 完整到达，说明该现象有条件性；见 [S3 记录](../fix-issue115/raw/s2-c-s3-readout.md)。
- “只有 `keyup`、无 `keydown/input`、textarea 为空”也出现在正常英文软键盘路径中，不能单独作为失焦或 `onData` 未触发的证明。
- 既有材料没有完整记录 `term.onData`、HTTP 兜底结果与 DOM 焦点，因此本计划不把某一个历史假设写成已证实根因。

本 issue 的交付依据是 owner 新明确的产品行为，不再依赖对旧偶发现象做完整根因复原。

### 1.2 当前实现中必须复用或改变的部分

| 当前机制 | 位置 | 本计划处理 |
|---|---|---|
| WS `ready` 后已安排 `focusTerminalIfPossible()` | [index.html](../../../internal/ui/static/index.html) | 保留；解除阻塞必须先于该回调执行 |
| `focusTerminalIfPossible()` 有 READY、活动实例、对话框、重命名和外部 editable 守卫 | 同上 | 不改内部规则，作为恢复回归门禁 |
| WS 非 OPEN 时，两个 `onData` 工厂会缓冲并 POST `/api/instances/input` | [index.html](../../../internal/ui/static/index.html)、[pty.js](../../../internal/ui/static/kinds/pty.js) | 仅在输入传输不可用时禁止；正常 SSE 降级仍可使用 HTTP |
| legacy 输入使用 `termInputBuffer` / `termSendTimer` | index.html | 进入不可用状态时取消未发送部分 |
| renderer 输入使用 `_inputBuffer` / `_inputFlushTimer` | pty.js | 同上，避免两套工厂行为漂移 |
| 快捷按键经 `term.input()` 进入共享 `onData` | index.html | 保留共同出口；在进入 composition 队列前也要拒绝不可用输入 |
| 全屏 `#connection-overlay` 用于后端不可达和认证失效 | index.html | 不复用为本次局部遮罩，避免盖住 Transport 和外壳 |
| Transport 是 fixed、z-index 20 的独立底栏 | 同上 | 保持位置、尺寸、层级与交互不变 |

## 2. 产品契约

### 2.1 唯一输入可用判定

后续实现提供一个共享只读判定，暂名 `isTTYInputReady(session)`。它不得写 DOM、调用 focus、拨号或发送网络请求，只能读取该 session 对应实例和传输状态。

判定先拆成两个互不妨碍的输入条件：

```text
wsInputReady  = ttyState === READY
                && ttySocket 存在且 OPEN
                && heartbeat 未 stale
sseInputReady = 当前 logStream 存在且 EventSource readyState === OPEN
inputReady    = wsInputReady || sseInputReady
sendPath      = wsInputReady ? WS : (sseInputReady ? HTTP : NONE)
```

**WS 优先只决定发送路径，不覆盖 SSE 的可用性；任一传输可用即允许新输入。** 总函数的真值表如下，不存在重叠行：

| WS 状态 | SSE 状态 | 输入是否可用 | 局部遮罩 | 发送路径 |
|---|---|---|---|---|
| READY + OPEN + fresh | 任意 | 是 | 隐藏 | 只走 WS |
| CONNECTING / HANDSHAKING | OPEN | 是 | 隐藏 | 只走 HTTP |
| READY + OPEN + stale | OPEN | 是 | 隐藏 | 只走 HTTP；既有 stale healer 仍可随后 teardown SSE，届时再转入阻塞 |
| CLOSED / IDLE / backoff / 其他非 READY 状态 | OPEN | 是 | 隐藏 | 只走 HTTP |
| CONNECTING / HANDSHAKING / stale / CLOSED / IDLE / backoff / 无 WS | 非 OPEN（含不存在、CONNECTING、CLOSED） | 否 | 显示 | 不 WS、不 POST、不排队 |

上述真值表还必须受实例类型与全局状态约束：

| 实例/全局状态 | 输入与遮罩 |
|---|---|
| 实例 stopped / failed / exited | 输入拒绝；不显示本次重连遮罩，保留现有停止界面 |
| `state.authExpired === true` | 输入拒绝；本次局部遮罩让位给 #137/#143 全局认证失效界面 |
| 当前为 opencode-web / dsh-web / 空实例 | 本次判定不适用，局部遮罩隐藏，不影响 Web UI |
| 实例 starting/stopping 等 pending | 没有可用传输时显示英文 pending 提示（见 §2.2），不得伪装成 Process Stopped |

补充约束：

- 不能只用 `ttyState !== 'READY'` 判断断线，否则正常 SSE 降级会被永久禁用。
- 不能只用 WS `readyState === OPEN`，否则 half-open 仍可能吞输入。
- SSE 必须以真实 `EventSource.OPEN` 为准，不能在刚创建 EventSource 时就宣称可用。
- 任一传输可用只表示当前允许新输入，不改变既有 WS 优先、SSE 降级的传输所有权。

### 2.2 视觉与交互契约

1. 在 `#workspace` 内新增一个 PTY 专用阻塞层；当前活动实例不是 PTY 时必须隐藏。
2. 阻塞层覆盖终端内容和终端快捷控件，阻止指针/触摸继续操作这些区域；阻塞层自身 `pointer-events: auto`。
3. 现有 `#terminal-controls` 与 `#status-bar` 都是 z-index 20，因此阻塞层也固定为 **z-index 20**，DOM 必须位于 `#terminal-controls` 之后、`#status-bar` 之前：同级后画的阻塞层盖住快捷控件，最后出现的 Transport 再盖住阻塞层。不得把“低于 Transport”误写成数值小于 20，也不修改这两个既有元素的 z-index。
4. 标签页、侧栏和实例切换保持可用，让用户可以离开故障实例。
5. 使用与 #137/#143 认证失效遮罩一致的视觉语言（`var(--overlay-bg)` 背景、`var(--overlay-text)` 文字、粗体大标题与说明行），不给 `#app`、`#workspace` 或其他 Transport 祖先增加 `filter` / `transform`，避免改变 fixed 包含块。
6. 不修改键盘避让、宿主 bottom、quick-keys bottom、根滚动、safe-area 或 resize/refit；Transport 只新增异常状态的 warning/error 文本胶囊配色与字重（T06 反馈，见 §8），不改其位置、尺寸、层级与交互。
7. 文案只表达事实，必须为英文（issue #73 的 `TestUICopyIsEnglishOnly` 要求 UI 资源零 CJK）：断线用 `Terminal connection unavailable` / `Input is disabled until the connection is restored.`，pending 用 `Terminal connecting` / `Input is unavailable until the connection is ready.`；详细 connecting/retrying 状态仍由 Transport 展示，不新增第二套重连状态机。

### 2.3 输入硬门禁契约

遮罩不是安全边界。两个 `onData` 工厂都必须在任何 WS send、HTTP 缓冲或 POST 之前检查同一可用判定：

- 不可用：立即返回，不写 socket，不创建输入缓冲，不启动 40ms timer；
- WS 可用：只走 WS，不重复 POST；
- WS 不可用但 SSE 可用：只走既有 HTTP 发送与正常批量行为；
- 停止实例和认证失效的现有拒绝仍然有效；
- 快捷按键在加入 `quickKeysQueue` 之前也检查可用性，避免遮罩期间仅因 composition 而绕成另一种队列。

进入不可用状态时，应取消并清空两套**尚未开始网络请求**的应用层输入缓冲：

- legacy：`termSendTimer`、`termInputBuffer`；
- renderer：`_inputFlushTimer`、`_inputBuffer`；
- 快捷按键：清除待发送的 `quickKeysQueue`，防止恢复后补发旧按键。

**IME/composition 必须作为独立待发送路径处理，不能只依赖最终 `onData` 的发送时刻判定：**

1. `iosImeSendPayload` 在调用 `term.input` 前先检查共享可用判定；不可用时返回 `false`，让既有调用方把 `iosImeTermText` 置为 UNKNOWN，而不是把未送达内容记成已送达。
2. iOS IME watermark 对已被硬门禁拒绝的数据不得更新 `iosImeTermText`；不可用期间模型保持 UNKNOWN，下一次新 229 窗口或 compositionstart 再按既有规则重同步。
3. 当前活动终端在进入不可用状态后，先在硬门禁已生效的情况下调用既有 `term.blur()`，再禁用其 helper textarea。这样既有 blur 清理会清空 textarea，已排队的 xterm composition 回调只能看到清空后的值；恢复前 disabled 也阻止窗口 focus 等既有调用重新打开输入会话。
4. 随后复位本 session 的桥接待发送状态：取消 `iosImeFailsafeTimer` 与 `iosImeReconcileTimer`，清空 `iosImePending`、emissions、failsafe armed、composition prefix/base 和 composing/line-key 标志，并将 `iosImeTermText` 置为 UNKNOWN。keyup-defer 等未保存 handle 的 0ms 回调触发时必须因 pending 已清空而无声退出。
5. READY 或 SSE OPEN 后先重新启用 helper textarea，再允许新输入；只有 WS READY 继续沿用现有焦点回调。恢复后的第一次新输入不得携带阻塞期间的 pending/composition 内容。

这些改动只处理断线生命周期，**不改变正常可用状态下的 IME 差分算法、750ms/0ms 时序、xterm 行为或终端行模型规则**。不得为了复用字段而顺手合并两套终端工厂。

### 2.4 不可承诺的边界

- 已经执行过 WS `send` 或已经发出的 HTTP 请求无法在发现断线后召回；本方案不承诺消除“浏览器尚未发现断线”的物理竞态。
- **SSE OPEN 是浏览器已观察到输出连接的近似判据，不是输入 POST 必然成功的证明。** 服务端现有 `: ping` 注释心跳不触发客户端 `onmessage`，本 issue 不为它新增 named event、freshness 阈值或 Go 改动。浏览器尚未报告 SSE half-open 时沿用上述检测边界；`onerror` 后立即转入阻塞，POST 失败继续通过现有 `reportSessionError` 明确显示，不排队重试旧输入。
- 本方案保证的是：**从客户端已判定不可用开始，不再接受新输入，不保留应用层离线队列，也不在 READY 后主动重放。**
- 输出侧 ring cursor、replay、压缩和背压机制与输入阻塞无关，不改变。
- 不追求断线输入 exactly-once；owner 已明确选择禁止输入而非可靠重放。

### 2.5 焦点与恢复契约

1. 当前活动终端进入不可用状态时，**必须先让硬门禁生效，再调用既有 `term.blur()`，随后设置 helper textarea.disabled=true 并复位 IME 待发送状态**；后台实例不执行 DOM 焦点操作。不得再使用“可调用”“按需 blur”这类不可验收措辞。
2. disabled 在阻塞期间抑制既有窗口焦点调用重新进入 helper textarea；无需修改 `focusTerminalIfPossible()` 的内部守卫。
3. 当前新 WS 的 `ready` 处理先更新 READY，再重新启用 helper textarea、同步解除遮罩，最后进入既有 0ms 聚焦回调。SSE OPEN 同样解除 disabled/遮罩，但不新增 SSE 专用聚焦策略。
4. 旧 socket 的迟到 `ready` 不得重新启用 textarea、解除阻塞或恢复输入。
5. 不新增 pageshow/visibility 焦点策略；非活动实例 READY 只更新自身状态，不抢当前页面焦点。
6. blur 与 disabled 是必须验收的 DOM 行为；软键盘是否立即收起仍受 iOS 平台控制。真机记录实际表现，最终恢复证据以 textarea 已启用、遮罩消失、WS READY 时现有聚焦调用发生以及恢复后的新输入能够到达 PTY 为准。

## 3. 实施设计

### 3.1 三个窄职责

后续代码只增加三个窄职责，不建设通用状态框架：

1. **`isTTYInputReady(session)`**：唯一输入可用判定；生产页面导出给 renderer 使用。renderer 侧必须有测试证明实际消费该判定，不能复制一套不同规则；生产导出缺失时按不可用 fail closed，不得以缺省 true 绕过门禁。
2. **`syncTTYInputBlocker()`**：把当前活动实例的可用性投影到局部遮罩；只读写必要 DOM，不负责重连、不发送输入。
3. **`dropPendingTTYInput(session)`**：进入不可用状态时取消两套输入防抖、快捷按键待发送队列及 IME pending/composition/timer 状态；不得发起网络请求。IME 的拒绝返回值、UNKNOWN 模型和 watermark 守卫属于同一职责在桥接内的必要配合。

如实现者认为需要缓存 `ttyInputBlocked`，该字段只能是上述判定的派生缓存，不能成为第二真源；优先直接读取共享判定。

### 3.2 必须覆盖的同步点

- 新会话创建、实例 activate/deactivate 和活动实例切换；
- `connectTTY` 进入 CONNECTING、`onopen` 进入 HANDSHAKING；
- 当前 WS 收到 `ready`；
- heartbeat stale 触发 teardown/reconnect；
- WS `onclose` 完成 socket/state 清理后；
- SSE 真正 `onopen`、普通 `onerror` 和关闭后；
- disconnect/destroy、实例进入 stopped/failed/exited；
- 认证失效全局入口；
- renderer 的显示/隐藏或通用 render 导致活动 PTY 变化时。

只增加必要调用点。若现有统一 render/ready/disconnect 已覆盖多个事件，不为“清单对齐”重复添加定时器或轮询。

### 3.3 顺序要求

断线：

```text
确认当前传输不可用，硬门禁立即生效
  → 当前活动终端 blur（既有终结/清空逻辑运行时发送仍被拒绝）
  → 禁用 helper textarea，阻止阻塞期间重新聚焦/开始新 composition
  → 取消应用层输入缓冲并复位 IME pending/composition/model
  → 显示局部高对比遮罩
  → 保留现有状态栏与重连逻辑
```

WS 恢复：

```text
当前 socket 收到 ready
  → ttyState = READY
  → 重新启用 helper textarea
  → 同步输入可用性与隐藏遮罩
  → 保留 resize / watchdog 既有顺序
  → 既有 setTimeout(0) 焦点恢复
```

SSE 恢复同样先启用 helper textarea 再隐藏遮罩，但不新增焦点回调。不得通过新增独立重连 timer、修改 backoff 或在 onData 内拨号来实现上述流程。

## 4. 允许修改范围与明确非目标

### 4.1 后续实现允许触及

| 文件 | 限定内容 |
|---|---|
| `internal/ui/static/index.html` | 局部遮罩 CSS/DOM、共享可用判定、DOM 同步、pending/IME 清理、helper disabled、legacy 门禁、必要状态迁移接线；T06 反馈的 Transport 状态栏 warning/error 胶囊样式 |
| `internal/ui/static/kinds/pty.js` | renderer 消费共享门禁及其必要测试接线；不顺手重构 renderer |
| `internal/ui/testdata/terminal_status.test.mjs` | 状态矩阵、双工厂输入、遮罩、重连、SSE、实例切换和现有 READY 焦点回归 |
| `internal/ui/testdata/monitor_alerts.test.mjs` | 仅补充 T06 反馈的 Transport 状态栏 warning/error 分类断言（updateStatus），不改其他 monitor 行为 |
| `internal/ui/testdata/quick_keys.test.mjs` | 不可用时不进入快捷按键/composition 队列，恢复后不补发 |
| `internal/ui/testdata/ios_ime_direct_input.test.mjs` | 229 pending、composition、延迟 timer、拒绝发送与 UNKNOWN 模型的断线用例 |
| `CHANGELOG.md` | **只同步上述三个既有 suite 的用例计数**，满足既有计数守护；不顺手修改其他条目 |
| `docs/plans/fix-issue150/PLAN.md`、`TASK.md` | 仅由主集成者登记实际执行状态、证据与偏差 |

优先复用上述既有 Node suite 和 Go wrapper，不新增测试框架或 Go 产品文件。只有实际 diff 证明必须超出清单时，先回到计划评审，不由实现者自行扩大。

### 4.2 明确不做

- 不做离线输入缓冲、重连重放、输入 ACK、序列号或服务端去重；
- 不改 Go 产品代码、PTY 协议、HTTP API、WS close code 或 SSE 数据格式；
- 不改输出 replay/cursor、压缩、overflow、resize/refit、心跳阈值和重连 backoff；
- 不改全屏 `#connection-overlay`、认证失效、停止实例的既有界面；
- 不改 `focusTerminalIfPossible()` 内部规则、`windowHasFocus` 或 iPadOS 视口/键盘避让；本 issue 的焦点改动仅限断线时既有 blur + helper disabled 以及恢复时既有 focus 入口；
- 不修改 vendored xterm 或正常连接下的 IME 差分/时序算法，不引入新依赖、通用 overlay 框架或新的诊断系统；
- 不顺手修复 legacy/renderer 的其他历史差异或 #150 之外的输入问题。

## 5. 验证计划

### 5.1 先行失败证据

在修改产品代码前，用现有真实源码切片 suite 增加最小行为用例，至少证明旧实现存在以下差异：

1. running 实例无可用 WS/SSE 时，旧 `onData` 仍会进入 HTTP 输入路径；
2. 旧代码没有当前活动 PTY 的局部输入阻塞层；
3. 旧 quick-keys 路径只依赖最终发送出口，未表达“不可用时不排队”的新契约；
4. 向 IME harness 注入“输入不可用”后，旧 229 flush 仍会发送，证明仅检查最终 onData 发送时刻不足以覆盖桥接。

这些失败证明新测试对旧行为敏感，不等于真机行为已经复现。

### 5.2 自动验证矩阵

至少覆盖：

- 两个 `onData` 工厂：IDLE、CONNECTING、HANDSHAKING、CLOSED、stale 且 SSE 非 OPEN 时均零 WS send、零 POST、零新增 timer/buffer；
- WS CONNECTING/HANDSHAKING/stale/CLOSED 与 SSE OPEN 的重叠组合均只允许 HTTP；WS READY + OPEN + fresh 与任意 SSE 状态只走 WS；
- READY + OPEN + fresh 且 SSE 非 OPEN：输入恢复且不重复 POST；
- SSE 仅以 OPEN 作为浏览器观察到的近似可用条件，onerror 后禁止；不新增 heartbeat 协议；
- 进入不可用状态后，两套待发送 timer/buffer 和 quickKeysQueue 被清理；
- IME 在 229 pending、failsafe、keyup-defer、composition reconcile 和删除 reconcile 下被拒绝时均不发送且模型为 UNKNOWN；watermark 不记录被拒绝数据；延迟到 READY 后触发的旧回调也不发送；
- 断线时活动终端先 blur、helper textarea 随后 disabled，桥接状态完整复位；恢复时先启用 textarea，WS READY 再走既有 focus；
- 遮罩、快捷控件和 Transport 均为 z-index 20，DOM 顺序为 controls → blocker → status-bar，且 blocker 自身拦截 pointer；
- 当前活动 PTY 断线显示遮罩，Transport 不被遮罩；READY 后遮罩消失；
- 旧 socket ready、后台实例 ready、实例切换和非 PTY 激活均不会错误解锁或抢焦点；
- stopped/failed/exited 与认证失效不显示本次“正在恢复”遮罩；
- 现有 READY 后 `focusTerminalIfPossible()` 调用保持，既有 focus guard 不回归；
- 正常 WS 输入、快捷按键、Paste、认证 teardown 和其他既有相关测试不回归；
- `terminal_status`、`quick_keys`、`ios_ime_direct_input` 三个文件的顶层 `test(...)` 总数与 CHANGELOG 每一处对应计数一致，两个既有计数守护纳入 T05，不能靠子测试或改写守护规避。

最低成本验证按顺序执行：

```sh
node --test internal/ui/testdata/terminal_status.test.mjs
node --test internal/ui/testdata/quick_keys.test.mjs
node --test internal/ui/testdata/ios_ime_direct_input.test.mjs
node --test internal/ui/testdata/focus_terminal_guard.test.mjs
node --test internal/ui/testdata/connection_overlay_auth.test.mjs
node --test internal/ui/testdata/auth_revoke_teardown.test.mjs

go test ./internal/ui -run '^(TestTerminalStatusHandling|TestQuickKeysHandling|TestConnectionOverlayAuthHandling|TestAuthRevokeTeardown|TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount)$' -count=1
```

同一失败先归因，不无条件重跑；返工只跑受影响项，通过后再跑上述相关集合。无需为本 issue 默认运行全仓测试或启动浏览器。

### 5.3 真机验收与诚实边界

由于原始现象来自 iOS/iPadOS，本计划把独立沙盒真机验收列为**完整收口门禁**；如 owner 后续决定豁免，必须显式记录该决策，不能由执行者自行省略：

1. 使用独立 worktree、独立二进制和固定独立端口，`-portal-port 0`；不修改生产 daemon；
2. 复用既有认证 token，不传 `-auth`，不执行任何 set/clear/regen；前后记录 auth.json 的 mtime、长度和哈希，且不输出 token；
3. 选择一种可重复且能保留原实例的方式制造 WS 1005；若某种服务端重启方式会销毁 PTY，则不能作为本 issue 的有效验收；
4. 断线后确认整片 TTY 工作区置灰、Transport 可见，尝试实体/软键盘、快捷按键以及中文 IME 直提交和 composition；
5. 分别构造 229 pending 与 composition 中途断线，确认活动终端失焦、helper textarea disabled，延迟回调和恢复后均不补发旧内容；恢复后的第一次新 IME 输入不得误删或错发；
6. 重连 READY 后确认 textarea 重新启用、遮罩消失，使用与断线期间不同的固定测试字符串验证只有恢复后的输入到达 PTY；
7. 验证切换实例、停止实例、Paste 外部输入框焦点不回归；
8. 清理自己启动的进程树、端口、worktree 和临时缓存。

真机不可用时应标记 **Not verified**，只能交付“实现及自动验证完成”的中间结果；PLAN/T06 保持未收口，不得宣称真机通过。issue 是否在没有真机证据的情况下关闭，只能由 owner 另行明确决定。

## 6. 执行、停止与回退

1. 按 [TASK.md](TASK.md) 串行实施，不允许多个执行者并发修改同一工作区。
2. 先测试证明旧行为，再实现共享判定、局部遮罩和输入硬门禁；任一环节发现需要服务端协议、vendored xterm 或冻结焦点/视口规则配合时立即停止并回报。
3. 遮罩、双工厂门禁、pending/IME 清理和 helper disabled 共同构成一个不可拆卖的用户行为；若用户要求提交，建议作为一个原子产品提交，不把“只置灰但仍可输入”或“只禁输入但无强提示”作为最终提交。直接相关的测试计数同步可随该提交，不夹带无关文档。
4. 每个返工只处理一个被证据推翻的假设；测试 agent 不顺手改产品代码。
5. 交付前由主集成者审查实际 diff、相关测试、文件清单和敏感信息；计划/任务状态只有核对证据后才能勾选。
6. 回退只需撤销该原子产品提交，即可恢复现有输入与界面行为；不得改写既有稳定回退点或历史提交。

## 7. 完成定义

只有同时满足以下条件，才能宣称本计划完整收口：

- 断线置灰、Transport 保留、输入硬阻断、无离线队列及 IME 延迟状态复位均有直接行为测试；
- 双终端工厂、SSE、实例切换、停止和认证边界已覆盖；
- READY 后输入与既有焦点恢复已验证；
- 实际 diff 未超出批准范围，相关既有测试通过；
- 真机验收已通过；若结果为 Not verified，只能宣称实现与自动验证完成，不能宣称计划完整收口；
- 未遗留本任务启动的进程、浏览器、端口、临时文件或敏感证据。

---

## 8. 执行记录（2026-12-17）

- **实现提交**：`505cf7d`（本地原子提交，未 push）。提交只包含 `internal/ui/static/index.html`、`internal/ui/static/kinds/pty.js`、三个 Node suite 与 `CHANGELOG.md`；PLAN/TASK 状态登记不在该提交内。
- **自动验证**：`terminal_status` 108/108（顶层 `^test(`=106）、`quick_keys` 28/28、`ios_ime_direct_input` 24/24、`focus_terminal_guard` 5/5、`connection_overlay_auth` 8/8、`auth_revoke_teardown` 16/16；`go test ./internal/ui -run '^(TestTerminalStatusHandling|TestQuickKeysHandling|TestConnectionOverlayAuthHandling|TestAuthRevokeTeardown|TestResponsiveLayerChangelogCounts|TestTerminalStatusChangelogCount)$' -count=1` 通过。
- **先失败后通过**：T01 在旧实现上取得 11 个真实断言失败红灯（0 个 harness/语法/切片错误）；按 TASK.md:80 与 PLAN §0.2/§2.1 记录了被 owner 决策替换的契约断言来源，并保留正向对照。
- **双评审与仲裁**：评审1 `deepseek/deepseek-flash` APPROVE；评审2 首节点 `minimax-cn/MiniMax-M3.1-Flash` 因 provider 429 未产出，切换至 `opencode-go-openai/minimax-m3.1-flash` 后 APPROVE。仲裁 `kimi-cn/k3.1-pro` 裁定评审发现 F1/F2/F3（证据覆盖缺口）VALID、须收口前补齐；builder 仅改测试补齐真实 `renderTerminalSessions` 切片、`disconnectTTY` 零 POST 用例与 `showAuthExpired` 锚点，并以隔离变异 M15/M28/M38/M18b/M33 验证可失败；两位评审差量复审均 APPROVE。F4（CHANGELOG L29/L86 散文计数不被既有 Go 守护覆盖）登记为后续项，未改守护。
- **过程偏差**：T04 builder 自测了 3 轮（名义预算 2 轮，均为测试自身接线/假语义并已归因）；T04 在 PLAN §4.1 允许下顺带同步了 `CHANGELOG.md` 的 terminal_status 计数；#143 源码锚点以“保留原 `es.onerror` 行 + 追加 error 监听”兼容，未修改 `auth_revoke_teardown.test.mjs`。
- **T06 owner 验收完成**：owner 于 2026-12-17 在独立沙盒真机测试中发现三项反馈：断连提示应为英文（既有 issue #73 的 `TestUICopyIsEnglishOnly` 要求 UI 资源零 CJK；上一轮 T05 未运行该测试，属验证遗漏）；浅灰底白字可读性不足、应参考 #137/#143 认证失效遮罩；Transport 状态栏异常时需要 warning/error 样式。三项已分别在实现提交 `505cf7d`（初版）与 `f97c894`（反馈返工）中完成；owner 在最终版本上测试完成并明确表示无其他意见，T06 按 owner 验收完成。真机设备/OS/浏览器与逐项检查明细未补录，不额外宣称未观察到的行为。
- **T06 反馈（Transport 状态栏）**：`#status-bar-transport.transport-warn` / `.transport-error` 复用 warning/danger token，只改胶囊配色/字重；`updateStatus` 按 transport 文案分级（connecting/retrying/stale/stream reset/pending=warning；disconnected/stopped/connect+handshake timeout=error；健康与非 transport 文案清空）；`monitor_alerts` 24/24、`terminal_status` 108/108、`go test ./internal/ui` 全包通过（含 `TestUICopyIsEnglishOnly`）；`internal/ui/testdata/monitor_alerts.test.mjs` 已登记为 §4.1 验证面。Transport 位置、尺寸、层级、交互与 alert badge 样式未改。
- **PR #169 评审返工**：评审 `linletian` 提出两条意见。P1（VALID）：认证失效 teardown 先设 `authExpired`、后在 `disconnectTTY` 先调用 `term.blur()`，xterm 焦点上报 `ESC[O` 可能经仍 READY/OPEN/fresh 的旧 socket 发出；已在共享 `isTTYInputReady` 处理 `state.authExpired`，并把 `disconnectTTY` 的既有 blur 移到 socket/SSE 关闭之后（保留 blur），补了真实 renderer onData + 真实 disconnectTTY 的焦点上报回归用例。P2（部分成立）：首次 `activate()` 创建 session 后确实没有立即执行 drop/helper disabled（pending 分支直接返回），但“完全没有 blocker”与代码不符——无 session 时 `render()` 已通过 `isTTYInputReady(null)=false` 投影遮罩；已让 `kinds/pty.js activate()` 在创建 session 后立即调用 `dropPendingTTYInput`/`syncTTYInputBlocker`，并让 index.html 无 renderer fallback 同步，新增首次 pending/live 激活用例（含 render 已投影 blocker 的对照）。修复提交 `c7e0aca`；`terminal_status` 108/108（顶层 `^test(`=106）、`quick_keys` 28/28、`go test ./internal/ui` 全包通过（含 `TestUICopyIsEnglishOnly` 与计数守护）；两条行内评审回复已发布。
- **接受边界**：`isTTYInputReady` 存在而 `isTTYWsInputReady` 缺失时 renderer 走 HTTP 批处理的分支未专测（需改 `kinds/pty.js`，本计划未纳入）；T04 焦点矩阵在 heartbeat-stale 窗口驱动；`CHANGELOG` L29/L86 数值正确但不受守护覆盖。
- **隐私与清理**：提交前对 staged diff 扫描 token/API key/Bearer/密码/私钥/私网 IP/主机名/账户名/含用户名路径/邮箱/电话/原始证据，0 命中；T06 沙盒使用独立 worktree、独立二进制与端口 41850，未触碰现有 mw daemon/Portal；验证结束后已停止沙盒进程、注销 worktree、删除沙盒数据目录并确认端口释放；auth.json 基线未变；未读写认证 token。证据保留在任务专用目录 `/tmp/fix-issue150-evidence/`。

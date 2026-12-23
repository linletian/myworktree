# Issue #154 相关开发计划：fullscreen TUI 退出洪峰的有界合批消费

**日期**：2026-12-18
**状态**：COMPLETED v5；Phase A0、Phase A、Phase B 与 Phase C（文档同步）已完成。Track B 不在本计划交付内，issue #154 不得据此关闭。
**Issue**：`Refs` [linletian/myworktree#154](https://github.com/linletian/myworktree/issues/154)（不是 `Fixes #154`）
**基线**：`17ff7c6`

> 本文只规划 fullscreen TUI 退出 transcript 洪峰这一独立问题。它不能、也不得被用来关闭 issue #154 原文的 regular/main-screen backlog + `term.reset()` + tail replay 问题；后者按 §9 单独跟踪。

---

## 0. 目标、范围与停止条件

### 0.1 用户结果

在 Web TTY 中退出 fullscreen pi / Kimi Code CLI 时，不再因为整段 transcript 被拆成数千次小型 `term.write()` 而阻塞几十秒；输出内容、顺序、cursor、重连和 scrollback 语义保持不变。

### 0.2 证据与目标

- 单元/协议测试全部通过，尤其是原型暴露的 8 项失败所对应的确定性 flush 场景。
- 同一 24,000 行 pi 沙盒用例从基线 **52.75s** 降至 **不高于 3s**，且 24 段 bash 标记和最终 shell 标记完整到达。
- 普通小消息、regular 模式、replay/closing sync、overflow、断连和 reset 不出现新增延迟、丢字、重复、错屏或 cursor 越界。
- 不需要调用任何付费模型；Kimi 以固定版本源码和可选的人工复验为准。
- 本计划验收只允许关闭 **fullscreen transcript 洪峰（Track A）**，不得据此关闭 issue #154 的 **regular backlog/reset/tail replay（Track B）**。Track A 自身的关闭凭证为本计划、最终 `VALIDATION.md` 及对应实现提交，不虚构一个新的 issue 编号。

### 0.3 允许修改的文件

正式实现阶段原则上仅限：

- `internal/ui/static/index.html`：compressed TTY 消费泵及其 flush 调度；
- `internal/ui/testdata/tty_overflow_reconnect.test.mjs`：直接相关协议与定时测试；
- `internal/ui/tty_overflow_reconnect_test.go`：仅在 Node 测试入口确需调整时；
- `docs/API.md`、`docs/ARCHITECTURE.md`、`docs/PRD.md`：本文 §6 所列同步更新；
- `CHANGELOG.md`：交付时的行为修复记录；
- `docs/plans/fix-issue154/`：本计划及必要的最终验证摘要。

新增测试文件只有在现有 suite 无法承载时必须说明理由；不引入依赖、通用调度框架或新的诊断系统。

### 0.4 非目标

- 不修改 Go 服务端、WS frame schema、ring/replay window、2MB backlog 上限、认证和实例生命周期。
- 不修改 pi、Kimi 或其 `pi-tui` 上游代码，不要求用户改用 regular 模式。
- 不处理 issue 原文中 regular/main-screen 的 backlog + `term.reset()` + tail replay（Track B）；该问题需要按 §9 独立取证、独立计划和独立验收，不能用 Track A 的合批结果冒充已经解决。
- 不调整 #114 的历史结论、#87/#94 cursor 规则、#150 输入 blocker、#163 文本过滤边界。
- 不触碰冻结的 iPadOS UI 兼容性机制、样式、诊断、测试和验收口径。
- 不在主工作区先做未验证实现，不用生产 daemon 做实验。

### 0.5 停止条件

- 若确定性 flush 无法同时满足现有协议断言，停止合批实现，不以延长超时或删除断言换取通过。
- 若同一性能用例无法保持收益，停止扩大修改面，回到真实 DecompressionStream 时序调查。
- 达到 §5 全部交付门禁后停止；真实 Kimi 的付费会话、其他终端优化和 regular 独立问题均不自动延长本任务。

---

## 1. 已验证事实与归因边界

### 1.1 原始根因证据

在独立 worktree、独立 daemon/配置根和单一浏览器中，24 条 pi bash 命令构造 24,000 行展开 transcript，Ctrl+D 退出 fullscreen pi：

- 退出逻辑输出约 **3.94MB**、约 **3936 个输出消息**；
- 输出基本在 **1.05s** 内到达浏览器，但 shell 标记在 **52.75s** 才被 xterm 解析；
- 只有一条 WS，`term.reset()` 为 0，未发生 tail reconnect；
- daemon `maxWriteBlockMs=2`，因此主要耗时在浏览器串行消费，不在网络或服务端。

pi fullscreen 的退出实现会切回 regular 并写回 transcript。Kimi Code 2.10.1 的固定源码也确认了同构路径：

- [`stopUiForExit()`](https://github.com/MoonshotAI/kimi-code/blob/a0315bcad0ffa29985da02296cf2f2f53a1a45b4/apps/kimi-code/src/tui/kimi-tui.ts#L1666-L1670)
- [`exitToMainScreen()`](https://github.com/MoonshotAI/kimi-code/blob/a0315bcad0ffa29985da02296cf2f2f53a1a45b4/apps/kimi-code/src/tui/tui-renderer.ts#L212-L242)
- [`fullRender(false)` 的 first render](https://github.com/MoonshotAI/kimi-code/blob/a0315bcad0ffa29985da02296cf2f2f53a1a45b4/packages/pi-tui/src/tui-main-screen.ts#L398-L403)

### 1.2 合批原型证据

仅在沙盒修改 `pumpTTYDecompressor()`，在 awaited write 之前按 **64KiB / 4ms** 合批：

| 指标 | 原始实现 | 合批原型 |
| --- | ---: | ---: |
| Ctrl+D → shell 标记 | 52.75s | **1.79s** |
| 真实 xterm write 次数 | 4203 | **141** |
| 输出量 | 约 4.03MB | 约 4.03MB |
| WS / reset | 1 / 0 | 1 / 0 |
| 24 段 bash + shell 标记 | 完整 | 完整 |

这证明性能方向有效，但**不能证明原型可合入**。脱敏聚合数据、环境、复现步骤及计算口径见附录 B。

- `go test -count=1 ./internal/ui` 为 **18/26 通过、8/26 失败**；逐项“测试 → 违反的不变量 → 修复点 → 断言变化”见附录 A；
- 失败表现为小 chunk 等待 4ms 定时器，造成尚未绘制、backlog 未清零、closing sync/fencing 断言时尚未满足；
- 因此正式设计的核心不是简单调大 chunk，而是**确定性的 quiet/drain/flush 语义**。

### 1.3 边界

- regular 对照只新增约 244B、8 个消息、约 97ms，没有 fullscreen 的 transcript 洪峰；原文 regular 现象不能套用本条根因。
- Kimi 未做付费端到端测试；已确认其退出字节产生机制，耗时放大复用 myworktree 的同一前端路径。

---

## 2. 实现不变量

1. **合批发生在 awaited write 之前。** 不在 `term.write()` 外包装；外层 await 会阻止形成真实批次。
2. **单 reader、严格有序。** 不并发调用 `reader.read()`，不用 `Promise.race()` 取消或丢弃 read，不调用 `reader.cancel()`。
3. **原始 chunk 元数据不丢失。** 每批保存有序 `{chunk, byteLength}` 记录；合并的只是送往 xterm 的文本。
4. **过滤与解码边界不变。** `TextDecoder(stream:true)` 和 `sanitizeTerminalOutput()` 仍按原 chunk 执行，不把多个原始 chunk 先拼大再做过滤，避免改变 #163 的 chunk-local 行为。
5. **背压仍然存在。** 串行 write chain 等待 xterm 回调；`ttyBacklogBytes` 继续同时计算 pending-decode wire bytes 和 pending-write inflated bytes，只有对应内容消费后才扣减，2MB 上限不变。
6. **cursor 仍按原始记录推进。** 每批回调后按原顺序处理 `frameLedger`、`syncBaseKnown`、`head.live` 和 `ttyClosingSyncAt`，不得按拼接后的总长度只记一次账。
7. **closing sync 精确。** replay 在 closing sync 后绘制不得把 cursor 加到 `sync.offset` 之上；mid-replay 断连的 `since` 必须指向实际已绘制位置。
8. **空文本也完成记录。** sanitize 后为空的 chunk 不调用 xterm，但仍须按原规则完成 backlog/cursor/ledger 处理。
9. **preamble 不是 ring 输出。** 不进入本合批器，不推进 cursor。
10. **旧 generation 不 flush。** reset/overflow/teardown 先 fence，旧批次的文本、计时器、回调和 write chain 均不得再绘制或移动 cursor。
11. **sync 是硬 flush 边界。** start/closing sync 之前的批次必须先提交 flush，sync 之后的记录另起新批；不得跨 sync 合批。sync 的绝对 offset 处理保持现有事件顺序，不为了等待 xterm 回调而改成另一套协议。
12. **inflate error 先结算健康前缀，再 fence。** 对当前 generation 在首次 inflate read/write error 之前已经接收的健康记录，先按序 flush 并完成其 backlog/cursor/ledger 记账，再执行既有 reset；若 flush 失败或 generation 已变化则立即 fence。reset/overflow/teardown 等其他事件仍先 fence、丢弃旧批次，不套用这次健康前缀 flush。

---

## 3. 确定性合批与 flush 设计

### 3.1 批次边界

初始候选值沿用原型：**64KiB 或 4ms**。它们只在持续输出时控制批量，**4ms 不得成为尾包唯一排空手段**；最终取值必须由 §4 和 §5 的数据决定，而不是视为新协议常量。

每个批次至少维护：

- 原始 chunk 记录数组；
- 已 sanitize 的拼接文本；
- 逻辑字节数；
- 当前 generation / socket 身份；
- 一个串行 write chain；
- quiet flush 调度状态及可取消的兜底计时器。

### 3.2 quiet/drain 判定（A0 必须先验证）

正式实现前先用现有 fake DS 和真实 `DecompressionStream` 验证一个**单 read 的 read-settlement quiet probe**：

1. 为当前 `reader.read()` 注册完成标记，仍保留同一个 Promise；
2. 让出一个明确的微任务检查点；
3. 若 read 已完成，说明当前输出可继续入批；
4. 若 read 尚未完成且已有待写批次，视为当前输出暂时 drained，先 flush，再继续等待**同一个** read Promise；
5. 不在此过程创建第二个 read，也不取消第一个 read。

A0 要证明：

- 连续 50 个孤立小帧在每个既有 `settle()` 检查点都完成 flush，write 次数仍为 50、backlog 为 0，且不得引入固定 4ms 等待；
- 突发 >=4MB 时真实 xterm write 次数 **<=300**，最终 write chain 和 backlog 均排空；达到阈值的大批之外，不得要求每个尾批也凑满 64KiB；
- 真实浏览器记录 `批次建立 → quiet flush 开始` 的附加调度延迟：普通小消息 **p95 <=5ms、max <=20ms**，不以 xterm 自身解析时间冒充调度开销；
- `r.done`、sync、断连和 reset 都能结束尾包；
- 真实 DS 的异步入队时序不会把 quiet probe 误判成永久 quiet。

若微任务检查点对真实 DS 过早切批，只允许再比较一个**同样保留单 read 的下一宏任务 quiet probe**。不得退回“所有小消息固定等待 4ms”的实现，也不得通过修改测试时钟掩盖误判。

### 3.3 必须 flush / discard 的事件表

| 事件 | 要求 |
| --- | --- |
| 批次达到大小阈值 | 按 write chain 顺序 flush，并等待背压 |
| quiet/drain | 立即 flush 尾包，不等待 4ms |
| `r.done` | flush 并等待全部 write chain 完成后再返回 |
| start/closing sync | **硬 flush 边界**：先提交 sync 前尾批，再开始 sync 后新批；sync 绝对 offset 仍按现有控制事件顺序处理，不要求等待绘制才采用该 offset。批次回调时读取一次 `ttyClosingSyncAt` 快照，批内每条记录按该快照和各自 feed-time `head.live` 分支判定 |
| 普通孤立小消息 | quiet 后立即绘制，不能固定增加 4ms 延迟 |
| inflate read/write error | **先结算错误前已接收的健康当前 generation**：按序 flush 并完成 backlog/cursor/ledger，再执行既有可见错误和 reset；若结算失败或 generation 已变化，立即 fence，不强行补画 |
| overflow / reset / reconnect / teardown | 先 bump/fence，旧批次**丢弃而不是补画**；清计时器并阻止后续回调 |
| 新 connection / replay 开始 | 不继承上一 connection 的 pending 文本、write chain 或 ledger |
| 页面隐藏 | 不改变现有节流语义；quiet 与 backlog 仍须最终收敛 |

### 3.4 不做的事

- 不通过提高 2MB 上限换取速度；
- 不使用 `writeSync()` 或屏蔽 xterm 的渲染调度；
- 不把 WS binary frame 当作文本合并边界；原始 frameLedger 的 replay/live 归属继续按现有规则处理；
- 不新增用户配置项，避免把正确性变成需要调参才能成立的行为。

---

## 4. 分阶段实施

### Phase A0 — 确定性 quiet probe（先于产品修改）

**目标**：只验证 §3.2 的 quiet/drain 机制，不捆绑正式实现。

- 在独立沙盒的测试副本中实现 probe；
- 用 fake DS 验证同步出队、异步出队、单帧多 read chunk、流结束和 teardown；
- 用真实 DS 验证 50 个孤立小帧、replay burst、持续 4MB 混合输出；
- 记录批次数量、尾包 flush 时刻、backlog 和 cursor，不采集会话正文。

**通过门**：§3.2 的全部行为断言成立。若两种 probe 都不能满足，停止本方案，不进入 Phase A。

### Phase A — 实现与协议回归

**目标**：把选定的 quiet 机制接入 compressed pump，保持 §2 全部不变量。

至少覆盖以下测试，不能只增加等待时间：

1. 现有 26 项 `tty_overflow_reconnect` 全过，尤其是原型失败的 8 项；
2. 孤立 1 帧、50 帧的 quiet flush 和 backlog=0；
3. 64KiB 边界前后、尾包、sanitize 后空文本、UTF-8 分片；
4. replay burst + closing sync 的 `sync.offset` 精确，包含“sync 前尾批先 flush、sync 后记录另起新批”的定向用例；
5. mid-replay 断连从实际 painted offset 恢复，包含 start sync 前后两个独立批次；
6. overflow/reset 后旧批次零绘制、零 cursor 变化；
7. `r.done` 等待全部 write chain， teardown 无未处理 rejection；
8. 高膨胀合法流和 >=4MB 混合流全量绘制、无 reset、backlog 最终为 0；
9. plaintext 路径和 preamble/cursor 行为不变。

对依赖实现内部 write 次数的旧断言，应改成验证**输出内容、最大 quiet 延迟和 flush 次数上界**，而不是删除行为断言或把超时放大到掩盖尾包未 flush。

**harness 纪律**：不得给 `setTimeout`/`settle()` 加全局自动推进。每个用例必须显式推进其实际使用的 quiet 调度点，并保留负向对照：只等待固定 4ms、没有 quiet/drain 时，尾包不得被判为已 flush。若调整 harness，须证明其不会掩盖原型中的固定延迟。

**通过门**：`go test -count=1 ./internal/ui` 全绿，`git diff --check` 通过。

### Phase B — 同一真实流程 A/B 复验

使用与基线相同的独立 daemon、浏览器、窗口尺寸和 24 条 pi bash 命令，不调用模型：

- 记录 Ctrl+D → shell 标记、真实 xterm write 次数、字符数、WS 数、reset 数、backlog 峰值；
- 24 段 bash 和 shell 标记必须全部出现，应用交付/实际写入/解析字符数一致；
- 验收 **<=3s**、write 次数 **<=300**、无 reset、无丢标记；
- regular 小对照不出现额外 transcript 洪峰，退出标记目标 **<=250ms**；
- 记录真实 DS 的普通小消息延迟，确认满足 §3.2 的 p95/max 调度门槛，而不是只验证 fullscreen 洪峰；
- 本节全部指标只证明 **Track A**，不得用来声称 Track B 的 `term.reset()`/tail replay 已消除或可以接受。

只允许同时运行一个沙盒 daemon 和一个浏览器；记录所有者、worktree、二进制、端口、日志和清理命令。

### Phase C — 主文档与交付

完成 §6 的主文档更新，复核实现描述与实际代码一致。若用户要求真实 Kimi 复验，可作为非阻塞人工验收；不为此调用付费模型。

---

## 5. 验证与交付门禁

### 5.1 最小自动验证

```sh
go test -count=1 ./internal/ui
git diff --check
```

本方案不改 Go 服务端，不默认运行全仓浏览器矩阵。若最终交付门禁要求全仓测试，单独记录其结果，不能把未运行写成通过。

### 5.2 必须附带的性能证据

最终摘要只保留无敏感信息的聚合值：

- 基线与候选的退出耗时、write 次数和逻辑输出量；
- 24/24 bash 标记、shell 标记、reset/WS 次数；
- 最大 backlog、最大单批大小、普通小消息 quiet 延迟；
- regular 对照和失败/未验证项。

### 5.3 通过条件

- Phase A0、A、B 全部满足；
- 没有遗留沙盒进程、监听端口、可执行文件、临时 profile 或 Go 构建缓存；
- 主工作区只包含本任务文件；
- 主文档、实现、测试和最终摘要口径一致。

---

## 6. 主文档同步更新（正式交付项）

### 6.1 `docs/API.md` — 必须更新

位置：Web TTY `compress` 与 **client consumption contract / Client-side bounds**（当前约 §5 Web TTY stream）。

更新内容：

- 把“每个 output chunk 都 awaited `term.write`”改为“原始 chunk 元数据有序保留，在背压边界前进行有界合批”；
- 说明 quiet/drain、流结束、reset/teardown 的 flush/discard 语义；
- 明确 2MB 仍覆盖 pending-decode + 所有 pending-write 批次；
- 明确 cursor 仍按原始逻辑 chunk 推进，不按合并后的 write 次数推进；
- 明确网络 frame schema、压缩格式、replay window、sync 和 dropped-byte 单位均未变化。

### 6.2 `docs/ARCHITECTURE.md` — 必须更新

位置：§5 Terminal Protocol Timing Specification，新增或扩展输出消费小节。

补充：

- PTY → ring/subscriber → deflate → pump quiet/batcher → xterm 的数据流；
- 为什么 fullscreen TUI 退出会形成 transcript 洪峰，以及为什么原生终端与 Web 的观感不同；
- 单 reader、原始 chunk 元数据、write chain、quiet flush、generation fence 和 backlog 的不变量；
- 合批发生在浏览器客户端，不改变服务端 replay 和 ring 架构。

### 6.3 `docs/PRD.md` — 必须更新

位置：§7 “已实现 PTY + Web TTY”及 §8 验收标准。

补充产品级规则：

- fullscreen TUI 退出写回整段历史时，Web UI 也应在可接受时间内返回 shell，不得出现几十秒的全量回放阻塞；
- 该优化不得丢弃用户历史、改变终端模式或牺牲 reconnect/scrollback 语义；
- 将同一 24,000 行用例 <=3s 和 regular 小对照列入对应验收证据。

### 6.4 `CHANGELOG.md` — 交付时更新

用一条 fix 记录说明：减少 fullscreen TUI 退出时浏览器小 chunk 串行绘制造成的长阻塞，采用有界合批，协议与历史内容不变。不得写成“修复所有 regular tail 重绘”。

### 6.5 不更新的文档

- `docs/plans/fix-issue114-tty-overflow/` 等历史计划保持当时事实，不回溯改写；
- `docs/IPADOS-UI-COMPATIBILITY.md` 及冻结机制不更新；
- `docs/TERMINAL_STATE_ROUTE_ANALYSIS.md` 等分析稿只有实际机制与其描述冲突时才另开文档任务，不夹带在本修复中。

---

## 7. 回退、资源与隐私

- **回退点**：只回退 compressed pump 的合批与调度代码，保留协议测试；不改变服务端和上游 CLI，因此回退面单一。
- **提交形态**：若用户要求提交，实现、直接测试和上述主文档可作为同一行为提交；性能原始日志、截图、临时 profile、构建缓存和临时认证文件不得混入。
- **模型与费用**：pi 使用本地 `!` bash 构造 transcript，不调用模型；Kimi 只查固定源码，不调用付费模型。
- **认证隔离**：沙盒使用独立配置根和假 daemon，不读取真实 token；前后只比较真实认证文件的名称、mtime、长度和哈希，不输出内容。
- **隐私**：最终计划/摘要不含 token、私网地址、主机名、本机用户名、真实会话正文、pi/Kimi session id 或终端截图。
- **清理**：先停自己启动的进程树并确认端口释放，再移除 worktree、二进制、配置根、浏览器 profile、临时目录和 Go 构建缓存；不触碰生产进程或其他任务目录。

---

## 8. 评审时必须回答的问题

1. quiet probe 在真实 DS 上是否既能及时绘制孤立小消息，又不会把持续突发切碎？
2. sync 前后强制切批并逐原始 chunk 记账，是否完整保留 W1 closing-sync 和 W8 mid-replay 的 cursor 语义？
3. reset/teardown 是否只丢弃旧 generation，而没有把旧批次“补画”到新 screen？
4. 原型 8 项失败是否全部由明确的行为修复关闭，而不是通过延长 settle/timeout 隐藏？
5. 最终收益是否仍来自 write 次数下降，而不是以丢失 transcript 或跳过绘制为代价？

---

## 9. Track B：regular backlog + reset + tail replay（不在本计划交付内）

### 9.1 对补充评审证据的判定

评审提供的 regular 沙盒数据支持以下路径**可达**：慢客户端 → feed backlog 超过 2,000,000B → 一次 `term.reset()` → 无 `since` 重连 → 64KiB tail replay。其主屏退出样本只有约 193–196B，且无清屏/alt-screen 序列，说明退出本身不是 transcript 来源。方法、聚合值和限制见附录 C，不再依赖临时评审或单独证据文件。

这些结果与源码一致，但本主线程未独立复跑，且它们仍有三个不能外推的边界：

1. 未还原报告者的 hidden-tab 节流或稳态输出来源，CPU 20x 只能证明慢客户端路径；
2. reset → ready 约 1.3–1.45s、64KiB 单次写入回调约 1003ms，并未解释报告中的几十秒；
3. 因此不能据此直接决定提高 backlog 阈值、删除 reset 或改变 tail replay；Track B 仍需先判定触发源和耗时组成。

### 9.2 Track B 的独立前置证据

后续若处理 issue #154 原文，必须先建立与之一致的 regular 复现并记录：

- regular pi、慢客户端或可验证的后台节流条件、稳态输出；
- `[tty] … resetting stream` 原因、`term.reset()` 次数、无 `since` 的 tail/catchup 重连次数；
- replayLogicalBytes/replayBytes/replayMs、实际 xterm 写入与可见重画耗时；
- 退出原始字节中无 transcript/清屏序列，区分“退出时发生”与“退出触发”；
- 若 reset 保留，必须说明为什么重画仍不可感知；若合批足以避免 2MB backlog，必须给出稳态数据，而不是用 fullscreen 结果推断。

只有这些证据齐全后，才能另立 Track B 的实现计划。**在该计划出现并通过其自身验收前，issue #154 不得因 Track A 合入而关闭。**

---

## 附录 A：原型 8 项失败映射

| 失败测试 | 被违反的不变量 | 正式修复点 | 断言要求 |
| --- | --- | --- | --- |
| B1 `ready.compress===true … cursor speaks inflated bytes` | 单个小帧应在 quiet 后及时绘制并按逻辑字节记账 | quiet 时立即 flush，不等待固定 4ms | `"hello"` 已绘制、cursor=105；另一 3x 帧 cursor=203，不得只增加等待 |
| B2 fencing `output of a fenced generation never paints or moves cursor` | 已进入 xterm 的内容可先绘制，但回调在 fence 后不得记账 | 让首帧及时进入 xterm；write continuation 继续逐 generation 判定 | `"late"` 已绘制且 fence 后 cursor 不变；不是通过禁止首帧绘制来通过 |
| B2 fencing `binary frame dispatched after the fence never enters pipe` | 首个正常帧与 fenced 帧必须严格区分 | 正常帧 quiet flush；旧 generation 直接丢弃 | 只绘制 `"first"`、cursor=105；不得把两帧合并后一起丢弃 |
| B1.6 `healthy compressed stream drains backlog to zero` | 孤立小帧也需最终排空，不能积压尾批 | 每个 quiet 点 flush 并扣减对应记录 | 50 帧全部交付、backlog=0、连接保留、cursor等于内容字节数；write 次数不得靠放大窗口掩盖 |
| v8 P2 `inflate read rejection on CURRENT generation resets visibly` | 错误前的健康帧必须保持原有可见顺序 | 在错误/reset 前先交付健康的当前 generation 内容，再 fence 错误代际 | `"ok"` 已绘制，随后可见错误、reset 和重连；不能丢失健康前缀 |
| W1 `replay burst + closing sync … cursor exactly on sync.offset` | sync 前后两个独立批次的 replay 不得因回调推迟而越过绝对 offset | sync 前尾包有序 flush；批次回调读取一次快照，批内逐记录分支判定 | 三段 replay 全绘制且 cursor 恰为 9000；新增 sync 前后两个独立批次用例，不只延长 settle |
| v8 `multi-frame burst … >=4MB paints every byte` | 持续大批后的尾批和 write chain 必须全部排空 | quiet/done 强制尾批 flush，保留原始记录顺序 | >=4MB 全量交付、backlog=0、无 reset；不得以剩余 41,928B 未绘制作为“性能优化” |
| W8 `mid-replay disconnect resumes at painted position` | 断连时 cursor 只能指向实际已绘制位置 | 断连前按实际回调完成记录 flush/记账，禁止未绘制内容提前占位 | reconnect 的 `since = BASE + painted`，不得回退到 replay start 或越过 painted end |

**共同约束**：以上修复不得通过删除断言、全局自动推进 timer 或单纯延长 `settle()`/超时完成；每项都必须证明其对应行为，而非只让测试变绿。

---

## 附录 B：Track A 的复现与证据口径

### B.1 环境与输出构造

- 独立 worktree、二进制、配置根、固定非生产端口和浏览器 profile；daemon 以 `ttymetrics` 构建，Chrome 159 + CDP，xterm 为 125×47。
- pi 1.8.0 fullscreen，`--offline --no-session` 并禁用工具/扩展；不调用模型。
- 对 `i=1..24` 执行以下 pi `!` bash 命令，每条 1000 行、每行 40 个 ASCII 字符，首条后用 Ctrl+O 展开，合计 24,000 行：

  ```sh
  !yes '0123456789012345678901234567890123456789' | head -n 1000; printf '\n__PI_BASH_DONE_%02d__\n' "$i"
  ```

### B.2 外层 shell 标记与计时点

初始输入是同一个交互 zsh 中的复合命令：

```sh
pi --offline --thinking off --no-session <其他禁用工具参数>; printf '\n__ISSUE154_SHELL_%s__\n' 'READY'
```

`;` 后的 `printf` 只在 pi 返回后由外层 zsh 执行，生成 `__ISSUE154_SHELL_READY__`。输入中只有格式串和独立参数 `READY`，没有完整标记，因此命令回显不会误触发完成条件。该标记不是 PS1/precmd、退出后补发命令或 pi 内部 `__PI_BASH_DONE_%02d__`。

**52,751.5ms / 1,790.9ms 均指 `ctrl-d-sent` 到外层 shell 标记首次进入 xterm write 完成回调的时间差**，不是进程退出、截图或 pi 内部 bash 标记耗时。

### B.3 回归残差来源

原型 `go test -count=1 ./internal/ui` 为 18/26 通过、8/26 失败，实际失败项即附录 A 的八项。真实 DS 测试 `multi-frame burst … >=4MB` 的断言 `every inflated byte reached the terminal` 记录为：

- 期望 4,367,304B，实际 4,325,376B；
- 因而残差 **41,928B = 4,367,304 − 4,325,376**，不是另行估算。

不同运行的外围输出可能不同，不对整会话逐字节相等作声明；候选内部“应用交付 = 实际写入 = 解析完成”及 24/24 bash 标记、外层 shell 标记完整性成立。每个版本只有一个性能样本，不据此声称覆盖所有设备或内容形态。

---

## 附录 C：Track B 的 regular 评审证据口径

以下来自 regular 评审记录，**主线程未独立复跑**：独立 worktree/配置根、headless Chrome + CDP、CPU 20x，regular pi；以独立 4MB 随机 base64 突发触发 backlog，未调用模型。

- 两次均出现 feed backlog 守卫、`term.reset()`、无 `since` 重连及 64KiB tail replay；reset → ready 约 1.3–1.45s，tail 写入回调约 1003ms。
- 服务端慢写按运行分别记录：pi 存活运行 `slowWrites=0 / maxWriteBlockMs=25`；纯 shell 4MB 突发运行 `slowWrites=1 / maxWriteBlockMs=2932`。
- regular 退出样本约 193B/196B，无清屏或 alt-screen 序列。
- hidden-tab 节流未复现；pi 稳态输出未自然触发 2MB backlog，2MB 来自独立突发。上述数字不能解释报告中的几十秒，也不能据此直接改阈值、删 reset 或改 tail replay。

评审与证据的必要口径已分别并入附录 A–C；本 PLAN 因此可独立保存和提交。

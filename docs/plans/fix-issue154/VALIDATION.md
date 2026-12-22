# Issue #154 Track A 验证摘要

**状态**：COMPLETED v5；Phase A0、Phase A、Phase B 与 Phase C（文档同步）已完成。本文只验收 fullscreen TUI 退出时的 transcript 洪峰（Track A）。regular backlog + `term.reset()` + tail replay（Track B）不在本计划交付内，issue #154 不得据此关闭。

## 1. 口径与环境

- 候选：`7891091` + `8f0977c` + `32ff0b5`（含 drain 死锁修复、两处 drain 确认修复与 ownership shadow 压缩）；基线：`17ff7c6`。
- 最终权威样本来自带埋点的沙盒 A/B：独立 worktree、`-tags ttymetrics` 二进制、配置根与日志，固定非生产端口并禁用 Portal 注册；串行运行 1 个 daemon 和 1 个浏览器，不连接生产实例。
- 最终带埋点 A/B 样本测于 `8f0977c` 期代码；`32ff0b5` 只触及 fatal drain 确认路径（A/B 运行 reset=0，从未进入该路径）与 ownership shadow 物理压缩（行为中性），故 Phase B 性能证据不受 `32ff0b5` 影响。
- fullscreen pi 1.8.0，最终运行实测 xterm 几何为 **125×44**；24 条 `!` bash 命令各产生 1000 行、每行 40 个 ASCII 字符，合计 24,000 行。首条后展开 transcript；live 阶段确认 **24/24** 标记后才发送 Ctrl+D。
- 退出耗时统一指 **Ctrl+D 发送 → 外层 shell 标记首次进入 xterm write 完成回调**，不是进程退出时间或人工观察时间。
- 每个版本仅有一个最终性能样本；下表不是多设备或多次运行的统计结论。最终带埋点运行是本文最终 A/B 的权威样本，历轮数据只用于定位与解释，不与它混为一次运行。

## 2. 最终同口径 A/B 结果

| 指标 | 基线 `17ff7c6` | 候选 `7891091` + 工作区修复 | 判定 |
| --- | ---: | ---: | --- |
| Ctrl+D → shell 标记 | 27,232.8 ms | **1,749.5 ms** | 候选满足 ≤3,000 ms |
| 真实 xterm writes（全程） | 3,963 | **202** | 候选满足 ≤300 |
| exit 段 writes | 3,770 | **68** | 记录值 |
| exit 段 write 回调总耗时 | 26,634.0 ms | **1,446.8 ms** | 记录值 |
| exit 段 inflated 逻辑输出量 | 3,772,085 B | **3,772,085 B** | 两版均通过 ≥1,000,000 B 健全性门 |
| exit 段字符数（entry = 回调） | 3,759,572 | **3,759,572** | 入口与回调字符数一致 |
| `term.reset()` 次数 | 0 | **0** | 两版均未观察到 reset |
| WS handshake 次数 | 1 | **1** | 两版均无 reconnect |
| 最大单批 | 不适用（未合批） | **66,490 字符** | 字符数不是 65,536 B 逻辑阈值 |

候选的 **24/24 bash live 标记**与**外层 shell 标记**均到达；基线外层 shell 标记也到达并用于上述计时。本文不展示或存档会话正文。

65,536 B 是泵按原始 inflated chunk 累计、在 read 之间检查的切批阈值；最后一个 chunk 可以使其越界，且 xterm 文本字符数不等于逻辑字节数。因此“最大单批 66,490 字符”不与 65,536 B 阈值矛盾。

### Backlog 数值峰值

| 版本 | total 峰值 | decode 峰值 | write 峰值 | 2,000,000 B 守卫 |
| --- | ---: | ---: | ---: | --- |
| 基线 `17ff7c6` | 161,726 B | 160,702 B | 1,024 B | **通过：峰值低于守卫** |
| 候选 `7891091` + 工作区修复 | **265,402 B** | 133,636 B | 132,924 B | **通过：峰值低于守卫** |

total、decode、write 分别报告各自运行内峰值，不作同一时刻求和解释；exit inflated 逻辑输出量也不是 backlog。最终运行已经直接记录数值峰值，不再仅依赖 reset/reconnect 的间接证据。

## 3. 纯调度延迟与 regular 对照

### 纯调度延迟（候选，直接埋点）

30 条孤立小 `printf` 标记共产生 **69 个 stall-flush 样本**：

| 样本数 | min | p50 | p95 | max | 门禁判定 |
| ---: | ---: | ---: | ---: | ---: | --- |
| 69 | 0 ms | 0.2 ms | **2.3 ms** | **4.5 ms** | **通过：p95≤5 ms、max≤20 ms** |

测量方法：沙盒泵内埋点在首 chunk 入批时以 `performance.now()` 记录 `batchStartPerf`；stall 定时器回调确认 read 仍 pending 且 batch 非空时，记录 `stallFirePerf - batchStartPerf`。只计 `chainBusy=false` 样本。这是 PLAN §3.2 所要求“批次建立 → quiet flush 开始”的纯调度口径，不是包含输入、PTY、WS 与 xterm 回调的端到端耗时。

早期普通小消息端到端上界仍保留为历史定位数据：30 个样本的 p50/p95/max 为 **8/15/16 ms**；它不是上述纯调度门禁的替代测量。

### regular 小对照

| Ctrl+D → shell 标记 | 基线 | 候选 | 门槛与判定 |
| --- | ---: | ---: | --- |
| regular pi | 92.6 ms | **90.1 ms** | **通过：候选 ≤250 ms** |

该对照只证明此 regular 小用例未新增 transcript 洪峰或明显退出回归，不验证 Track B 的稳态 backlog、reset 和 tail replay。

## 4. 门禁判定清单

| 门禁 | 最终证据 | 判定 |
| --- | --- | --- |
| fullscreen Ctrl+D → shell ≤3,000 ms | 候选 1,749.5 ms | **通过** |
| fullscreen 全程 xterm writes ≤300 | 候选 202 | **通过** |
| 24/24 bash 标记、shell 标记完整且无 reset | 标记均到达，候选 reset=0 | **通过** |
| exit inflated 健全性门 ≥1,000,000 B | 两版均 3,772,085 B | **通过** |
| backlog 峰值低于 2,000,000 B 守卫 | 候选 265,402 B；基线 161,726 B | **通过** |
| 纯调度 p95≤5 ms、max≤20 ms | 69 样本；p95=2.3 ms、max=4.5 ms | **通过** |
| regular 小对照 ≤250 ms | 候选 90.1 ms | **通过** |
| Kimi 付费端到端性能 | 未执行 | **未验证** |
| Track B backlog/reset/tail replay | 不在本计划交付内 | **未验证，不得关闭 issue #154** |

## 5. 自动验证记录

差量修复后的定向回归记录：

- drain 死锁修复及定向回归已完成；Node 套件 **66/66**。
- Go 测试全绿。
- `git diff --check`：通过。

本次文档回填没有修改生产代码或测试代码，也没有重新运行上述 Go/Node 套件；文档任务自身另做 diff/whitespace 与隐私检查。

## 6. 历轮失败与定位

以下均为聚合结果，用来解释最终门控为何必要，不应与最终权威 A/B 样本混为一轮：

| 迭代 | Ctrl+D → shell / write 次数 | 结论 |
| --- | --- | --- |
| 初始候选 | 35,666 ms / 1,889 | 固定 4 ms fallback 持续切批，批次恒为约 2 chunks / 2 KiB，合批失效 |
| 删除 fallback；stall quiet + 65,536 B 阈值 + 50 ms 年龄上限 | 21,258 ms / 511 | 有改善，但稳态 read 仍等待 write 回调 |
| 稳态 flush 解耦，不在 read 循环 await 回调 | 约 19.9 s / 519–526 | 回调解耦本身不足，在途批次仍会积累 |
| read 循环流水线化，stall 判定异步 | **未执行 Phase B** | 没有该版本的性能通过记录 |
| 门控前诊断运行 | 1,992 ms / 147 | reset=1 且洪峰丢弃，不满足完整性，不能判为通过 |
| 门控后、最终埋点前运行 | 1,725 ms / 203 | 无 backlog 数值峰值埋点；不是最终权威样本 |
| 最终带埋点运行（权威） | **1,749.5 ms / 202** | exit 段 68 writes；reset=0、WS=1，backlog 与纯调度门禁均有直接实测 |

门控后、最终埋点前那次 A/B 的基线为 **32,475 ms / 4,159 writes**，与候选 **1,725 ms / 203 writes** 同属较早运行；这些数值保留用于历史对照，不替代第 2 节的最终带埋点结果。

PLAN §1.1 与附录 B.2 的 **52,751.5 ms**（正文约写为 52.75 s）来自更早的调查沙盒；它与最终 A/B 的 **27,232.8 ms** 是同一基线提交 `17ff7c6` 的不同运行。两者口径与运行批次不同，不得混写、平均或相互替代。

## 7. 未验证与未闭合项

1. **Kimi 未做付费端到端测试**：只核对了固定版本源码中的同构退出路径，没有真实 Kimi 会话性能样本。
2. **单样本限制**：每个版本仅一个最终性能样本；regular 对照同样不能外推到所有设备、终端尺寸、内容形态或负载。
3. **Track B 未交付**：regular backlog + reset + tail replay 需要独立复现、计划与验收。Track A 的耗时、write 次数和 reset=0 不得用于宣称该问题已解决，也不得用于关闭 issue #154。

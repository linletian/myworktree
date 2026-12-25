# Issue #167 Web UI 实例生命周期状态机与状态展示 — 开发计划（草案 v4）

**日期**：2026-12-23
**状态**：APPROVED v4；第四轮独立复审结论为 APPROVE；Phase 0 设计交付与评审及 Phase A/B/C/D 产品实现与沙盒验收均已落地（见 §5.1、§11 与同目录 `VALIDATION.md`）
**Issue**：`Refs` [linletian/myworktree#167](https://github.com/linletian/myworktree/issues/167)
**分支**：`plan/issue167-web-ui-lifecycle`
**基线**：`25fcc53`（`develop`）

---

## 0. 目标、范围与停止条件

### 0.1 用户结果

把 Web UI 实例从创建、启动、就绪、停止到终态的过程做成一套可预测的状态机：

- 慢设备上 dsh-web 启动接近 20 秒时，用户始终能看到“正在启动”、经过时间和可执行的下一步，第一次 Start/Restart 不会被误认为失败。
- 启动、停止请求发出后立即出现反馈；在同一 daemon 的受管操作路径上，重复点击、跨标签页竞争和迟到响应不会制造第二个进程或弹出误导性错误。
- 运行中、页面加载中、健康异常、停止中、已停止、失败和自行退出具有一致且互不混淆的表现。
- dsh-web 与 opencode-web 共用生命周期展示和操作规则；Restart 换 ID 后，所有旧页面都能收敛到当前实例。
- UI 设计稿、主文档、实现和验收矩阵同步更新，均为正式交付项。

### 0.2 已确认事实与第一轮评审处置

Issue #167 已有 HTTP 与真实浏览器证据：第一次 Restart 后端成功；沙盒 `starting` 约 6.5–8.3 秒，慢设备接近 20 秒；透明状态点、残留 stopped 标题、第二次点击报错和换 ID 共同造成“第一次失败”的误判。

第一轮独立评审的六项阻断意见经主线程对照源码复核均成立，本版作如下结构性修订：

1. 启动中取消不再只依赖 `m.running`：增加覆盖“记录可见前 → Spawn → 句柄注册”的启动操作协议。
2. 在同一 daemon 的受管操作路径上，`failed` 成为可 Start 终态前必须完成存活进程的有界回收，并隔离迟到的 ready/publisher 写入；daemon 崩溃恢复的记录收敛例外单独标识。
3. `stopping` 由统一迁移仲裁保护；真实 Web driver 的退出回调、Stop 错误和有界 reap 纳入范围。
4. Restart 改为按当前 ID 串行化，并在 Spawn 前原子提交替换记录；并发和落盘失败不得各自拉起进程。
5. 完整实例 tombstone 改为独立的 **replacement alias 映射**；刷新响应同步携带映射，在选择修正前完成旧 ID 接续。
6. `stopping` 纳入 daemon 启动恢复，避免重启后永久等待。

评审指出的 pending 归属、iframe 导航代际、后台清理、测试 Skip、存储兼容和退出码 0 问题也在本版闭合。

第二轮复审进一步要求：操作锁不得跨进程等待；Stop 等待必须有界且后台回收只能有一个 owner；stopping 的最终意图必须持久化；启动提交失败必须释放 startOperation；实例列表必须来自单一快照；替换复核不得自等待。本版逐项补齐。对于 `cmd.Start` 后 daemon 崩溃的残留进程识别/回收，本版明确收窄承诺并列为独立后续任务，不用状态文案冒充已解决。

第三轮复审指出 stopOperation 缺少失败后再次调用 Kind.Stop 的 attempt 合同，以及普通新建 Start 在响应前没有服务器 ID。本版增加顺序化 stopAttempt/retry 通知和客户端 createPending；同时把 abortBeforeCommit 严格限定为 pre-commit，并收窄所有崩溃恢复相关承诺。

此处记录的是计划修订，不代表产品问题已经修复。

### 0.3 默认产品决策

- 沿用后端现有七态：`starting / running / unhealthy / stopping / stopped / failed / exited`；不新增持久化的 `restarting`、`loading` 或 `deleting` 状态。
- `stopped / failed / exited` 的主操作文案统一为 **Start**，继续调用 Restart 能力；`running / unhealthy` 不提供 Restart。
- `starting / running / unhealthy` 均允许 Stop；启动中 Stop 表示取消启动。`stopping` 禁止 Start/Delete，停止失败后允许重试 Stop。
- Restart 继续换新实例 ID；替换关系使用独立的最小 alias 映射，不在本次改为稳定实例 ID。
- 后端是进程生命周期和启动超时的唯一事实源；浏览器只维护操作 pending 与 iframe 导航状态。
- 实例 tab 与操作按钮使用共享状态矩阵；主面板改造覆盖 dsh-web / opencode-web。共享后端合同的修改必须回归 PTY，但不重写 PTY 的终端、日志或传输设计。

### 0.4 允许修改的模块

正式实现原则上仅限：

- `internal/framework/`：统一迁移仲裁、启动操作、Stop/Restart 串行化及直接测试；
- `internal/store/`：replacement alias 的持久化、tab_order 替换和删除回收；
- `internal/app/`：实例 API 状态冲突、替换响应、Web info 字段、退出码及直接测试；
- `internal/instance/dsh_web/`、`internal/instance/opencode_web/`：启动上下文、有界 Stop、退出/失败事件接入统一仲裁及直接测试；
- `internal/instance/pty/`：仅在共享 Kind/Stop 合同需要时做最小适配和回归；
- `internal/ui/static/index.html`：共享展示映射、替换接续、tab、操作按钮与 pending 状态；
- `internal/ui/static/kinds/dsh_web.js`、`opencode_web.js`：统一主面板、iframe 导航和轮询收敛；
- `internal/ui/` 现有 Go/Node 测试入口与 `testdata/`：直接相关行为测试；
- `docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`、`CHANGELOG.md`：§7 所列主文档更新；
- `docs/plans/fix-issue167/`：本计划、UI 设计稿及必要验证摘要。

不引入新依赖，不迁移前端框架，不建立新的诊断系统。

### 0.5 非目标

- 不优化 dsh/opencode 的进程启动速度，不放宽 ready 超时或健康阈值。
- 不实现 running/unhealthy 实例的“先停止再启动”式 Restart。
- 不调整 Portal、认证、scope 限制、daemon reconcile 的既有总体策略；仅把新增的持久化 `stopping` 纳入现有 stale 状态恢复。
- 不处理尚未定性的 dsh `transport failure`；稳定复现后另立任务。
- 不清理历史遗留孤儿进程，不修复无关 kind 的既有缺陷。
- 不新增 daemon 崩溃后残留子进程的识别、回收或 reattach，包括 `cmd.Start` 已成功但 Manager 尚未注册句柄的窗口。该窗口是明确未覆盖风险；本计划的“无第二进程/终态可信”承诺只覆盖同一 daemon 内新建的受管操作路径，crash 恢复记录不得被解释为已完成 OS 进程核查。
- 不调整冻结的 iPadOS UI 兼容性机制、设计稿、诊断、测试和验收口径；只做实例状态区域的新设计与既有窄屏回归。
- 不修改生产 daemon，不在主工作区运行测试服务。

### 0.6 停止条件

- 本计划未获复审 APPROVE，或 Phase 0 的 UI 设计未确认时，不进入产品实现。
- 任一纳入范围的同一 daemon 启动、停止、失败或 Restart 路径无法证明“进程归属唯一、终态可信、迟到事件无效”时，停止该阶段并回到设计评审；§0.5 明确排除的崩溃残留窗口不得被写成已验证。
- 达到 §8 的定向测试、单浏览器真实流程、设计一致性和主文档门禁后停止。

---

## 1. 状态机与统一迁移仲裁

### 1.1 状态迁移

```text
stopped / failed / exited
          │ Start（Restart 能力）
          ▼
       starting ────────► running ⇄ unhealthy
          │                 │          │
          │ Stop            │ Stop     │ Stop
          └─────────────────┴──────────┴──► stopping ──► stopped（用户取消/停止完成）
          │                 │          │        │
          │                 └──────────┴────────┴──► failed（存活进程失败并回收完成）
          │
          ├──────── 尚未启动进程的 Spawn 失败 ──► failed
          └──────── 非停止请求的进程自行退出 ──► exited

running/unhealthy 下非停止请求的进程自行退出 ──► exited
```

规则：

1. 只有 `stopped / failed / exited` 可 Start；`starting / running / unhealthy` 可 Stop。
2. 在同一 daemon 的受管操作路径上，尚未创建进程的启动失败可直接 `failed`；只要进程可能已经启动，失败路径必须先进入有界 teardown，确认回收后才能成为可 Start 的 `failed`。§2.5 的 daemon 恢复只产生带未确认诊断的记录收敛例外，不构成回收证明。
3. 在同一 daemon 的正常操作路径上，`stopped` 表示用户停止/取消完成，`exited` 表示无停止意图的自行退出。停止期间收到进程退出事件，按持久化的最终意图落成 `stopped` 或 `failed`，不先暴露一次误导性的 `exited`。
4. `unhealthy` 保留进程和可 Stop 能力；健康恢复回到 `running`。
5. 进入 `stopping` 时同时持久化 `termination_intent=user_stop|start_cancel|failure_teardown`。该字段只表达最终意图，不能用 `last_error` 猜测：用户停止 unhealthy 实例也可能带历史错误。Stop 重试、迟到退出事件和 daemon reconcile 都读取同一意图；自动失败回收重试后仍落 `failed`。
6. `stopping` 是真实可轮询状态。停止失败保留 `stopping + termination_intent + last_error`、运行/启动句柄和重试入口，不得伪报 `stopped`。

### 1.2 单一迁移仲裁器

所有 ready、Publisher、健康轮询、进程 wait、ready timeout、Stop 和 daemon reconcile 的状态写入必须经过同一个按实例仲裁入口：

- 每次 Start 分配内存中的 `lifecycleGeneration`；同一 ID 只对应一次启动代际，Restart 通过新 ID 隔离旧代际。
- `runningInstance`、启动操作和 `kindPublisher` 都绑定 `{id, generation}`；写入时同时核对 ID、代际、当前状态和允许的源状态。
- `MarkRunning` 只接受当前代际的 `starting → running`；进入 `stopping` 或终态后，迟到的 ready/MarkRunning 只记录诊断，不改状态。
- 进程退出、失败和用户停止按当前停止意图仲裁；旧代际或已完成操作的回调不得清除新错误、删除新句柄或复活实例。
- Publisher 绑定前发生的事件由 ReadySignal、进程退出状态和下一次 Status 对账，不能把“一次性推送一定送达”作为正确性前提。
- 任一终态事件都要结束对应 ready 等待和 watcher；自然退出不得继续等满 ready 超时。
- 状态保存失败必须返回给操作所有者。初始 `stopping + termination_intent` 保存失败时不得发送进程信号；最终状态保存失败时保留实际退出证据，期间不得允许再次 Start。
- 每代际最多只有一个 persistence retry owner，使用既有轮询或 100ms 至 2s 的有界退避完成最终落盘；其他回调只补充进程事实，不创建额外恢复循环。持续故障下保持 stopping 和可见错误，禁止热重试。

### 1.3 锁与等待边界

- 以实例当前 ID 为单位的操作锁只保护 claim、代际检查、所有权提交和注册表变更；Store 乐观版本仍作为持久化原子性保障。
- 持有任何全局状态锁或按实例操作锁时，都不得执行 cancel、信号、Kind.Stop、Spawn、HTTP 调用、进程等待、启动完成等待或 `wg.Wait()`。这些动作先在锁内确定 owner，再释放锁执行。
- Publisher/进程 wait 回调进入仲裁器时只需要短暂的代际检查，不获取 Stop 正在跨等待持有的锁；进程事实先写入操作状态，最终提交由唯一后台 owner 完成。
- `runLifecycle` 只发布 timeout/状态事件，不能调用会等待自身 `wg` 的 Stop。失败清理由独立 teardown owner 执行，所有等待路径都必须避免自等待。
- 进程已经退出但状态落盘失败时，重试 Stop/状态对账只能完成清理和落盘，不能再次 Spawn。

---

## 2. 启动取消、停止与失败回收协议

### 2.1 从记录创建到句柄注册的启动操作

每个 Start 在记录可见前建立按 ID 可查的 `startOperation`，至少包含独立 context、cancel、generation、完成信号和迟到句柄归属：

1. 启动 context 由实例操作拥有，不能直接使用会因浏览器断开而取消的 HTTP request context。
2. `starting` 持久化、preStart、版本/overlay 校验、`cmd.Start` 和 Spawn 返回后的句柄注册都使用同一代际。
3. dsh/opencode 的 preStart、dump-config 和其他阻塞启动步骤必须响应该 context，并保留各自原有超时；驱动不能以 `context.Background()` 绕过取消。
4. Spawn 返回后、注册句柄前再次检查取消状态。若已取消，新句柄只进入回收路径，不发布 running、不注册可导航 proxy。
5. 迟到 ready、Publisher 或健康事件由 §1.2 隔离；启动操作完成后才从启动操作表移除。
6. 每个 startOperation 都有唯一、幂等的 `abortBeforeCommit/complete` 出口。普通 Start 首次记录保存失败、Restart 原子提交失败及其他 **pre-commit** 返回，都必须取消 context、关闭 done、唤醒等待者并移除注册项；此时尚未 Spawn，不存在迟到句柄。后续操作不得再认领旧 generation。
7. 记录提交后的 preStart、版本/overlay 校验、cmd.Start 和其他启动失败不能 abort 掉可见记录：必须经仲裁器落 failed，或在已收到用户取消时落 stopped，再执行 startOperation.complete。这样可见 starting 不会失去操作 owner。

### 2.2 启动中 Stop

- Stop 先在短锁内通过启动操作/运行句柄联合注册表认领当前代际，并持久化 `stopping + termination_intent`；找不到当前操作时才按 not-found/终态规则返回，不能对 visible starting no-op 成功。
- 若 Spawn 尚未返回，原 Start owner 始终保留迟到 Spawn 的回收责任。Stop 只在释放锁后 cancel，并有界等待 startOperation.done；它不会接管为第二个回收 owner。
- 若 Spawn 在取消后仍阻塞，Stop 请求在确认上限后返回“停止仍在进行”，记录保持 stopping。原 Start owner 在后台继续等待；Spawn 最终返回时按取消意图回收，不能提前写 stopped。
- Spawn 未完成时，重试 Stop 只重新 cancel 并有界等待同一个 startOperation；进入 stopOperation 后则按 §2.3 的 stopAttempt/retry 通知再次执行 Kind.Stop。两者都不创建第二个回收 owner。
- 若句柄已注册，则认领或加入该代际唯一的 stopOperation，走与 running 相同的有界停止。所有请求等待同一个 done；后台 owner 不受单个 HTTP 请求返回影响。
- 进程从未启动时直接完成 stopped；进程曾启动时确认退出和资源回收后才完成 stopped。ready 与 Stop 竞争由仲裁器决定，取消获胜后不得再出现 running。

### 2.3 有界 Stop、stopAttempt 与重试

- 修改 Kind 合同：Stop 成功后不再调用；返回错误时允许同一存活句柄重试。两个 Web driver 的 Stop 必须可重入安全、重复信号安全。
- 同一 generation 只有一个 stopOperation 和一个后台 teardown owner，但其生命周期内包含顺序化的 `stopAttempt{sequence, done, error}`。整个 stopOperation.done 只在可信终态关闭；每次 attempt 有独立的完成通知。
- attempt 进行中，并发 Stop 只等待当前 attempt。attempt 失败后关闭该 attempt.done、保留 stopOperation 和句柄；Retry 通过明确的 retry 请求/channel 通知同一个后台 owner 开启下一 sequence，并再次调用 Kind.Stop。多个并发 Retry 合入同一下一次 attempt，不能只返回旧错误。
- 每次 attempt 先核对进程退出事实；若已退出，只完成清理/落盘，不重复信号。自动 failure_teardown 的 Retry 沿用持久化 termination_intent，成功后落 failed；user_stop/start_cancel 成功后落 stopped。
- 若初始 `stopping + termination_intent` 持久化失败，不发送信号，当前 attempt 以错误结束并释放尚未生效的 stopOperation/owner，记录保持原状态；后续 Stop 可重新提交一个全新的首次 attempt，不会认领一个永久等待的旧操作。
- 操作锁在调用 Kind.Stop 前释放，进程 wait/Publisher 回调无需获取该锁即可报告事实。SIGTERM、grace 后 SIGKILL、进程 reap 和 proxy/资源释放都返回真实结果；SIGKILL 后也不得无限等待。
- Stop HTTP 请求只对有界等待负责；超时不断言停止完成，也不取消后台 owner。最终状态由仲裁器写入一次，资源清理只执行一次。

### 2.4 ready 超时与运行失败

- ready 超时不再先 `failed`、删句柄后留下活进程。若进程可能存活，进入带失败原因的 `stopping`，由独立 owner 完成回收后落 `failed`。
- proxy failure 等 driver 内部失败同样先表达 teardown 意图；进程 wait 确认后再发布最终 `failed`。不得先暴露可 Start 的 failed。
- Spawn 明确在进程创建前失败时才可直接 `failed`；部分启动结果不明时按“可能存活”处理。
- timeout-vs-ready、failure-vs-Stop、failure-vs-Restart 均由代际和停止意图仲裁，旧 ready/Status 不得覆盖最终状态。

### 2.5 daemon 重启恢复与未覆盖窗口

- `ReconcileRunningOnStartup` 把持久化 `stopping` 与 `running/starting/unhealthy` 一样纳入 stale 处理。
- 对 stopping 读取持久化 `termination_intent`：`user_stop/start_cancel → stopped`，`failure_teardown → failed`；自动失败回收不会因重启变成用户停止。缺少 intent 的历史/损坏记录按现有保守恢复策略处理并写明原因，不猜测。
- 当前没有 shipped kind 实现 RestartSurvivor，因此 stale 记录按现有策略收敛，UI 不永久等待。恢复记录附带“daemon 重启前最终结果未确认”的诊断；这与正常同 daemon 路径的 stopped/failed 回收证明不同。
- **明确未覆盖风险**：daemon 在 `cmd.Start` 成功后、Manager 注册句柄前崩溃，可能留下无法识别的子进程。本计划不新增该场景的 PID 核查、跨平台回收或 reattach，也不保证恢复后 Start 不会与这种崩溃残留并存。
- 因此，恢复后的 stopped/failed 只表示管理记录已收敛，不宣称该崩溃窗口的 OS 进程已回收。真实验收不得把 §0.5 排除窗口写成通过；若后续要提供该保证，必须另立带进程所有权/崩溃取证的计划。

---

## 3. Restart 原子替换与 alias 协议

### 3.1 存储模型

新增独立映射，而不是把旧实例留在 `instances`：

```go
Replacements map[string]string `json:"replacements,omitempty"` // historical ID -> current visible ID
```

规则：

1. `instances` 永远只含当前可管理实例；replacement alias 不是实例、没有独立状态、不能 Spawn/Stop/Delete，也不会被旧二进制误列为实例。
2. 新实例保留 `restarted_from=<immediateOldID>` 用于展示；`restarted_to` 不再承担查询索引。独立映射是旧 ID 接续的事实源。
3. 每次替换把所有指向旧当前 ID 的 alias 和旧当前 ID 本身直接改写为新 ID，因此查询最多一跳，不需要链式跟随或中间 tombstone 删除。
4. alias 只保存两个 ID，不保存 Env、KindBlob、路径或历史错误。当前实例长期存在并持续 Restart 时，映射条目随历史 ID 数量线性增长；删除当前实例时回收整条别名集合。本计划接受这一明确代价，不宣称固定条目上限。
5. 旧版本读取新 state 时忽略未知 `replacements` 字段，看到的仍是当前实现已有的“旧实例删除、新实例存在”；降级会失去旧 ID 接续，但不会列出假实例或重复启动旧记录。

### 3.2 Restart 原子顺序

Restart 仅接受当前可见的 `stopped/failed/exited` 记录，并对 old current ID 与其他生命周期操作串行化：

1. 重新加载并确认记录仍为当前、仍为可 Start 终态；old alias 请求只返回 410，不借旧 ID 再执行 Restart。
2. 分配 new ID，建立对应 startOperation。
3. 用一次 `SaveWithVersion` 原子完成：
   - 从可见实例中移除 old 记录；
   - 添加带相同配置和 `restarted_from=oldID` 的 new `starting` 记录；
   - 将旧 alias 集合及 oldID 直接指向 newID；
   - 在 `tab_order` 原位置以 newID 替换 oldID，不追加重复项。
4. 原子提交失败时不 Spawn，旧记录和 tab_order 保持可用；立即调用 §2.1 的幂等 abortBeforeCommit，取消 context、关闭 done、唤醒等待者并移除 new startOperation，再返回真实错误。普通 Start 的首次记录保存失败走同一出口。
5. 提交成功后才进入 §2 的 Spawn。Spawn 失败只产生一个可见的 new `failed/stopped` 记录，alias 始终有效；old 不再成为第二个可 Start tab。
6. daemon 在提交前崩溃等价于未开始；提交后、Spawn 前崩溃由现有 stale starting 恢复收敛 new 记录，alias 仍指向 new。
7. old kind 资源只由 old 记录的替换路径清理一次；new 进程/记录的所有权从原子提交起唯一。

Restart 与 Delete/Stop 交叉时由同一操作锁和持久化状态判定先后：替换先提交则旧 ID 返回 410；Delete 先完成则 Restart not-found；任何一侧失败都不能产生无主新进程。

### 3.3 API 入口矩阵

实例列表通过一个 `Manager.Snapshot()`（或等价单次 Store.Load）同时取得 `instances / replacements / version`，并传播读取错误。禁止分别调用 List 和再次 Load 后拼成混合代际响应；读取失败不能伪装成空 replacements。

| 入口 | 当前 ID | replacement alias | 真正未知 ID |
|---|---|---|---|
| `GET /api/instances` | 从同一快照返回当前实例、replacements 和 version | 不生成实例行；只在同一快照映射中出现 | 不出现 |
| Start/Restart/Stop/Delete | 按状态机执行或结构化 409 | `410 instance_replaced`，带当前 `new_id` | 既有 not-found 错误 |
| dsh/opencode info、scope、launch/install | 按当前状态响应 | 同样的 410，不返回旧地址 | not-found，不返回地址 |
| reorder / stats / 普通列表消费者 | 只接受或返回当前 ID | 不占顺序、不统计、不生成资源操作 | 按既有未知 ID 规则 |
| PTY input/log/WS/SSE 等既有流协议 | 保持既有合同 | Web UI 必须先完成替换再调用；为控制协议变更范围，旧 ID 在这些非 Web 入口保持既有 unknown-ID 行为，并在 API 文档明确 | 保持既有合同 |
| CLI/MCP | 只操作当前实例 | 不产生自动 Restart 等副作用；按明确 not-found/替换错误处理 | not-found |

410 响应至少为：

```json
{"error":"instance_replaced","id":"<oldID>","new_id":"<currentID>"}
```

非法状态使用：

```json
{"error":"invalid_instance_state","id":"<id>","status":"starting"}
```

`status=exited` 时 API 始终返回 `exit_code`，包括 0；其他状态不改变现有 omitempty 规则。

### 3.4 刷新时先接续，再修正选择

`GET /api/instances` 同步返回 `replacements`，避免旧页面必须等待一个可能被取消的 info 请求：

1. 前端保留 `lastKnownByID={id: {kind, worktree_id}}`。每次 refresh 使用同一快照中的 instances/replacements；只要 active ID 出现在映射中就优先解析，即使异常响应同时残留旧实例行也不继续信任旧行。
2. 目标存在时，用 last-known kind 停用旧 renderer、销毁旧 frame，再原子选择当前 ID；随后清理不再需要的旧 lastKnown 条目。只有确认 not-found/删除时才走普通选择修正。
3. 若映射目标缺失，保留本地占位并登记一次性 replacementRetry，不自动选择无关实例。当前 refresh 内不得 `await refresh()`：single-flight 会返回自身 Promise。复核只能在当前 finally 清理 refreshInFlight 后调度一次，或使用带序号的独立单次 API 查询；全程不得重叠 refresh 或自等待。
4. 下一份一致快照恢复目标后完成接续；仍缺失则显示“替换目标暂不可用”并提供手动 Retry，不跳到无关实例。replacementRetry 受 active ID 和 refresh 序号保护，用户手动切换后取消。
5. replacements 直接指向当前 ID，覆盖连续 Restart、唯一实例和多实例页面。迟到的 410 走同一接续 helper并核对操作 generation，用户已切换后不得强制跳回。
6. alias 随当前实例删除而回收；此后旧 ID 是 not-found。确认 not-found、替换完成且旧 renderer/frame 销毁后，都清理对应 lastKnownByID；长期页面不因 Restart/Delete 累积无用元数据。

### 3.5 Web info 就绪字段

- `starting`：不就绪字段为空。
- `running`：仅在当前实例确实可导航时返回 `iframe_src` 与 kind 所需端口字段。
- `unhealthy`：保留当前实例地址供既有 iframe 使用。
- `stopping / stopped / failed / exited`：不就绪字段为空。
- replacement alias：410，不返回过期地址。

---

## 4. 前端状态、展示与交互

### 4.1 三个正交维度

| 维度 | 来源与身份 | 规则 |
|---|---|---|
| `status` | 后端七态 | 唯一进程生命周期事实源 |
| `pendingAction` | 当前浏览器；已有实例为 `{id, action, generation}`，普通新建为 `{createPending:true, worktreeID, action:"create", generation}` | 第一次点击时同步建立并禁用对应提交入口；响应、错误、轮询证明已进入目标状态或有界确认超时都能释放。超时只显示“结果未确认”，不推断成功/失败 |
| `frameState` | 当前浏览器；`{id, navigationGeneration, state}` | `idle/loading/ready/error`；只描述 iframe 文档，不回写进程状态 |

所有 Start/Restart/Stop/Delete 调用，包括 dsh 缺失依赖恢复，必须走同一 operation helper；Restart 成功后使用响应的 new ID，不能再 `selectInstance(oldID)`。实现中活跃 pending 按操作键存入 `pendingActionsByKey`（`inst:<id>:<action>` 或 `create:<worktreeID>`）避免不同实例互相覆盖槽位与超时定时器，`pendingAction` 保留为最新活跃 pending 的单对象镜像（记录见 §11 PR #182 评审修复轮）。

普通新建 Start 在第一次点击、任何 `await` 之前建立 createPending，因此 deferred 响应期间的双击只发送一次 POST。响应返回后把该 pending 映射到服务器实例 ID；失败或网络不确定时走有界确认和刷新，不自动重发创建请求。不同浏览器标签页分别点击普通 Start 表示两个独立创建意图，本计划不为它们添加跨标签页幂等键；只有同一浏览器的重复提交被合并。

### 4.2 统一展示与操作矩阵

| 状态 | 标签与可访问文本（2026-12-24 owner 修订） | 主面板 | 操作 |
|---|---|---|---|
| `starting` | tab 蓝色圆点＋实例名（`title`/`aria-label` 含 Starting） | `Starting <kind>…`，基于 `created_at` 的经过时间与旋转圆环弧图标（无底色框） | Stop；禁止 Start/Delete |
| `running` | tab 绿色圆点＋实例名（`title`/`aria-label` 含 Running） | iframe ready 后直显；文档 loading 时显示同一圆环弧界面加载中图标 | Stop；禁止 Start/Delete |
| `unhealthy` | tab 琥珀色圆点＋实例名（`title`/`aria-label` 含 Unhealthy） | 保留 iframe，顶部琥珀色警示横幅（左 22px 环＋感叹号图标＋右侧左对齐标题/说明与 `last_error`，不含 `instance:` 行，不盖 iframe 遮罩）；无存活 iframe 时回退全屏居中状态卡 | Stop；禁止 Start/Delete |
| `stopping` | tab 蓝色圆点＋实例名（`title`/`aria-label` 含 Stopping） | 保留旧 iframe 时顶部浅蓝横幅（左 22px 环＋方块图标＋右侧左对齐标题/不可交互说明与可选 `last_error`），下方旧 iframe 压暗（`opacity: 0.55`）且 `pointer-events: none`；无存活 iframe 时回退全屏居中静态环＋方块卡 | 禁止 Start/Delete；失败可重试 Stop（按 `stop_attempt_failed`） |
| `stopped` | tab 灰色圆点＋实例名（`title`/`aria-label` 含 Stopped） | 明确的已停止面板＋同环几何的静态空心环图标（绝不旋转、无底座框） | Start、Delete |
| `failed` | tab 红色圆点＋实例名（`title`/`aria-label` 含 Failed） | 显示失败原因、静态环＋叉图标；保留缺失 dsh 恢复流程 | Start、Delete |
| `exited` | tab 深灰圆点＋实例名（`title`/`aria-label` 含 Exited） | 显示自行退出、静态环＋箭头图标及包括 0 在内的退出码 | Start、Delete |

共同要求：

- 按 owner 2026-12-24 复测指令，tab 可见内容恢复经典“状态圆点＋kind 徽章＋实例名”（不显示文字状态标签；圆点尺寸 8px，`starting`/`stopping`/`unhealthy` 均补齐背景色变量不再透明缺失）；英文状态文本提供在 tab `title`/`aria-label`，主面板标题明确写出状态文本，不仅靠颜色区分。
- **保留 iframe 时的横幅版式（owner 2026-12-25 确认，`status-banner-layout.png`）**：有 iframe 保留的 `unhealthy` / `stopping` 不用全屏居中样式，顶部横幅为“左 22px 圆环图标 + 右侧左对齐文字块”（第一行粗体标题+浅色说明同行，失败时第二行等宽 `last_error`），横幅内不含 `instance:` ID 行、不重复放操作按钮（沿用右上角按钮）。后端只持久化 `stop_attempt_failed` 布尔值而无 attempt 次数计数，因此横幅不硬编码 `Attempt N` 数字以免伪造次数。
- 主面板全屏状态卡共用一套 36px 圆环线条图标（`viewBox 40`、`r=16.25`、`stroke-width 3.6`、`currentColor`、无背景填充与边框盒）：只有 `starting`/文档加载弧旋转（`prefers-reduced-motion` 下静帧为弧），`stopping`/`stopped`/`failed`/`exited`/`unhealthy` 分别为静态环＋方块、空心环、环＋叉、环＋箭头、环＋感叹号。契约见 [status-icon-family.png](design/status-icon-family.png)。
- **图标位置锁定（owner 2026-12-24 补充指令）**：整屏状态卡使用固定网格行轨 `minmax(0, 22%) 36px auto auto auto minmax(0, 1fr)`——图标钉在固定高度的第 2 轨（标题、详情、Reload 依次钉在第 3–5 轨），底部 `1fr` 弹性行先吸收剩余高度；下方说明/`last_error`/`exit_code`/恢复诊断行数变化不再触发整堆居中重排，图标相对页面/卡片高度的纵向位置恒定。文本极端超长时卡片内滚动（`overflow-y: auto`＋`align-content: start`），紧凑横幅仍用 flex。
- 每次渲染完整覆盖标题、图标、说明、计时和按钮，不能残留上一状态。
- daemon 恢复得到的 stopped/failed 显示“重启前最终结果未确认”的诊断，不使用“进程已回收”措辞；其未覆盖风险按 §2.5 展示。
- 后端执行相同操作矩阵；409/410 是并发收敛路径，不用 `alert()` 作为正常反馈。
- 动画遵守减少动态效果偏好；窄屏只验证不溢出。

### 4.3 iframe 导航代际

- 每次首次导航、Reload 或 Retry 都递增 `navigationGeneration`；设置新 src 前同步复位为 loading。
- load/error 回调同时核对实例 ID、iframe 元素身份和 navigationGeneration；初始空文档及旧导航事件不得完成新一次加载。
- `ready` 只表示浏览器触发了当前导航的 load，不代表上游应用内部 WebSocket 正常。
- `error` 只由实际可观察的 iframe error 或明确的父页代理错误触发；浏览器 HTTP 错误事件行为未被证明时，不宣称能识别所有 HTTP 失败。
- 长时间 loading 只显示“界面加载时间较长”并提供 Reload；不改写后端状态。Reload 使旧代际失效。

### 4.4 全部已跟踪 Web 实例的清理

- 每次 refresh 对所有已跟踪 Web ID 做一次轻量状态对账：进入 stopped/failed/exited 时销毁对应 iframe并停止其轮询，不要求它必须是 active。
- replacement/disappeared ID 按 §3.4 处理；网络失败保留最后已知状态，不误判停止。
- Web 展示新增 unknown/not-found/replaced 分支；不得直接复用“unknown 即 terminal”的 PTY 安全分类来生成文案。PTY 的现有分类和传输清理保持不变。
- info/scope 等周期请求仍只对 active 实例运行，避免把全量清理变成全量轮询。

### 4.5 超时归属

- 后端 ready 超时是启动失败的唯一判定；删除 Web renderer 独立的“实例启动 60 秒失败”结论。
- 后端仍为 starting 时持续显示启动中；可以提示启动较慢，但不伪造百分比或失败。
- running 后的文档加载时间只属于 frameState；frame 超时不等于实例启动失败。

---

## 5. UI 设计更新（Phase 0 正式交付与实施门禁）

### 5.1 设计产物

在 `docs/plans/fix-issue167/design/` 新增并评审：

- `instance-lifecycle.figcraft`：可编辑源文件（FigCraft）；
- `instance-lifecycle.png`：状态总览导出图；
- 必要的局部导出图：慢启动、停止中、失败、替换接续；
- 在本 PLAN 补充最终设计链接和评审结论。

设计源文件与导出图必须同步；视觉变更后实际重新打开源文件并导出检查。

**最终设计链接**（T01 实际产物，2026-12-23 初版评审通过；2026-12-24/25 经 owner 指令修订后已同步重出，当前源文件经 `figcraft-cli info` 实测为 **7 页 / 1551 节点**）：

- [instance-lifecycle.figcraft](design/instance-lifecycle.figcraft)：可编辑源文件（7 页，含第 6 页图标/圆点合同与第 7 页横幅版式）
- [instance-lifecycle.png](design/instance-lifecycle.png)：七态总览（已含修订后标签圆点与图标图例）
- [starting-slow.png](design/starting-slow.png)：慢启动、经过时间与取消入口
- [stopping-retry.png](design/stopping-retry.png)：停止、失败原因与 Retry Stop
- [failure-exit.png](design/failure-exit.png)：unhealthy / failed / exited 差异与 `last_error`、`exit_code` 层级
- [replacement-continuation.png](design/replacement-continuation.png)：replacement alias 接续与禁止残留旧标题/旧 frame 的反例
- [status-icon-family.png](design/status-icon-family.png)：圆环主面板图标家族与 8px 标签圆点合同画板（第 6 页）
- [status-banner-layout.png](design/status-banner-layout.png)：2026-12-25 owner 确认的 Unhealthy/Stopping 保留 iframe 时“左图标+右文字”横幅版式画板（第 7 页 `7 Banner layout v3`）
- [validation/README.md](design/validation/README.md)：T29 真实页面验收截图索引（25 张，全部在当前最终版式代码上实拍或不受影响状态实拍）

**评审结论**（T02，2026-12-23）：

- 评审人：产品 owner（本轮确认评审通过）。临时评审稿结论为 PASS、无必须返工项。
- 两条非阻断澄清已退回 T01 修复并复验：stop failed 卡补画不可交互的旧 frame；Exited 面板标注"两个示例变体，实例只显示自己的一个 `exit_code`"。
- 设计取舍（随本次评审通过一并接受，实现时按此执行，不再另行解释）：
  - `stopping` 复用进行中蓝色，以"环＋方块"图形和英文标签区分，不新增色相；
  - tab 增加可见英文状态标签（现有产品只有色点），glyph 保持 `aria-hidden`；
  - `stopping` 的 attempt 进行中 Retry Stop 为 disabled，仅在失败后开放；
  - 窄屏只验证实例状态区域，不引入新的截断规则，drawer / safe-area / 软键盘保持冻结机制。
- 门禁：视觉实现门禁解除，T21–T29 可在各自依赖满足后开始；真实页面对照、明暗主题与窄屏实测仍属 T29。
- 临时评审稿按 owner 指示在记录完成后删除，不作为验收账本。

**设计修订记录（2026-12-24，owner 在 T26 沙盒复测后直接指令修改设计稿与实现）**：

- 取代上方 T02“tab 增加可见英文状态标签”的取舍：owner 明确要求改设计稿、tab 只保留以前那样的“图形＋名字”，不要文字状态。实现同时去掉 T21 引入的 Unicode 字符 glyph（`.status-*` 是背景色类，套在字符上会产生色块底色），恢复经典 8px `.tab-status` 圆点＋kind 徽章＋实例名；owner 回忆“老的图标只是 starting 缺显示”经核对 `25fcc53` 属实（基线缺 `.status-starting` 背景规则），现七态 `.status-*` 背景变量齐备。状态英文文本保留在 tab `title` 与 `aria-label`。
- 取代主面板“Stopped 底座徽章 vs 旧 loading 光杆圈”两套风格：owner 指出二者风格与底色不统一，要求都按 UI 设计重做。新图标合同（新增第 6 页 `StatusCardIcons` / `status-icon-family.png`）统一为 36px 槽位、`viewBox 40`、`r=16.25`、`stroke 3.6` 的平面描边圆环家族，无背景盒；只有 loading 弧旋转（减少动态效果下静帧），`stopping`/`stopped`/`failed`/`exited`/`unhealthy` 分别用静态环＋方块、空心环、环＋叉、环＋箭头、环＋感叹号。`.figcraft` 已经 `figcraft-cli run` 写回并经 `info` 重开与实际 `render`/`export` 重出当日全部 6 张 PNG（截至 2026-12-24；2026-12-25 新增第 7 页横幅版式并导出 `status-banner-layout.png` 后，当前导出 PNG 共 **7 张**，与下方列表一一对应）。

### 5.2 必须覆盖的画面

1. 七态的 tab 圆点颜色、实例名、`title`/`aria-label`、主面板标题和按钮矩阵（标签可见文字按 2026-12-24 修订不含状态词）。
2. stopped → Start → 约 20 秒 starting → running/frame loading → ready，包括取消启动入口。
3. running/starting/unhealthy → stopping → stopped，以及停止失败重试。
4. unhealthy、failed、exited 的差异和 `last_error/exit_code` 层级。
5. 旧页面通过 replacements 自动接续，新实例进入 starting，不残留 stopped 标题。
6. 明/暗主题、非颜色提示、disabled 与减少动态效果表现。
7. 窄屏状态区域回归；不 redesign drawer、safe-area、软键盘或其他冻结机制。

### 5.3 设计评审门禁

- 设计通过前，不开始依赖视觉契约的产品实现。
- 设计与状态/并发协议冲突时，先修订设计或本计划并记录原因。
- 实施后以真实页面截图对照；截图只用合成实例名，不含 token、真实路径、主机名、账户名或真实会话正文。

---

## 6. 分阶段实施与独立门禁

### Phase A0 — 竞争测试夹具

先建立能确定控制以下事件的 fake kind/store，而不是只测顺序函数：

- pre-Spawn 取消、Spawn 返回后注册前取消、ready-vs-Stop，以及**取消后仍卡住的 Spawn**；
- Stop 等待期间同步调用 Publisher 的 driver，证明操作锁已释放且无自等待；
- 第一次 Kind.Stop 返回错误、第二次成功，实际调用恰为 2；并发加入不增加调用，整体 done 只在终态关闭，资源仍只清理一次；初始 stopping 落盘失败可重新提交；
- ready 超时后迟到 ready、失败回收、reap 超时、唯一后台 owner 与 stopAttempt/retry 通知；
- 同一 oldID 并发 Restart、Restart/Delete 竞争、替换提交失败、Spawn 失败和提交后崩溃恢复；
- 反复 pre-commit 失败后的 startOperation/context/done/等待者清理，后续操作不能认领旧代际；记录提交后 preStart/校验失败必须落 failed/stopped 后再 complete；
- Store 版本冲突、最终状态连续保存失败、唯一 persistence retry owner 与退避调用次数；
- 单快照 instances/replacements/version，以及首份 alias 目标缺失、下一份恢复且 refresh 不自等待。

**通过门**：这些夹具能区分现有错误实现与目标协议；不得靠延长时间让竞态偶然通过。

### Phase A — 迁移仲裁、启动取消与失败回收

- 实现 §1–§2 的统一仲裁、启动操作、短锁所有权、有界等待、唯一后台 stop/teardown owner 和持久化 termination_intent。
- 接入 dsh/opencode driver；按需最小适配 PTY，并运行全部直接相关包测试。
- 将 stopping 及 termination_intent 纳入 daemon 恢复；实现退出码 0 的 API 表示，明确 crash-after-cmd.Start 未覆盖边界。
- 同步更新 `docs/ARCHITECTURE.md`、`docs/API.md`。

**通过门**：同一 daemon 受管路径的所有竞争窗口、stopAttempt 重试、迟到事件和进程回收测试通过；old/new PID 与进程树证明这些路径无重复进程、无假 stopped/failed。daemon 崩溃恢复用例只验证 alias、termination_intent、记录迁移和未确认提示，不计入 OS 进程唯一性证明。

### Phase B — Restart alias 与 Web info

- 实现独立 replacements 映射、Spawn 前原子提交、tab_order 原位替换、删除回收和提交失败 abortBeforeCommit。
- 以单次 Store.Load/Manager.Snapshot 返回一致 instances/replacements/version；实现 §3.3 的入口矩阵及 409/410，Web info 在终态清空旧地址。
- 同步更新 API/架构文档。

**通过门**：并发 Restart、Restart/Delete、提交/Spawn 失败、连续替换、daemon 重启和删除回收均有直接测试；旧版本不会把 alias 当实例。

### Phase C — 共享前端展示与替换接续

- 建立单一 presentation/action 映射，补全七态、ARIA、按钮和完整重绘。
- 实现 refresh 内 replacements 先接续、last-known kind 清理、pending 身份和 iframe 导航代际。
- 对所有已跟踪 Web ID 做终态对账；active-only 请求预算不变。
- 所有 Start/Restart/Stop 走统一 helper，包括 dsh 缺失依赖恢复；普通新建在任何 await 前建立 createPending，响应后映射到服务器 ID。
- 更新 Node/Go UI 测试与 `docs/PRD.md`。

**通过门**：新增测试实际执行且全绿；旧 load、旧响应、连续替换、手动切换和后台终态均不能覆盖新状态。

### Phase D — 单浏览器真实流程、设计对照与交付

- 在独立沙盒制造约 20 秒 starting、可观察 stopping、启动失败和停止失败；默认一个 daemon、一个浏览器。
- 按 §8 验收 dsh-web，并用 opencode-web 验证共享路径和真实启动/停止。
- 对照 UI 设计检查七态、明/暗主题和窄屏状态区域。
- 完成全部主文档与 CHANGELOG，核对实现口径，记录未验证项和清理结果。

**通过门**：第一次操作即可自动到可用页面；跨标签页、刷新和失败路径均收敛；任务进程、端口、缓存和临时认证文件完成清理。

---

## 7. 主文档更新（正式交付项）

主文档随对应 Phase 同步修改：

| 文档 | 必须更新的内容 | 阶段 |
|---|---|---|
| `docs/ARCHITECTURE.md` | 七态迁移、统一仲裁与代际、完整启动取消窗口、短锁与唯一后台 owner、持久化 termination_intent、独立失败 teardown、有界 Stop 与 stopAttempt/retry、stopping 恢复、crash-after-cmd.Start 未覆盖风险、replacement alias、一致快照、三层前端状态、全量 Web 清理与超时归属；修正旧行为描述 | A/B/C |
| `docs/API.md` | 操作前置状态、Stop 有界等待/后台进行语义、409/410、同快照 instances/replacements/version、restarted_from 与 restarted_to 的新边界、§3.3 全入口矩阵、Web info 空值、exited 退出码 0；修正旧记录删除与双向链接的矛盾 | A/B |
| `docs/PRD.md` | 七态用户表现、启动取消、慢启动无需二次点击、运行中与页面加载中的区别、跨标签页接续、同一 daemon 正常路径失败回收后可安全 Start 的承诺，以及 crash 恢复记录的能力边界与验收入口 | C/D |
| `CHANGELOG.md` | 一条用户可理解的修复：完善 Web 实例状态反馈、启停竞争处理与 Restart 接续；不得宣称缩短启动耗时 | D |
| `docs/plans/fix-issue167/PLAN.md` | 记录复审结论、设计链接、实际偏差和最终验证状态；不回溯改写历史事实 | 全阶段 |

README 双语文档默认不新增宣传；如评审决定增加，必须同步。若实现触及 `AGENTS.md` 已记载机制，同步检查说明；本计划不改变冻结边界。

---

## 8. 测试与真实验收

### 8.1 自动测试

后端至少覆盖：

- 七态合法/非法迁移和所有源状态检查；
- pre-Spawn、注册前、ready 同时发生的取消，以及取消后仍卡住的 Spawn：Stop 有界返回、原 owner 保留、最终迟到句柄被回收；
- Stop 期间同步 Publisher 回调无锁死；并发加入共享当前 stopAttempt，失败后 retry 通知驱动同一 owner 再次调用 Kind.Stop；第一次失败第二次成功时调用恰为 2，整体 done 只在终态关闭，资源只清一次；初始 stopping 落盘失败后可重新提交；
- termination_intent 的持久化、重试与 reconcile：user_stop/start_cancel→stopped，failure_teardown→failed；
- ready 超时后进程回收、迟到 ready、自然退出提前结束 ready 等待；
- 并发 Restart、Restart/Delete、原子提交失败、Spawn 失败和崩溃恢复；反复提交失败无 startOperation/context/等待者泄漏；
- 单快照 instances/replacements/version 与读取错误传播；alias 单跳直达、tab_order 原位替换、列表/reorder/stats 无 alias 行、删除回收和旧版本读取；
- 最终落盘连续失败时只有一个 persistence retry owner，按退避恢复且不能 Start；
- starting/stopping/terminal 的 Web info 空地址及 exited=0。

前端至少覆盖：

- 七态文案、class、ARIA、按钮、iframe 可见性；
- pending 的 ID/action/generation、迟到响应、状态驱动释放和确认超时；
- deferred 普通 Start 响应下的双击只发送一次 POST，createPending 在响应/错误/超时后正确释放并映射服务器 ID；两个标签页的独立普通 Start 不被误合并；
- created_at 计时、reload/切 tab 不归零；
- 同 ID 连续导航、旧 load/error、初始空文档、手动 Reload；
- replacements 在自动选择前接续、唯一/多实例、连续替换、用户已切换后的迟到 410；
- alias 目标首份缺失时下一份恢复；复核在当前 refresh 清理后调度，无 single-flight 自等待或重叠；
- lastKnownByID 在替换完成、not-found 和 renderer/frame 销毁后回收；
- 后台终态清理、unknown/not-found/replaced 分支和 PTY 分类不变；
- dsh/opencode 共用矩阵，auth-latch/scope/delete/ghost-select 既有测试不回归。

定向命令根据实际改动包执行，至少包括：

```sh
go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/ui ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty
node --test internal/ui/testdata/web_lifecycle.test.mjs
git diff --check
```

Node suite 必须直接运行或显式证明未 Skip；Go wrapper 全绿不能替代这一证据。若新增测试文件名调整，最终命令同步更新。

### 8.2 真实流程矩阵

| 场景 | 必须观察到的结果 |
|---|---|
| 约 20 秒慢启动 | 一次 Start 后持续显示进度，无需第二次点击即自动显示页面 |
| 启动各窗口取消 | pre-Spawn、注册前、ready 竞争分别收敛 stopped；无迟到 running、proxy 或存活新进程 |
| 重复操作与并发 Restart | 服务端最多一个新进程；409/410 收敛到同一当前实例，无误导 alert |
| running 与 frame loading | tab 与主面板分别正确；旧 load 不影响新导航 |
| 正常停止与失败重试 | 先 stopping，确认回收后 stopped；失败不伪报成功且可重试 |
| ready 超时/运行失败 | 最终 failed 前 PID/进程树已回收；随后 Start 不会并存旧进程 |
| 健康异常恢复 | iframe 保留，unhealthy/running 正确切换，不新建进程 |
| 自行退出 | exited 与 stopped 可区分，退出码 0/非 0 均可见 |
| 单次/连续/多标签 Restart | 旧页面直接到当前 ID，旧 proxy/frame 清理，不跳到无关实例 |
| 刷新、daemon 重启、删除 | elapsed 不归零；stopping 按 termination_intent 恢复为 stopped/failed；alias 接续与删除回收符合合同 |
| 视觉与窄屏 | 与设计一致，非仅颜色可辨，无溢出，冻结机制不变 |

每个场景记录实际状态序列及结果。涉及“无第二进程/已回收”的结论必须记录 old/new PID、端口或进程树证据，不能只根据 UI 推断；这些结论仅限 §0.5 纳入的同一 daemon 受管路径。`cmd.Start` 后 daemon 崩溃的残留进程场景标为未覆盖风险，不纳入本计划通过声明。其他未执行项目明确标为未验证。

---

## 9. 沙盒、提交、回退与隐私

- 沙盒使用独立 worktree、二进制、配置根、固定非生产端口和日志目录，`-portal-port 0`；登记所有者、路径、端口和清理命令。
- 不读取、复用、生成、轮换或删除真实用户 token；假 token 不进 argv、日志、截图、测试输出或证据。沙盒前后只比较真实认证文件元数据。
- 受控延迟和失败注入优先使用测试 double；临时产品探针只留独立沙盒。
- 默认一个沙盒 daemon、一个浏览器；结束后停止本任务进程树、确认端口释放，再清理临时配置、profile、二进制和本任务构建缓存。
- 若用户要求提交，迁移仲裁/启动取消、Restart alias、前端展示分别形成可独立解释和回退的原子提交；直接测试与对应设计/主文档随行为提交。
- 提交前逐文件检查 staged diff、新文件和 commit message，扫描 token/API key/密码/私钥、私网地址、主机名、本机账户名和绝对路径、真实会话与浏览器证据；未解决命中不提交。

---

## 10. 复审检查清单

1. visible starting 的每个阶段是否都能取消；卡住 Spawn 时 Stop 是否有界返回，原 owner 是否继续负责迟到句柄回收？
2. 按实例锁是否只保护 claim/提交，所有进程等待与 Publisher 回调是否无自等待？
3. 同一 daemon 内可能存活进程的 failed 是否都先完成有界回收，且没有旧事件复活？
4. stopping 是否持久化 termination_intent，stopAttempt 是否在失败后由 retry 通知真实再次调用 Kind.Stop，并覆盖 Publisher、健康轮询、初始/最终落盘错误、唯一 persistence retry 及 daemon 重启？
5. Restart 是否在 Spawn 前原子提交，闭合并发、Delete/Stop、Spawn/提交失败与崩溃恢复，且所有 pre-commit 失败释放 startOperation？
6. replacements 是否与实例记录分离、单跳直达，列表响应是否来自同一快照，并正确处理 tab_order/删除/降级和存储代价？
7. refresh 是否在自动选择前接续，目标缺失复核是否无 single-flight 自等待，lastKnown 是否回收？
8. pending 是否覆盖尚无服务器 ID 的普通新建 createPending，iframe navigation 是否有代际；两者的释放、超时、迟到响应和错误语义是否闭合？
9. 自动测试是否覆盖卡住 driver、同步 Publisher、所有改动包和未 Skip 的 Node suite，真实进程证据是否仅限纳入范围的路径？
10. crash-after-cmd.Start 是否始终标为未覆盖风险，恢复文案是否不冒充进程已回收？
11. UI 设计与 `docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`、`CHANGELOG.md` 是否仍为明确交付门禁？
12. 是否只宣称已执行并通过的验证，且沙盒资源和隐私检查全部收尾？

---

## 11. 实际偏差追加记录

### Phase B / T20（2026-12-24）

- **Delete 真正未知 ID 的 HTTP 行为**：§3.3 当时仅写“既有 not-found 错误”，未记录旧 handler 对未知 ID 实际返回历史幂等 `200`。本批 T18 将其统一为 not-found `404`；这不是对旧行为的事后改写。`docs/API.md` 已同时标明“历史 200 → 本批 404”。其余计划结论不变。

### Phase C（2026-12-24）

- **新增持久化字段 `stop_attempt_failed`**：§4.2 要求 stopping 失败后可 Retry Stop，但 §1.1/§2.3 未规定 attempt 失败的显式标记；`last_error` 在 unhealthy 历史错误与本次 Stop 失败间不可区分。Phase C 差量新增 `ManagedInstance.StopAttemptFailed`（JSON `stop_attempt_failed`）：仅在当前 stopping 期间最近一次 stop attempt 明确失败时为真，`enterStoppingOnce`/终态/恢复收敛清除，retry attempt 在信号前清除；前端 Retry Stop 只认该标志，`last_error` 仅作诊断。此为 §2.3 合同的最小补全，不改变七态与终止意图语义。
- **`docs/API.md` 陈旧表述修正**：Phase B 文档称 refresh-first 浏览器接续“remain Phase C work”；Phase C 落地后已改为已实现表述，并新增 `stop_attempt_failed` 字段说明。实现结论未变。
- **评审残留已闭合**：双评审首轮发现的迟到完成覆盖手动选择（Create/Restart/410）、后台 load/error 覆盖当前实例、renderer 第二套 elapsed、重复 `start-instance-btn` id、wrapper 自检假绿等，及 delta 复审的 Restart 快照缺席推断与 retry attempt 标志不清，均已修复并以差量断言/定点变异复核；最终双 APPROVE。真实浏览器与 OS 进程证据仍属 Phase D，未验证。

### Phase D 与最终交付（2026-12-25）

- **owner 视觉设计修订（均已在源文件 `.figcraft` 落地并导出同步）**：
  1. 标签恢复经典 8px 状态圆点＋kind 徽章＋实例名，不显示文字状态标签（`title`/`aria-label` 保留英文状态）；`25fcc53` 缺 `.status-starting` 背景色的历史缺口已补齐（七态 `.status-*` 背景 token 全部存在）。取代 T02“tab 增加可见英文状态标签”。
  2. 主面板图标统一为无背景底座的圆环线条家族（`viewBox 40`、`r=16.25`、`stroke-width 3.6`、`currentColor`）：仅 Starting/Loading 弧旋转（`prefers-reduced-motion` 下静帧），`stopping`/`stopped`/`failed`/`exited`/`unhealthy` 用同环静态符号图标；全屏状态卡用固定网格行轨 `minmax(0, 22%) 36px auto auto auto minmax(0, 1fr)` 锁定图标位置，实测不同文字行数下 `top` 差值 `0.00px`。
  3. 有保留 iframe 的 `unhealthy` / `stopping` 采用顶部“左 22px 图标 + 右侧 14px 基线对齐文字块”横幅（`status-banner-layout.png`），有 `last_error` 时才显示第二行（自适应 1～2 行，owner 确认保留此自适应规则），标题与说明统一 `14px/20px` 并以 `align-self: baseline` 对齐；下方旧 iframe 在 Stopping 时 `opacity: 0.55` 且 `pointer-events: none`。全屏 Starting/Stopped/Failed/Exited 卡维持居中不动。设计稿全稿 19 处面板标题图标已同步做垂直中心对齐。
- **Phase D 真实验收暴露并修复的 T24 缺陷**（不在原 Phase C 合同预料内，均为真实浏览器取证）：
  - 远程嵌入跨源时 `reloadFrame` 读取 `contentWindow.location.reload` 抛 `SecurityError`：改为 `try/catch` 并在跨源拒绝时回退重赋 iframe `src`。
  - 5s 长加载 Reload 提示与按钮会被周期重绘覆盖、loading 中 iframe 被强显：新增按代际复位/清除的 `session.longLoading` 保持提示与 `Reload`，共享展示下不再强行露出未 `ready` 的 iframe。两代际真实竞态（旧 8s 慢文档 `8010ms` 完成、新代际 `6089ms` 先 ready）实测旧回调零覆盖。
  - 远程 `iframe_src` 参数为 `?mw_lease=`（T45 后端），前端 `_tokenizeIframeSrc` 旧代码只查 `token=` 造成永久“缺凭证”误报：改为识别 `[?&](?:mw_lease|token)=`，并保留无凭证负向对照测试。
- **不硬编码 `Attempt N` 数字**：后端只持久化 `stop_attempt_failed` 布尔值而无 attempt 次数计数器，横幅不显示伪计数；失败反馈由 `last_error` 行和按 `stop_attempt_failed` 启用的 `Retry Stop` 提供。
- **范围外基线观察（未顺手修改）**：`GET /api/instances` 的 `instances` 按 `st.Instances` 切片顺序返回（Restart 在切片中删旧添新，UI 标签条视觉顺序移至末尾，持久化 `tab_order` 字段本身已原位替换）；`Delete` 不从 `st.TabOrder` 移除历史 ID。两者经核对在基线 `25fcc53` 完全相同，不在本 issue 修改，留后续独立议题。
- **最终验证与边界**：T30 四条门禁命令全部 exit `0`，Node 生命周期套件 40/40 pass / 0 skipped，`-race` 下 0 DATA RACE。外部不可无侵入注入的少数子项保留 **Not verified**（不勾完成、不用单测冒名顶替）：第一次 `Kind.Stop` 真实报错的端到端 Retry（及对应专用截图格）、reverse proxy listener 意外死亡的端到端 proxy failure、真实缺依赖环境三选一弹窗完整端到端、精确“Spawn 返回后句柄注册前”纯内存微秒指令子窗口取消；均有本轮新跑且全绿的 `-race`/driver/Node 直接测试承接（明细见 `VALIDATION.md`）。`cmd.Start` 成功后句柄注册前 daemon 崩溃的 OS 残留窗口始终为未覆盖风险；daemon 重启恢复只证明管理记录收敛，不证明 OS 进程已回收。由于仍保留上述明示 Not verified 子项，PR 使用 `Refs #167` 关联而不使用自动关单关键词，是否关闭 issue 由 owner 决定。

### PR #182 评审修复轮（2026-12-25）

- **合并 `origin/develop` 冲突处理（含 #175、#176、#178）**：采用普通 merge 合入（未 rebase、未改写任何已推送历史）。后端 #176 的 `stopping` 前置落盘/防复活/禁 Restart/恢复 sweep 已由 #167 状态机原生覆盖；PTY `Driver.Stop` 合并为 #167 的退出事实缓存与 ESRCH/EPERM 精确 `signalGroup` 加 #176 的 `stopGraceDefault`（5s 默认 grace）和 `stopReapTimeout`（2s KILL 后回收上限）常量旋钮，信号/回收错误一律返回仲裁器而不伪报 `stopped`。前端合并为稳定 ID DOM + `projectInstanceActions` 单一投影（`Start` 标签、`Retry Stop` 按 `stop_attempt_failed`、`unknown` 无按钮，叠加 #176 的 `instanceActionInFlight` 同实例跨操作入口锁、焦点回退与首渲染异常零请求保护）；`*Instance()` 包装统一调用 `stopOperation`/`restartOperation`/`deleteOperation` 保持 409/410/404 不弹窗收敛，有界超时同时释放 `instanceActionInFlight` 对应 ID。`manager_stopping_test.go` 与 #176 临时语义冲突的断言按 #167 PLAN/API 适配（并用 `atomic.Bool` 开关取代 `mgr.Store` 重赋值竞争），防复活/乐观重试/零 Spawn/恢复 sweep 等测试意图保留。

本 PR 评审提出并经独立复现确认的边界问题已按原子提交修复；以下口径补充/细化 §1–§4 与 C3 差量（不回溯改写上方历史阶段的当时实现摘要）：

- **`stop_attempt_failed` 与退出落盘停放态**：`parkExitPersistFailure` 仅在记录本就以合法 `termination_intent` 处于 `stopping`（确有停止/teardown attempt 在进行）时保留/置 `stop_attempt_failed=true`；从 live 状态因自然退出落盘失败停放（空 intent）或再次停放空 intent 记录时置 `false`，不再点亮 Retry Stop（符合 `API.md` 对 `stop_attempt_failed` 的定义）。修正 T21 R2-01 对从非 stopping 停放也置 flag 的宽泛预期（同步更新原测试）。`Manager.Stop`（含 `stopStartOperation` 与 Spawn 注册后 handover 分支）遇到空/无效 intent 的 `stopping` 停放记录时改走 `convergeParkedStoppingExit`：不调用 `Kind.Stop`、不 Spawn、不映射成新 `user_stop` 信号，只确保唯一 `persistRetryOwner` 运行并有界等待终态落盘，超时返回 `ErrStopInProgress`（HTTP 409 `stop_in_progress`）；park 写失败记录诊断日志（§1.3）。（该句“遇到停放即走 `convergeParkedStoppingExit`”的适用范围已被下方第二轮句柄感知规则收窄：有注册句柄或在飞 `startOperation` 时改走 `stopOperation` 回收。）
- **启动取消与并发 intent 竞争**：`stopStartOperation` 在 `<-startOperation.done` 后对已存在的 `stopOperation` 用 `waitFirstAttemptBounded` 只读取当前首次 attempt 结果——首次 `Kind.Stop` 失败原样返回并保留 `stopping + start_cancel + stop_attempt_failed=true`，绝不发 `retryCh` 自动补打第二次信号；只有后续用户显式 `Stop` 才经 `joinStopOperation` 触发下一 sequence（§2.2/§2.3）。`user_stop`/`start_cancel` 与 `failure_teardown` 并发时 `enterStoppingOnce` 仍拒绝覆盖已持久化的不同 intent（§1.1 规则 5 首写 intent 胜出）；`Manager.Stop`/`stopStartOperation`/`reclaimLateHandle` 捕获该 `ErrInvalidLifecycleTransition` 后重读持久化记录并收敛（已注册 `sop` 只 join 当前 attempt 不发 `retryCh`；尚未注册 `sop` 返回有界 `ErrStopInProgress`；`reclaimLateHandle` 采用持久化 intent 且 `needsPersist=false` 以便回收落盘到 `failure_teardown` 对应的 `failed`）。非 stopping 非法源状态返回 `InvalidInstanceStateError`；`writeStopError`（HTTP Stop 与 MCP `instance_stop` 共用）兜底把残余 `ErrInvalidLifecycleTransition` 映射为结构化 409 `invalid_instance_state`，绝不以裸 400 触发前端 `alert`（§4.2）。Kind.Stop 自身失败与 Stop 未知 ID 保持原 HTTP 400 合同。
- **第二轮评审补充（退出停放与句柄交接，`af4f8d3`）**：第 1 轮修复中 `convergeParkedStoppingExit` 只应服务“无句柄且无在飞 `startOperation`”的纯落盘收敛，此前被用于句柄交接窗口，引入了两条已复现的问题（真实 OS `sleep` 存活进程在 `exited` 行下永不回收、`spawnCommitted` 丢弃句柄并 `_ =` 吞错返回旧 `starting` 快照）。现统一句柄所有权规则：
  - 空/无效 intent `stopping` 停放但句柄已注册（`m.running`）或 `startOperation` 仍在飞时，一律交给唯一 `stopOperation`（`ensureReclaimOnCurrentRecord`，`needsPersist=false`，intent 取持久化值、空 intent 保持为空）：`runStopAttempt` 先查 `k.Status(handle)`——已退出句柄**零 `Kind.Stop` 信号**，仍存活句柄由 `Kind.Stop` 真正回收（`Kind.Stop` 自身失败才置 `stop_attempt_failed=true` 供显式 Retry）。
  - `finalizeStopAttempt` 对空 intent 停放改走 `finalizeParkedExitPersist`（`writeExitDirect` 落 `exited` + 保留 `exit_code`，或中途已有合法 intent 则按 intent 落盘），不再走会因空 intent 报错的 `arbitrateStatus`/`ResolveStoppingExit`；其落盘失败合入唯一 `persistRetryOwner` 完成后 `finishStopOperation`，不置 `stop_attempt_failed=true`。
  - `stopStartOperation` 在 `startOperation` 仍在飞时不提前 `convergeParkedStoppingExit` 写终态：只 cancel 并 bounded 等 `<-op.done`，超时返回 `ErrStopInProgress`（HTTP 409 `stop_in_progress`）；`<-op.done` 后无句柄才做纯落盘收敛。`reclaimLateHandle` 在 `ErrLifecycleAlreadyTerminal`（行已终态）和空 intent 停放的 `ErrInvalidLifecycleTransition` 下均不直接丢弃非零句柄，而是经 `stopOperation` 按 `k.Status` 回收。`spawnCommitted` 后句柄注册分支对 `stopping` **及已终态**记录统一走 `stopOperation`，等待首次 attempt、向上传递 `attemptErr` 并返回重读的最新持久化记录状态（不再是过期 `starting`）。`Start`/`Restart` 因此遇到回收或持久化失败时返回错误（经既有 HTTP 400 映射），Stop 有界超时仍由 `writeStopError` 映射 `409 stop_in_progress`。

- **`pendingAction` 按键隔离**：活跃 pending 存于 `pendingActionsByKey`（键 `inst:<id>:<action>` / `create:<worktreeID>`），每项持有独立 `timerID` 并以 map 中同一对象身份判断 current；`operationGeneration` 仅用于生成单调递增 generation 序号与最新镜像排序，不再作为跨实例 completion 的互斥开关。`pendingAction` 镜像最新活跃条目以保持 `{id, action, generation}` 读取合同。不同实例并发操作不再互相清槽、提前放开按钮或清掉 30s 确认定时器；失效/超时 pending 的迟到失败只触发一次 best-effort `refresh()`，不 alert、不改选择。`checkPendingConfirmed` 遍历全部活跃非 create pending。
- **前端 400/404 收敛与 `unknown` 矩阵**：`restartOperation` 对 HTTP 400 先 `await refresh()` 并查同快照 `replacements[requestedID]`：存在目标即接续到新卡（`refresh` 的 `handleReplacementContinuation` 或显式 `selectInstance`），由新卡 `last_error` 展示失败原因，不弹泛化 alert（§3.4/API.md）；无 replacement 的提交前 400 仍返回 `error` 提示。Delete 新增 `deleteOperation`（`acquirePending` action `"delete"` 同步防重并禁用 Delete 按钮；409/404 `refresh()` 收敛不 alert；410 走 `followReplacedInstance` 仅切 UI 选择、绝不对 `new_id` 重发 Delete；其余错误返回 `error` 提示）。`lifecyclePresentation` 对 `unknown` 不再开放 Start/Delete（§1.1 规则 1、§4.4）。
- **保持不变项（评审非阻断建议的判定结论）**：底部 `instanceStatusLabel`（Transport 文案）按既有 live/pending/terminal 传输桶输出（`failed`/`exited` 与 `stopped` 同属 terminal 桶显示 `stopped`，由 `terminal_status.test.mjs` 与 `ui_test.go` 钉死，且属冻结传输机制）；实例生命周期 `Failed`/`Exited` 继续由 tab `title`/`aria-label` 与主面板七态卡明确区分，不改该桶语义。
- **本轮修复后门禁**：`node --test` 生命周期套件更新为 **44/44 pass / 0 skip**（38 contracts + 6 self-checks，`web_lifecycle_test.go` 精确钉值同步为 38/44）；`node --test internal/ui/testdata/*.test.mjs` 全量 **660 pass / 0 skip**。

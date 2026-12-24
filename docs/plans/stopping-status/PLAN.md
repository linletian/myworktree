# `stopping` 状态补写计划

> **日期**：2026-12-24  
> **状态**：已实现并通过双评审；Go 测试与沙盒同轮 GET+DOM 验收通过（`stopping` 窗口约 4.8s、DOM `Stopping…` 121 帧、三按钮隐藏、无 banner/灰化，随后 `stopped` 恢复 Restart+Delete）  
> **批准基线**：`fdab585`  
> **阶段目标**：`stopping-status-docs`  
> **上游 UI 契约**：`docs/plans/fix-issue176/PLAN.md` §2 已定义 `stopping` 的动作矩阵；本计划只补后端持久化与收敛，不修改该计划或前端实现

## 0. 一句话目标

让 `Manager.Stop` 真正持久化已定义且前端已支持的 `stopping`，并以状态回写护栏、Restart 拒绝和启动对账保证它不会被并发探针复活、不会被 Restart 绕过，也不会在 daemon 重启后永久滞留。

## 1. 基线事实与仲裁结论

### 1.1 已对照源码确认的事实

| 事实 | 基线位置 |
|---|---|
| 七态枚举和 wire string 已包含 `StatusStopping` / `stopping`，无需新增状态 | `internal/framework/status.go:27-65`、`:67-88` |
| `Manager.Stop` 当前只在 `k.Stop → ri.cancel → ri.wg.Wait` 后写 `stopped`；无运行句柄时提前返回，正常 Stop 路径没有 `stopping` 写入 | `internal/framework/manager.go:403-422` |
| watcher 会写新进入的 `unhealthy`，也会在 `Unhealthy → Running` 痊愈时回写 `running` | `internal/framework/manager.go:357-398`，尤其 `:374-392` |
| `setStatus` 在 `updateStore` 的乐观并发回调内改记录；冲突会重新 Load 并重试，因此护栏必须在每次回调执行时判断最新持久态 | `internal/framework/manager.go:743-765`、`:772-803` |
| Restart 不调用 Stop；它读取旧记录后直接以新 ID 调用 Start。现守卫只拒绝 `running/starting/unhealthy` | `internal/framework/methods.go:91-139`，尤其 `:113-118`、`:121-132` |
| 启动对账只扫描 `running/starting/unhealthy`，会跳过持久化的 `stopping` | `internal/framework/methods.go:239-280`，尤其 `:257-262` |
| 当前没有 shipped kind 实现 `RestartSurvivor`；通用对账分支仍保留未来重附加能力 | `docs/ARCHITECTURE.md:96-97`；`internal/framework/methods.go:267-275` |
| 前端已有真实 `stopping` 分支：pending 不显示按钮、显示 `Stopping…`；terminal bucket 才灰化 | `internal/ui/static/index.html:3676-3698`、`:7441-7460`、`:7508-7518`；矩阵见 `docs/plans/fix-issue176/PLAN.md:36-50` |
| PTY 的 `Driver.Stop` 只发 SIGTERM 后返回，不自行等待或保证一个轮询窗口（第二轮已修订，见 §6） | `internal/instance/pty/driver.go:214-227`（基线） |

### 1.2 仲裁：RECOMMEND_IMPLEMENT（已定，不得在实现阶段改判）

1. **补写位置与 Stop 顺序**：在 `Manager.Stop` 成功查到 `m.running[id]`、完成 `!ok` 提前返回之后，且在 `Registry.Get` / `k.Stop` 之前，best-effort 写入 `stopping`。保持 `k.Stop → ri.cancel → ri.wg.Wait → stopped` 的既有顺序。进程若在调用期间退出，终态写可以发生，但 Manager.Stop 最后仍收敛为 `stopped`。`k.Stop` 出错继续只记日志，仍取消、等待、写 `stopped` 并清理运行句柄。无 `m.running` 条目时必须在任何状态写入前返回；`stopping` 写入失败不得跳过信号、取消、等待或最终清理。
2. **派生缺口一：非终态回归写**：`setStatus` 必须在乐观并发更新回调内拒绝“最新持久态为 `stopping`，目标为 `starting/running/unhealthy`”的写入；冲突重载后也要重新执行该判断。`stopped/failed/exited` 等终态写仍可发生，最终由 Manager.Stop 写 `stopped`。该护栏同时拦住 watcher 的 `Unhealthy → Running` 回写和 Stop 期间新进入 `Unhealthy` 的回写。
3. **派生缺口二：Restart 双活**：把 `stopping` 加入 Restart 拒绝集，且拒绝必须发生在 `Start` / `Spawn` 之前。否则 Stop 尚未完成时的 API Restart 会以新 ID 启动第二个活进程。
4. **派生缺口三：重启后 wedged**：启动对账把陈旧 `stopping` 一并收敛为 `stopped`，并在 `StoppedAt` 为空时补齐。`stopping` 表示上一个 daemon 已进入停止流程，因此该分支须在 `RestartSurvivor.Reattach` 之前直接清理，不得借重附加恢复为 live；否则“对账为 stopped”对未来 survivor kind 不成立。
5. **不采纳替代方案**：不补写会让已合入的前端 `stopping` 分支在正常后端 Stop 流程中不可达；前端本地推断只覆盖当前浏览器，刷新、其他客户端、CLI 和 MCP 均观察不到，并引入第二状态源；仅内存 transient 同样不能提供持久化 API 真源。因此三者均不替代本次后端补写。
6. **UX 可观察性边界**：第一轮 PTY 的 `k.Stop` 仅发 SIGTERM 即返回，不能承诺每次 PTY Stop 都横跨一次 2 秒刷新。“每次点击必显示 `Stopping…`”是额外 UX 需求，不属于本次后端补写的验收保证；真实浏览器验收使用延迟退出的真实实例，不能把该个例外推为所有实例保证。第二轮（§6）让 PTY `Stop` 内部等待进程退出并升级 KILL，使 `stopping` 在真实运行时可观测，但仍不承诺每个实例每次 Stop 都被某一次轮询捕捉。

## 2. 实现范围与文件边界

### 2.1 精确实现范围

| 文件 / 函数 | 仅限的变更 |
|---|---|
| `internal/framework/manager.go` / `Manager.Stop` | 在基线 `:407-410` 之间插入 best-effort `setStatus(id, StatusStopping.String(), "")`；忽略或记录该写失败但绝不提前返回。其余 Registry/Get、kind Stop 错误处理、`ri.cancel`、`ri.wg.Wait`、最终 `stopped` 和 running map 删除顺序保持不变 |
| `internal/framework/manager.go` / `setStatus` | 在传给 `updateStore` 的回调内、赋值前检查最新 `inst.Status`；持久态为 `stopping` 且目标为 `starting/running/unhealthy` 时返回拒绝错误且不保存。不要只在 `updateStore` 外预检，也不要把通用 `updateStore` 改成禁止其他字段更新。终态与其他既有语义不变 |
| `internal/framework/methods.go` / `Manager.Restart` | 在基线 `:113-119` 的现有拒绝集中加入 `StatusStopping.String()`；不得调整成先 Stop，也不得在 Start 之后才检查 |
| `internal/framework/methods.go` / `Manager.ReconcileRunningOnStartup` | 将陈旧 `stopping` 纳入同一次启动清理；在 Reattach 分支前直接写 `stopped`、按需补 `StoppedAt` 并计入 `changed`，然后继续下一条。同步函数注释中的状态清单；既有 running/starting/unhealthy 重附加逻辑不变 |
| `internal/framework/manager_stopping_test.go`（新建） | 只放本计划 §3 的可控 kind/store 与针对性测试；不改既有测试辅助函数或生产 kind |
| `docs/ARCHITECTURE.md` | §5.3 记录真实 Stop 持久化时序、并发收敛和启动对账语义 |
| `docs/API.md` | 状态词表及 Stop/Restart 章节记录 GET 可观察 `stopping`、Restart 拒绝 `stopping`；不改 API 形状 |

### 2.2 后续实现允许修改的完整清单

仅限以上文件：`internal/framework/manager.go`、`internal/framework/methods.go`、新建的 `internal/framework/manager_stopping_test.go`、`docs/ARCHITECTURE.md`、`docs/API.md`，以及主线程需要登记执行结果时的本计划文件。产品实现不得增加其他文件。

### 2.3 明确不做

- 不改 `internal/framework/status.go`、任何 kind driver（包括 PTY）、`internal/app/app.go`、路由、payload、响应结构或前端实现。（第二轮修订见 §6：仅允许修改 PTY driver 及其测试以实现内部等待/升级，不改其他 kind driver。）
- 不改 `ui/` 设计源、`docs/IPADOS-UI-COMPATIBILITY.md`、`docs/plans/fix-issue176/PLAN.md`，不调整冻结的 iPadOS 机制或既有 UI 验收口径。
- 不新增前端本地 `stopping` 推断、内存 transient 状态、第二状态源、新状态枚举、额外轮询、通用生命周期框架或新依赖。
- 不承诺普通/每次 PTY Stop 都能被 2 秒轮询捕捉，不顺手处理其他生命周期问题；发现即记录并停止扩面。

## 3. Go 测试计划（后续执行，本规划轮不运行）

在 `internal/framework/manager_stopping_test.go` 内实现可控 fake kind：Ready 可立即关闭，`Spawn` 计数，`Stop` 先通知“已进入”再阻塞于测试控制的 release channel，并可配置返回错误；`Status` 由测试切换并通知 poll。需要时用仅存在于本文件的 `InstanceStore` wrapper 注入指定状态写失败或版本冲突。所有等待都有超时和清理，优先用 channel/poll 通知同步，不靠固定 sleep 猜时序。

1. **阻塞 Stop 暴露持久态**：Start 并等待 `running`，goroutine 调用 Stop；在 fake `kind.Stop` 尚未释放时，从 Store/Manager.Get 断言持久态为 `stopping`。释放后等待 Stop 返回，断言最终 `stopped`、`StoppedAt` 非空、运行句柄删除且 kind.Stop 恰好一次。
2. **Stop 的三条结束路径均收敛**：表驱动或独立子测试覆盖正常释放、`k.Stop` 返回错误、Stop 期间 watcher 先观察到 `StatusExited`；三者最终都必须是 `stopped`。错误路径仍返回 nil、取消并清理；提前退出路径允许 watcher 的终态先落盘，但 Manager.Stop 尾部必须覆盖为 `stopped`。
3. **无句柄终态 no-op**：对没有 running map 条目的 `stopped/failed/exited` 记录调用 Stop，断言记录、`StoppedAt` 和 state version 均不变，没有中间 `stopping`，也没有 kind.Stop。
4. **`stopping` 写失败不短路**：store wrapper 只令目标为 `stopping` 的保存失败；断言 kind.Stop 仍被调用、生命周期仍取消等待、运行句柄仍清理，后续 `stopped` 保存成功。
5. **`setStatus` 双向护栏**：持久态为 `stopping` 时逐一尝试 `starting/running/unhealthy`，均拒绝且状态与 LastError 不被部分修改；`stopped/failed/exited` 仍可写入。另做一次“第一次 Load 看到 running，Save 冲突后重载已变为 stopping”的用例，证明护栏在乐观重试的最新记录上生效，而非只在入口预检。
6. **watcher 两条非终态回写均被拦截**：分别覆盖 `Unhealthy → Running` 痊愈回写和 Stop 期间新进入 `Unhealthy`。在 kind.Stop 阻塞期间等待对应 Status poll 确实发生，再断言持久态保持 `stopping`；释放后均为 `stopped`，不得以“等了一会儿没变化”代替 poll 同步。
7. **Restart(stopping) 零 Spawn**：优先在真实阻塞 Stop 的同一实例上调用 `Manager.Restart`，断言返回错误、Spawn 总数保持启动时的 1、旧记录未被 Restart 删除且没有新实例；随后释放 Stop 并确认 `stopped`。
8. **启动对账清理 stopping**：预置陈旧 `stopping`，执行 `ReconcileRunningOnStartup`，断言返回变更数包含该记录、状态为 `stopped`、`StoppedAt` 为空时补齐且已有值不覆盖。用带 Reattach 计数的 fake survivor 固定 `stopping` 不进入 Reattach；既有其他状态行为由同包测试回归。

最小自动验证为受影响包：

```sh
go test ./internal/framework -count=1
```

失败先区分真实回归、fake 同步缺陷和 2 秒 watcher 时序，不无条件重跑或扩大负载。

## 4. 总体验收标准

1. §3 的 Go 阻塞与派生缺口测试全部通过；实际 diff 不超出 §2.2，未修改状态枚举、kind 或前端。
2. 在独立沙盒中以**真实后端实例**验收，不以合成 UI 测试替代：使用现有实例启动能力运行一个收到 SIGTERM 后延迟至少 4 秒再退出的真实进程（超过一个 2 秒刷新周期），不得通过修改产品后端或前端制造延时。
3. 同一轮 Stop、同一个实例 ID 上，在 POST Stop 尚未完成时同时取得两类证据：`GET /api/instances` 中该记录 `status == "stopping"`；真实 DOM 中 `#instance-state-text` 可见且文本精确为 `Stopping…`（U+2026），`#restart-btn`、`#stop-btn`、`#delete-btn` 全部隐藏。
4. 同一中间帧没有新增 `[Process Stopped]` banner，活动终端未应用 stopped 的 `grayscale(100%)` / `opacity: 0.6`；保存同轮 GET、DOM/样式快照与页面截图，不能把不同轮次或纯合成状态截图拼成通过证据。
5. 随后继续观察同一 ID：GET 最终为 `stopped`，`Restart` / `Delete` 恢复可见且可用，Stop 与状态文本隐藏，并观察既有 stopped 终态表现。若延迟窗口内未捕获任一真实中间帧，该项记 **Not verified**，不得用已有合成 UI 测试宣称 E2E 通过。
6. 既有合成 UI 测试只证明状态到渲染的链路；Go fake kind 测试只证明 Manager 持久化与并发收敛。二者都不能替代 §4.2-4.5 的真实后端 GET + 浏览器同轮观察。
7. 沙盒遵守仓库规约：独立 worktree、二进制、配置根、固定非生产端口、`-portal-port 0` 和独立日志；最多一个 daemon、一个受控浏览器。token 不进 argv/URL/日志/截图/证据，前后核对真实认证文件元数据；结束只清理本任务进程树与资源并确认端口释放。

## 5. 开放问题与未验证项

- **无待改判的仲裁项**。实现按 §1.2 执行；若必须偏离插入点、护栏位置、Restart 拒绝或 stopping 对账语义，停止并回主线程，不自行替代设计。
- 延迟退出真实进程的具体启动命令、沙盒认证建立与浏览器证据路径由执行者在启动前登记；本规划轮未启动 daemon/浏览器，真实 GET 与 DOM 结果均为**未验证**。
- 本计划不回答“所有 PTY Stop 是否都显示 Stopping…”；该命题已被 §1.2.6 明确排除在本次保证之外，不作为阻塞实现的问题。

## 6. 第二轮修订：PTY `Stop` 内部等待退出（kind-local）

仲裁结论 `RECOMMEND_WAIT_FOR_EXIT`：仅改 PTY kind，不新增 Kind 接口、不改框架等待/轮询顺序（`stopping → k.Stop → ri.cancel → ri.wg.Wait → stopped` 不变）。

- `Handle` 增加 `exited chan struct{}`（`Spawn` 初始化）；`h.wait()` 在 `cmd.Wait()` 返回后关闭它。
- `Driver.Stop`：进程组 SIGTERM → 等待 `exited`，上限为 `graceSeconds`（默认 5 秒）→ 超时后对同一进程组 SIGKILL → 再等 `exited`，上限 2 秒（reap 上限）。
- KILL 投递失败或 reap 超时返回 error；Manager 保持 best-effort：记日志并最终写 `stopped`，不永久停在 `stopping`。因此停止失败例外下，`stopped` 不保证进程已退出。
- 测试（`internal/instance/pty/driver_test.go`，真实 helper-process + 真实 PTY）：TERM 后正常退出并快速返回、忽略 TERM 后 grace 期满 KILL 并 reap、调用 Stop 前进程已退出时立即收敛、KILL/reap 超时返回 error（通过可注入的包级变量 `stopGraceDefault` / `stopReapTimeout` 缩短，不依赖真实 5 秒等待）。

## 7. 执行记录

### 7.1 `29181d4`（评审修复，终态 `stopped` 写失败仅 log）

- `internal/framework/manager.go` 的 `Manager.Stop` 终态 `setStatus(id, StatusStopped.String(), "")` 失败时仅 `logf("Stop(%s): stopped write failed: %v", ...)`，不重试、不改变 `Stop` 返回 `nil` 的语义、不改变 API 错误语义；`k.Stop → ri.cancel → ri.wg.Wait → stopped` 写入与运行句柄删除的清理顺序不变。
- `docs/API.md` 与 `docs/ARCHITECTURE.md` 的收敛表述限定为终态写成功时才收敛为 `stopped`（"when the final `stopped` write succeeds"），不再无条件承诺收敛。
- 评审修复偏差：补 `#instance-state-text` 三条设计 CSS（`color: var(--text-secondary)`、`font-size: 12px`、`white-space: nowrap`，`internal/ui/static/index.html`），属评审阶段补齐原计划 §2.3 前端不改边界之外的样式细节，非原计划实现范围。
- delta 双评审：APPROVE。

### 7.2 第四轮评审仲裁修复（提交 `9efa780`）

- 发现 1（低）：新增同形状的 `failStoppedStore`（`manager_stopping_test.go`），拒绝携带 `stopped` 记录的保存、`starting`/`running`/`stopping` 放行，钉住 `stopped write failed` 日志路径：`TestStoppingFailedStoppedWriteLeavesStoppingAndCleansHandle` 断言日志含 `stopped write failed`、`mgr.Get(id).Status == "stopping"`、`waitStopDone` 接受 `nil` 且 `hasRunningHandle == false`。
- 发现 2（低）：`docs/API.md` 与 `docs/ARCHITECTURE.md` 补失败残差句：`stopping` 已持久化但终态写失败时记录停在 `stopping`、清理后 web UI 无操作按钮；存储恢复可写后，下一次 daemon 启动对账为自动恢复路径（不绝对化为所有持久性存储故障必然恢复，也不将 UI 无按钮扩大为 API 不可操作）。

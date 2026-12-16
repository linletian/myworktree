# Issue #143 验证证据账本（VALIDATION）

> 唯一证据账本：所有实际验证结果由主集成者统一登记；agent 报告只有经实际文件与输出核实后才写入。
> 账本尚未创建或某项没有记录时，对应结论一律视为未验证。

## T10 — token 快照、刷新结果与 `authGen` 纯状态逻辑（2026-12-08）

- **基线/冻结对象**：`cb2c4b7`；新增 `internal/authn/revocation.go`（8537B/245 行，sha256 `92da3ce4…254d5`，全程零修改）与 `internal/authn/revocation_test.go`（修复后 19129B/543 行，sha256 `3ccec99f…1bc8e`，权限 0644）。无其他改动。
- **实现摘要**：`Loader` 窄 seam + `ConfigLoader()` 生产适配（转调 `config.Load`，`ErrNotExist`=成功空值）；`IsTokenEmpty`（TrimSpace 判空，与精确比较分离）；`applyLoadResult` 纯迁移（错误冻结 / 首次成功建基线 gen 0 / 此后原始精确比较不同 +1）；`Revocation`＋`New/Refresh/Snapshot`（loader 锁外、锁内纯迁移）。无 goroutine/timer/HTTP/registry/lease。
- **验证命令与结果**（builder、tester、两位评审三方独立复跑，GOCACHE=/tmp 可写目录，均带 `-count=1`）：
  - `gofmt -l internal/authn` → 空（exit 0）；
  - `go vet ./internal/authn/` → exit 0；
  - `go test ./internal/authn/ -count=1` → ok，**44 例（10 顶层 + 34 子测试）0 FAIL**（修复前 40 例）；
  - `go test -race ./internal/authn/ -count=1` → ok；
  - `go build ./...` → exit 0。
- **覆盖范围**：PLAN §2.1 成功值变化矩阵（含空白对偶 `""`↔`"  "`、`" abc"`↔`"abc"` 原始精确比较 +1）、读/解析错误冻结与错误后恢复、初始化无误报、17 步长混合序列（末态 gen=7，评审2 以独立参考模型逐步对拍一致）、纯函数不可变性、`ConfigLoader` 生产接线（经 `config.SetPathForTest`+`t.TempDir`：不存在→("",nil)；坏 JSON→error；合法文件→原始 token 不 trim）。
- **变异测试证据**（评审2，`go test -overlay` 编译期替换，仓库文件零改动）：修复前 24 变异体 20 杀 / M20·M21 存活；修复轮后 M20/M21 转为被杀（红点：`TestConfigLoaderProductionWiringOnTempDir/corrupt_json…` 等），新增 M25（seam 处 trim）亦被杀，回归组 M01/M03/M05/M12/M19 仍全杀，假红探针 M24 由红转绿。
- **隐私证据**：strace 全量套件追踪，真实 `~/.config/myworktree/auth.json` 打开次数 0；测试失败输出仅打印长度/代际，无 token；`grep` 本机路径/账户名 0 命中。
- **登记口径（F4）**："纯函数不改 prev" 的证据为**编译期按值签名钉死**；运行时断言经 `assertSameState` 逐字段化（含 `errors.Is`），不宣称独立运行时纯度证明。
- **遗留/defer（仲裁裁定）**：
  - F2 → T11/T12：并发 `Refresh`/登记竞态覆盖与实质性 `-race` 证据由 T11（互斥域、竞态矩阵）与 T12（单轮询器生命周期）承接；当前 `-race` 对本包为串行套件。
  - F5 → T11：`Snapshot.Token` 为导出原始凭证，无 Redacted 表示；T11 引入消费者/日志面时须把"日志与错误输出不得含 token/片段、不得 `%v` 打印 Snapshot"列为验收项。
  - F6 驳回：包注释"T11 在同一 type 内加 registry"与 T11 卡允许 `registry.go` 独立文件不冲突（Go 同 type 方法可跨文件），不改。
  - 环境注意：默认 `~/.cache/go-build` 在本会话沙盒只读，`go vet/test` 需 `GOCACHE` 指向可写目录（后续 T70 沿用）。
- **未验证项**：T11–T14（登记/通知/轮询/lease）、§2.2 第 2–7 条、全仓 `go test ./...`（T10 为无导入方的新包，`go build ./...` 通过，按最小验证原则不扩大）、真实 token 轮换（未获专项授权，PLAN §6.3）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（1 minor+6 INFO）→ delta APPROVE（M20/M21 必杀条件清除）。仲裁（kimi-cn/k3.1-pro）：F1/F3/F7 本轮修，F2/F5 defer，F4 登记口径，F6 驳回。

## T11 — 连接登记、注销和原子撤销发布（2026-12-08）

- **基线/冻结对象**：`ec68602`；修改 `internal/authn/revocation.go`（+40/−9：Refresh 的 Bumped 分支锁内 `revokeBeforeLocked`、锁外 `publishRevocation`；`ApplyResult.RevokedConns` 计数；注释同步）、新增 `internal/authn/registry.go`（304 行）与 `internal/authn/registry_test.go`（修复后 1004 行）。无其他改动。
- **实现摘要**：`Register` 同互斥域先拒后存（`ErrStaleGeneration`/`ErrFutureGeneration`/`ErrNoCloseHook`，撤销后旧代际登记立即失败）；`unregisterLocked` 指针比对幂等注销；`revokeBeforeLocked` 单-shot 摘除 + `publishRevocation` 锁外单次扇出（panic 只计数不打印）；`RegistryStats/LiveRegistrations` 无 token 摘要。
- **验证命令与结果**（builder、tester、两位评审三方独立复跑，`-count=1`）：
  - `gofmt -l internal/authn` 空；`go vet`、`go build ./...` 通过；
  - `go test ./internal/authn/ -count=1` → **60 RUN（26 顶层 + 34 子）全绿**（T10 44 + 新增 16）；
  - `go test -race ./internal/authn/ -count=1` → ok（修复轮后 ~6.2s，因 G1 提高轮数）；整仓 `go test -race ./...` 22 包 ok、0 DATA RACE（评审2 独立复跑）；
  - 竞态矩阵：4 个真实并发 `TestRace*`（多 goroutine、barrier/WaitGroup、无 sleep）+ 1 个改名后的串行性质检查（G4）。
- **G1 灵敏度证据（评审2 独立复算 + builder 自测一致）**：`rounds=20000` 下"代际比较移出互斥域"三种 TOCTOU 变异形态（a-i/a-iv/a-iv′）均 100% 检出（不带 race 20/20、带 race 6/6），原码 0 假红。**登记口径**：该护栏为统计灵敏度证据（`sync.RWMutex` 写者优先下纯黑盒确定性构造不可得），非确定性断言。
- **变异测试证据**（评审2，overlay 编译期替换、仓库零改动）：16 功能变异体 14 杀 / 2 存活者经独立证明为等价变异体（属主守卫、curGen 记录）；2 中性重构预期存活（扇出顺序假红检验通过）；回调持锁变异体以死锁被杀。修复轮后 a-i/a-iv/a-iv′ 全部转被杀。
- **评审发现与处置**（评审1 F1–F5、评审2 F1–F7 → 仲裁 G/H 编号）：本轮修 G1（rounds=20000）、G3(b)（删空测试改真名+零值句柄断言）、G4（去 Race 前缀）、G5（Registered 绝对值链）、H1/H2（注释自洽）；**defer** G2（nil `Revoked()` 守卫→T13/T14 卡）、G6（`ApplyResult.Err` 消费面→T13/T14 F5 清单）、H3（Published 瞬态口径→T13）、H4（ErrFutureGeneration 语义→T13/T14）；驳回 G7（白盒耦合为常规 in-package 实践）。收口 nit D1（`120 times`→`20000 times` 注释）由 builder 修复、主线程核验（残留 grep 0、整包重跑全绿）。
- **登记口径变更**：`go test -race -run TestRace` 子集为 **4/4 PASS**（G4 改名后）；改名用例仍在整包 26 顶层中全绿。
- **隐私证据**：token 全为显式假值；`Snapshot` 全仓从未被格式化打印；`internal/authn` 无任何 `fmt.Print/log.`；真实 auth.json 未被触碰。
- **未验证项**：T12 轮询器生命周期与多调用方 last-writer-wins 收口、T13/T14 接线（nil 句柄语义与 ErrFutureGeneration 映射在该处定调）、时延上界（PLAN §6.3 需专项授权沙盒）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（1 MEDIUM+2 LOW+4 INFO）→ delta **APPROVE**（a-i/a-iv/a-iv′ 100% 检出、SHA256 判据证明 delta 范围恰为裁定落点）。仲裁（kimi-cn/k3.1-pro）逐条裁定如上。

## T12 — 单轮询器及 Start/Stop 生命周期（2026-12-09）

- **基线/冻结对象**：`194fa82`；修改 `internal/authn/revocation.go`（+11/−1：私有 `pollerBound` 槽位由既有 mu 守护，类型级"一 authority 一 poller"强制）、新增 `internal/authn/poller.go`（修复后 719 行）与 `internal/authn/poller_test.go`（修复后 24 顶层用例）。无其他改动。
- **实现摘要**：独立 `Poller` 类型持 `*Revocation`+`Loader`（生命周期状态不入 Revocation）；默认 1s/可压缩周期/手动 tickSource 时钟接缝；Stop 三分支幂等 join；错误边沿去抖（连续失败仅计数）；事件经 `PollEvent/PollStats/SetEventHook` 无 token 摘要面；撤销发布复用 T11 路径。
- **验证命令与结果**（builder、tester、两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/authn/` **83 RUN（49 顶层+34 子）全绿**；`go test -race` ok（~6.8s）；整仓 `go test ./...`/`-race ./...` 22 包 ok 0 DATA RACE；`-count=3`/`-race -count=2`/`-shuffle`×3 无 flake。
- **关键证据**：`TestDetectsExternalRotationWithoutAnyAPIRequest`（全程零 Refresh，`loads==Ticks` 钉死归因）；`TestNoPollerIsStartedPerConnection`（100 连接仅 1 goroutine/1 ticker/1 load）；Stop 后 loads 冻结 + ticker 恰停 1 次 + NumGoroutine 回 baseline；并发 `Refresh`×tick race 用例收口 T10 defer F2（AuthGen==loads−1 与交错顺序无关）。
- **评审与仲裁处置**：评审1 APPROVE（F1–F3 info/low）；评审2 REQUEST_CHANGES（F1 MEDIUM：事件 hook 调 Stop 自死锁并永久占死槽位 + F2/F3 LOW + 4 覆盖缺口）。仲裁裁定：K1 选 a（SetEventHook/PollEvent 硬契约文档——"hook 不得调同一 poller 的 Stop（自 join 死锁+槽位永久泄漏）/不得等待/必须快返回"，§2.2 第 6 条延伸至 PollEvent hook；不做 Stop 自 join 布尔标记——无法区分自调用与并发外部 Stop）、K2（独立 `tickOn` 闩锁使 panic 后 `TickInFlight` 必为 false；"panic 不算完成"判据保留）、K3①（Start 复位 InError/ConsecutiveErrors，累计计数跨重启保留并文档化）、K4(b)（tickTaken 后置复检标注 defence-in-depth）、K5/K6（补并发 Start 原子性与 join 窗口槽位占用用例）；L1（newTicker panic seam 楔子，生产不可达）defer 另立测试-seam 加固项、K7-INFO1 defer T70 观察（已写入承接条目）、K7-INFO2/3/4 与 L2 驳回。
- **变异回归（评审2 独立复算 + builder 自测）**：修复轮后 f3w/f1 确定性转杀；收口微修后 **f3 亦确定性转杀**（测试侧惊群+持锁让位设计，`-count=1` 下 5/5 首波即杀、pristine 10/10 无假红）；c/cwc 为仲裁已接受残余（代码注释记录）；a/b1/b2/d/e/f2 全部仍被杀且检出面扩大。
- **登记口径**：hook 内调同一 poller 的 Stop 的死锁**运行时守卫按裁定不做**（永久残余，文档契约正面覆盖）——已作为 T13 接线前硬性检查项写入 T13 卡；f3 护栏灵敏度经收口微修达确定性检出。
- **隐私证据**：PollEvent/PollStats 无 token/Err 字段；`%+v` 全片段扫描含 12 字符前缀；真实 auth.json 全程仅查元数据未读未改。
- **未验证项**：T13 Server.Start/Shutdown 接线、生产 1s 长时漂移、永久阻塞 Loader（设计为接线 bug）、PLAN §6.3 真实 token 轮换（需专项授权）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → delta **APPROVE**（上轮 11 探针全量回归：K2/K3 修复探针实测转绿；13 变异体处置与裁定一致）。仲裁（kimi-cn/k3.1-pro）逐条裁定如上。

## T13 — 主站认证和登录接入统一认证中心（2026-12-09）

- **基线/冻结对象**：`3038554`；修改 `internal/app/app.go`（+133/−16）+ 新增 `internal/app/auth_lifecycle.go` 与 `auth_lifecycle_test.go`（本任务累计新增 34 用例）。无其他改动；`internal/authn`、dsh/Portal/opencode 上游凭证路径、CLI 写盘零改动。
- **实现摘要**：Server 增认证中心句柄（供 T40/T50 共享）；New() 建中心 + ConfigLoader 初始 Refresh（失败仅 token-free 日志、不 fatal）；Start 在 validateSecurity 之后、bind 之前启动唯一 Poller（默认 1s，SetEventHook 仅 `PollEvent.String()` token-free 日志）；Shutdown 最先停止并 join（幂等）；withAuth/POST login/GET login 全部改走中心（读失败 503、空 token 放行、mismatch 401、429/Cookie/redirect 不变）；POST /login config 错误 **401→503**（显式行为变更）；validateSecurity 用中心初始客户端 token（文件空/不可读不被 flag 掩盖，非 loopback 启动失败且不残留 socket）；`cfg.AuthToken` 仅保留 opencode 上游凭证用途。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app/` **319 RUN（315 PASS + 4 既有 SKIP）/ 0 FAIL**；`go test -race ./internal/app/` ok（~27–43s 视负载）；`go test ./internal/authn/ ./internal/config/` ok。
- **假绿攻击证据（评审2，overlay 13 变异 + 11 探针）**：login 503/401 拆分、flag 不可掩盖、unknown≠invalid、poller 检轮换（无请求轮换 gen 0→1，对照组停 poller 后 gen 不动）、Shutdown join 全部有真实杀死能力；返工后 e2/f2/m1a/m1d/m3/m3b 全杀；收口微修后 **m1b/m1c 确定性转杀**（各 3/3）；无假红（pristine 多次全绿）。
- **评审与仲裁处置**：评审1 APPROVE（R1–R4）→ delta APPROVE；评审2 APPROVE（R2-01..05）→ delta APPROVE（13 变异处置与裁定一致、封闭性源码走查成立、M3① 三重证据 + strace 取证回归基线）。仲裁裁定：M1/M2/M7（Start 失败路径唯一回滚点闭包 `stopPollerOnErr` 接 bind 前三处失败 + rogue-poller/坏地址用例）、M3①（startAuthPoller 对 nil authLoader no-op，废止回落——消除既有手搭测试 server 的真实 auth.json 后台轮询放大；生产 New 恒设 loader）、M5/M6 注释随修；**M4 defer**（二次 Start 泄漏 listener 为基线既有缺陷 → 另立 Start 重入/listener 生命周期卡，不顺手修）；收口微修补 m1b/m1c 守护用例（主线程核验）。
- **登记口径与残余**：① 既有测试 `TestWithAuth_NonLoopbackRequiresToken`（app_test.go:976，唯一未 SetPathForTest 的 New 调用者）仍读真实 auth.json **2 次**（基线 1 次；poller 连续后台读已归零；只读、零写入、真实文件 mtime/size/sha256 全程未变）——TestMain 级全包隔离属"允许改既有测试文件"的跟进卡，非本批门槛；② hook 禁令（不得调 Stop/等待/慢调用）已作为 T13 卡硬性检查项登记；③ `time.Sleep` 型取证用例增加 ~2.9s 包耗时（评审2 判定可接受）。
- **隐私证据**：真实 auth.json 全程只读（strace 实证写模式 0 次）、零输出（503 分支零日志、`[authn]` 行仅 gen/counts）；staged 扫描 0 命中。
- **未验证项**：T14 代际绑定/撤销上下文、T40/T50 dsh/Portal 接线、全仓 race、真实沙盒轮换（T80–T84 专项授权 BLOCKED）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（R2-01..05）→ delta APPROVE。仲裁（kimi-cn/k3.1-pro）：M1/M2/M3①/M5/M6/M7 提交前修，M4 defer，收口微修经主线程核验。

## T14 — 给远程请求绑定代际并提供撤销上下文（2026-12-10）

- **基线/冻结对象**：`31bb75b`；修改 `internal/app/app.go`（+19/−3）+ `internal/app/auth_lifecycle.go`（+246/−7）+ 新增 `auth_lifecycle_test.go` 增量 +1076/−0（纯增量，基线 921 行零改写）。TASK.md +1 行范围注记。生产代码经 SHA/mtime/numstat 三重核验零差量。
- **实现摘要**：withAuth 经 `authRefreshRemoteGate`（单次 `Snapshot` 原子同取 token+gen）后以 `authBindAndServeRemote` 绑定当前代际（`Register(gen, hook)`，hook=close+once 非阻塞），defer 对称注销；空 token 放行同样绑定、loopback 与 `/login`/`/api/csrf-token` passthrough 不绑定（TASK.md 范围注记）；`AuthRevoked/AuthRevokeNotify/AuthGeneration` 访问器向 handler 暴露与网络 context 可区分的撤销通知；ErrStale→401/302 拒绝（不 clamp 不重试）、ErrFuture→500 不可重试；nil 句柄语义=方案 a（reg==nil 即已撤销态，`Revoked()` 永不在 nil 接收者调用——G2 承接）；internal/authn 零改动。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app/` **326 RUN（322 PASS + 4 既有 SKIP）/ 0 FAIL**；`go test -race` ok（0 DATA RACE）；竞态用例单独 `-race -count=20` 20/20。
- **变异证据（评审2 overlay，仓库零改动）**：18 变异体 16 杀（含删 defer 注销、unbind 误 close、ErrStale clamp、notify 用 ctx.Done、loopback 误绑定、stale 拒后继续服务等）；返工轮新增同源不变量用例后 **(d) token/gen 两次分离读 与 (t) withAuth 两次刷新 分别取值 两变异在 idle 各 20/20 被不变式违规判红**（红点 :1892/:1984）；负载（16 burner）下 (d) 19/20、(t) 20/20。**段归属更正（评审2 R3-01，分段隔离实验实证）**：S1/S2 承重"逐调用精确 bump+台账单值+同源复核+工作量活性门"（调度无关）；**S3 承重 (d)**（并发闸门同代际诚实见证窗口）；**S4 承重 (t)**（端到端 retroactive 台账）。
- **登记口径（仲裁终裁 A）**："20/20 为重复实证，非全调度数学保证；负载检出率为已知限制；不得宣称所有负载/调度下变异必杀"。活性门经三轮"无轮换"变异实验证明不可能空转放行（V1/V2/V3 确定性判红）；测试侧 credential→gen 回溯台账经 builder 自证不 sound 已撤回（:1700-1712 记录）。
- **评审与仲裁处置（两轮 REQUEST_CHANGES→修复→收口）**：轮1 评审2 REQUEST_CHANGES（同源护栏缺口）；轮2 评审2 REQUEST_CHANGES（新用例活性门调度依赖 + 既有竞态用例断言实现未承诺的"瞬时两面一致"致 `-race` 门 40% 失败）。仲裁终裁：Q1 修（请求驱动 rotator+工作量活性门；**拒绝**"纯完成调用数"与"rotate-in-gate"两形态——前者掩盖无轮换、后者使撕裂配对凑不齐）、Q2 修（有界等待弱性质断言——PLAN §2.2.6 要求锁外回调、从未承诺瞬时一致，属修正假红非改 DoD；其余不变式保留）、Q3 defer；**拒绝授权生产 seam**。终轮 delta 双 APPROVE（评审2 复算：假红归零、活性门非空转三重证明、弱断言 soundness 逐条推演、(c)/(e) 仍杀）。
- **隐私证据**：真实 auth.json 全程未触碰（mtime/size/sha256 三轮一致）；失败输出仅代际/计数/凭证索引，无完整凭证值；测试凭证全合成。
- **未验证项**：T20/T21/T32 对绑定形状的消费、hijack 路径 context 生命周期（卡面明示不包装）、真实 token 轮换沙盒（T80–T84 专项授权 BLOCKED）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES ×2 → 修复后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）两轮裁定 + 终裁 A。

## T15 — 版本化签名 lease 原语与 purpose/audience 隔离（2026-12-10）

- **基线/冻结对象**：`ff33cb4`；新增 `internal/authn/lease.go` 与 `lease_test.go`（15 顶层 lease 用例；整包 98 RUN = 64 顶层 + 34 旧子例）。无其他改动；既有文件零触碰。
- **实现摘要**：`v1.<purpose>.<audience>.<expiry>.<signature>` 五段编码（base64url Strict 无 padding，Cookie 值安全）；签名输入 `v1.purpose.audience.expiry` 覆盖全部字段含 version；HMAC-SHA256 以原始 master token 为密钥；`hmac.Equal` 常量时间比较（单点）；`Clock` 注入签发与验证；无宽限（now>=expiry 即过期、无记忆）；MaxLeaseTTL=24h、验证 horizon now+24h+5min；purpose 枚举 main/dsh/portal、audience 注入（T28 生成真实值）；`CookieName` = `mw_<purpose>_<audience>_lease`（audience 字符集 [A-Za-z0-9_-] 1..128B）；`sealLease` 测试 seam（绕过 mint 上限、被验证 horizon 兜住）；11 个 sentinel 错误。无 HTTP/goroutine/session 持久化/第三方框架/新依赖。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/authn/` **98 RUN 全绿（64 顶层 + 34 子）**；`go test -race` ok（~6.8s）；`-count=5` 抖动抽验 ok。
- **变异证据**：评审1 节点轮 + 评审2（节点2）26 变异体（20 杀/6 存活）→ 返工后 26 变异体 **24 杀 / 2 构造性或等价存活**（f1 `hmac.Equal`→`==` 语义完全等价、j3 负值守卫被数字守卫吸收为等价变异体）。j1（数字守卫移除）/g1（去 Strict）/k1/o1（错误分类漂移）/j3 定向转杀全部钉在目标断言行。
- **评审与仲裁处置（两评审事实冲突→仲裁实证裁决）**：评审1 主张"`+` 形必签名失败不可绕过"被评审2 探针**证伪**（leaseSigningString 由解析值 FormatInt 重建——"规范体签名+线缆 `+`"可验证通过）；仲裁独立探针实证（`v1.main.<aud>.+EPOCH.<规范签名>` → err=nil）裁定 **J1 代码显式拒**（数字守卫+ErrLeaseMalformed+篡改行；文档修正路线被否）。评审2 另发现 :52-54 "回拨不能复活过期 lease" 为假断言（回拨可复活——无状态验证必然语义），裁定文档改写+跨 expiry 回拨用例钉死（PLAN 无需改：绝对 expiry 仍是签名组成部分非滑动续期；T17 卡已要求回拨复核，该语义供 T17 验证）。J1–J6 提交前修，J7 静态登记；返工后 delta 双 APPROVE。
- **登记口径（静态确认项与残余）**：① `hmac.Equal` 的常量时间性质依赖 stdlib（`crypto/hmac.Equal` ≡ `subtle.ConstantTimeCompare(...)==1`，长度不等即 0），与 `==` 语义完全等价、无可测差异——变异 f1 构造性存活，登记为静态确认项非覆盖缺口；② 时钟回拨可让曾被拒 lease 重新有效为**已钉死的真实语义**（无状态验证；T17 服务端到期计时按卡面要求做回拨复核/重排，不受此影响）；③ lease_test.go:423 的 `v<0` 守卫经数字守卫后不可达（等价防御，保留）；④ 真实 token 强度与离线猜测残余见 PLAN §8。
- **隐私证据**：真实 master token 全值/首尾 4、8 字符/全部 21 个 12 字符子串命中 0；assertNoCredential 含全值+前/中/尾窗（收口微修补中段窗，防越界守卫枚举验证 0..70 无 panic）；lease 原文零回显（:623 改 len）；真实 auth.json 未触碰（两新文件零 os. 访问）。
- **未验证项**：T16+ 消费方（Set-Cookie/bootstrap/代理脱敏）、T17 服务端到期计时接线、T28 instance_id 生成、T45/T51 多 daemon Cookie 罐、真实沙盒短 TTL 端到端（T80–T84 专项授权 BLOCKED）、生产时钟回拨真实概率。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE（接受其论证被证伪并确认完整修复）；评审2（opencode-go-openai/minimax-m3.1-flash，节点2 技术切换后首战）REQUEST_CHANGES（R2-01..08）→ 修复后 **APPROVE**（26/26 变异复跑、落点逐字核对、探针无自身错误）。仲裁（kimi-cn/k3.1-pro）J1–J7 逐条实证裁定。

## T28 — 每实例独立 opaque instance_id（2026-12-10）

- **基线/冻结对象**：`2f50a30`；修改 `internal/app/app.go`、`internal/instance/dsh_web/proxy.go`、`internal/portal/portal.go` 及直接测试 `app_dsh_test.go`/`proxy_test.go`/`portal_test.go`，新增 `internal/app/instance_id_test.go`。无其他改动。
- **实现摘要**：`New()` 内 crypto/rand 32B→hex64 生成一次（`newDaemonInstanceIDFrom` reader seam，失败即 error，公开 `New` 转调 `newServerWithMint`），同一值注入 main（`Server.daemonID`/`DaemonInstanceID()`）、dsh proxy（`ProxyConfig.DaemonInstanceID`，与框架 `proxyHandler.instanceID` 显式区分）与 Portal（`Config.InstanceID`）；生产空 ID 入口失败四层：`New` fail-closed → `portalConfig` 拒绝 → `portal.New`（签名改 `(*Portal,error)`，空/空白拒）→ `portal.Start` 二次 fail-closed；删除 PID+时间戳 `generateInstanceID` 的 audience 用途（server.json 持久化 ID 不作为 audience，由测试钉住）；测试回退 helper（`testDaemonInstanceID`/`fixtureDaemonID`/`fixturePortalID`/`newTestPortal`）仅存在于 `_test.go`。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app ./internal/instance/dsh_web ./internal/portal` 全绿（app 328 PASS + 4 既有 SKIP / dsh_web 128 / portal 82）；`go test -race ./internal/app` ok；评审2 补跑 dsh_web/portal race ok；4 个高风险新旧用例 `-count=20` 无失败；heartbeat/cleanup 既有矩阵无回归。
- **变异证据（overlay，仓库零改动，恒等对照 exit 0）**：首轮 tester 6 变异 6 杀，评审2 独立变异 3 杀 3 存活（R2-M1 `New` 吞错、R2-M2 Start 后丢 audience、R2-M6 `startProxyListener` 运行期丢投递）→ 返工后 R2-M1/M2/M6 全部转杀（tester 复杀：M2 首版无效变异如实记录后重制）；评审2 delta 轮 D1/D2/D2b/D6/D7/D8 全杀——D7/D8 钉死 `observeProxyHandler` 断言作用于真实对外服务 handler 的活对象（伪造/观察点后篡改均不可绕过）；SUP-M2b（仅撤 app 级守卫）证明分层：app 级守卫由 `TestPortalConfigRefusesEmptyAudience` 独立钉住，"无 audience 不起 Portal/无注册"由 portal.New/Start 第二层冗余保证，两层各有独立杀伤。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1–F3 info）→ delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1–F8）→ 修复后 **APPROVE**（F1–F8 关闭核验 + `-count=20` + 隐私复核）。仲裁（kimi-cn/k3.1-pro）逐条裁定：**F1/F2/F3 VALID**（卡片"生产缺失 ID 启动失败/Portal 注册 ID 一致"完成门缺证，返工补 `newServerWithMint` seam、真实 `Start→portal 注册` 用例、starter 观测断言）；**F4 VALID**（旧"hex 含 PID 十进制子串"断言为概率性假红判据，改 `id != pid` 且无 `-`/`%`）；**F8 VALID**（helper 补 `t.Cleanup(srv.Shutdown)`，实际 4 个 watcher 非 3）；**F5 INVALID**（Start 守卫 `==""` vs TrimSpace 生产不可达，另立 nit 不扩本批）；**F6 INVALID**（InstanceID 文件名字符集校验为当前不可利用的假设性加固，生产 ID 固定 32B hex）；**F7** 定因 tester 控制命令构造错误（`go test -overlay=/dev/null` 解析空 JSON exit 1，非对照污染；identity-overlay 对照补证 exit 0）。收口 nit N1（注释假阳数字失真：实为 3 位 PID 1.50%/次、4 位 0.093%/次）由 builder 修正、主线程核验（grep 0、app 包重跑全绿）。
- **登记口径与残余**：① `observeProxyHandler` 为生产文件内包级测试观测 seam（恒 nil、每启动一次 nil 判断、不读不判不记；dsh_web 无 `t.Parallel`、race 干净）——按 T12-L1 口径登记 seam 加固项；② Portal 注册文件名/Dashboard ID 形状由 `pid-ts-rand` 变为 64 位 hex，旧格式注册文件按既有 foreign-cleanup 矩阵处理，未迁移；③ `Start` 在 `portalConfig` 报错时沿用既有 warn-and-drop（`s.portal=nil`），"缺失 ID 启动失败"由 `New()` fail-closed 承担；④ T27 承接：dsh_web `startProxyListener`/`ProxyStarterFn` 无空 audience 门（集成测试夹具在禁改清单），T27 签发必须自检非空，权威由 mint + authn 兜底；⑤ N3：F2 用例让 Portal 绑定 `0.0.0.0:<临时端口>` 数秒（生产 Host 语义、token 为合成 `test-token`）。
- **隐私证据**：diff 无真实 token/PID/主机名/用户名/私网 IP；真实 auth.json mtime/sha256 全程未变（评审2 复核）；F2 真实 `Start` 用例 `XDG_CONFIG_HOME` 与 project dataDir 均 TempDir 隔离，真实 portal registry 零写入（评审2 复核无新增文件）。
- **未验证项**：T45/T51 lease 签发 audience 闭环（路径尚不存在）；dsh_web `integration_test.go`/`integration_remote_test.go` 无 audience fixture 兼容（禁改清单，未实测）；真机 Portal 注册端到端；T80–T84 真实沙盒（专项授权 BLOCKED）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 修复后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F8 逐条裁定。

## T16 — 主站签发并验证固定 24h per-daemon main lease（2026-12-10）

- **基线/冻结对象**：`3f5e4f4`；修改 `internal/app/app.go`（withAuth 判定状态机、`extractAuthToken` 删 mw_token Cookie 分支、handleLogin GET/POST lease 门）、`internal/app/auth_lifecycle.go`（+164：`authIssueMainLease`/`authMainLeaseValid`/`authRequestCarriesMainLease`/`isPageNavigation`/`cookieIsSecure`/`authLeaseClock` seam）；新增 `internal/app/auth_lease_test.go`（10 顶层 TestT16*）+ 适配 `app_test.go`/`auth_lifecycle_test.go`/`login_page_test.go`。未触碰 internal/authn、前端、代理、Portal。
- **实现摘要**：POST /login 成功与"页面导航 query-token bootstrap"成功时只种 `mw_main_<daemonID>_lease`（HttpOnly/Lax/Path=/、MaxAge=剩余寿命、Secure 沿用现规则），同请求种 `mw_token=; Path=/; Max-Age=0` 清除；导航判定=GET/HEAD+非 `/api/` 前缀+Sec-Fetch-Mode==navigate（缺失回落 Accept 含 text/html）；cookie 认证仅验 main purpose+当前 audience lease（hmac.Equal 常量时间，authLeaseClock 生产 nil=真实时钟），普通请求不续期；login GET 已登录跳转须有效 lease；空 token 不签发；非导航 API query 不 Set-Cookie；显式 Bearer/query master-token API 寿命不变。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app ./internal/authn` 全绿（464 RUN）；`go test -race ./internal/app` ok；`-run TestT16` 10 顶层+24 子用例全 PASS；`-count=20 -run TestT16` 与 `-count=3` 稳定性复跑 ok。
- **变异证据**：tester A/B/C/D 4/4 killed + 恒等对照 exit 0；评审2 M1–M6 6/6 killed + M0 恒等 exit 0（删 audience 比较、过期宽限化、删非 `/api/` 条件、非导航 Set-Cookie、跳过 lease 验证、删 legacy 清除，各自有明确杀点）；评审2 边界探针 12 项（`/api` vs `/api/`、navigate+POST、cross-site GET/POST、Bearer-only、双 daemon 同罐共存与互斥）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1–F6 info）；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE + F1–F4；仲裁（kimi-cn/k3.1-pro）裁定：**F1 VALID 登记放行**——legacy `mw_token` 清除为 PLAN §4.3.1 第1条/条款9 授权语义，但同主机 Portal（仍以 `mw_token` 承载会话）登录主站后被迫重 `/api/auth` 为过渡期行为回退（无安全损失、可恢复；静态链确认，无 Portal 端到端探针）；T51 承接权威 Cookie 名 `mw_portal_<instance_id>_lease`（非 `mw_portal_session`），T51/T52 重验同 CookieJar 共存；**F2 VALID 观察**——跨站顶层 GET + `?token=` 可种 lease（须先持有 master token、POST 仍 403，属条款 10 保留语义；Sec-Fetch-Site allowlist 属后续独立收紧）；**F3 VALID 字面边界**——裸 `/api` 按冻结口径"非 `/api/`"判为导航，测试显式钉死，不改代码；**F4 VALID 本批修**——PLAN §2.2.6 无条件禁止 Cookie 进测试失败输出，7 处 `%v` 整 Cookie/raw Set-Cookie 打印改 names/count only（`t16CookieDigest` 只打段数与属性布尔，值/签名永不入消息），断言与生产代码零改动，主线程核验（grep 残留 0、app 包重跑全绿）。
- **隐私证据**：diff 与新测试真实 token/lease 值命中 0；真实 auth.json mtime=1794215493/size=54/sha256=880c617… 跑前跑后不变（tester+评审2 双复核）；测试凭证全合成。
- **未验证项**：真实浏览器 24h 到期断连与 Lax 投放端到端（T80–T84 沙盒专项）；反代 TLS 终止下 Secure 属性行为；T17 registry expiry、T19 认证上下文 expiry 传递、T18 authq 脱敏（后续卡）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F4 逐条裁定（3 登记 + 1 本批修）。

## T17 — registry 可选 expiry 与到期回调（2026-12-10）

- **基线/冻结对象**：`83f6b30`；修改 `internal/authn/registry.go`（返工后 +~580/−30）、`internal/authn/revocation.go`（仅 2 处注释更正）、新增 `internal/authn/registry_clock_test.go`（返工后 18 顶层用例）。未触碰 poller.go/lease.go/internal/app。
- **实现摘要**：`RegisterExpiring(gen, expiry, hook)` 可选 expiry（零值=master-token 连接：不读时钟、不建 timer、T11 撤销语义逐字不变，测试断言 reads==0/arms==0）；每连接一次性 timer 注入 factory（`timerSource`，生产 `time.AfterFunc(delay, fire)`——armed 期零驻留 goroutine，到期才起、回调返回即退）；到期回调先同一注入 Clock 复核（未到期按剩余时间重排、已到期 detach+发布 `ReasonExpired`）；`expired`/`revoked` 原因分离（`DisconnectReason`/`CloseReason()`→`authentication expired|revoked`），共用幂等 detach latch 与 `runHooks`（`publishRevocation` 行为逐字不变）；`Unregister`/`revokeBefore`/`Stop` 全走 `stopTimerLocked`，`TimersPending` gauge 与 seam arms−stops 一致；`Stop()` 不触发 hook（文档契约）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/authn` **82 PASS / 0 FAIL**；`go test -race` ok；`-run TestRace` 10 PASS（含 T11/T12 既有回归）；目标 race 用例 `-race` 连续 5 次+全包 5/5+6× CPU 负载 60× 全绿；新测试 100× `-race`；主线程合并前 3 次 race 确认全绿。
- **变异证据**：tester 5/5 killed（删复核/删停表/复用原因/删幂等 latch/无 expiry 建表）+ 恒等对照 exit 0；评审2 N1–N7 7/7 killed；首轮 **N8（newSystemTimer 死缝）与 N9（expiry 分支禁用）全绿存活**（假绿实证）；返工后评审2 复杀 N8b/N9/N10/N11 全转杀 + 生产缝 probe 实测 31ms 触发 expired=1/pending=0。
- **评审与仲裁处置（双评审独立同判 CRITICAL）**：评审1 B1=评审2 F1 CRITICAL——`time.NewTimer` 建后从不消费 `t.C`，生产到期回调永不执行（最小复现 NEVER FIRED vs AfterFunc FIRED；无生产调用方故无在途故障，但卡片核心能力失效）。仲裁（kimi-cn/k3.1-pro）裁定：**C1 VALID 必修**（AfterFunc 形态）；**C2 VALID 但只改测试**——`Expired` 保持 `publishExpiry` fan-out 后统一 bump（`Published−Expired` 可派生 revoked-only，账务不得前移），race 用例按各 handle `Reason()` 统计终局+有界等待（calls=投递事实 ≠ live=0 的台账事实，builder 顺手修复的同源错窗一并按此口径）；**C3/C4 VALID 假绿必修**（生产缝正控正测杀 N8；竞态测试 race 前钟 set 到 expiry、200 轮双分支必须都出现，实测 194/6）；**L1 VALID 随批**（past/now→0 delay、hook 内 Unregister/Stop 不自 join 两条契约测试）；**L2 VALID/LOW defer**（`expiryFired` 持锁调注入时钟无 defer，时钟 panic 致 mutex 永锁；生产 nil=SystemClock 安全——登记注入缝加固项）；**F6 INVALID**（`Expiry()` nil 守卫与其余访问器不一致无行为危害）；**I1 INFO**（`timerPending` 只写不读，可选收口）；tester 计数口径更正（15 顶层用例非 13，返工后 18）。
- **登记口径与残余**：① R1 LOW——`TestExpiryHookMayUnregisterAndStopWithoutSelfJoining` 依赖 20ms timer 先于 40ms，>20ms 停滞下可 flake（100×+60× 未复现，最小修法=拉宽第二 deadline 或按 Reason() 断言）；② C4 expired 边距 5–9/200 薄，高负载 flake 风险为观察项；③ publish 计数与 detach 之间的合法窗口为 C2 仲裁设计（非缺陷）；④ `newWithTiming` unexported，T19 需自备 knob；⑤ T20 须确认 shutdown 路径自行关闭 transport（Stop 不触发 hook）。
- **隐私证据**：测试/日志零真实凭证（全 `fake-t11-token-NNNN`）；真实 auth.json mtime/size/sha256 全程未变（评审2 复核）；overlay 变异源全在 /tmp，仓库零改动。
- **未验证项**：T19/T20 接线（生产 `RegisterExpiring` 调用方尚不存在，端到端到期断连未验证）；非 Linux timer 语义；T80–T84 沙盒。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）REQUEST_CHANGES → delta **APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → delta **APPROVE**。仲裁（kimi-cn/k3.1-pro）C1/C2/C3/C4/L1/L2/F6/I1 逐条裁定。

## T18 — 查询与 Cookie 脱敏同步剥离 myworktree 凭证（2026-12-10）

- **基线/冻结对象**：`02d5b51`；修改 `internal/authq/authq.go`（收口后 +143/−14）与 `authq_test.go`（+238/−9）。未触碰 Director/上游/internal/app/解析框架。
- **实现摘要**：`StripToken` 双删（`credentialSegRe` 精确匹配 `token|mw_lease`，parse 失败走 verbatim 正则回退，无凭证段整串丢弃）；新增共享 `StripMyworktreeCookies(http.Header)`：逐 header/逐 Cookie 解析，删除 `mw_` 前缀名（各 lease 与遗留 `mw_token`，前缀匹配大小写不折叠——myworktree 只铸小写名、折叠会误删第三方 `MW_`，与 dsh Director 遗留 EqualFold 的有意差异已注明），保留非 myworktree Cookie 顺序与值（分段 TrimSpace+`; ` 重组，段内字节不改），空结果删除整个 header；导出 `CookiePrefix`/`LeaseQueryParam`。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/authq` **21 RUN（5 顶层+16 子测）全绿**；`-race` ok；opencode_web/dsh_web 回归 ok。
- **变异证据**：tester A/B/C 3/3 killed + 恒等对照 exit 0；评审2 12 变异 11 杀（EqualFold 折叠、重排、整 header 删、Contains、`;` join、取消 mw_lease、保空 header、值篡改、只删 mw_token、丢尾 Cookie）+ M0 恒等；M8（空白归一化）首轮存活 → 收口用例 `inner space run kept` 转杀（builder overlay 自证：唯一失败子测即新用例）；评审2 边界探针 14 项（重复名、非规范化键、空 header、子串值、空前缀名、lookalike 保留等）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1–F5 info）；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE + F1–F6；仲裁（kimi-cn/k3.1-pro）裁定：F1–F5 VALID（注释与实现事实一致性收窄：TrimSpace/重组口径、断言注释反向纠正、Director EqualFold 差异注明、bootstrap 顺序约束、规范性 must call 措辞；均为注释+1 用例，生产逻辑零改动）；F6 INVALID（非规范化 header 键仅手工 map 探针可达，http.Header 规范键语义即仓库实路径，不为此扩大扫描）。
- **登记口径**：① `StripMyworktreeCookies` 本批无生产调用点——opencode/dsh 两 Director 接线属 T27/T32/T42 义务（authq.go 注释已改为规范性 must call）；② dsh bootstrap 必须先消费入站原始 query 验 lease、再对出站调 StripToken（顺序约束入注释）；③ query 形式遗留 `mw_token=` 按 PLAN 仅删 token/mw_lease（不在本批范围）；④ `a=1&&token=x`→`a=1&` 尾分隔符为基线既有解析 quirk。
- **隐私证据**：测试值全合成、失败输出仅名称/计数/长度；真实 auth.json mtime/size/sha256 全程未变（评审2 复核）。
- **环境记录**：/tmp tmpfs 配额一度被多批 GOCACHE 占满致评审2 转用 /dev/shm；主集成者收口时清理全部可再生构建缓存（证据目录保留）后 authq 复跑 ok——首次主线程 FAIL 为磁盘配额非测试失败。
- **未验证项**：Director 接线与上游抓包 fixture（后续批次）、真实代理链路端到端、T80–T84 沙盒。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F6 逐条裁定。

## T20 — TTY WS 撤销后发送 4401 并完整退出（2026-12-10）

- **基线/冻结对象**：`437ef21`；修改 `internal/app/app.go`（TTY handler 段，返工后 +212/−24）+ `internal/app/tty_ws_test.go`（+20 queueDepth helper）+ 新增 `internal/app/tty_auth_test.go`（7 测试）。SSE/超时数值/env/T14 认证中心零改动。
- **实现摘要**：Upgrade 后、写 ready 前 `conn.SetWriteTimeout(ttyWriteTimeout())`（arm 先于 pre-ready 撤销检查与 ready 帧，:3642→:3650→:3656）；撤销源=T14 `AuthRevokeNotify(r)` 闭通道（非轮询，loopback/未绑定 nil 惰性）；19 处撤销检测点（18 处写前闩 `revokedNow()`+主 select `case <-revokeNotify:`）覆盖 ready 前/回放每 chunk/双 sync/订阅前/输入/心跳 ping→text→notice/live 输出 notice+chunk；主 select 撤销分支 closeRevoked() best-effort 发 `4401 authentication revoked`（固定非敏感字面量）后 return 走既有 defer（取消订阅/唤醒读 goroutine/关 socket，无第二套生命周期）；对端停滞允许写超时后异常断开。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app` ok（整包 368+ PASS）；`go test -race ./internal/app` ok；`-run TestTTYWSAuth -v` 7 PASS（返工后连续 3 次+评审2 7 例×10、StalledPeer ×20、AfterReady ×40 全绿无 flake）。
- **变异证据**：tester D1（code→1013）/D2（reason 含 token）/B4（回放 start-sync 闩）/G（删 ready 前闩）/H（删主分支+心跳闩）/F（整体移除）killed；字面量判据缺口（D3/D4 常量自洽存活）→ 补裸字面量 socket 级断言（`\x11\x31`+reason 逐字节，2/7 例逐字节+4/7 例码/因）；评审2 首轮 M3（4401 无界直写）/M3b（删写期限）/M5/M7 存活假绿 → 返工后磁盘变异 D1–D4/N3/N6/N7/N8 全杀（D4 无写期限 12/12 确定性 FAIL；D2 结构钉杀；D3 arm 后移结构杀）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）首轮 REQUEST_CHANGES（F1 major：pre-ready 撤销检查在 SetWriteTimeout 之前，该路径 4401 无写期限可永久 pin handler+ws.Conn mutex，注释与顺序矛盾）→ delta APPROVE（全文重读确认脚本重施无漂移）；评审2（minimax-cn/MiniMax-M3.1-Flash）首轮 REQUEST_CHANGES（StalledPeer 假绿且不稳定、4401 写期限无覆盖、"输入不到 PTY"断言不判别、字面量 2/6）→ delta **APPROVE**（变异矩阵全杀、flake 归零、F3 替代方案接受：arm 先于首个 closeRevoked 蕴含每个 4401 写均有 socket 级期限——`SetWriteTimeout`→`SetWriteDeadline` 每次 writeFrame 重臂已实证）。仲裁（kimi-cn/k3.1-pro）裁定：F1 生产必修（arm 前移，数值/knob 不动）；F2–F5 假绿/判别力必修（确定性停读三元组证实在途写、read timeout 永不算结束、并发键入+bump 线性化、自有字面量）；F6 范围注记（撤销为 T11 代际级扇出，非单连接撤销——已写入 TASK.md）。
- **事故披露**：builder 返工时误跑 `git checkout -- internal/app/app.go` 短暂回退全部 T20 生产改动，随后以 21 锚点脚本重施（sha 校验 restored_identical、closeRevoked 站点 17 不变）；主线程核验最终 diff（+212/−24、闩 18/17、arm 位置正确），评审1 全文重读确认无重施漂移。无并发写入者，无数据损失。
- **登记口径与残余**：① L1 泄漏界已改字节口径（`leakBytes`，界=64 帧×最长载荷）；② 结构钉（go/parser 读磁盘 app.go）对 overlay 变异不可见——评审2 方法学要点：项目变异测试需磁盘副本；该钉对无害重命名敏感但响亮失败；③ 撤销先于 Upgrade 完成走 T14 401/302（既有语义，声明接受）；④ L3 可选：awaitStreamEnd 可再断言 4401 帧；⑤ 停滞对端 4401 可能落在缓冲内（PLAN §2.2.3 明示允许，测试以流终止+界内释放为约）。
- **隐私证据**：测试凭证全合成（authTokAlpha/authTokBravo）；diff 无真实 token/IP/主机名/账户名；真实 auth.json mtime/size/sha256 全程未变（评审2 复核）。
- **未验证项**：真机/浏览器侧 4401 wire 到达（T80–T84 沙盒专项）；replay 预算耗尽×撤销、compress cap 路径×撤销、实例停止→重连×撤销；真实 auth.json 轮换。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）REQUEST_CHANGES → delta **APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → delta **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F6 逐条裁定。

## T21 — 日志 SSE 撤销后发送 auth_expired 并结束（2026-12-10）

- **基线/冻结对象**：`0ec731a`；修改 `internal/app/app.go`（+101/−5：`sseWriteDeadline=15s`+`armSSEWriteDeadline`、`handleInstanceLogStream` 撤销分支/逐写 arm/`revokedNow` 检查、`sendAuthExpired` 固定字面量帧、ping 写错误收敛）+ `instance_log_test.go`（fixture 补 SetWriteDeadline 记录与 flush 计数）+ 新增 `logstream_auth_test.go`（8 顶层测试，裸字面量断言）。TTY/帧格式/env/全局超时/T14 零改动。
- **实现摘要**：主 select 独立 `<-revokeNotify` 分支（不骑 r.Context()）；`sendAuthExpired()` 一次写 `event: auth_expired\ndata: authentication revoked\n\n`（字面量）+flush+return，不推进 cursor、不再读/写日志；四类写（初始/ping/日志/认证）各自先 arm 固定 15s `ResponseController.SetWriteDeadline`，失败一律结束（fail-closed）；tick 分支 read 与 write 前各一次撤销检查；ping `_, _ =` 改检查返回（帧格式不变，停滞对端不再靠 ping pin handler）；撤销连接仍先 200+text/event-stream 头（卡面如此，HTTP 状态不区分认证失效留给 T23 客户端分类）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app` ok（34s）；`go test -race` ok；`-run TestLogStream -v` 12 RUN（8 顶层）全 PASS；`-race -count=3` ok；主分支时序实测 ~5.5ms（×5 无 flake）。
- **变异证据**：tester A 删主分支 SURVIVED（ticker 兜底 ≤1 tick）→ 补 <400ms 判别门后 A2/M2 实测 1.0008s FAIL；B（15s→1h）×3 killed（上界夹逼成立）；B2/C/C2/D/F killed；评审2 独立矩阵 M2/M3/M4init/M4all/M7/M8 全杀 + M5 恒等 exit 0 + M6（阈值放宽 2s 则 M2 存活，证明 400ms 恰为判别点）；评审2 边界探针 5/5（撤销×实例结束/客户端断开并发、双客户端隔离、撤销后无 ping/读数冻结、flush 真实发生 1→2）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1 读窗口 LOW）；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（flush 不可观测假绿 M1 + F2–F5）。仲裁（kimi-cn/k3.1-pro）裁定：**F1 INVALID**（PLAN §5.B.4 未要求 ReadSince 后写前检查；§2.2.3 允许至多一次在途写；日志先于 auth 帧不违反"事件后无日志"）；**F2 VALID 假绿必修**（两 fixture `Flush()` 空实现致"flush 后返回"不可观测——flush 为卡面字面要求；收口：受锁计数+撤销前后恰增 1 断言，M1 删生产 flush 转杀自证 `flush count = 2 … want exactly 3`）；**F3/F4 VALID 注释**（"at most one frame" 措辞改为 ticker 竞争窗口口径；arm 失败分支前提注明）；**F5 VALID 零修复**（<400ms 为主分支判别门不得放宽，实际重复 flake 再独立处理）。收口仅测试+注释，生产逻辑零改动（grep 非注释 diff 为空自证）。
- **隐私证据**：测试凭证全合成（authTokAlpha/authTokBravo）；diff 无真实 token/IP/主机名；真实 auth.json mtime/size/sha256 全程未变（tester+评审2 双复核）。
- **未验证项**：HTTP/2/反代真实链路、真机浏览器 EventSource 行为、>15s 真实网络写停滞（net.Pipe 模拟）、cookie 到期路径（T19）、4401/auth_expired 前端消费（T22/T23）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F5 逐条裁定。

## T22 — 客户端幂等撤销 teardown 原语（2026-12-10）

- **基线/冻结对象**：`724c7d8`；修改 `internal/ui/static/index.html`（返工后 +131/−3，纯注释与新增脚本段，生产语句零改动）+ 新增 `internal/ui/testdata/auth_revoke_teardown.test.mjs`（9 例切片测试）+ `internal/ui/auth_revoke_teardown_test.go`（Go wrapper，node 缺失时 Skip）。
- **实现摘要**：`teardownAllTransportsOnAuthRevoke()` 幂等入口——顺序 `state.authExpired=true`（闩）→ `authTransportsTornDown` 一次性闩 → `stopAuthPolling()` → 遍历 `terminalSessionsForAuthTeardown()`（renderer `allSessions()` 否则 legacy map，与 `reconnectRunningTerminalSessions` 同权威）调既有 `disconnectTTY` + `clearAuthTeardownSessionTimers`（`_inputFlushTimer`/`_inputBuffer`/`iosImeReconcileTimer`/`iosImeFailsafeTimer`/`loadLogController.abort`，即 disconnectTTY 触不到的字段）→ `showAuthExpired(false)`（复用 #137 遮罩）；重复调用返回 false 零副作用；onclose 先摘后关无递归。闭包局部定时器（connectTimeout/handshakeTimeout/startSSE 匿名 retry/ttyStateCheck→connectTTY）靠 connectTTY/startSSE 首行闩卫拦截，不重构函数。
- **验证命令与结果**（builder/tester/两评审多方独立复跑）：`go test ./internal/ui` ok（顶层 63 PASS）；`node --test` T22 套件 9/9、#137 套件 7/7、两套同跑 16/16、internal/ui 全部 23 个 .mjs **481/481**；go wrapper 真执行 .mjs（stdout 含 node 9 行 ✔；node 缺失 Skip 语义成立）；gofmt/vet/build 干净。
- **变异证据**：tester A（删幂等闩）/B（删 session 循环）/C（闩移 stopPolling 后）/D2（破防守卫）killed + F（disconnectTTY onclose 顺序）反证切片真实 + E 恒等；返工后 F1 判别力：D2-A（connectTTY guard 前插 `new WebSocket`）→8/1、D2-B（startSSE 前插 `new EventSource`）→6/3；评审2 独立复杀 D2-A–F 6/6（含 D2-C `fetch(`/D2-D `api(`/D2-E 后移/D2-F 删构造触发非空判）+ 恒等 9/9 + go wrapper 路径同敏感（副本变异 FAIL）；评审2 36 变异 32 杀、4 存活中 C9 被 #137 既有套件真杀。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（全 info）；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（3 LOW/INFO，自评可降级）→ 仲裁（kimi-cn/k3.1-pro）裁定 F1–F4 全 VALID：**F1 假绿必修**（原 test 7 锚点仅约束 guard 位置未约束 guard 前无新建传输——闩卫前 `new WebSocket` 正是守卫生效前拨号，违反卡面"到期后不会重建传输"；收口 test 7 增 guard 前缀四类语句 0 次断言+主构造 guard 后存在性防空转）；**F2 注释失真**（"Single writer of the stop latch" 已不实，改两写入者单向置 true）；**F3 边界注释+T23 承接，本批不改生产**（一次性快照闩只覆盖撤销时刻 session 集合；新 session 出生 ttySocket:null/ttyState:IDLE 故探针 READY 态属人工注入非生产缺陷；loadLog 无闩卫真实可达性由 T23 验证处置）；**F4 T23 承接**（入口无调用点属 T22 明示禁止项；T23 不得以 T22 全绿作接线证据）。窄返工后 delta 双 APPROVE（生产语句零改动：去注释行 diff 为 0）。
- **登记口径与残余**：① F1 断言为纯文本匹配，guard 前注释含 "fetch("/"api(" 会假红（当前 0 命中，message 自解释）；② 撤销后新建 session 的 loadLog/input 路径归属仅在代码注释+本卡承接行，T23 执行者须读 T22 承接；③ pty.js `_inputBuffer`/`termInputBuffer` 双工厂字段漂移由 clear 兜底未统一（既有，范围外）；④ 切片+stub 未证真实浏览器行为（本卡无 UI 变更，未起浏览器）。
- **隐私证据**：三文件 0 命中（仅合成 `?token=stale`/token=null）；无 token/IP/主机名。
- **未验证项**：真实浏览器 4401/SSE 触发与端到端（T23 接线 + T80–T84 沙盒）；多 renderer 并发；T23 接线。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 窄返工后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F4 逐条裁定。

## T23 — 接线 4401 / SSE auth_expired / API 401（2026-12-11）

- **基线/冻结对象**：`a38fdcd`；修改 `internal/ui/static/index.html`（+99/−4：认证分类、onclose 4401 首判、SSE auth_expired、401/429 分叉、loadLog+输入 POST 首行闩卫）+ `testdata/auth_revoke_teardown.test.mjs`（+376→收口微调）+ `testdata/connection_overlay_auth.test.mjs`（+48：harness 注入真实切片入口、latch 锚点 5→7、401/429 判别）。kinds/pty.js、go.mod/go.sum、403/5xx/network 分类、视觉零改动。
- **实现摘要**：TTY onclose 首判 `ev.code===4401` → T22 入口后 return（不进 backoff）；SSE `auth_expired` 监听器先 `es.close()` 再进同一入口（latch setter 观测证明 close 早于入口首行）；API 401 经 showConnectionFailure 唯一分类点复用同一入口；独立 429 仅 `showAuthExpired(true)`（latch+停轮询+限流文案，传输清理实测 0 次）；loadLog 与 legacy 输入 POST 补首行闩卫（#137 遮罩挡点击之上加结构保证，真实可达性分析入注释）；无自动重试/第二登录链接/location.reload 新增。
- **验证命令与结果**（builder/tester/两评审多方独立复跑）：`go test ./internal/ui` 68 RUN 全绿（11s）；`node --test` auth_revoke_teardown **16/16**、connection_overlay_auth **8/8**（各复跑 2 次一致）；六受影响 suite 合跑 156/156；gofmt/vet/build 干净。
- **变异证据**：tester A–E2 7/7 killed + F 恒等对照 24/24 + Z 还原对照；评审2（节点2）M1–M9 全捕获无假绿（M1 4401 判后移、M2 删 es.close、M3 删 401 入口、M4 429 调清理、M5 403 触发清理、M6 删幂等闩、M7/M8 删闩卫、M9 4401 不早退）+ 边界探针 7/7（双 WS 并发 4401 清理恰一次、401→429 清理不重入但文案重贴（基线既有）、429→401 终态正确、SSE onerror×auth_expired 三到达序均无重拨、隐藏 tab/renderer session 均被 disconnect；4401 早退跳过的语句无遗漏清理——connectTimeout/handshakeTimeout 回调被 ttySocket 身份检查+闩卫兜住）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1–F6 OK/INFO）；评审2（opencode-go-openai/minimax-m3.1-flash，**minimax-cn/MiniMax-M3.1-Flash 节点技术失败无输出后链切换**）APPROVE（F1 LOW 锚点真空 + F2/F3 INFO）；仲裁（kimi-cn/k3.1-pro）裁定：F1 VALID（:877 锚点 indexOf -1 假阳性——收口加 includes 守卫，M2 转杀自证第 16 例 FAIL；非套件级假绿，运行时断言本已捕获）；F2 INVALID 驳回（401 后 429 重贴限流文案为基线既有分类行为，PLAN §2.4 明确保留 #137 语义——记入 TASK.md 范围注记作后续独立项）；F3 VALID（删两处死语句+无用途残留变量）。
- **范围注记**：401 后再来 429 会把已撤销标题重贴为"Too many failed attempts"（清理不重入）——基线既有分类行为，PLAN §2.4 保留，属后续独立项。
- **隐私证据**：冻结 diff 无 token/高熵串/路径/邮箱/私网 IP；kinds/pty.js:414 renderer input fallback 经全仓 grep 确认为死码（window.api 未导出）。**环境事故（均已复原并复跑全绿）**：tester 首轮 `GOFLAGS=-mod=mod` 误改 go.mod（x/term indirect→direct）→ git checkout 复原；评审2 首跑同因误改 go.mod → 还原后默认 readonly 重跑结果不变。
- **未验证项**：真实浏览器/真机 4401/auth_expired 端到端与多 backoff 周期观察（T80–T84 沙盒专项）；Go 侧 401/429 响应体；iPadOS Safari EventSource 重连时序；渲染器输入（T24 域）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（opencode-go-openai/minimax-m3.1-flash，节点2 链切换）**APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F3 逐条裁定。

## T19 — cookie expiry 接入主站请求、TTY 与 SSE（2026-12-11）

- **基线/冻结对象**：`088a78a`；修改 `internal/app/auth_lifecycle.go`（AuthContext/terminalReason/AuthRequestContext/AuthTerminalReason/authBindRemoteRequestContext（零 expiry→Register、非零→RegisterExpiring）/authMainLeaseContext/authCloseReason）、`internal/app/app.go`（withAuth cookie 分支携带上下文经 ctx 绑定；TTY closeRevoked 从 ledger 取 reason；SSE 注释）、新增 `internal/app/auth_expiry_test.go`（9 用例，收口后 655 行）。tty_auth_test.go/logstream_auth_test.go/internal/authn 零改动。
- **实现摘要**：cookie-session 请求在 T14 代际之外附加 purpose/audience/expiry（单次 VerifyLease 取 claims，不二次验签）；master-token/空 token 请求 expiry 为空、走普通 Register（T14 原语义）；到期走既有断开路径且不递增 authGen；TTY 4401 文案按 ledger reason 区分 `authentication expired|revoked`（CloseReason 单一写点，闩位置与写上界未动）；SSE 沿用 T21 固定字面量 `event: auth_expired`（不按 reason 区分——PLAN 条款 6 单事件名，原因留服务端 ledger）；19 处 closeRevoked 闩覆盖两原因；到期↔撤销共用幂等 detach/通知/注销（T17 path）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净（vet unreachable 已修）；`go test ./internal/app ./internal/authn` 全绿（app 328+ PASS）；`-race` 两包 ok；`-run TestT19` 9 用例 PASS；`TestTTYWSAuth|TestLogStream` 15 PASS 回归（T20/T21 既有用例零改动）；目标三用例 `-race -count=30` 无 flake。
- **变异证据**：tester A/B/C/D 4/4 killed（expiry 置空、reason 文案混淆、到期递增 authGen、删停表）+ E 恒等；评审2 M1–M6 6/6 killed（expiry 固定 future、reason 取反、删上下文、重复发布、TTY 忽略 reason、hardcode revoked）+ CTRL exit 0 + 边界探针 P1–P5 全 PASS（生产门禁→TTY 到期、恰到期瞬间注册、一撤销一到期互不影响、1s 竞速、SSE 同形）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（全 info）→ delta APPROVE；评审2（opencode-go-openai/minimax-m3.1-flash，**minimax-cn/MiniMax-M3.1-Flash 节点本轮再次技术失败后链切换**）REQUEST_CHANGES → delta **APPROVE**。仲裁（kimi-cn/k3.1-pro）裁定：**F1 VALID 必修**（auth_expiry_test.go 三站点把 RegistryStats().Published/Expired 当通道关闭后的首次同步点——publishExpiry 先 runHooks 后 bump，探针逐行复刻 P7 25/20000、P8 3/6000、P6 2/20000 命中窗口；收口：终局按 reg.Reason()/Expired() 判定、计数带 deadline 等值轮询（非 >=、无固定 sleep）、竞态按最终 reason 分支 wantExpired；生产与 registry 账务零改动，与 T17 C2 先例一致）；**F2 INVALID**（withAuth 直链已覆盖 cookie expiry 传递 :103-151、过期拒绝 :204-230；P1 生产接线探针独立 PASS 且 M5 下转杀，不强补单链测试）。
- **登记口径与残余**：① SSE 帧文本不按 reason 区分（`data: authentication revoked` 固定字面量，expired 时亦同形——PLAN 条款 6 规定单事件名，原因留服务端 ledger/日志）；② 未加 app 侧 fake-timer seam（newWithTiming 保持 unexported；测试用 1s/2s 真短 lease 驱动真实 timer，观测窗 1–2s 非确定性）；③ 空 token gate-off 不验证 lease、上下文为空（既有语义）；④ TTY 到期用例容忍 close 前一次在途普通帧（§2.2 第3条允许）；⑤ 无关既有 flake `TestRuntimeHealthStopJoinsAndIsSticky`（goroutine 计数负载敏感）在 -race 全量首轮出现一次，单独复跑与全量二跑均绿。
- **隐私证据**：diff 无真实 token/密钥/主机名；真实 auth.json mtime/size/sha256 全程未变（评审2 复核）；go.mod/go.sum 零改动。
- **未验证项**：真实浏览器/真机端到端（T80–T84 沙盒）；24h 生产租约跨度（合成 1s/2s 租约替代）；生产时钟跳变下真实 timer 重排（T17 层已覆）；dsh/Portal 代理继承（T32/T45 范围）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（opencode-go-openai/minimax-m3.1-flash，节点2 链切换）REQUEST_CHANGES → 修复后 **APPROVE**（P9 复测 26000 轮假红归零）。仲裁（kimi-cn/k3.1-pro）F1/F2 逐条裁定。

## T25 — cookie-only bootstrap 并移除地址栏 master token（2026-12-11）

- **基线/冻结对象**：`f929999`；修改 `internal/ui/static/index.html`（+121/−26：addressBarUrlWithoutToken/stripAddressBarToken replaceState、删 token 常量与 headers 注入、fetchAPI/loadLog 裸 fetch、WS/SSE 构造删 &token=、3 处过期注释校正、F2 守卫改解码后 key 判定+注释登记）、`internal/ui/static/framework.js`（+26/−：删 document.cookie mw_token 读取与 Bearer 回退，CSRF 保留）+ 新增 `testdata/cookie_only_bootstrap.test.mjs`（13 test 案，收口后含 stripComments/functionBodies/assertCorpus/sliceFunction 与 14 行双向不变量 CASES）+ `cookie_only_bootstrap_test.go`（Go wrapper）。服务端（internal/app 等）、kinds/*.js、视觉零改动。
- **实现摘要**：页面加载即无条件 `stripAddressBarToken()`（401 时 reject 在文档渲染前返回，不会清掉仍需 token 的会话——取舍注释在案）；fetchAPI/loadLog/TTY WS/log SSE 全构造点零 Authorization/零 ?token=（credentials 保持默认 same-origin，lease cookie 自随）；framework.js 不再读 mw_token Cookie/地址栏 token 回退；过期唯一出口 #137 遮罩+token-free `/login?next=`，authExpired 单向、零 cookie 写/零 storage token/零自动续期；非浏览器 API 客户端语义零改（服务端 Authorization/query 继续有效）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑）：`go test ./internal/ui` ok（11.5s）；`node --test` cookie_only_bootstrap **13/13**、testdata 全套 **502/502**（含 #137/auth_revoke_teardown/overlay 无回归）；gofmt/vet/build 干净；assertCorpus 覆盖率门禁 index 55.1%/framework 52.2%（11 守卫函数+锚点全在语料，node --check PARSE-OK，语料落至文件末语句）。
- **变异证据**：tester A/B/C/D/E 组 killed（E 组经切片修复后）；评审2 15 变异全杀（M01 pushState/M02 WS 复加 token/M03 framework Bearer/M04 loadLog headers/M05 URLSearchParams 往返/M09 解闩/M10 SSE 模板串/M13b 正则字面量内活 token 等）+ 恒等对照；收口 D03/D05 双解码变异由 %2574oken/%zzoken CASES 转杀（pre-nit 漏洞真实性已校验）；F2 修复 OLGGUARD 旧守卫变异转杀；评审2 独立 23-key 矩阵+Go 服务端 url.ParseQuery 逐键一致实证（页面既不留服务端认的 token 也不删服务端不认的参数）+17 shipped/R2 探针全 PASS。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE ×2。仲裁（kimi-cn/k3.1-pro）裁定：**F2 VALID 必修**（effect 守卫只认字面 `token` 而 `%74oken=` 被服务端 url.ParseQuery 认作 token 且导航成功会签发新 lease——残留编码 token 使刷新持续自动续期，违背 §5.F.7；§2.5.10 仅保留显式书签申请语义）；**F1 INVALID**（hash fragment 丢弃超出卡面"保留其他 query 参数"——注释登记后续 LOW）；**F3 INVALID**（kinds/dsh_web.js 地址栏 token 回退成死代码+文案过时——交 T24，非本批冻结范围）。
- **环境记录**：tester 首轮 /tmp tmpfs 配额 EDQUOT（同机另一任务 pnpm test:e2e 争用）阻塞 go 门禁——主线程清理本会话全部可再生构建缓存后复测全绿；tester/builder 均未用 -mod=mod。
- **隐私证据**：无真实 token（合成 stale/S3cr3t-prefix 等）；auth.json mtime/size 未变未读内容；diff 无 go.mod/internal/app。
- **未验证项**：真实浏览器地址栏/fragment/cookie 流（T80–T84 沙盒）；T16 服务端种 Cookie 响应头实机；多标签页为静态评估。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE** ×2。仲裁（kimi-cn/k3.1-pro）F1/F2/F3 逐条裁定。

## T24 — opencode/dsh renderer 停止与重认证收尾（2026-12-11）

- **基线/冻结对象**：`74fb707`；修改 `kinds/opencode_web.js`（ready-poll latch 入口+await fetch 后复查+注释）、`kinds/dsh_web.js`（同+latch、删 `_tokenizeIframeSrc` 地址栏 token 死回退、警告文案改"回主站登录并刷新"）、`connection_overlay_auth.test.mjs`（latch 计数 1→2→收口改 >=2 特征化）、`docs/plans/dsh-native-ui/dsh_web.test.mjs`（1 案断言改"永不读取/追加地址栏 token"——dsh_web.js 直接单测，baseline 在新行为下必 FAIL 经 tester 证实）+ 新增 `testdata/web_renderer_auth_latch.test.mjs`（14 案，readFileSync+eval 载入真实 renderer 源）+ `web_renderer_auth_latch_test.go`。index.html/framework.js/iPadOS 冻结资产/62 张 PNG 零改动。
- **实现摘要**：scope poll 已满足（既有 #137 守卫未动）；iframe ready-poll tick 入口首判 authExpired→return 不重排（F1 返工后另在 `await fetch` 后复查——在途响应撤销后整段丢弃，不赋 frame.src）；撤销入口不做 renderer 级 deactivate/cleanup（§5.D.2 不为字面清理重构，靠 tick latch 拦停）；重登录=token-free `/login?next=` 整页导航→新文档重建 state/renderer/iframe。
- **验证命令与结果**（builder/tester/两评审多方独立复跑）：`go test ./internal/ui` ok；`node --test testdata/*.test.mjs` **516/516**；latch 套件 14/14；docs/plans/dsh-native-ui 4/4；gofmt/vet/build 干净；五张设计 PNG 与 74fb707 sha256 逐字节一致（冻结未改）。
- **变异证据**：tester A/B/C/D1/D2 5/5 killed + E 恒等；返工后评审2 独立矩阵 M0 恒等 PASS、M1（闩后重排 tick）2 FAIL（pendingTimers 空队列断言）、M9（只删 await 后复查）8 FAIL（IN FLIGHT 用例承重）、MA（合法加守卫）全绿（F4 放宽生效）、M2–M7 全杀；probe_inflight 独立探针改前两 kind `IFRAME NAVIGATED AFTER LATCH=true`→改后 `src=undefined/false` 反向对照。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1 in-flight LOW 非阻塞）→ delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1 MEDIUM in-flight 拨号+opencode 同源 401 计入按 IP 限流器与 diff 自注冲突）→ delta **APPROVE**。仲裁（kimi-cn/k3.1-pro）裁定：**F1 VALID 必修**（闩后 frame.src 是新 iframe 导航，非 §2.2 第3条"已建连接至多一次在途写"语义，属"到期后新建传输"同 T22 闩卫契约；窄时间窗只降可达性不改契约违约）；**F2/F3/F4 VALID**（循环停止断言、用例改名+在途用例兼作回归、锚点特征化）；**F5/F6 INVALID**（基线 192.168.1.5 占位与 `token=` 子串判定不夹带修）。
- **视觉核对（主线程）**：五张 PNG 与 TASK.md 登记的 sha 完全一致；目视核对 scene-web-ui-expired——父级 #137 遮罩、iframe 内无第二登录框、"New iframe load only after parent re-authentication" 与本批实现一致；本批零 CSS/DOM 层级改动，唯一可见文本为 dsh 警告文案。像素级真机比对留待 T71/T81。
- **范围注记（登记待指令）**：dsh_web.js:465 `"token="` 子串判定既有误判；远程 src 仍由服务端追加 master `?token=`（lease-only iframe src 属 T27/T40）；docs/plans 测试文件的 192.168.1.5 基线占位保留。
- **隐私证据**：新文件无真实 token（PROXYTOKEN/203.0.113.9 占位）；auth.json 未动（size=54/mtime 不变）。
- **未验证项**：真实浏览器/daemon 在途竞态与限流计费实测（T80–T84）；iPadOS 真机回归（冻结基线字节级核对替代）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 返工后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F6 逐条裁定。

## T30 — 沙盒实证 ReverseProxy cancel 与 hijack 行为（2026-12-11）

- **性质**：调研批（主工作区零修改）。沙盒=/tmp/mw-t30-sandbox（stdlib-only go.mod + q1/q2/q3/q4 四个 main.go，GOPROXY=off，不联网）；raw 输出 16 份 + 索引 /tmp/mw-t30-evidence/README.md。Go 版本=1.25.0（go1.25.0 linux/amd64）。
- **四问结论（全部来自真实 TCP 实跑，附 no-cancel 控制组）**：
  - Q1 普通 SSE 流（FlushInterval=-1）：registry cancel→代理同 ms `panic net/http: abort Handler`（无 recover 形态为 unexpected EOF）退出、upstream ctx Done 退出、client EOF；下游 TCP 关闭同样双端退出。
  - Q2 Upgrade downstream（已 hijack）：流式中 cancel→代理 +1ms 退出、client EOF、upstream EOF；控制组（不 cancel）9.5s 无人退出。下游停滞时不退出（并入 Q4）。
  - Q3 Upgrade upstream：raw-TCP 与 net/http Hijack 两形态 cancel→upstream 经 stdlib 关 backConn 引发 EOF 退出；upstream 侧 `r.Context()` 仅在 handler 返回后才 Done（不能依赖它做撤销信号）。
  - **Q4 下游停滞写（SO_RCVBUF 8KiB、256KiB chunk 灌满）+ 仅 cancel→proxy handler 6s 内无退出（卡死）**；`ResponseController.SetWriteDeadline`（穿透既有 headerTrackRW.Unwrap）或捕获 hijacked conn 后 Close→≤100ms 退出。
- **核心结论：需要 hijack 连接捕获（T31 必须产出代码）**——ctx cancel 已能关 upstream 并在 pump 可结束时拆双端，但停滞下游只有"登记 hijacked net.Conn+撤销幂等 Close"或 SetWriteDeadline 能让 handler 返回。
- **方法学证据**：httptest.NewRecorder 下 Upgrade 直接失败（non-Hijacker）、停滞写永不阻塞、inTest 吞 copyResponse panic——**Q2–Q4 禁止用 Recorder，必须真实 TCP listener**（已写入 T32/T42 测试要求）。
- **主集成者核对**：沙盒源码与 16 份输出存在，q1/q2/q4 关键 verdict 行与结论一致（q3 首轮 mode 判断 bug 未触发 cancel，agent 修复后同名覆盖，无效版不作证据）。沙盒 bin 已删（源码+go.mod 保留供 README 复现命令）；在途自有进程 0；主工作区 git status 干净。
- **承接（T32/T42）**：10 场景永久回归测试清单——①普通 SSE+registry cancel 双端退出；②普通 SSE+下游 TCP 关闭；③Upgrade(101)+cancel 双端退出 0 goroutine/FD 残留；④Upgrade+下游关闭；⑤Upgrade+停滞+仅 cancel 断言 N 秒内不返回（记录缺口=T31 存在理由）；⑥停滞+捕获 conn Close ≤100ms；⑦普通 SSE 停滞+SetWriteDeadline 写超时退出；⑧raw-TCP upstream Upgrade cancel→upstream EOF；⑨每个 Upgrade 场景配 no-cancel 控制组；⑩禁用 httptest.NewRecorder。
- **未验证项**：Q2–Q4 未在 HTTPS/真实反代链路复测（T32/T42 永久测试将覆盖真实 mock upstream）；Go 未来版本行为漂移风险（结论绑定 1.25.0）。
- **双评审**：不适用（调研批，按卡面"主集成者核对实际沙盒源码和输出"验证；无生产代码产出）。

## T31 — 认证感知 hijack/ResponseWriter 助手（2026-12-11）

- **基线/冻结对象**：`3241e70`；新增 `internal/authn/http.go`（344 行）与 `internal/authn/http_test.go`（970 行，13 新测试）。registry/lease/app/proxy 零改动；stdlib only。
- **实现摘要**：`RevocableResponseWriter`——`NewRevocableResponseWriter(rw, ctx, revoked)`；能力透传 Header/WriteHeader/Write/Flush（ResponseController）/Hijack（ResponseController，错误透传）/ReadFrom（Unwrap 链查找，无则回落 io.Copy）/Unwrap（SetWriteDeadline 穿透，T30 q4b 实证）；`CloseHijacked()` 幂等（mutex 下取 conn 锁外 Close，至多一次，错误记录不 panic）；竞态双向闭合——撤销先到：capture 时一次性非阻塞读命中→**当场 Close 不起 goroutine**（同步性判据 closeGID==callerGID 钉死）；conn 先到：仅 Hijack 成功后起 1 个 parked watcher（select revoked/ctx.Done，随请求退出），ctx.Done 分支退出前 `revokedNow` 复查再 Close（闭合 select 随机性）；两者之间由已关闭通道必然命中。构造器对 `revoked!=nil && ctx==nil` fail-fast panic（不静默禁用核心安全功能）；`ctx==nil && revoked==nil` 透明包装。集成形状=消费 T14 revoked 通道（`app.AuthRevokeNotify(r)` 形状），不二次 Register（remote gate 已占一条账本条目+hook，二次注册多一套 at-most-once 调和）。不用于 TTY 4401。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/authn` 全绿（94→收口后含 13 个 T31 新测试）；`-race` ok 0 DATA RACE；`-run Revoc -v` 17 RUN（13 新+4 既有）。
- **变异证据**：tester A/C/D killed + E 恒等 → B（撤销先于 hijack 改 armWatcher）暴露同步性判据缺口 → closeGID 补齐后 B 5/5 转杀；评审2 独立矩阵 M1（删 ctx.Done 分支）/M2/M3/M4/M5/M6/M7/M8/M9 全杀 + P1–P8 探针；返工后 P1（撤销与 ctx 同刻）200/200 全关、M1a（删分支）/M1b（删复查）/M3/M4 全转杀（M1b 经收口用例 `TestRevocableWriterRevokeAndCancelSameChannelAlwaysCloses`——sameInstantCtx 同通道 50 轮逐轮 closes==1——首轮即 FAIL）；评审2 反向 M10（ctx 分支无条件 Close）被 NormalCancel 用例杀——"撤销必关/正常取消不关"双向钉住。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1–F4）→ 返工后 REQUEST_CHANGES（M1b 假绿残留：builder 转杀证据来自仓外探针，仓库无护栏）→ 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）裁定：F1 VALID/MEDIUM（两通道同时就绪 select 随机丢撤销=核心承诺实质违约；修法=ctx.Done 分支复查；P2"请求结束后才发生的撤销"不扩成无限 watcher 义务——stdlib 在 ServeHTTP 返回即 cancelCtx，godoc 钉生命周期契约）；F2 VALID（补 cancel 用例，断言 conn 未关+goroutine 回 baseline）；F3 VALID/LOW（二次 Hijack 委托前返回 http.ErrHijacked，不静默覆盖）；F4 VALID/LOW（构造器 fail-fast panic，不换 context.Background）；F5 VALID/INFO（registry_clock_test.go:538 为既有负载 flaky，本批不改不放宽，交付如实登记全包曾 FAIL）。
- **登记口径与残余**：① ctx 生命周期契约（ctx 须活到 hijacked conn 用完）仅 godoc，T32/T42 接入前如需测试钉住须补；② ReadFrom 回落 io.Copy 分支仅 fake 覆盖；③ 每成功 hijack 起 1 parked watcher（随请求退出），T32 的"0 goroutine 残留"按此口径计数；④ TLS/h2 未复测。
- **隐私证据**：两文件无 token/sk-/Bearer/私网 IP/路径（仅 127.0.0.1）；auth.json mtime/size/sha256 全程未变（评审2 复核）。
- **未验证项**：T32/T42 生产接线、TLS/h2 链路、T80–T84 沙盒。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES ×2 → 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F5 逐条裁定。

## T32 — opencode 代理流式与 WS 双端撤销（2026-12-11）

- **基线/冻结对象**：`98b4f01`；修改 `internal/instance/opencode_web/proxy.go`（+106/−1：ProxyAuth/SetAuthBridge 窄桥 atomic.Pointer 同 SetPublishers 形状、revoke→派生 ctx cancel 前传（父 ctx 不动、defer cancel）、Upgrade hijack 路径包 T31 `RevocableResponseWriter`、proxyAuthOf 注释修正）+ `internal/app/app.go`（+32：`opencodeProxyAuth` 桥安装于 registerAPIs 的 `/__opencode/` mount 前一行——卡片允许清单外的集成安装点由主集成者明确扩约；New→newServerWithMint→registerAPIs 唯一生产调用链、无包级 init）+ 新增 `proxy_auth_test.go`（1268 行 12 测试，真实 TCP mock upstream）与 `opencode_auth_bridge_test.go`（356 行 4 测试）。Basic Auth/HTML 注入/scope/Director 行为零改动；绑定所有权：代理未二次 Register/RegisterExpiring（T19 已在 withAuth 完成），桥只透传 purpose/audience/expiry 不决策。
- **T30 十场景对齐**：①②③④⑤⑥⑧⑨⑩ 进仓为永久回归（⑤ 缺口负断言=仅 cancel 后 1.5s 不返回；⑥ 撤销+停滞→handler 5ms 返回 upstream reset；③ goroutines 4→4/fds 8→8 按"每 hijack 1 parked watcher"口径；⑧ raw-TCP upstream EOF；⑨ no-cancel 控制组；⑩ AST 守卫按导入路径+符号名识别 NewRecorder/NewServer，别名/dot-import 走私均被杀）；⑦ 归 T21/T42。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；三包全绿（opencode_web 4s/app 32s/authn 4s）；`-race` 两包 ok 0 DATA RACE；`-run 'Proxy|OpenCode' -v` 21 PASS。
- **变异证据**：tester A–D 4/4 killed（删桥安装/删 cancel 前传/删 wrapper 包装/伪造未绑定 revoked）+ E 恒等；评审2 独立矩阵三轮累计 M1–M9 全杀（含 M3b 停止臂、M6a–f AST 走私、M5/M7 app 包挂死、M8 HTML 跳过、M8b CSP 丢弃、M9 Basic Auth 改变）+ M0 恒等；收口对照：M5/M7 在 app 包由 48–120s httptest blocked+panic 变 3.00s 干净 FAIL。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES ×2 → 二次收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）裁定：R2-01 VALID 阻断（停止臂 `case <-ctx.Done():` 无护栏，M3b 删臂全包绿、独立 E6 暴露 4 goroutine 泄漏——补"绑定请求正常结束从不撤销→回基线"用例）；R2-02 VALID（禁 Recorder 自检改 go/ast 符号名，不无差别禁既有非流式 Recorder 用例）；R2-05 VALID/INFO（流存活断言改 EOF/非超时错误判终止、控制臂跨多 tick 验证新帧）；F-1 VALID/INFO（注释 drift 删除）；R2-03/R2-04 INVALID 驳回（安装顺序注释已表达真实不变量；defer 与 t.Cleanup 执行顺序分析成立）。评审2 delta 轮另报 R2-06/R2-07（本轮测试改动引入：失败路径挂死、HTML 共存用例误删）——builder 二次收口修复，评审2 复核 APPROVE。
- **登记口径与残余**：① dsh/Portal 代理同场景归 T42；② 租约到期端到端已核 registry publishExpiry 与撤销同通道但无端到端用例；③ TLS/h2、真机 101 隧道、撤销×上游主动断开极端交错未实测；④ 既有 flake `TestRuntimeHealthStopJoinsAndIsSticky`（基线）建议单独立项。
- **隐私证据**：无真实 token（合成 upstream-secret/alpha-token）；auth.json sha256/mtime 未变；go.mod/go.sum 零改动。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE ×3；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES ×2 → **APPROVE**。仲裁（kimi-cn/k3.1-pro）R2-01–R2-05+F-1 逐条裁定。

## T33 — opencode 原实例存活与重新认证集成验收（2026-12-11）

- **基线/冻结对象**：`c9877d1`；仅新增 `internal/app/opencode_reauth_test.go`（924 行 3 测试，收口后含 F3 差集判定）。生产代码零改动。
- **实现摘要（测试）**：真实装配链=raw client socket→非 loopback front `http.Server{Handler: srv.withAuth(srv.mux)}`（与生产 app.go:907 包装一致）→`registerAPIs`（T32 bridge mount）→`ProxyHandler`→单条真实 TCP mock upstream。①身份矩阵撤销前后全等（daemonID/PID/上游 host:port/worktree/instance ID/status，L722 全等唯一承重经 A/A2 变异锚定）；②旧 SSE+Upgrade 双端终止（客户端 ended+上游 streams==0+teardown≥6 条）；③旧 token 401(API)/302+Location:/login(浏览器)；④新 token 新 SSE/新 Upgrade 读原 fixture 会话字节全等；⑤上游 Authorization 每一条恒为 `Basic opencode:<实例凭证>`（全量遍历，失败只报长度）；⑥/proc children 差集判定无轮内新增子进程+listener 增量 0+blob 指向唯一；⑦AST 守卫（0 recorder/0 exec·process control/≥2 net.Listen）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app` 全绿；`-race` ok 0 DATA RACE；`-run T33 -v` **3 PASS / 0 SKIP**（非 loopback 门真实生效）；`-count=10 -race` 稳定。
- **变异证据**：tester A–D 4/4 killed（身份值注入→L723 FAIL；proxyAuthOf 恒透明→旧流不终止；上游凭证随客户端 token→长度断言 FAIL；伪造第二 upstream listener→FAIL）+ E 恒等；评审2 独立矩阵 M1–M11 全杀（采样型 Basic Auth 泄漏、撤销不传导、上游保活隧道、teardown 归零、浏览器分支改 401、网关不比对、fixture 字节漂移、身份漂移、/proc 读自身 pid、front 绑 loopback）+ M9 强制 skip=3 SKIP（Skip 路径真实可达不静默 PASS）+ 恒等对照；边界探针 SSE 半读 371B 后仍 EOF、Upgrade 101 即撤 EOF、新旧 token 无并存窗口；F3 收口三变异自证（旧判定+预存子进程=假红复现、新差集+预存=PASS、新差集+轮内新增=FAIL）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（12 变异+边界探针）。仲裁（kimi-cn/k3.1-pro）：维持双 APPROVE、不重开 T32；**F3 随批修**（/proc 绝对零断言改差集——既有合法子进程假红）；**F4 纳入验收记录**（门禁须显式 3 PASS/0 SKIP，CI 改造另登记）；**F1/F2/F5/F6 登记**（矩阵 harness 常量标注、teardown bound 提到 4、AST 自检补本文件 os.StartProcess/syscall.ForkExec 检查不扫全包、SSE 缓冲字节形态永久化时须按规范移入非探针）；**F-01（评审1）驳回**（空 token 与旧 token 在 withAuth 汇合同一 reject，401+302 组合覆盖充分）。
- **登记口径**：PID=测试进程自身（in-process mock upstream），不证明真实 opencode 子进程存活；真实 Agent 任务连续性属 T83；ProxyAuth 三元组纯透传（T27 消费）；front 绑非 loopback 为承重设计（loopback 旁路使 401/302 空转），无可绑地址显式 Skipf。
- **环境记录**：/tmp 配额事件后证据已压缩归档至 本机用户归档目录 `dsh-archives/fix-issue143/`（55 个 tar 包；T16–T33 各批 builder/tester/评审 raw 全部在内；VALIDATION 各节原引 /tmp/mw-tXX-* 路径以归档为准），/tmp 仅留可再生缓存。
- **未验证项**：真实 opencode 子进程与 Agent 任务连续性（T83，T80–T84 沙盒）；生产 1s 轮询器并存窗口；macOS/CI 环境。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F6+F-01 逐条裁定。

## T27 — opencode 代理继承 cookie expiry 并接入连接登记（2026-12-11）

- **基线/冻结对象**：`8898e9c`；修改 `internal/instance/opencode_web/proxy.go`（+20/−2：唯一生产行为变化=Director 内 `authq.StripMyworktreeCookies(req.Header)` 一行+T27 结论注释）+ `proxy_auth_test.go`（+315/−16：lastCookie 抓包、newProxyEnv/newProxyEnvBridge 拆分、3 新测试）。Basic Auth/HTML 注入/scope/实例生命周期/authGen/internal-authn/authq 零触碰。
- **expiry 决策通路结论（零生产 diff，3 测试钉住）**：withAuth bind 对 cookie-session 已走 `RegisterExpiring`（auth_lifecycle.go:554）→registry 真实 timer→`expiryFired`→`detachLocked(ReasonExpired)`→`publishExpiry`→`runHooks`→`notifyRevoked` 关**同一条** `b.revoked` 通道（proxy.go 已消费的 RevokeNotify）——到期即断双端，reason=expired 与 revoked 可辨；master-token 零 expiry 走 plain `Register` 不 arm timer（T32 语义原样）；代理不重复登记（T31 承接①）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；opencode_web+authq 两包全绿；`-race` ok；`-count=20`/`-race -count=5` 新测试稳定；`-run 'Cookie|Expir' -v` 3 PASS。
- **变异证据**：tester A–D 4/4 killed（删剥离调用/只删 mw_token/到期误标 revoked/零 expiry 伪 arm）+ E 恒等；评审2 独立矩阵 M1（拆分丢旧语义）M2（剥离擦 Authorization）M3（固定 sleep）M4（去剥离）M5（去 RevokeNotify 监视）全杀 + M0 恒等 + 边界探针 P1 多 Cookie header/P2 空值与裸 mw_/P3 到期恰在流中（deadline 后 1.571ms 结束）/P4 双连接一到期一撤销（Expired=1/Published=2）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（全 info）；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（F1–F6 info/low 自评不要求返工）。仲裁（kimi-cn/k3.1-pro）：F1/F3/F4 随批（注释"分隔符空白规范化"修正、删 revoke 死字段、readHTTPRoundTrip 恢复 path 前缀）；F2/F5/F6 INVALID 登记（多 header 端到端断言为可选强化——authq 单测+P1 探针已证生产正确；end-deadline 上界不引入防 flaky；hijack 捕获路径判别力边界由 T30 q4b 覆盖）。
- **登记口径**：dsh_web Director 尚未调 StripMyworktreeCookies（dsh 卡/T42 范围）；T30 q4 停滞 gap 既有记录不变（本卡走 T31 capture）。
- **隐私证据**：无真实 token（t27-fake*/upstream-secret 假值）；auth.json mtime/size 未变（tester 记录）。
- **未验证项**：真浏览器 Cookie 流（T80–T84）；dsh 侧 Director（T42）；代理端多 Cookie header 端到端断言（可选强化）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F6 逐条裁定。

## T26 — opencode cookie 到期与原实例恢复集成验收（2026-12-11）

- **基线/冻结对象**：`9aba95d`；仅新增 `internal/app/opencode_expiry_test.go`（返工后 1281 行 3 测试）。生产代码零改动。
- **实现摘要（测试）**：真实装配链（raw socket→非 loopback front http.Server→生产 withAuth cookie 分支 VerifyLease→AuthContext→RegisterExpiring→registry 真实 timer→/__opencode/ T32 bridge→ProxyHandler→真实 TCP mock upstream）；短 lease 由生产 `authn.IssueLease(main, ttl=3s)` 铸出（second 精度→真实 deadline ∈(2s,3s]）；t26Observer 进入 next.ServeHTTP 前 **defer 捕获** AuthTerminalReason（闭合 stdlib `panic(ErrAbortHandler)` 跳过返回后语句的盲区）并带通道 path；同步点=按通道 reason 条数==通道数（test1 /event+/pubsub 各 1、phase A 2/2 revoked、phase B 2/2 expired、全 run revoked==2&&expired==2）；readHeadStatus 在 head 已含 `\r\n\r\n` 时直接解析（快径不入通用流读取）；武装判据=TimersPending+本轮 Expired 覆盖两条，终态两条均 Expired 且 pending=0（TTL 保持 3s）；差集判定沿 T33 F3 修法；authGen 三处持平；AST 守卫（0 recorder/0 process control/≥2 net.Listen）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`-run TestT26 -v` 3 PASS/0 SKIP；整包 ok；`-race` ok 0 DATA RACE；同进程双 T26 门禁形态 `-count=20`（40 次执行）与 `-count=30`（60 次执行）合计 100 次执行 0 失败（修复前 1/50 `reasons=[]`）；测试1 耗时 10.98s→5.05s（F3 快径）。
- **变异证据**：tester A/B/C 3/3 killed（身份矩阵弱化/expired 误标 revoked/恢复读新 fixture）+ 恒等对照；评审2 独立矩阵 M1–M6 全杀（重登录复用过期 lease、到期借 revoked reason、不武装计时器、过期场景误用旧 token、重登录错 audience）+ M5 等价变异体判定；返工后评审2 复杀 M2/M3/M7b（去 head 快径）/M8c（判据退回 pending-only 且期限先触发=第一轮假红原样）/M10（defer 改回调用后捕获=失败签名与首轮一致）+ 探针 P1（纯 SSE reasons 由 [] 转可见）、P2（六连接 6 条 expired 分路可见）、P3/P4。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 返工后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）裁定：F1 VALID/high 必修（交付门禁可复现 flake 1/50 不可接受；defer 捕获+reason 计数同步点）；F2 VALID/medium（reason 证据不得只覆盖 101 端，按通道断言条数）；F3 VALID/low（快径不入通用流读取）；F4 VALID/low（放宽断言而非 TTL 提 5s——避免 +2s 等待且 M3 无计时器仍必败）；F5 INVALID 登记（M5 为测试判据等价变异体非生产缺陷存活）。
- **登记口径**：builder 遗留"/event goroutine 未回落"观察经 tester 裁定为观测假象（recover 探针：到期瞬间 handler 已拆栈 reason=expired；goroutine 11→4；对端完全不读场景 Expired@+2.74s、goroutines 11→4）——返工 F1 defer 捕获闭合后该信号可见；普通 SSE+到期在 cancel 下即退，T30 Q4 停滞缺口仅指 hijack 下游（普通 SSE 停滞+SetWriteDeadline 归 T21/T42）；authn lease second 精度限制如实登记。
- **隐私证据**：凭证全合成（t26-master-token-alpha 等）；auth.json mtime/sha256 全程未变（评审2 两轮复核）；工作树仅 1 untracked。
- **未验证项**：真机/浏览器/真实 opencode 子进程（T80–T84）；auth.json 真实路径复验；100 次执行 0 失败为点估计。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 返工后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F5 逐条裁定。

## T40 — dsh 客户端 token gate 改用共享动态来源（2026-12-11）

- **基线/冻结对象**：`3cb0be2`；修改 `internal/instance/dsh_web/proxy.go`（ClientToken func 桥字段、checkToken 200/401/503 三分支、AuthToken 降级仅 iframe_src）、`internal/app/app.go`（dshClientTokenSource 只读 Snapshot、authRev 提前创建、ProxyStarterFn 快照前注入）+ `proxy_test.go`（5 新测试+诱饵断言+assertRefusalIsTokenFree）+ 新增 `app_dsh_token_gate_test.go` + `app_dsh_test.go`（注释）。iframe_src 行为/bridge/upstreamAuth relay 零改动。
- **实现摘要**：ProxyConfig.ClientToken func 字段（选型优于 T32 包级桥：ProxyConfig 已经 dshProxyConfig→ProxyStarterFn 快照→handler.cfg 流到 handler，加字段即到位，零包级可变全局/零安装顺序约束/多 Server 无 last-wins）；三分支=mismatch/空 present 401、loadOK=false 503（不回退最后成功值）、空 token+RequireToken=true 非 loopback 401（刻意不镜像主站放行，独立测试钉住）；loopback bypass 保留；每请求零文件 I/O（仅 RLock 内存快照）；authRev 提前创建仅内存句柄，poller 仍 Start 时启动，失败经 stopPollerOnErr 回滚（T13 路径不受影响）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；三包全绿；`-race` 三包 0 DATA RACE；`-run 'Token|Gate' -v` 79 RUN 全 PASS。
- **变异证据**：tester A–D 4/4 killed（启动快照回退/空 token 放行/失败回退旧值/无桥回落 AuthToken）+ E 恒等；评审2 独立 10 变异：M3–M6/M8/M9 killed（旧凭证重开/loopback 放宽/无桥回落/503 改 401/桥快照化/空 token 放行），M1/M2/M7/M10 首轮 SURVIVED → 收口后 M1（-race DATA RACE）、M2（503 体 token）、M10（拒绝 Set-Cookie）转杀，M11（桥返 flag 值）/M12（loadOK 取反）另杀；评审1 delta 复核注释准确性。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（R2-F1 Medium→仲裁降 Low 仅注释）→ delta APPROVE。仲裁（kimi-cn/k3.1-pro）：R2-F1 VALID/Low 仅注释（iframe_src 启动快照=TASK 卡明示 T41 承接的计划内中间态，注释改"src 每请求重建但恒含启动快照、重建不愈合、T41 闭环"）；R2-F2 VALID（补并发 Refresh+桥读测试）；R2-F3 VALID（补 401/503 体无凭证+失败无 Set-Cookie 断言）；authn 既有高负载 flake 维持登记。
- **登记口径与残余**：① M7（一次 Snapshot 拆两次取 token/loadOK）SURVIVED=登记残余（现码单次 Snapshot 同取两字段；抓撕裂需桥侧单次性断言或失败加载注入）；② hand-wired Server 无 loader 恒 503（生产 New 必设）；③ Portal 静态 cfg.AuthToken=T50 域；④ 真机+真实 dsh 进程端到端、真实 1s poller 时延（测试用显式 Refresh 模拟）未验证。
- **隐私证据**：真实 token 命中 0；无账户名/绝对路径/主机名；auth.json mtime=1794215493/size=54/sha256=880c617… 前后一致；新增测试拒绝输出只报长度。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE** ×2。仲裁（kimi-cn/k3.1-pro）R2-F1/F2/F3 逐条裁定。

## T41 — dsh iframe_src 使用当前 token 完成重认证闭环（2026-12-11）

- **基线/冻结对象**：`7d0173d`；修改 `internal/app/app.go`（handleInstanceDshInfo iframe_src 改读与 T40 gate 同一个桥 Proxy.ClientToken + 注释同步）+ `app_dsh_test.go`（重写+新增测试+严格 Has 断言+双诱饵 backstop）+ `internal/instance/dsh_web/proxy.go` **+11 行 CheckTokenGate 委托**（T41 卡允许清单外——测试缝：值接收者逐字委派未导出 checkToken，零自身逻辑、零生产调用点；评审1 特批"必要且最小"（跨包测试须导出符号，observeProxyHandler 同模式先例），评审2 评 M13/M14/M15 证缝测试真绑真 gate 且约束缝本身）。bridge/upstreamAuth relay 零改动。
- **实现摘要**：src 与 gate 同源同函数值（RequireToken && loadOK && TrimSpace 非空才附加 `?token=`；空/未知/读失败三形态 src 无 token、gate 401/503，fail-closed 不镜像主站放行）；RequireToken=false 本地/无 gate src 不变；0.0.0.0/:: host 推导、QueryEscape 形状、dsh proxy 首导航验证+独立 origin Cookie+302 去 token 零改动；T40 中间态"重建不愈合"注释缺口关闭。src↔gate 为两次独立非原子读（跨请求轮换窗口靠重载 iframe 恢复，结构性 TOCTOU 注释登记）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；三包全绿；`-race ./internal/app` ok（T41 定向 race 0 DATA RACE）；`-run 'DshInfo|IframeSrc' -v` 6/6 PASS。
- **变异证据**：tester A/D killed → B/C 存活（缺非空 decoy+桥空/读失败 fixture）→ builder 补严格 Has+decoy backstop 后 A/B/C/D 全杀；评审2 独立矩阵 M3–M9/M11/M12 全杀，M1（忽略 loadOK）/M2（退回 cfg）/M10（去 TrimSpace）首轮存活 → 收口后全转杀（失败行先轮换 charlie 建立最后成功值、cfg decoy、空白行）；评审2 round2 另杀 M13（缝恒 200）/M14（生产 checkToken 恒 200）/M15（缝换源）；真启动路径探针证 fixture 顺序与 app.go:573-574 生产顺序功能等价。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE（特批 proxy.go 委托缝）；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（R2-F1–F6）→ 收口后 **APPROVE**（R2-D1 注释措辞+R2-D2 登记移交）。仲裁（kimi-cn/k3.1-pro）：R2-F1/F2/F3/F5+R1-F1 VALID 随批；R2-F4 注释债 app.go 侧随批、proxy.go 一处留 T45；R2-F6 INVALID 登记（192.168.1.5 基线占位）。
- **登记口径**：① R2-D1 注释已修；② CheckTokenGate 缝符号 T45 须删除/改写（见 TASK.md T45 前交接）；③ R2-D2 fixture 捕获顺序无测试钉住（建议 T45 补 `seen.cfg.ClientToken != nil`）；④ TestRuntimeHealthStopJoinsAndIsSticky 既有 goroutine 计数偶发抖动（多批复现，基线用例）建议单独立项。
- **隐私证据**：双诱饵（startup-snapshot-decoy / cfg-authtoken-decoy）零外泄（只报长度/布尔）；真实 auth.json sha256/mtime/size 全程未变。
- **未验证项**：真机浏览器端到端、前端轮询/重载、Portal（T50）/per-daemon lease src（T45）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE → 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）R2-F1–F6+R1-F1 逐条裁定。

## T42 — dsh 普通 ReverseProxy 流式与 WS 双端撤销（2026-12-11）

- **基线/冻结对象**：`748ae11`；修改 `internal/instance/dsh_web/proxy.go`（RemoteBind seam+消费、writer 链、ErrorHandler Unwrap 链）、`internal/app/app.go`（dshClientTokenSource 三元组+dshRemoteBind+安装点——扩约安装点自然延续）+ `proxy_revocation_test.go`（17 测试，harness 用真 authn.Revocation）+ `dsh_remote_bind_test.go`（4 测试）+ 既有测试三元机械适配（签名涟漪，登记无逻辑夹带）。bridge.go/relay/CheckTokenGate 语义/每实例生命周期零触碰。
- **实现摘要**：ProxyConfig.RemoteBind `func(gen uint64) (<-chan struct{}, func())`——gate 认证成功后以**同源 gen** 入账（Register(gen, once 关通道)，拒绝即已闭通道=fail closed）；gate 读与 bind 同一次 Snapshot 的 token+gen（轮换窗口闭合）；writer 链=Revocable→headerTrackRW→w（tracker 在内供 ErrorHandler Unwrap、T31 在外供 Flush/Hijack 捕获）；拒绝 bind 在武装 forwarder/wrapper/上游前非阻塞命中→401 return（defer unregister 保留）；普通 SSE=revoke→派生 ctx cancel→ReverseProxy 停复制；findHeaderTracker 加 seen/self 自环防护。loopback 不入账。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；三包全绿；`-race` 两包 0 DATA RACE；`-run 'Revoc|RemoteBind' -v` 14 PASS（T42 套件 17 测全 PASS）。
- **变异证据**：tester A–D killed（删安装/缓存旧 gen/删 T31 包装）+ F1 复活（包原始 w）killed + E 恒等；评审2 独立探针 A（生产桥+真实中心+真实轮换）首轮 FAIL-OPEN 确定性复现→返工后 A' 陈旧代际 REFUSED+账本 0；MA/MA1/MA2（Register 改回现读 Snapshot）、MD/MD2（删 fail-closed notify）、MF（401 也入账）、MG（删拒绝检查）全转杀；MB/MC/ME 不回退（defer unregister/ErrorHandler/hijack 捕获）；D'/E'（拒绝=401 非 502、撤销恰 101 前→401 零隧道）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1 MEDIUM 承认窗口建议修）→ delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（R2-F1 HIGH fail-OPEN）→ 返工后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）：R2-F1 VALID/HIGH 本批必修（T14 (d) 两次分离读必杀先例+PLAN §2.2.7"authn owns the answer"恰要求传入 gate 同源 gen；T45 是 lease 化不能承接本批 master-token DoD、deferral 未登记不得 defer；app.go 为已扩约安装点自然延续可随批）；R2-F2 VALID（拒绝=401 非 502，重认证语义）；R2-F3 VALID（拒绝路径三测）；R1-F2 VALID/LOW 采纳、R1-F3 由 R2-F2 吸收。
- **登记口径与残余**：① ⑦ 普通 SSE 停滞无 write deadline=如实缺口（不引入主站 15s 语义；hijack 停滞由 T31 capture 兜；普通流式 PARKED copy 按 T30 Q4 仍不闭合，边界已钉）；② R2-D1 自环防护无回归用例（MH 未杀）登记；③ R2-D3 占位风格（192.168.1.9 vs RFC5737）登记；④ TestRuntimeHealthStopJoinsAndIsSticky 与 authn 统计竞态用例=既有 flake 维持登记；⑤ T45 lease 化将重写 seam（本轮过渡态）；⑥ TLS/h2、真机 101 未验证。
- **隐私证据**：无真实 token（alpha/bravo/flag 合成，输出只报长度/代际/计数）；auth.json mtime/size/sha256 前后一致；7 文件敏感串 0 命中。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 返工后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）R2-F1/F2/F3+R1-F2/F3 逐条裁定。

## T43 — dsh muxBridge 每条连接接入撤销（2026-12-12）

- **基线/冻结对象**：`d21ce66`；修改 `internal/instance/dsh_web/bridge.go`（收口后 +89/−21，其中生产改动仅 serveUplink fail-closed select +8/−1：新增 `case <-conn.revoked:` 共用原 close/409 分支）、`proxy.go`（+10/−1 单 hunk 分派点传 revoked——纯消费，RemoteBind 契约/CheckTokenGate 零触碰）+ 新增 `bridge_revocation_test.go`（964 行 9 测试，真 TCP+真 authn.Revocation+lateRevoke seam+waitRev 有界等待+goroutine 栈名计数含非空守卫）。
- **实现摘要**：mwbridge=1 经 proxy.go gate 之内分派，复用 RemoteBind(gen) 同源代际登记（不新增 seam）；channel 原样穿入 serveHTTP→bridgeConn.revoked；撤销=现有幂等 close（关 upstream+downstream）→pump 断→keepAlive/watchDownstream 由 done 唤醒（撤销 case 挂在已存在 watcher 同一 goroutine，无双 watcher）；不写协议帧直接 EOF（shim terminal-teardown 收尾）=既有语义；uplink fail-closed select 双通道（上行请求自己的 revoke + conn.revoked——新代际票不得驱动已撤销会话上行）；nil 双 inert、loopback 不入账。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；两包全绿；`-race` ok 0 DATA RACE；`-run Bridge -v` **23/23 PASS**；`-count=3`/`-race -count=2` 稳定。
- **变异证据**：tester A（删分派点传 revoked）/C（拆唤醒链，keepAlive:7 泄漏钉死）/D（陈旧代际重连 200）killed；B（删 fail-closed）首轮存活→builder 补 lateRevoke 定点用例后转杀；评审2 独立 M1/M2/M4/M5/M7 killed、M3（close 帧写两次）存活→上游逐帧计数后**六处转杀**（:392/:441/:470/:695/:865/:957 close frames=2 want 1）、M8（teardown watcher 不 arm）收口后红在守卫；评审2 独立红绿：R2-F1 修前（去 conn.revoked 分支）定点用例 FAIL、修后 GREEN。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 收口后 **APPROVE**。仲裁（kimi-cn/kimi-cn 参数误传由主线程修正重发，不切换链）裁定：R2-F1 VALID/MEDIUM 必修（新代际票驱动已撤销会话上行=DoD"撤销关闭 upstream"实质缺口；+永久回归，不能只留概率探针）；R2-F2 VALID/LOW（逐帧计数）；R1-F1 VALID/INFO（守卫硬化）；**R2-F3 INVALID**（正式测试已撤销前非空确认 keepAlive、PROBE-B 撤销后 2.4ms 退出证 done 分支已钉；M6 改的是未触发的 15s 写错误分支）；**R2-F4 INVALID**（未复现泄漏/漏断；短暂 upgrade→close 满足 §2.2.7 不漏断，若收紧另立卡）。
- **登记口径与残余**：① hammer 用例 seenCheck 仅 Logf 未断言（红绿由定点归因用例承担）；② 模拟上游 10s read deadline 会断开存活>10s 的 conn（测试形态提示）；③ 概率窗口依赖调度（3/60 vs 0/60 空闲机），永久守卫=定点形态；④ T45 seam 重写过渡态。
- **隐私证据**：无真实 token（bridge-token-N 合成）；IP 仅 127.0.0.1/192.0.2.10；auth.json mtime/size/md5 全程未变（两评审复核）。
- **未验证项**：真机/真浏览器（沙盒内 TCP+WS 全真）；TLS/h2。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）R2-F1/F2/F3/F4+R1-F1 逐条裁定。

## T44 — dsh 原实例存活、listener 保留与重认证集成验收（2026-12-12）

- **基线/冻结对象**：`87a04ba`（AGENTS.md 缓存清理条款已先行单独提交）；仅新增 `internal/app/dsh_reauth_test.go`（收口后 958 行 4 测试）。生产代码零改动。
- **实现摘要（测试）**：真 TCP+真 authn+真 Server 装配链（main front withAuth→handleInstanceDshInfo iframe_src→生产 ProxyStarter per-instance listener→真实导航），生产 seam 复用 T40 ClientToken/T42 RemoteBind；①普通 WS 撤销、②bridge 撤销（同一 seam 两次 bind 的 app 层弱口径，字节级双端 teardown 归 T42/T43 既有测试）、③listener 保留（**经生产 ProxyStarter(&dsh_web.Handle{}) 启动真 per-instance listener**：捕获前 BindHost=bindIP+装 ClientToken/RemoteBind、closeFn 仅 t.Cleanup；真实当前 token 导航→gate 200→302、旧 token 401；生产地址轮换前后逐字节不变；accept 计数只增+listener 上限 3）、身份矩阵 struct 全等（含 running；A1 负向对照证全等断言承重）、动态 src 重认证（轮换后 iframe_src 新 token→gate 200→原 fixture 字节全等；TOCTOU 探针：stale src 401、重载恢复 94B fixture 逐字节）、无第二进程差集（t44NewPIDs+外来子进程反证）、AST 守卫（0 recorder/0 process control/≥2 net.Listen→3）。harness 两处缓冲 bug 修复（BUF1/BUF2 变异证承重）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`go test ./internal/app` ok；`-race TestT44` ok 0 DATA RACE；`-run TestT44 -v` **4 PASS/0 SKIP**；`-count=3` 无 flake。
- **变异证据**：tester C（动态 src 冻结首次读）/D（RemoteBind 断链）killed；A1（矩阵弱化 status）存活=负向对照（证 struct 全等承重）；B（listener 弱化）存活=口径登记（计数器为唯一可观测量+构造性保证）；评审2 独立 10 变异：M3/P1/P2/BUF0-2 killed，M1/M2/M4/M5/P3 首轮存活 → 收口后 **M5a/M5b 由评审2 独立施加转杀**（3/3 红：捕获顺序破坏→503 或 loopback 200）；评审2 边界探针：TOCTOU 重载恢复、并发 revoke/恢复 200×1119/401×1240 零字节错配、多实例互不串扰。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（静态，/tmp 配额限动态复跑由评审2 补）→ delta APPROVE；评审2 首实例（minimax-cn/MiniMax-M3.1-Flash）技术失败无输出→链切换 opencode-go-openai/minimax-m3.1-flash → APPROVE（F1–F6）→ 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）：F1 VALID/MEDIUM 随批修（listener 保留须有生产证据；零值 Handle 可直接调 starter 不推 T45/T46；T46 只写"listener 不变"未规定必经 ProxyStarter）；F2/F3/F4/F5 INVALID 驳回（map 已分通道 select；stale-gen 用例已存在于 dsh_remote_bind_test.go 杀 P3；running 在 identity 内；AGENTS.md 已单独提交）；F6 VALID/INFO 注释。
- **登记口径**：真实 Agent 任务续跑不宣称（T83）；无可绑非 loopback IPv4 环境整体 skip（门禁显式 4 PASS/0 SKIP）；上游 Authorization/targets 死数据未断言（INFO）；生产 listener 绑 LAN 地址为破 loopback 旁路所必需（合成 token+临时端口）。
- **环境记录**：本批经历两次 /tmp 用户配额耗尽（bash 不可用），用户清理+AGENTS.md 新增"测试构建后及时清理可再生构建缓存"条款（87a04ba）后恢复；评审2 首实例技术失败按链切换；证据统一迁 /dev/shm。
- **未验证项**：真实 dsh 进程/真实 Agent 任务（T80–T84）；expiry（T46 域）；TLS/h2。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（opencode-go-openai/minimax-m3.1-flash，节点2 链切换）**APPROVE** ×2。仲裁（kimi-cn/k3.1-pro）F1–F6 逐条裁定。

## T45 — dsh per-daemon lease-only bootstrap（2026-12-12）

- **基线/冻结对象**：`06bc572`；修改 `internal/instance/dsh_web/proxy.go`（gate 重写 checkToken→(status,gen,expiry)、plantDshLeaseCookie（收口后 maxAge<=0→-1 归一）、302 双凭证清理、Director authq 接入、RemoteBind(gen,expiry)、LeaseClock 缝、CheckTokenGate 改写 lease gate 缝、删旧 mw_token 种/认）、`internal/app/app.go`（handleInstanceDshInfo 租约 src+fail-closed、dshBootstrapLease、dshRemoteBind expiry 分支）+ 新增 `proxy_lease_test.go`（8 测试+OBS-1 边界）/`app_dsh_lease_test.go`（3 测试）+ 迁移 6 个既有测试文件到 lease 契约（proxy_test/proxy_revocation_test/bridge_revocation_test/app_dsh_test/dsh_reauth_test/dsh_remote_bind_test）。bridge.go diff=0（expiry 经 RemoteBind 参数+返回 channel 已覆盖）；internal/authn diff=0；upstreamAuth relay 零改动。
- **实现摘要**：主站依据 main lease audience/expiry 铸 dsh purpose mw_lease（IssueLease，URL 零 token；无 main lease/空 token/未知→src 空 fail-closed；loopback src 原样）；dsh gate 只认 dsh purpose+当前 audience（VerifyLease 常量时间+LeaseClock 生产 nil）；验证后种 `mw_dsh_<id>_lease`（HttpOnly/Lax/Secure-on-TLS/Path=/、MaxAge=剩余秒）+尽力清 mw_token+302 双凭证清理（token/mw_lease 均剥）；cookie 会话零 Set-Cookie 零续期（expiry 恒主站签名值）；master-token query 直接 API 保持（POST 到撤销、零 expiry→plain Register、GET/HEAD 302 Location 无凭证不 Set-Cookie）；mw_token cookie 零读取、无 Bearer；Director StripMyworktreeCookies+dsh-auth-* 删除+relay 注入；expiry 经 RemoteBind(gen,expiry)→RegisterExpiring（T19 形状）+重启换 audience 旧 lease 失效。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；三包 **735 PASS / 0 FAIL / 4 SKIP**（既有子进程/build-tag 辅助体）；`-race` 两包 0 DATA RACE；`-run Lease -v` 16 顶层 PASS。
- **变异证据**：tester A–D 4/4 killed（purpose 混用/MaxAge 固定 24h×3/Director 跳剥离/302 保留 query）+ E 恒等；评审2 独立矩阵 M1–M9 全杀（cookie 分支 PurposeMain/新鲜 24h/MaxAge 新鲜/铸造 PurposeMain/忽略时钟/Director 不剥/302 保留 lease/legacy mw_token 复活），M4（登记永不 RegisterExpiring）首轮存活 exit 0 → 收口后转杀（TestDshRemoteBindLeaseExpiryArmsTimerMasterTokenDoesNot 超时红）；评审2 delta 独立复现 M4 killed/OBS-1 红→绿（退回 maxAge<0 → 656 行 cross-second MaxAge=0 会话 cookie FAIL）/F3 红绿（gate 回退比对 cfg.AuthToken → decoy 200 FAIL）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（OBS-1 LOW 非阻塞）→ delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1/F2/F3/F4）→ 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）：F1 VALID/MEDIUM 冻结态完成门未达标（卡面同时要求传 expiry 与验证到期断连；最小修=一条生产 dshRemoteBind 非零 expiry 用例+零 expiry 对照，**不扩成全 T46**——完整 WS/SSE/bridge 到期、恢复及身份矩阵仍归 T46）；F2 INVALID/流程项（PLAN §6 主集成者统一登记先例；提交前必须补台账——已办）；F3/F4/OBS-1 VALID 随批。
- **登记口径**：loopback 未登录主站时远程 src 空=§5.F.5 字面口径（前端停留占位，文档 T60+）；loopback dsh gate 旁路沿 T40/T42；普通 WS/SSE/bridge 到期双端+listener 保留完整集成=T46；src↔gate 非原子轮换窗口结构性登记；F1 新测为计时型断言（真时钟 120ms+3s 等待+400ms 对照，本次 3/3+race+三包过，INFO）。
- **隐私证据**：diff 全量扫 sk-/Bearer/私钥/API key 0 命中；新增长字面量仅 fixture audience 与既有 sekret-dynamic；auth.json mtime 2026-11-09（未读未写）；失败信息只报长度/布尔/状态码。
- **未验证项**：真实浏览器跨 origin、真机/真沙盒短 TTL（T80–T84）、多 daemon 同罐浏览器级互斥（单测覆盖未独立复跑）、src↔gate 轮换窗口。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F4+OBS-1 逐条裁定。

## T46 — dsh cookie 到期与原实例恢复集成验收（2026-12-12）

- **基线/冻结对象**：`fae6cc2`；仅新增 `internal/app/dsh_expiry_test.go`（收口后 1277 行 6 测试）。生产代码零改动。
- **实现摘要（测试）**：真 TCP+真 authn 中心+真 Server+**经生产 ProxyStarter** 起真 per-instance listener（bridge-before-starter 序），LeaseClock=nil 真时钟；沙盒短 main lease 由 `authn.IssueLease` 直铸（§2.5 条款 8 禁生产 TTL 开关——测试直铸合规）→生产链铸短 dsh lease（ttl=mainExpiry−now 逐字继承）；到期时普通 SSE/WS+bridge-shaped 请求双端退出（客户端 socket EOF+上游 leg write 失败+`RegistryStats.Expired` +≥2，各 ≥2 帧先行证真活）；同 listener 重登录（POST /login 换新 main lease→重载 iframe 拿新 dsh lease）恢复原 fixture 字节全等；无自动续期（普通 cookie 导航 0 Set-Cookie；到期旧 lease 与重放 one-shot query 均 401 且 0 Set-Cookie）；无第二进程（/proc children 差集）；authGen 到期/恢复两相均不变；revoked/expired 双相可辨（Expired vs Published 计数+时序+签名拒绝）；身份矩阵 struct 全等（daemonID/PID/instanceID/status/upstream/proxy host:port/worktree）；AST 守卫（0 recorder/0 process control/0 shutdown-delete/≥2 net.Listen）。bodyAfterHead 有 Content-Length 读满即返回（零墙钟代价），无 CL 走读截止（SSE/101 流式语义零改动）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`-run TestT46 -v` **6 PASS/0 SKIP**（连跑 6+4 轮全绿）；`-race` ok 0 DATA RACE；liveness 窗口实测 4.0–4.8s（收口前 79ms–960ms、红率 4/6 → 修后 0/7）。
- **变异证据**：tester A–D 4/4 killed（身份漂移注入/expiry 记账改 revoked/恢复读新字节/401 上 Set-Cookie）+ E 恒等（拥塞 flake 串行复跑绿，登记）；评审2 独立 M1–M5 killed（停摆服务端到期定时器/lease 改发新 24h/门禁接受过期 cookie/上游忽略 write 失败/恢复返回不同字节），M6/M8 弱口径变异存活=弱口径披露证据（仲裁不要求转杀）；评审2 独立插桩：链前开销 4.002s→~15ms、开流租约余量 4.018–4.431s、帧数 98–109（裕度 ~50 倍）、F1 探针复验 bridgeNil=true 一致。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1 证据口径+二轮 F5 HIGH 窗口）→ 两轮收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）：F1 VALID/MEDIUM 如实改写沿 T44 弱口径先例（无须造真 bridge——T44 已接受 app 层弱口径、字节级双端归 T43；登记真 muxBridge 由 T43 承重，T46 不得宣称该覆盖）；F2 VALID/LOW（WS 上界沿 SSE/bridge 同形）；F3 INVALID 登记（计数仅覆盖套件自建 listener 不得单独援引；AST 强化不强制）；F4 INVALID 对 T46（红在既有 T19 SSE 用例、0 DATA RACE、去 T46 亦红——**由主集成者另立独立 flake 跟踪项，不再仅重复登记**）；F5 为评审2 delta 轮新发现（非本轮引入但属交付物缺陷）由 builder 二轮收口。
- **独立 flake 跟踪项（主集成者登记，2026-12-12）**：`TestRuntimeHealthStopJoinsAndIsSticky`（goroutine 计数负载敏感，多批复现）+ authn `TestExpiryAndRevocationRaceNotifyExactlyOnce`（200 轮统计竞态 1/15 级）+ T19/T44 相关 race 用例偶发——合计作为单独立项待用户排期，不在任何交付批的门禁绿里引用。
- **隐私证据**：全程合成 token；auth.json mtime/size/sha256 复验未读未写；新文件无私网 IP/主机名/路径命中（测试日志运行时派生 IP 入报告需脱敏——未入提交）。
- **未验证项**：真机/真沙盒短 TTL（T82 域）；到期瞬间 200→401 边界样点与到期×轮换并发（registry 层覆盖）；TLS/h2。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES ×2 → **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F4+P1/M6 口径逐条裁定。

## T50 — Portal 登录、校验和 Cookie 刷新接入共享 token（2026-12-12）

- **基线/冻结对象**：`bb5a6f5`；修改 `internal/portal/portal.go`（+137/−12：Config.ClientToken 桥、checkAuthStatus 状态矩阵、handleAuth 503/400/401 矩阵+Cookie 动态值、refreshAuthCookie、logAccessBanner 彻底移除 token 行）、`internal/app/app.go`（portalConfig 注入 `ClientToken: dshClientTokenSource(s.authRev)`——扩约安装点；AuthToken RETAINED-UNUSED）、`internal/portal/dashboard.html`（**仲裁一次性窄扩约**：fetchList 503 分支+login 503/401 分流）+ 生成物 `csp_gen.go`（go generate 同步 script hash）、`portal_test.go`（+10 默认桥）、新增 `portal_shared_token_test.go`（8 测试）、`portal_bridge_test.go`（3 测试）。CSRF/logout/滑动参数（T51 域）/路由范围零改动。
- **实现摘要**：三入口（handleAuth/checkAuthStatus/refreshAuthCookie）读 Config.ClientToken（与 T40 dshClientTokenSource 同签名同 authRev——Portal 与 dsh/主站同源同语义）；mismatch 401 常量时间、load 失败 503 不回退 last-good、空 token fail-closed（受保护 401、/api/auth 维持 400 刻意差异、nil 桥 503）；刷新 Cookie 种"刚验证的呈现凭证"非快照（杜绝快照-验证间轮换错配）；横幅按 §4.2.1 owner 裁定彻底移除（零 token 字节+长度不泄露，dashboard URL 保留、指 auth.json）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；portal 80 PASS/0 FAIL、app ok；`-race` portal ok；`-run 'Shared|Portal' -v` 16 PASS；CSP hash 测试通过（go generate 产物与仓库逐字节一致）。
- **变异证据**：tester A–D 4/4 killed（回退快照/刷新回退/空 token 放行/横幅重打）+ E 恒等；评审2 独立 M1/M3a/M3b killed、M2（503 体 leak token）/M4（CSRF verifyAndConsume 删除）/M5（刷新重读桥）SURVIVED → 收口后全转杀；收口自证 M-A~M-F 6 变异转杀（含 dashboard 503 文案破坏）；评审2 delta 独立复杀 M2/M4/M5（杀手=定向用例）+自抽 3 等价变异（删 dashboard 503 分支/挪到 r.json 后/CSP hash 回退——后者被既有 TestCSPHashes_MatchesDashboardHTML 捕获）+恒等对照。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（F1–F5 low/info）→ delta **APPROVE**。仲裁（kimi-cn/k3.1-pro）：F1 VALID 随批+一次性窄扩约（本批新增受保护路由 503 的必要 UI 配套，非泛化前端整改；dashboard.html+csp_gen.go 纳入差量冻结；503 不进 r.json、登录 503≠401 分流——削弱 PLAN §2.1"暂时不知道≠凭证无效"）；F2/F3/F4 VALID 随批（无凭证断言、CSRF 错 body token 用例、刷新不重读桥钉）；F5 INVALID 登记（503 短路在限流前=独立策略，不扩 T50）。
- **登记口径**：dashboard 503 用切片断言（浏览器渲染未验证）；跨进程轮换/双 Server 门户并存=T52；AuthToken 待退役；503 限流顺序=独立策略。
- **隐私证据**：横幅/错误体零 token 字节（PROBE-A 实测）；auth.json mtime/size 未变；全程合成 token（assertToken 只报长度）。
- **未验证项**：真实浏览器渲染、跨进程端到端轮换、双 Server 门户并存（T52）、T51 滑动 lease。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE** ×2。仲裁（kimi-cn/k3.1-pro）F1–F5 逐条裁定（含一次性窄扩约授权）。

## T51 — Portal holder 滑动续期 per-daemon portal lease（2026-12-12）

- **基线/冻结对象**：`b5b5a88`；修改 `internal/portal/portal.go`（LeaseClock 缝生产 nil、issuePortalLease、handleAuth 种 lease、authOutcome 状态矩阵、extractExplicitToken 不读 Cookie、clearPortalCookies）、`portal_test.go`（e2e 改 lease 语义）、`portal_shared_token_test.go`（T50 矩阵重钉+F2 digest helper 23 处）+ 新增 `portal_lease_test.go`（fake clock 8 组）。dashboard.html/csp_gen.go 零改动（T50 冻结）；CSRF/400/401/503 矩阵零改动。
- **实现摘要**：登录只种 `mw_portal_<id>_lease`（MaxAge=剩余秒）+尽力清 mw_token；认证成功经 viaLease→refreshAuthCookie 滑动续 24h；Bearer/query 优先且无状态（200 零 Set-Cookie、/api/*?token= 不建立会话）；无显式凭证只验 portal lease（purpose/audience/expiry，到期秒 401 不复活、拒绝零种除）；extractExplicitToken 不读 Cookie（旧 mw_token 401）；logout 清 mw_token+当前 portal lease（不触 main/dsh/他 daemon、不触发全局撤销）；Open 链接/根页面零凭证消费。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；portal 全包+app 全绿；`-race` ok；fake clock 边界（+12h/+30h 续期链、24h±1s 到期秒）真实生效；扩展门禁 `-run 'Lease|Logout|OpenLink'` 10 PASS。
- **变异证据**：tester A–D 4/4 killed（先续后验/logout 越界清 main-dsh/Bearer 状态化/跨 purpose）+ E 恒等；评审2 独立 9 变异 9/9 CAUGHT（绕 VerifyLease/logout 不清 mw_token/Open 链接带 lease/恢复读 Cookie/登录写回 master/取消滑动/错 audience/到期宽限/续期重读桥）+ 恒等对照；F2 修复后评审2 复验 3 关键变异仍 3/3 CAUGHT（digest 重构未掏空真牙）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（F1–F7）→ delta **APPROVE**（+1 nit :214 段数化）。仲裁（kimi-cn/k3.1-pro）：**F2 VALID 随批**（DoD 8 禁 Cookie 进测试输出，合成不豁免；覆盖所有全值打印不止点名 12 处）；**F1 INVALID/流程硬门**（git add -A+staged 核对 4 文件——已办）；F3 INVALID（空 Bearer 401 为基线既有语义、注释已声明，§2.5.4 兼容语义不变）；F4 INVALID（"认证成功续 24h"契约成立，校验/铸造双时钟读登记）；F5 INVALID（MaxAge 亚秒差与 T16 同公式先例）；F6 INVALID（门禁口径改 'Lease|Logout|OpenLink'）；F7 INVALID（authn 既有 flake 登记）。
- **登记口径**：logout 后未撤销 lease 重放 200（无状态 lease+Portal 无 registry，D2-B 设计边界）；升级后旧 mw_token 401 需重登（§4.3.1 第 5 条已接受）；/api/logout CSRF-only（既有）；双时钟读 µs 窗口；MaxAge 亚秒取整差（T16 同公式）。
- **隐私证据**：cookieDigest helper（沿 T16 t16CookieDigest 同形）覆盖 23+1 处，值/签名零入输出；grep 残留 0；auth.json mtime/size/sha256 未变；master token 未进任何 Cookie。
- **未验证项**：真浏览器/真 daemon E2E、双 daemon 真实同罐（T52 域）；lease 解析 fuzz（authn 域）；实例迁移真机路径。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE** ×2。仲裁（kimi-cn/k3.1-pro）F1–F7 逐条裁定。

## T52 — 多 daemon 与 Portal 会话隔离集成验收（2026-12-12）

- **基线/冻结对象**：`279a801`；仅新增 `internal/app/multi_daemon_test.go`（收口后 1290 行 6 测试）。生产代码零改动。
- **实现摘要（测试）**：同进程真 New()+Start()×2（相同 master token、不同 instance_id=T28）+双生产 ProxyStarter+双 Portal（诚实声明单进程，非伪称多进程）；非 loopback bindIP+Skip 语义；XDG 隔离。①六 Cookie 共存（mw_main/dsh/portal A/B 六名六值、purpose/audience 交叉验证、mw_token Max-Age=0 清除）；②A 到期只断 A（A 新请求+A 既有 keep-alive 均 401；B 新请求 200+B 既有连接继续 200）；③A 重启（Shutdown+重建换 audience）旧 main/dsh/portal lease 三面 401+B 三面不受影响+新登录与 B Cookie 共存；④Portal holder 隔离（跨 daemon portal lease 401、main/dsh lease 开不了 dashboard、Open 链接零 token/lease/handoff、无凭证登录必败、显式登录恢复、logout 只清 mw_token+自身 portal、沙盒 2s lease 自然到期行——T51 滑动重种按名+audience 校验兜底）；⑤22 行 purpose×audience×名称三维矩阵+真代理回源字节归属+到期抽验+set-auth 轮换杀两端旧凭证双恢复；⑥AST 守卫（禁 os/exec·syscall·os/signal+凭证标识禁入 formatter+负向 canary，收口补 t52Master/t52Rotated/t52Decoy/ca/cb 五标识）。F1 收口：进程级端口账本（一次发放永不重发）+Portal 路由探测 25s+失败 Shutdown 重装配（≤2 次）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；`-run TestT52 -v` **6 PASS/0 SKIP**（收口后连跑 4 轮无假红，收口前 1/25 假红≈4%）；`-race ./internal/app` ok 0 DATA RACE；全包 ok。
- **变异证据**：tester A–D 4/4 killed（主门跳 audience 维/共享到期账本/lease 原语删 audience/Portal logout 越界）+ E 恒等（副本缺 git 根伪影如实记录后 git init 复跑绿）；评审2 独立 M1–M5 5/5 killed（重启复用 audience/Open 带 lease/名丢 audience 维/登出越界/VerifyLease 去 expiry）；收口后评审2 复杀 M1–M7 含自加 M6（formatter 直传凭证→守卫 FAIL）/M7（凭证表删 t52Master→canary FAIL）——守卫有牙双向验证；F1 红绿自证（撤去重→RED 54s 路由探测 404→恢复 GREEN）。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE（F1–F8 info/ok）→ delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1–F5）→ 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）：F1 VALID/medium（主端口与 Portal 端口撞号永久冲突，backoff 不能治愈；端口去重+≥25s 等待+超时重启）；F2 VALID（credential 表补全+canary）；F3 VALID（改投 master 真钉旧版 mw_token 不迁移）；F4 VALID（合法 JSON 精确钉 403/401/200 三段对照）；F5 VALID（B 登录失败 Fatal 不静默跳维）；F6–F9 INVALID 登记（href panic 为鲁棒性改进且显红非假绿；无 Origin=sameOriginHost 生产接受形状；矩阵非全笛卡尔；LAN IP 运行时外发前脱敏）。
- **登记口径**：WS 4401/SSE 字节级 teardown 归 T17/T19；真多进程沙盒/浏览器渲染/Portal holder 接管序列/双 daemon 并发登录交错（mw_csrf 非 audience 化共享）=T80–T84/后续域；LeaseClock 生产 nil；LAN IP 运行时输出外发前脱敏。
- **隐私证据**：提交面私网 IP/主机名/账户名/绝对路径/sk-/Bearer/私钥 0 命中（仅 127.0.0.1 两处）；token 全合成；Cookie/lease 值零记录（digest+守卫 canary 双保险）；auth.json mtime/size/sha256 全程未变（夹具 SetPathForTest+XDG）。
- **未验证项**：真多进程沙盒（T80–T84 专项）；浏览器真实渲染；byte 级 4401/SSE 拆连；Portal holder 接管序列；>100 轮长尾 flake。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）F1–F9 逐条裁定。

## T70 — 全部针对性 Go/Node 验证与认证核心 race（2026-12-12）

- **基线/冻结对象**：`9f6a101`（工作树 dirty=0 全程）。验证工程师（studio2207 首节点）串行执行，无生产修改；证据 /tmp/mw-t70-evidence/（00-TARGETED-MATRIX.md 矩阵全文）。
- **矩阵**（GOCACHE=/dev/shm/mw-t70-cache）：①gofmt PLAN §6.2 八目录+全仓加扫=0 行；②go vet authn/authq/app/cli/opencode_web/dsh_web/portal/ui=0；③`go test ./internal/authn ./internal/authq`=152/152 PASS；④`go test -race ./internal/authn ./internal/app`=573 RUN/569 PASS/0 FAIL/4 SKIP、0 DATA RACE；⑤受影响包 app/cli/opencode_web/dsh_web/portal/ui=881 RUN/876 PASS/0 FAIL/5 SKIP；⑥node connection_overlay_auth=8/8；⑦node internal/ui/testdata 全量 25 文件=516/516；⑧node dsh-native-ui=4/4。
- **SKIP 全清单（5 项，全部既有，无可疑；无跳过被计为 PASS）**：app TestRRFixtureChild/TestRuntimeHealthFaultHelper（子进程辅助体 marker env）；app TestTTYMetricsRingFieldsOnSummaryLine/TestTTYMetricsHandshakeLineCarriesWindowFields（既有 -tags ttymetrics build-tag）；opencode_web TestOpencodeUpstreamContract（opt-in OPENCODE_CONTRACT=1+真实 opencode 二进制；contract_test.go 为 2026-08-13 b66f25b 既有，非本计划引入）。
- **flake 处置**：本轮 0 FAIL/0 DATA RACE→无隔离复跑。已知候选 TestRuntimeHealthStopJoinsAndIsSticky、TestExpiryAndRevocationRaceNotifyExactlyOnce 在 race 下真实 RUN+PASS；T12 承接（K7-INFO1）NumGoroutine 类断言所在 poller 用例 race 下全 PASS——未复现、未削弱断言。
- **未执行项**：全仓 go test ./...=PLAN §6.2 留 T85 交付门禁；§6.3 真实 token 沙盒/浏览器=T80+ 专项授权；opencode_web/dsh_web/portal/ui 的 -race 不在 §6.2 点名范围（各批已登记），未重复。
- **验证工程师**：studio2207/Qwen3.8-Flash-Next-oQ4e-mtp；清理 /dev/shm 缓存已自清、自有进程 0。

## T71 — 最终 UI/FigCraft/PNG 与冻结边界一致（2026-12-12）

- **基线/冻结对象**：`19bd02f`（工作树全程 porcelain=0；产品代码/iPadOS 冻结文件零改动）。设计/前端验证工程师（studio2207 首节点）。
- **info 重开检查**：`figcraft-cli info --json --automation-read-root docs/plans/fix-issue143/design --automation-write-root /tmp/mw-t71-export design/auth-revocation.figcraft` exit=0——1 页 Auth revocation、nodes=205、topLevel=5、missingFonts=[]；五画面 ID/尺寸（1400×1800/1440×1020/1600×1220/1440×990/390×1020）与 T04 登记逐字一致。
- **实际 export/render（非 info 替代）**：`figcraft-cli export --format png --scale 1` 五张 + `render` 全页 exit=0；五张 re-export sha256 与 T24 登记清单**逐字节一致**（notes-decisions 7eadcbfc…/scene-terminal-expired 905e5fb3…/scene-web-ui-expired a81e17be…/scene-reauth-resume 02624aa7…/scene-narrow-expired 4d2fd1fc…）⇒ 交付即 HEAD 最终版；源文件 4db321dc…，info/export/render 前后 `git diff --exit-code`=0。
- **设计要点→行为锚点（全表 /tmp/mw-t71-evidence/00-T71-MAPPING.md）**：notes 五态→showAuthExpired/showConnectionLost+connection_overlay_auth 8/8（独立 429 零 teardown）；4401 双 reason→T19 TTY/SSE 用例；per-daemon cookie/audience→T28/T16；固定 24h→T16LeaseIsFixedNotSliding+T45 ProxyDshLeaseCookieExpiresWithMainLease；Portal 滑动→T51 三用例；cookie-only bootstrap→T25 13 案；多 daemon/重启失效→T52；Portal 独立登录→T51/T52；不停实例→T44；terminal 无 Retry/无第二登录框→auth_revoke_teardown 16 案+web_renderer_auth_latch 14 案+createElement(input|form|button)=0；reauth→T44/T26/T46 恢复用例（Agent 续跑不宣称=T83）；narrow→@media coarse 44×44+z-index 9999 冻结由 ui_test 守卫。
- **偏差清单**：零新偏差；唯一注记=既有已批准项（notes 图头 APPROVED BASELINE df33142 为设计签署快照，PLAN §4.1.1/T05 owner 裁定不随提交漂移）。
- **主线程目视抽查**：scene-web-ui-expired（T24 时已核）、scene-reauth-resume（本批核）与实现契约一致。
- **验证工程师**：studio2207/Qwen3.8-Flash-Next-oQ4e-mtp；未启 GUI/--control/浏览器；自有进程 0；证据 /tmp/mw-t71-evidence/+export 产物。

## FLAKE-01 — 既有不稳定用例稳定化（2026-12-13，收口仲裁授权独立卡）

- **基线/冻结对象**：`baab2e2`；仅修改 3 个测试文件（收口后 +220/−29+注释修正）：`internal/app/runtime_health_test.go`、`internal/authn/registry_clock_test.go`、`internal/app/tty_ws_test.go`。生产代码零改动、无新 seam、未回开 T12/T17/T20 生产卡。
- **裁定来源**：收口仲裁（kimi-cn/k3.1-pro，owner 授权"非需求问题直接找仲裁决定"）——三处多批复现既有不稳定用例立即开独立修复卡：①runtime_health 删全进程 NumGoroutine 辅证（负载下 2s 松弛线误红）；②authn 200 轮统计性"双分支必须出现"改日志+两确定性先后子用例（T17 C4 先例）；③TTY responsive peer 删 900ms 墙钟线改工作量活性门。
- **实现摘要**：①确定性断言集：done 由 loop 自身关闭、Stop 等待 join、join 后 started/stopped 均真、sticky+幂等块（Stop 后再 Start 不复活 done/不重装通道，变异复杀@:1016）——无墙钟、无全进程计数；恒真断言（relaunched&&!stillStarted）删除、未证实失败的替换检查按诚实结论删除后由 sticky 正确形态补位。②`TestExpiryAndRevocationRaceBranchByOrder`：expiry→refresh 与 refresh→expiry 两个定序解各自确定性判红；200 轮循环保留 exactly-once/唯一原因/live=0/pending=0/sum==200；分支分布仅日志（50×200 轮实测 4828/5172 无单边）。③TTY：≥9 组 RFC ping/pong+≥9 text ping 工作量门+逐帧 2s 有界读+最终 probe；客户端 Pong 回复与读取解耦（独立回写 goroutine+pingSeen 后 ~readDeadline/3 主动兜底 ticker，不伪造未见 ping 的存活）。
- **验证命令与结果**（builder/tester/两评审多方独立复跑，`-count=1`）：gofmt/vet/build 干净；**全包 `go test -race ./internal/app` 连跑 3 次+3 次全绿**（tester+评审2 各自独立 3 次）；authn 目标 `-race -count=50`（10000 轮 0 单边）、app 两目标 `-race -count=30` 全绿；两包 plain 全绿；3 个历史 flake 候选 `-race -count=20` ok。
- **变异证据**：仲裁指定三负向变异全杀（漏 join 两种形态/双通知双发/忽略 Pong）+builder 追加 7 变异（2 存活=等价或冗余守卫，tester 独立复核成立+反向可达对照证明非灵敏度不足）；评审2 独立 M1a/M1b/M1c/M2/M2b/M3/M4full/M5 全杀（M1c 证 sticky 块非恒真有承重、M2b 证洪频伪造不了存活、M4full 证子用例负断言真牙）；tester 复核 2 存活变异等价结论成立。
- **评审与仲裁处置**：builder 链 studio2207 技术失败→deepseek/deepseek-flash（tester 同）；tester 首轮 FAIL（全包 race 门禁仍红+恒真断言）→builder 修复轮 2/3；评审1（opencode-go/muse-spark-1.3-contributor）APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）APPROVE（F1 LOW 注释证据不实+M3b 变异实证→nit 收口修正为如实口径：定序解由子用例钉、并发 split 仅观测）；F2–F5 INFO 登记（runtime_health 复活形态覆盖窄、tty pins 丢弃分支无害、sum 断言冗余非本次引入、子用例与既有用例重复非缺陷）。
- **登记口径**：并发 split 由断言降为纯观测（产品契约 at-most-once/唯一原因仍逐轮钉死，产品面非假绿）；TTY 窗口仍≈900ms 等价（9×100ms）——真正修误报的是解耦而非阈值；authn 长期分布仅 50 次抽样。
- **隐私证据**：diff 扫 13 类敏感串 0 命中；auth.json mtime/size/sha256 未变。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**（nit 收口经主线程核验）。

## T60–T63 — 当前产品文档同步与事项四/五登记（2026-12-13）

- **基线/范围**：`d93a90369cf4a4a597e3b95ff2fc6d9dcfeb7d72`（派单 HEAD，初始 `git status --porcelain` 为空）。docs 链首节点仅修改 `docs/ARCHITECTURE.md`、`docs/API.md`、`README.md`、`README.zh-CN.md`、`CHANGELOG.md`、`internal/cli/cli.go` 的 `-auth` 帮助/直接注释、`TASK.md` 与 `VALIDATION.md`；未改其他产品代码、设计稿/PNG 或冻结 iPadOS 文件，未执行 git add/commit/push。证据目录 `/tmp/mw-t6063-evidence/`。
- **T60 实现摘要（文档）**：§6 统一动态 `auth.json`、空 token、`-auth` 与 Portal lease；新增 §6.1 代际原始值比较、1s 轮询、在途写上界、ready 前/回放 TTY 写 deadline、SSE 15s 写 deadline、读失败不断旧连接、新会话 503、loopback（含本机反代）、代理双端关闭、进程/listener 保留及重认证；§6.2 记录 per-daemon lease-only Cookie、purpose/audience/名称隔离、固定/滑动寿命、跨 origin 同 audience/expiry、服务端计时、SameSite/Origin、Portal 独立 dashboard 与 Cookie 增长边界。§8/§9 旧 `mw_token`、token iframe 与“不同 origin Cookie 不可达”表述改为实际 Cookie host 共享 + purpose/audience 拒绝模型；Portal 横幅仅指 `auth.json`，不输出 token 值/片段。
- **T61 实现摘要（文档）**：通用认证节与 TTY/SSE/dsh/Portal/login 段登记 4401 `authentication revoked|expired`、SSE `auth_expired`（均健康可写连接 best-effort，停滞可异常断开）、旧凭证/过期/错 purpose/audience 401、配置错误 503、dsh/Portal 空 token fail-closed、无 main lease 无远程 src、一次性 `mw_lease` 同 audience/expiry、cookie/master-token 寿命差异、非导航 API 不 Set-Cookie、显式 token 书签、多标签页、多 daemon、Portal 普通 Open 与独立登录、dsh/Portal master-token API 边界。协议字段/状态码以 T10–T52 各批实现摘要及以上实际代码抽查为准。
- **事项四（收口仲裁边界登记）**：裸 `/api` 维持字面口径。`isPageNavigation` 排除的是 `/api/` 前缀，因此裸 `/api` 在 GET/HEAD 且满足 Sec-Fetch-Mode/Accept 条件时属于 query-token lease bootstrap 的导航分类；这不新增 `/api` 端点、不改变路由，也不使 `/api/...` 可种 Cookie。对应 `TestT16NavigationRulingMatrix/non-api boundary /api` 既有钉死，本批零代码改动。
- **事项五（收口仲裁条款 10 观察）**：显式 `?token=` 书签/历史在 master token 有效时仍向目标 daemon 申请新 lease，包括通过既有 Origin 检查的跨站顶层 GET；`Sec-Fetch-Site` 不充当 allowlist，后续收紧仍为独立观察项，本批不实现。主站 `SameSite=Lax` 与 sameOriginHost Origin 防护不变，跨站 Cookie 认证 POST 仍在状态变更前 403。该保留语义不把 Cookie 到期误写成 master token 失效。
- **T62 实现摘要（文档+帮助）**：中英文 Remote access 同步轮换/Cookie 到期断开远程活跃页面、实例进程/listener 保留与重新登录；主站热加载只读 `auth.json`；显式 `-auth` 不再覆盖客户端 gate，空 token 不开放 dsh/Portal；per-daemon 固定/滑动 lease、地址栏清理、显式书签、多标签页/多 daemon/重启/Portal 独立登录、master-token API 不受 Cookie 到期影响及弱 token 离线 HMAC 猜测风险。CLI 仅帮助字符串和直接注释改为 opencode 上游用途，配置写盘逻辑零改动。
- **T63 实现摘要（文档）**：Unreleased 记录撤销/恢复、TTY/SSE 契约、login 401→503、`-auth` 覆盖移除、空 token fail-closed、D2-B lease-only/到期断连/地址栏清理、dsh/Portal bootstrap、旧 Cookie 与重启重登、显式书签/多标签页/多 daemon、Portal 根页面 query 行为不变而 `/api/*?token=` 不再建立会话、独立 Open/登录边界、Portal 横幅脱敏及登出未覆盖偏差；建议升级重启全部旧 daemon，避免新旧 `mw_token` 种/清混跑反复登录。未写未经统计的测试数量或“所有寿命问题已解决”等宽泛结论。
- **验证命令与结果**：最终工作树上 `gofmt -d internal/cli/cli.go` exit=0（无 diff）；`GOCACHE=/dev/shm/mw-docs-cache TMPDIR=/dev/shm/mw-docs-tmp go build ./...` exit=0（无输出）；同环境 `go test ./internal/cli ./internal/ui -count=1` exit=0（两包均 ok；包含直接 CHANGELOG/UI 守卫）；`git diff --check` exit=0。仓库未发现针对 ARCHITECTURE/API/README 内容的直接 Go 断言，未新增文档测试适配；markdown 无专门 lint，本批人工核对新增标题层级、相邻段落与相对链接。
- **隐私与范围自查**：最终 diff 仅含允许的 8 个文件；扫描 token/lease 全值及片段、私钥、`sk-…`、私网/VPN IP、主机名、本机账户名和用户绝对路径，无真实敏感命中。正则对 `Bearer authentication`、`?token=` 文档占位及本自查行的命中经逐行复核为协议文字/扫描说明，不是凭证；未读取或变更真实 `auth.json`。
- **未验证/流程边界**：本批是文档与帮助同步，不重跑 T10–T52 的行为矩阵，也不把文档一致性核对冒充真实沙盒。真实 token 轮换、5–15s 短 TTL 浏览器、真多进程/浏览器矩阵待 T80–T82；上游运行任务在断链后的连续性由 T83 独立判定；资源与真实 token 基线清理由 T84 复核。T80–T84 未完成前不得据此宣称真实轮换/浏览器验收完成或 T91 收口。
- **自测后清理**：仅使用上述 `/dev/shm` 自建 cache/tmp 与 `/tmp/mw-t6063-evidence/`；测试未启动 daemon、浏览器或长期进程。缓存清理由本批收尾命令复核并删除，证据目录保留。

## 收口参考跑 — 全仓 go test ./... + race（2026-12-13，非 T85）

- **性质**：收口仲裁事项二裁定"FLAKE-01 与文档落位后执行一次全仓普通+race 作为编码收口参考；T85 仍须在沙盒返工及 T84 后对最终代码再跑，沙盒后代码变化使参考结果失效"。
- **基线**：`dc43ad2`（工作树开跑干净、收尾复查干净）。验证工程师链 studio2207 技术失败→deepseek/deepseek-flash。
- **结果**：`go test ./... -count=1` EXIT 0；`go test -race ./... -count=1` EXIT 0；两轮均 22/22 包 ok、RUN=1308/PASS=1303/FAIL=0/SKIP=5、DATA RACE=0；串行执行、无并行重型测试、无隔离复跑触发（0 失败）。
- **SKIP 5 项（预期，同 T70 清单）**：TestRRFixtureChild、TestRuntimeHealthFaultHelper（子进程 helper）、TestTTYMetricsRingFieldsOnSummaryLine、TestTTYMetricsHandshakeLineCarriesWindowFields（-tags ttymetrics）、TestOpencodeUpstreamContract（opt-in 契约探针）。
- **flake 候选表现**：TestRuntimeHealthStopJoinsAndIsSticky ×2 PASS、TestExpiryAndRevocationRaceNotifyExactlyOnce ×2 PASS（FLAKE-01 稳定化生效）、TTY responsive peer 全族两轮全 PASS。
- **证据**：/tmp/mw-ref-evidence/（plain/race 完整日志+exit 码+SUMMARY.md）；/dev/shm 缓存已自清、自有进程 0。
- **口径**：本参考跑不勾选 T85；T85 在沙盒专项（T80–T84，owner 最后处理）之后对最终代码执行。

## T80 — 真实轮换专项授权与沙盒/真实 token 基线（2026-12-13）

- **授权解释（主集成者裁定，经收口仲裁框架）**：沙盒 daemon 以隔离 `XDG_CONFIG_HOME=/tmp/mw-t80-xdg` 运行，其读写的 auth.json 为沙盒副本（cp -p 自真实文件）；轮换只发生在副本上，真实 `~/.config/myworktree/auth.json` 全程零触碰——"真实轮换专项授权"的实质风险（改写生产凭证）不成立。工程师实核成立：非测试 `config.Save` 仅 4 处全在 cli.go（mw config 子命令×3+空 token 隐式生成，后者已被预置副本规避），internal/app 不写 auth.json。
- **基线**：真实 auth.json mtime=2026-11-09 17:11:33.033463762+0800/size=54/mode=600/sha256=880c617…9ae8，首末两次比对完全一致；副本同哈希 0600。
- **资源登记（/tmp/mw-t80-evidence/T80-RESOURCES.md）**：所有者=lead+T80-B1(node2)；worktree=/tmp/mw-t80-sandbox/wt（detached 39327c6）；二进制=/tmp/mw-t80-sandbox/mw；XDG=/tmp/mw-t80-xdg；端口=203.0.113.136:38547（非 loopback，试启动后已释放）；日志=/tmp/mw-t80-sandbox/daemon.log；清理命令=git worktree remove --force + rm -rf（T84 统一执行）。
- **试启动**：1 个 daemon；`/`→302 /login；副本被实用于网关（副本 token→200、错误 token→302、无 token→302）。主站无 /api/csrf-token 路由（该端点在 Portal），以 / 与 /login 为可达证据。
- **短 TTL 入口**：生产无 TTL 开关（MaxLeaseTTL 24h 硬编码、无环境变量）；沙盒 worktree 内加**不提交**入口 `MYWORKTREE_T80_LEASE_TTL`（未设置=24h 行为不变），实际 TTL=10s、实测 Max-Age=10、10s 窗口内 200→12s 后 302 且 master token 不变；patch 归档 t80-sandbox.patch.txt（sha256 797ac426…）。
- **事件 A（token 明文入日志，owner 裁定：不轮换、已知悉）**：builder 首实例误跑 `mw start -h` 直接启动 daemon 读取真实配置根，真实 token 明文进入会话日志与 daemon.log；真实文件与进程 argv 未受影响；daemon.log 已等长占位脱敏、cookie jar/header 证据文件已删除。owner 2026-12-13 裁定不轮换（已知悉风险：轮换会使现有 6 个生产 daemon 会话失效）。
- **事件 B（生产缺陷，owner 裁定：先登记）**：`mw start -listen … -portal-port …` 参数被静默忽略（startCmd 收到含 "start" 的 args，fs.Parse 在首个位置参数处停止），实际绑随机端口；沙盒内一行修复验证根因。登记为独立后续项，不在本计划范围。
- **附带处置**：builder 误建到真实配置根的一条 portal 注册（pid 已死）已删除；生产两条注册完好。
- **T83 待用户提供**：真实 Agent 任务连续性需用户侧提供真实执行中的 opencode/dsh 任务；沙盒只能观测 PID/进程存活，无法判定上游 continue/pause/cancel。
- **验证工程师**：首实例 studio2207 技术失败→deepseek/deepseek-flash；GOCACHE/TMPDIR 已自清、自有进程 0、端口 38547 已释放、生产 daemon（6230/6243 等）未触碰。

## T81 — 沙盒验收主站 TTY/SSE 撤销、读失败与禁止重连（2026-12-13）

- **性质**：真实进程端到端验收（沙盒 XDG 隔离、真实二进制、真实 WS/SSE 客户端 wire 观测）。工程师链 studio2207 技术失败→deepseek/deepseek-flash。证据 /tmp/mw-t81-evidence/（JSONL 逐条含命令/时间线/wire 字面）。
- **资源**：daemon 203.0.113.136:39181、XDG=/tmp/mw-t81-xdg（隔离副本）、MYWORKTREE_T80_LEASE_TTL=10s（注意：该变量为 Go duration，裸数字静默回退 24h——须写 10s，已登记供 T82）、-portal-port 0；daemon pid 309818 保留给 T82。真实 auth.json 前后 size=54/mtime/sha256 完全一致（零触碰；未 set-auth/clear-auth/regen、未传 -auth）。
- **验收结果（7/7 PASS）**：①启动+登录换 lease：mw_main_<id>_lease HttpOnly/Max-Age=10/Lax/Path=/+mw_token Max-Age=0 清除、错 token 401；②TTY WS 撤销：101→ready→轮换副本 token→+371ms close 4401 "authentication revoked"（wire hex 1131…）→socket 关闭、close 后无帧、旧 token/lease 401；③SSE 撤销：+244ms `event: auth_expired`+`data: authentication revoked`→chunked 0 终止、无后续帧；④读失败：chmod 000→新 lease/新 token/POST /login 全 503 "auth config unavailable"、既有 WS+SSE 全程存活继续收帧、恢复 600→恢复服务；⑤自然到期（token 未变）：+9.75s WS 4401 "authentication expired"、SSE auth_expired+0、过期 lease 401 且 Set-Cookie=0（无自动续期）、1.2s 后仍 401、master token API 200；⑥禁止重连：3 个退避周期旧凭证全拒（旧 token 401、撤销 lease 401、WS 升级 302→/login、SSE 401、页面导航 302→/login 且 Set-Cookie=0 无新会话）。
- **口径记录**：WS 升级无 API Accept ⇒ isAPIClient=false ⇒ 拒绝为 302 而非 401（401 只给 API/SSE）——既有契约；认证限流 20/min/IP 后 429 fail-closed（首轮步骤7 因前序拒绝累积触发，重启同 daemon 重置窗口后复跑通过）；T81 事件证据与 T20/T21/T19 的单元/变异证据互证。
- **事件记录**：工程师自身客户端 bug 3 处自行修正（chunked 解析/ORIGIN 导出/go -mod=mod 误改 wt go.mod 已还原、patch sha 复核 797ac426…）。

## F3-REDACT 小卡 — cli.go daemon 启动横幅 token 脱敏（2026-12-13，T82 仲裁事项三，先于沙盒重启）

- **基线/冻结对象**：`0579dfa`；修改 `internal/cli/cli.go`（横幅改 `startupAuthTokenBanner` 函数：固定 "\nRemote access token: <redacted>\n"、空 token 不打印、删 "(source: …)" 静态猜测括注）+ `cli_test.go`（横幅脱敏测试+穷举窗口+全文件 AST 护栏）。裁定不依赖 redact.Text（不能识别任意 master token）。
- **实现摘要**：横幅零 token 值/零片段（固定 <redacted>）；空 token 沿既有不打印；`TestStartupAuthTokenBanner_RedactsToken` 穷举长度 4..N 全部连续窗口+去分隔符整串比对+合成 token/marker 碰撞自检；`TestNoFmtPrintTakesAuthToken` go/ast 全文件护栏（fmt.Print*/Fprint* 实参引用 auth 标识符即红，评审2 实测全文件 36 处调用零误报；startCmd 调用 startupAuthTokenBanner 断言+非空洞防呆）。
- **变异证据**：M5b（调用点回退基线 printf）/M8/M10/M11（marker+片段绕过）/M12（Fprintf）/M14（前8）全转杀；M1/M2/M4/M7 死于 marker 断言（初版）→穷举后全部由窗口断言独立杀死。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（R2-01 调用点假绿 M5b 全绿/R2-02 片段断言被 marker 遮蔽/R2-03 静态猜测括注）→ 仲裁（kimi-cn/k3.1-pro）三条 VALID 随批（护栏形状=AST 限定 startCmd 而非全文件正则（18 处误命中）→ 收口扩展为全文件+Fprint* 零误报；穷举窗口；仅删括注不扩重构）→ 两轮收口后 **APPROVE**（评审2 独立 M5b/M8/M10/M11/M14 复杀+AST 零误报核查）。残余登记：R2B-01 护栏绑标识符名 auth（改名需同步）、M13 下沉打印需数据流另议、:468 show-auth 前4后4/:510 regen-auth 完整值=基线既有另立登记。
- **验证**：gofmt/vet/build 干净；cli 包全绿；三测定向 PASS。builder 链 studio2207 技术失败→deepseek/deepseek-flash。隐私：横幅零 token 字节；auth.json 未读未写。

## F2-DRIVER 小卡 — driver ready 正则适配 opencode v2.4.4（2026-12-13，T82 仲裁事项二）

- **基线/冻结对象**：`5d2653f`；修改 `internal/instance/opencode_web/driver.go`（正则 `^(?:opencode )?server listening on http://([^:\s]+):(\d+)`——前缀可选、host/port 严格、未泛化任意 "listening"；注释改实测字节）+ `driver_test.go`（17 例矩阵：新旧行/ANSI/CRLF/尾空白/负例 bare·vite·myopencode·缺端口·缺 scheme·https）+ 新增 `driver_smoke_test.go`（OPENCODE_SMOKE 门控真实冒烟）。Spawn/env/健康探测/manager.go 零改动。
- **实现摘要**：输出兼容而非版本门控；冒烟=四 XDG 隔离（自检拒真实 HOME，UserHomeDir err 即 Fatal）+真实 Driver→running→host:port 非空→经代理 /api/__smoke_probe__ 404（证 Basic 注入生效）+直连无凭证 401 对照+/proc fd 无真实 HOME 路径；cleanup 兜底（mgr.Stop→/proc 判活→SIGKILL→等回收——M2 超时失败路径不再泄漏进程，复现 2 次修复前后对照 2 残留→0）。
- **变异证据**：评审2 独立 M2（回退旧正则→冒烟 60.22s FAIL+单测 5 正例 FAIL）、M3（泛化→负例 FAIL）、M4（去 ^→prefix_glued FAIL）、M5（宽松 scheme/port→FAIL）全杀；delta 后评审2 复杀 M2 超时 0 残留、Basic 注入失效变异 FAIL（/api 401 want 404）、env -u HOME Fatal。
- **评审与仲裁处置**：评审1（opencode-go/muse-spark-1.3-contributor）APPROVE → delta APPROVE；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（正则+矩阵 APPROVE，仅 smoke 测试 4 处窄返工）→ 仲裁（kimi-cn/k3.1-pro）：F-02/03/04/05 VALID 随批、F-01 流程（add -A）、F-06–10 INVALID 登记（mock 旧形态覆盖增强/上游再变另立/ANSI-CRLF 防御用例/IPv6 既有限制/正向隔离说明）→ 收口后 delta **APPROVE**（四项修复本机实跑验真）。
- **登记口径**：上游 /api/* 语义依赖=大声失败而非静默绿；ready 超时丢 handle 的既有 manager 问题因兜底收敛为不泄漏；IPv6/非回环既有限制；mock 旧形态=覆盖增强待办。
- **隐私**：冒烟进程内一次性假 token；auth.json mtime/size/sha256 未变；真实 HOME opencode 目录零触碰（fd 自检+find -newermt 双证）；评审2 自披露：一次未隔离的 opencode --version 向真实 opencode.log 追加 1 行（仅日志追加）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE** ×2；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES → 收口后 **APPROVE**。

## T82 — 沙盒验收 opencode/dsh 双端撤销/到期及原实例重认证（2026-12-13，三轮完成）

- **性质**：真实进程端到端验收（XDG+DSH_HOME 隔离、真实二进制、真实 WS/SSE/opencode v2.4.4）。工程师 deepseek/deepseek-flash 三轮；证据 /tmp/mw-t82-evidence/（24+ 文件 JSONL）。
- **dsh 侧（全 PASS）**：mw_lease 引导（iframe_src len126 零 master token）→302 种 mw_dsh_<id>_lease（Max-Age=10/HttpOnly/Lax）+mw_token 清除→cookie 导航 200 零 Set-Cookie（不续期）→purpose/audience 隔离矩阵（dsh lease 打主站 401、main lease 打 dsh 代理 401、main lease 打主站 200）→轮换后 /api/remote.mux 101 连接 3.44s 内关闭（含 1s 检测窗；无 cookie 对照 401）→旧 dsh lease 401。
- **opencode 侧**：F2 修复（driver 正则，4c2b6f3）解除阻塞——实例 running（真实 opencode v2.4.4）、?token= 导航 200+<base href>、/api/event SSE 200 经代理、轮换后 SSE +420ms 断开（连接关闭，非 auth_expired 帧——opencode 走 RevokeNotify→cancel）、轮换前 token 再请求 401。
- **到期补验（仲裁要求，解除"14s 存活"疑点）**：新鲜 main lease（cookie-only，无 query/Bearer）→SSE 200 后 **9834ms 断开**（lease deadline 驱动，daemon 日志无 revoked/gen bump——到期不走 authGen，与 T26 opencode_expiry_test 一致）；同 cookie 请求 401 且 Set-Cookie=0；token sameValue、master token 200。**根因更正**：前轮 14s 存活的请求形态未含新鲜 lease/轮次口径差异——本轮按仲裁口径复测即按期断开；前轮结果登记为"到期未通过待归因"已被本轮推翻。
- **重认证两组 PASS**：撤销后与到期后分别重新 POST /login→重载→同实例 ID/PID/host/port/worktree、经代理真实建 session（ses_d913513c…）后两次重登录读取 sameSessionIds=true、opencode 主进程恒 549713 零第二实例（ps 差集）。
- **daemon 重启隔离**：停止后重建——daemonID ab9a453e→0a40d02f、重启前 dsh lease 重放 401、旧代理端口 ECONNREFUSED、旧 PID 退出。
- **语义登记（仲裁裁定）**：F4=正确行为——main-cookie 通道直达 opencode 代理且随 main lease 到期（本轮已证 9834ms）；master-token/query 通道无自然到期（受 authGen 约束，轮换即断）——两通道分开记录，不得概括"opencode 无 lease"；F5=既有产品语义——UI Restart=新实例 ID+restarted_from、daemon 重启不自动拉起先前实例，T82"恢复原实例"仅指存活时重登录重连（同 ID/PID/port/worktree/历史）。
- **沙盒 SOP 缺口与修正**：F1=四 XDG 须齐全（CONFIG/DATA/STATE/CACHE；opencode 子进程曾触碰真实 ~/.local/share/opencode shm/wal——如实登记：元数据变化、主库 mtime 未变、已停实例遏制、业务数据写入未证实）；F6/F7=宿主会话导出的 DSH_HOME 被 daemon 继承传给 dsh 子进程（读写真实 ~/.dsh）——显式覆盖 DSH_HOME=/tmp/… 后 /proc fd 零 $HOME/.dsh、真实 ~/.dsh（.credentials.yaml 2026-10-16）mtime 未变；SOP 固化=四 XDG+DSH_HOME 显式覆盖+子进程 environ/fd 复核。F3 修复核实：daemon 日志 "Remote access token: <redacted>"。
- **事件与资源**：daemon 549547 已停、端口释放（不留保留口径）；真实 auth.json/opencode auth.json/真实 ~/.dsh 全程零触碰（前后 sha/mtime 三组一致）；证据扫描 0 token/0 lease 值。
- **T83 衔接**：真实 Agent 任务连续性需用户侧提供真实执行中的任务（continue/pause/cancel 分别如实记 PASS/FAIL/INCONCLUSIVE，进程存活不能替代）——**待用户提供，未验收**。

## T83 — 上游运行任务断链后连续性（2026-12-13，待用户提供，未验收）

- **口径（收口仲裁）**：真实 Agent 任务的 continue/pause/cancel 连续性须以真实执行中的任务为证；**进程存活不能替代**；无任务则如实记 INCONCLUSIVE/未验收，不得伪称。
- **状态**：**待用户提供真实执行中的 opencode/dsh 任务**——沙盒侧（daemon 39181、轮换/到期/重认证机制）已全部就绪并验收（T81/T82），缺用户侧真实任务接入观察。**未验收登记，T84 不因此受阻**。

## T84 — 清理全部沙盒并复核真实 token 未变（2026-12-13）

- **清理**：`git worktree remove /tmp/mw-t80-sandbox/wt --force` 完成；删除 /tmp/mw-t80-sandbox、/tmp/mw-t80-xdg、/tmp/mw-t81-xdg、/tmp/mw-t81-sandbox、/tmp/mw-t82-{sandbox,dshhome,xdg-data,xdg-state,xdg-cache,cache,tmp}（含沙盒凭证副本与 DSH_HOME 会话）；证据目录 /tmp/mw-t{80,81,82}-evidence/ 保留（台账引用）。
- **端口**：39181/38547/42135/44371 无监听；daemon 549547 已停（T82 轮已停，无"保留"口径）。
- **进程**：无本任务残留（现存 dsh web 13478/28833、opencode serve 41051、另一任务 e2e 550146/550455 均为 owner 既有实例，未触碰）。
- **真实凭证复核**：auth.json 54B/mtime=1794215493/sha256=880c61733153428d ✓（全程未变）；~/.dsh/.credentials.yaml mtime=2026-10-16 ✓；~/.local/share/opencode 数据目录 12:00 后有改动=已登记的 T82 F1 事件（沙盒子进程触碰 shm/wal，已遏制、业务写入未证实）+ owner 常驻 opencode --service（pid 41051，09:34 起）自身正常写入——两者区分登记，后者为 owner 日常运行。
- **执行者**：主集成者（lead）直接执行；主工作树 CLEAN @ 8ea4cbb+本批。

## T83 — 上游运行任务断链后连续性（2026-12-14，owner 亲自观察，PASS）

- **性质**：owner 用真实任务在沙盒实例（203.0.113.136:39183，四 XDG+DSH_HOME 隔离、24h lease、真实二进制含全部修复）上亲历 5 轮 token 轮换断链与重认证恢复。轮换由主集成者在沙盒副本上执行（daemon 1s poller 检测，每轮日志 `gen bump`+`[tty] auth teardown reason=authentication revoked`）。
- **核心判定（PASS）**：5 轮轮换中 owner 的任务进程始终存活（pgrep PID 不变，无一轮报进程死亡）；每轮重登（新 token）+重开同一 worktree 会话均可恢复继续使用；未出现重复实例/第二进程。
- **owner 观察项登记（前端细节，按 AGENTS "新反馈先记录等指令"处理，非本计划生产改动引入的回归，归对应前端卡后续处理）**：
  - OBS-T83-1：TTY 断开后遮罩下 transport 状态徽章仍显示 "websocket live"（未随失效翻转）——间歇性。
  - OBS-T83-2：重登录刷新页面后，首个显示的 TTY 实例 socket 持续失败直至切换实例——间歇性（第 2、5 轮复现，第 4 轮未复现；首个实例正常 live 并刷新）。
  - OBS-T83-3：Resource Monitor 窗口浮于遮罩之上、数据停止刷新但 STATUS 仍显示 running（层级/状态未随认证失效联动）。
  - OBS-T83-4（观察边界）：dsh 会话无法动态观察——沙盒无可用模型凭据，owner 无法驱动 dsh 会话；dsh 侧连续性由 T82 沙盒验收（重认证恢复原会话历史）+T44/T46 单元证据代偿。
- **资源与凭证**：T83 沙盒（worktree/daemon 663902/XDG/DSH_HOME）已全部清理（daemon 停止、端口 39183 释放、worktree 注销、隔离目录删除、凭证副本销毁）；仅 /tmp/mw-t83-evidence/ 保留。真实 auth.json 54B/mtime=1794215493/sha256=880c617… 未变 ✓；~/.dsh/.credentials.yaml 未变 ✓；~/.dsh/sessions 与 ~/.local/share/opencode 数据目录 17:00 后有写入=owner 自有常驻实例（dsh web 13478/28833、opencode serve 41051）的正常运行写入+owner 自身操作，沙盒侧实例为 XDG/DSH_HOME 隔离，精确逐笔归属不声明。
- **结论**：T83 PASS。至此 T80–T84 全部完成（T83 以 owner 亲历方式闭环）。

## T83UI — T83 观察到的三个前端细节缺陷修复（2026-12-14，owner 授权直接处理）

- **基线/冻结对象**：`2c79a3c`；修改 `internal/ui/static/index.html`（三修复+F1 闩卫+注释口径）+ 新增 `internal/ui/testdata/t83_ui_defects.test.mjs`（6 测试）+ `internal/ui/t83_ui_defects_test.go` + 既有 `auth_revoke_teardown.test.mjs`/`connection_overlay_auth.test.mjs` 锚点更新（latch 计数 9→10 补函数名）。kinds/*.js 零改动（T24 latch 冻结不触）；iPadOS 冻结资产零触碰（Resource Monitor 不在冻结范围，builder 核对 IPADOS-UI-COMPATIBILITY.md:5）。
- **根因与修复（双评审确认）**：
  - **OBS-T83-1（已修）**：teardownAllTransportsOnAuthRevoke→disconnectTTY 先摘 ws.onclose 再 close，原"ws closed, retrying..."徽章重绘路径永不跑→徽章停留 "websocket live"。修复：teardown 末尾 updateStatus("disconnected")（绑 state.activeInst）。
  - **OBS-T83-2（本批未修——机理待查，如实登记）**：500ms handshake 兜底窗口<backoff 下界 750–1250ms（TTY_RECONNECT_BASE 1000×0.75），主路径 onclose 接管不可能落进窗口，三条件让位在自动主路径为 no-op（探针：主序/退化序/基线 fallbackDialed 全 true）；owner 场景疑在 5s handshake 路径，本批不追。**保留三条件让位为窄防御语义**（500ms 内已被外部接管时避免重复传输），测试名/头注改为 defensive guard、明写 NOT FIXED/MECHANISM OPEN；无任何"已解决 owner 观察项"表述。
  - **OBS-T83-3（已修）**：Resource Monitor 是 open `<dialog>`（top layer，任何 z-index 都压不过 #connection-overlay:9999）；showAuthExpired 只画遮罩不关 dialog；openModalMonitor/fetchMonitorStats 无闩卫。修复：showAuthExpired 关闭全部 dialog[open]+两函数加 authExpired 闩卫（STATUS 冻结行随对话框关闭消失、轮询拦截）。
- **首轮评审发现并已修（双评审独立同发现 F1）**：新增"关闭全部 dialog"经 modal-monitor close 监听直调无闩卫的 fetchMonitorAlerts→放回一发死凭据 401（探针：基线 0 调用→首版 1 调用，计入 allowAuthAttempt 1/20 限额）。修复：fetchMonitorAlerts 首行闩卫+锚点 9→10+close 派发零请求回归用例（探针红绿：回退 guard 红/修后绿）。
- **变异证据**：builder 自证 5 变异+tester 独立 7 变异（A–D+附加 C2/D2/G）全杀、survived=0；评审2 delta 独立抽验：F1 探针红绿、新用例有牙（撤闩卫 2 FAIL）、闩卫非恒真死卫（改 if(true)→6+ 既有用例 FAIL）、F2 口径核对（四路径无"已修复"表述）。
- **登记口径**：OBS-T83-2 **未修**——机理待查（500ms<750ms 下界；owner 场景疑在 5s handshake 路径），后续卡处理；F3 LOW 残余登记（全量 close 绕过各 dialog 自身清理+prototype close 补丁 10ms 后 focusTerminal 可能抢焦点——清理状态随重登 reload 消失，未证成业务损害）；dialog[open] 全关对无关模态的影响=页面仅 monitor 一处 close 监听+revoke 后恢复即重载（评审2 INFO 判可接受）；latch 计数锚点为函数名级（新 guard 站点须同步）。
- **验证**：gofmt/vet/build 干净；go test ./internal/ui ok；node 全量 **522 pass/0 fail**；t83 套件 6/6。builder 链 studio2207 技术失败→deepseek/deepseek-flash。隐私：auth.json 仅 stat 未读未写；diff 零命中。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）REQUEST_CHANGES（F1）→ 收口后 **APPROVE**；评审2（minimax-cn/MiniMax-M3.1-Flash）REQUEST_CHANGES（F1/F2）→ 收口后 **APPROVE**。仲裁（kimi-cn/k3.1-pro）：F1 VALID 随批、F2 修复声明失实改诚实登记、F3 INVALID 登记、F4–F6 INFO。

## PR166-REWORK — PR #166 owner 评审意见处置（2026-12-14）

- **来源**：owner 以 Comment 形式评审 PR #166（基线 `5863773`），3 条行级意见 + 本地验证记录（`go test ./...` 仅 `TestBuildInjectScriptSingleServer` 因 Node 20 环境在基线 `01350df` 同样失败，不归因本 PR；建议合并前补真实 CI 门禁——属 owner 侧事项，本批不处理）。
- **意见1（authn/revocation.go Refresh 旧读覆盖新状态）= VALID，已修**：主线程代码核对确认锁外 load + `authRefreshForRequest`（auth_lifecycle.go:144）请求路径与 1s 轮询 goroutine 真实并发；仲裁（kimi-cn/k3.1-pro）/tmp replace 受控 loader 复现：`final={isOld:true gen:2} oldHooks=1 newHooks=1`（旧读回滚、gen 双 bump、new 代际连接被误撤销）。修复：`refreshMu sync.Mutex` 串行化 load+apply（含 nil loader/失败结果；panic 经 defer 释放不死锁）；状态锁仍只护内存状态；`publishRevocation` 在两锁外；`Snapshot`/`Register` 不取 refreshMu。红绿：`TestRefreshAppliesInLoadOrder` 旧实现红（"a later Refresh overtook an earlier blocked Refresh"，builder+tester+评审2 三方独立复算一致）/修后绿；`TestRefreshLockLeavesSnapshotAndRegisterFree` 锁边界（阻塞期 Snapshot/Register 有界返回）。旧口径注释同步（poller_test/registry_test/auth_lifecycle_test，评审2 机器校验零非注释行变更，断言未动）。
- **意见2（authq 解析失败残留编码凭证键）= VALID，已修**：`token=visible&to%6ben=encoded-secret&bad=%` 旧实现返回 `to%6ben=encoded-secret&bad=%`，下游解码得 `token=` 泄漏上游（主线程推演 + 仲裁 /tmp 直连真包复现）。修复：`ParseQuery` 失败 fail-closed 返回 `""`（整串丢弃），删 `credentialSegRe`/regexp 回退；成功路径逐字不变（无凭证原样返回保序保编码；有凭证 Values.Encode 双删）。评审2 逐条核对既有 7 例改 `""` 全落 parse 失败路径（真实行为变更，非误改）；dsh bootstrap 先验 lease 后剥离的顺序未破坏（proxy.go:384/901→450-454/508）。
- **意见3（OBS-T83-2 重登恢复缺口）= owner 裁定（2026-12-14）**："仅记录，无法复现，不做处理，以后有明确复现方法了再说"——接受当前合并边界；完成声明已收窄（PR body 已知边界 + CHANGELOG caveat 注明 owner 接受），代码注释保持 NOT FIXED/MECHANISM OPEN 口径不变，不做机理修复。
- **验证**：gofmt/vet 干净；`go test -count=1 -race ./internal/authq ./internal/authn` ok；`go test ./internal/app ./internal/instance/dsh_web ./internal/instance/opencode_web` ok；新增两测试 `-race -count=3` 无 flake；tester 独立反例（4 反例+衍生、去锁副本红复现、锁边界、-race 稳定性）与评审2 直连真包探针全部契约一致；builder 红证据被 tester/评审2 独立复算逐字复现（陈旧产物 `authq-test.log` 不可复现，已按评审2 建议从证据目录删除）。
- **双评审结论**：评审1（opencode-go/muse-spark-1.3-contributor）**APPROVE**（剩余边界：代理集成/全仓未跑、旧码红采信 tester 日志、分号整串丢弃的上游影响面未单评）；评审2（minimax-cn/MiniMax-M3.1-Flash）**APPROVE**（独立探针、假绿/假红排查、注释改写机器校验均通过；移交台账/CHANGELOG 收口由主线程完成即本节）。无 REQUEST_CHANGES，未触发仲裁返工。
- **提交**：两个原子 commit——① authq fail-closed（含 CHANGELOG 条目）；② authn refreshMu 串行化（含 CHANGELOG 条目、OBS-T83-2 完成声明收窄、TASK.md T18 修订、本节）。推送后 hash 以 git log 为准。
- **执行链**：builder 首节点 studio2207/Qwen3.8-Flash-Next-oQ4e-mtp 无适配器注册（本会话 provider 目录已无该 provider）→ deepseek/deepseek-flash；tester deepseek/deepseek-flash；评审1 opencode-go/muse-spark-1.3-contributor；评审2 minimax-cn/MiniMax-M3.1-Flash；仲裁 kimi-cn/k3.1-pro。
- **证据目录**：/tmp/mw-pr166-rework-evidence/（builder 红/绿 raw）、/tmp/mw-pr166-test-evidence/（tester 独立复算）、/tmp/mw-pr166-review2/evidence/（评审2 探针）；评审1 目录按其自述清理可再生缓存。
- **未验证项**：真机端到端（本轮全为单测+副本探针层面）；全仓 `go test ./...` 未在本批重跑（冻结范围外，基线收口跑仍有效）；fail-closed 对含 `;` 的合法 query 的上游影响面未单独评估（评审1 登记的有意代价）。
- **owner 真机验收（2026-12-16，REWORK 后二进制）**：沙盒 daemon（HEAD `8de5cf6` 构建、四 XDG+DSH_HOME 隔离、一次性测试 token、`-portal-port 0`）经局域网地址（203.0.113.136:39190）由 owner 驱动。**5 轮 token 轮换 gen 0→5 全部被 1s 轮询检出**，其中两轮真实撤销已登记远程连接（日志 `revoked=1`/`revoked=2`，撤销扇出命中）；owner 结论："测试好了，没有意见"。过程插曲如实登记：owner 一度以回环地址观察"无 token 直入主界面/轮换不断线"——为既有 **loopback trust 旁路口径**（issue #143 设计行为，非本 PR 引入），owner 自行纠正后按局域网地址复测。日志证据：/tmp/mw-pr166-e2e-evidence/daemon.log（含逐 tick `[authn] authn poll` 行）；沙盒已清（daemon 停止、端口 39190 释放、git worktree 注销、隔离目录与测试 token 销毁）；真实 auth.json 54B/sha256 880c6173… 全程未变 ✓。**本轮未覆盖**：TTY `4401`/遮罩/徽章等 UI 细节未逐项取证（撤销命中由 revoked 计数与 owner 使用体验代偿）；回环旁路口径未复核。

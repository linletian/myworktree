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

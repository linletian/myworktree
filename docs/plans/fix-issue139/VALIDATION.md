# Issue #139 实施验证账本

> **计划**：[PLAN.md](PLAN.md) / [TASK.md](TASK.md)<br>
> **实施基线**：`bdf72d2`（`fix/fix-issue139`，2026-12-17）<br>
> **账本建立**：2026-12-17，主集成者<br>
> **证据目录**：仓库根 `.task-issue139-evidence/`（git-ignored，本地保留；本文件只记录脱敏摘要、路径与结论，不收录 token、lease、真实本机路径、主机名或账户名）<br>
> **状态图例**：`NOT_STARTED` / `IN_PROGRESS` / `PASS` / `FAIL` / `BLOCKED`

## 0. 启动门禁与授权记录

- **DSH 兼容性**：`dsh --version` = `0.2.2-rc.2`；当前会话为异步激活模式（`subagent` 无 `run_in_background`，调用立即返回 name，结果由完成通知送回）。核心工具 `read/write/edit/glob/grep/bash`、`todo_write`、`get_goal/create_goal/update_goal`、`list_subagent_models`、`subagent`（显式 provider/model）、`list_agents`、`send_message`、`interrupt_agent`、`job_list/job_output/job_kill`、`ask_user_question` 均在当前工具表中可用。
- **首个真实只读探针**：`docs-probe`（`kimi-cn/k3.1-pro`，only-read）于 2026-12-17 完成；启动确认、完成通知唤醒与最终结果均正常，未写任何文件。**判定：PASS（异步模式）**。双评审并行启动/双通知行为待首次真实双评审轮验证。
- **DSH 降级项**：无；`interrupt_agent` 可用。
- **owner 授权（2026-12-17 本会话）**：
  - D1 §4.1 九项默认决策：**全部 APPROVE**（原文、无修改），签署记录见 PLAN §4.1.1。
  - 本地原子提交：**授权**（每批双评审 APPROVE、证据齐备后按 PLAN §8；不 push、不建 MR）。
  - T51–T54 真实沙盒与真实浏览器验收：**授权**（独立 worktree、两个测试 daemon、临时配置根，不碰生产配置/端口/token）。
  - T04 Portal 四张 PNG 设计批准：**待完成**（当前未批准，`dashboard.html` 不得修改）。
- **基线状态**：`bdf72d2` 上 `git status` 为空；主工作区当前仅有计划/任务/.gitignore 文本修改（本批将随计划与设计提交）。
- **已运行基线测试**：`go test ./internal/config/ ./internal/authn/ ./internal/cli/` 全部通过（2026-12-17，基线 `bdf72d2`；日志见 `.task-issue139-evidence/` 或主线程命令记录）。
- **例行进展汇报**：`last_progress_report_at=2026-12-17T18:20:46+09:00`。

## 1. 任务状态总览

| 任务 | 状态 | 实际路由 | 证据摘要 |
| --- | --- | --- | --- |
| T01 D1 签署 | PASS | owner + 主集成者 | PLAN §4.1.1；owner 全部 APPROVE |
| T02 Portal 设计源 | PASS | docs/design `kimi-cn/k3.1-pro`；独立 worktree 完成后由主线程合并 | `docs/plans/fix-issue139/design/portal-process-scope.figcraft`（25,649 B，sha256 `e94cfd91…a84e`）；见 §2 |
| T03 重开并导出四张 PNG | PASS | docs/design `kimi-cn/k3.1-pro`；主线程独立 info 复核 | 四张 PNG 实际导出；`info` 1 页/4 画面/missingFonts=[]；见 §2 |
| T04 仲裁审批设计 | PASS | arbiter `kimi-cn/k3.1-pro`（owner 委托） | **APPROVE**；T04-01 证据隐私阻塞已关闭；正式档 `ui/portal-process-scope/`；T21 门禁开启 |
| T10 每进程 token store | PASS（lead 复核；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | `.task-issue139-evidence/t10/`；`go test ./internal/config/` 31 PASS；见 §3 |
| T11 绑定实例的 authn loader | PASS（lead 复核；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | `.task-issue139-evidence/t11/`；`go test ./internal/authn/` 101 PASS；见 §3 |
| T12 daemon 认证接线与凭据分离 | IN_PROGRESS | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | T12a 进行中；T12b 待做 |
| T13 空 token 与读失败 gate 语义 | NOT_STARTED | builder | — |
| T14 config 命令实例寻址 | NOT_STARTED | builder | — |
| T15 `mw start` 参数分派 | NOT_STARTED | builder | — |
| T20 Portal typed DTO | NOT_STARTED | builder | — |
| T21 Portal 页面与安全 Open | NOT_STARTED | builder | 依赖 T04；含 `csp_gen.go` 重生成 |
| T22 holder 迁移/logout/Cookie 边界 | NOT_STARTED | builder/test | — |
| T30 双 daemon token/轮换/Cookie 矩阵 | NOT_STARTED | tester | — |
| T31 生命周期/Shutdown/重启矩阵 | NOT_STARTED | tester | — |
| T32 Portal 泄漏与入口安全专项 | NOT_STARTED | tester + reviewer | — |
| T40 PRD 契约与验收同步 | NOT_STARTED | docs | 三段文档随行为分批；T40–T42 最终一致性 |
| T41 ARCHITECTURE 与 API 同步 | NOT_STARTED | docs | 同上 |
| T42 README/AGENTS/CHANGELOG/注释同步 | NOT_STARTED | docs + 主集成者 | 同上 |
| T50 针对性测试、race 与设计对照 | NOT_STARTED | tester + 主集成者 | — |
| T51 授权与双 daemon 沙盒 | NOT_STARTED | 主集成者 | 授权已取得；待 T50 |
| T52 真实浏览器验收 | NOT_STARTED | 主集成者 + 浏览器操作者 | 待 T51 |
| T53 沙盒轮换/清空隔离 | NOT_STARTED | 主集成者 | 待 T52 |
| T54 沙盒清理与基线复核 | NOT_STARTED | 主集成者 | 待 T52/T53 |
| T60 最终全仓门禁 | NOT_STARTED | 主集成者 | — |
| T61 隐私与原子性检查 | NOT_STARTED | 主集成者 | — |
| T62 DoD 最终评审 | NOT_STARTED | owner + 主集成者 | — |

## 2. 设计门禁（T02–T04）

### T02/T03 — 设计源与四张 PNG（PASS）
- **执行方式**：设计 agent（docs 路由 `kimi-cn/k3.1-pro`）在独立 detached worktree `fix-fix-issue139-design`（基线 bdf72d2）制作；主线程核对后串行合并入主工作区，worktree 已移除（仅含已复制的 `docs/plans/fix-issue139/design/` 未跟踪文件，无 tracked diff）。
- **交付文件与尺寸/sha256**：
  - `portal-process-scope.figcraft` 25,649 B, `e94cfd918ff3167c08aae910821d5dfd9ddfcad6ba1836fa81d254fb5f3da84e`
  - `notes-decisions.png` 1400×1580, 179,879 B, `9cb010c6791846fda86156c593269f0f6651e2c7785e3ba11546789430056180`
  - `scene-holder-self-and-external.png` 1440×1080, 90,511 B, `b9ed7232b08b72e9988fa1f10d8ee3209db2b384b257a7179a26ec6192d771ed`
  - `scene-external-open.png` 1600×1120, 112,429 B, `69ef8b4a76e45744e3aa46ac9168b613ffe7041b7ba88e698ba9c462319141ac`
  - `scene-narrow-external.png` 390×844, 37,944 B, `b6d391d8011daec04a08e1294d1133b566979d675601c5303d743beb3e7f7bf1`
- **导出与重开**：设计 agent 以 headless `run --strict` 落源（首轮参数格式错误已回滚，二轮成功）、最终文案修正后重导 `scene-external-open.png`；`export --format png --scale 1` 退出 0；`info --json --no-system-fonts` 退出 0（1 页、nodes=197、topLevel=4、四画面名称/尺寸匹配、missingFonts=[]）。主线程独立重跑 `info` 退出 0，结果一致；源与 PNG sha256 与设计报告一致。
- **视觉抽查**：主线程 `read_image` 逐张查看；画面覆盖 self 完整行/external 最小行、独立认证说明、普通 Open、holder 自属关系、窄屏卡片；仅发现 "A ordinary" 语法问题，已修正为 "An ordinary" 并重导。
- **隐私**：源文本与 PNG 无真实 token/lease/Bearer/密钥、本机账户/路径、真实主机名/私网 IP、真实项目名；仅 acme-api/billing-web、43120/43121、/srv/worktrees/demo、203.0.113.10（RFC 5737）。设计 agent 报告与主线程扫描均零命中。
- **证据**：`.task-issue139-evidence/design/`（run 日志、info JSON、PNG 校验、sha256、隐私扫描、lead-info.json）。

### T04 — 设计审批（PASS，仲裁 APPROVE）
- owner 于 2026-12-17 指示：设计交仲裁审通过即可，正式档放 `ui/` 下；主线程已把 T04 委托与 `ui/portal-process-scope/` 落盘要求同步到 PLAN §4.2/TASK T04。
- **仲裁结论**：`t04-arbiter`（`kimi-cn/k3.1-pro`）逐张 `read_image` 审核四张 PNG + 源文件，结论 **APPROVE**：notes-decisions 覆盖 token/legacy/字段白名单/fail-closed/Open/实例保留/portal-port 0；桌面场景覆盖 self 九字段/external 三字段服务端省略/同 repo 仍 external/安全 Open；external-open 覆盖无凭据固定 `/` URL、当前页 host、安全 rel/referrer、B 独立授权及 Portal 不代签；窄屏覆盖名称/固定占位/独立认证/Open 且无第二登录框；`info` 1 页/topLevel=4/missingFonts=[]；无真实凭据/主机/私网 IP/账户路径/issue143 残留。
- **唯一阻塞与关闭（T04-01）**：初次审核发现 `.task-issue139-evidence/design/commands.txt` 含本机绝对路径/账户名/项目目录名；主线程将 commands.txt 路径脱敏为 `<repo>`/`<design-worktree>`/`${HOME}` 并全量重扫（19 个文本证据 + figcraft 文本，home path/account/workspace/project/token-like 均 0 命中），结果补记 `t03-structure-privacy.log`；五个设计交付物 hash 未变。仲裁复审后关闭 T04-01 并给 APPROVE。
- **正式档**：`ui/portal-process-scope/`（`.figcraft` + 4 PNG，hash 与 `docs/plans/fix-issue139/design/` 一致）；`ui/README.md` 已登记；`docs/plans/fix-issue139/design/` 保留为计划/评审记录。T21 门禁开启（仍受 T20 依赖约束；仲裁/主线程未在通过前修改 `dashboard.html`）。
- **证据**：`.task-issue139-evidence/design/`（含 lead-info.json、去敏 commands.txt、privacy 重扫）；`.task-issue139-evidence/t04/` 可留空（仲裁未写文件）。

## 3. 每进程 token、CLI 与 Portal 行为（T10–T22）

### T10 — 每进程 token store（PASS，待批测试）
- **实际修改**：新增 `internal/config/process_auth.go`（373 行）与 `internal/config/process_auth_test.go`（23 个新测试）。未改 `global.go`。
- **API**：`ValidateDaemonID` / `ProcessAuthPath` / `LoadProcessAuth` / `SaveProcessAuth` / `DeleteProcessAuth`；测试接缝 `SetProcessAuthConfigDirForTest`。
- **实现要点**：`^[0-9a-f]{64}$`；`<UserConfigDir>/myworktree/auth/<id>.json`；Load 只读且缺失/损坏/权限过宽/符号链接/非普通文件均报错；Save 建 0700 目录、收紧已存在过宽目录、唯一 O_EXCL 0600 临时文件、原子 rename、最终校验；Delete 仅自身文件；全部静态 sentinel 错误不回显 ID/token/路径/账户名。空 token 写合法 JSON 保留文件；缺失在 Load 是错误、Delete 幂等。
- **验证**：`gofmt -l internal/config` 空输出；`go test -count=1 ./internal/config/` 退出 0（31 PASS/0 FAIL）；builder 另跑 `go vet` 与 `-race` 退出 0。lead 复跑 `go test -count=1 ./internal/config/` 退出 0。证据：`.task-issue139-evidence/t10/RUNLOG.md` 及 raw 日志。
- **未验证/边界**：批次级独立 tester 尚未跑；T11/T12 接线未验证。测试首轮曾因测试自身清理 0500 目录失败 1 次，已修为 `t.Cleanup`，非实现缺陷。
- **范围外观察**：未校验 `auth/` 之上祖先链的符号链接（PLAN §2.1 只要求 `auth/` 目录 Lstat 与文件类型检查）；如需加强另立任务。

### T11 — 绑定实例的 authn loader（PASS，待批测试）
- **实际修改**：新增 `internal/authn/process_loader.go`、`process_loader_test.go`；`internal/authn/revocation.go` 删除 `ConfigLoader`/`authTokenFromConfig` 及旧注释；`revocation_test.go` 删除仅针对旧全局 loader 的测试，代际/撤销测试保留。
- **API**：`ProcessConfigLoader(daemonID string) Loader`，仅调用 `config.LoadProcessAuth(daemonID)`，原样返回 token/错误，无缓存、无写入、无回退、无 watcher。
- **验证**：`gofmt -l internal/authn` 空输出；`go test -count=1 ./internal/authn/` 退出 0（top-level 101 PASS/0 FAIL）；builder 另跑 `-race` 退出 0；lead 复跑 `go test -count=1 ./internal/authn/` 退出 0。证据：`.task-issue139-evidence/t11/`。
- **预期临时状态**：app 仍引用已删除的 `authn.ConfigLoader`，T12a 负责修复；`poller.go:325` 旧注释由 T12a 顺手更新。独立 tester 待批次级执行。



## 4. 集成回归与安全专项（T30–T32）

- 待登记：A/B token 与 legacy 文件、轮换/清空/缺失/损坏/重启、Shutdown、Portal 字段白名单与 no-store 矩阵。

## 5. 文档与最终一致性（T40–T42 / T50）

- 待登记：PRD/ARCHITECTURE/API/README/AGENTS/CHANGELOG 改动清单与逐项对照。

## 6. 真实沙盒与浏览器验收（T51–T54）

- 待登记：owner 授权（已取得）、沙盒 worktree/二进制/端口/配置根/日志/清理命令、生产 `auth.json` 基线、A/B 登录/Open/轮换/清空结果、清理复核。

## 7. 最终门禁与交付（T60–T62）

- 待登记：`go test ./...`、`go build ./...`、隐私扫描、提交清单、进程/端口/缓存清理、未验证项。

## 8. 保留的 FAIL / BLOCKED / 未验证项

- 当前无。

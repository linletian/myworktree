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
- **基线状态**：`bdf72d2` 上 `git status` 为空；计划/设计批已提交为 `e2ff8f4`（`docs(issue139): sign D1 and approve Portal process-scope design`，含 PLAN/TASK/VALIDATION、设计源与四张 PNG、`ui/portal-process-scope/` 正式档、`ui/README.md`、`.gitignore` 证据规则）。T10–T12 代码尚未提交。
- **已运行基线测试**：`go test ./internal/config/ ./internal/authn/ ./internal/cli/` 全部通过（2026-12-17，基线 `bdf72d2`；日志见 `.task-issue139-evidence/` 或主线程命令记录）。
- **基线预存在失败（已归因，非 T12a 回归）**：T12a 首轮 app 套件报 `TestT26OpenCodeCookieExpiryEndsStreamsThenReloginRestoresOriginalFixture` 与 `TestT33OpenCodeOriginalInstanceSurvivesReauth`。主线程在干净 `bdf72d2` worktree 单跑 T33 复现失败（exit 1）；T12a 用临时 stash 在未改动代码上复现同两失败。原因：issue159（`cc3a11b`）已将 opencode ProxyHandler 的 worktree 传递从 `?directory=` 查询改为 `x-opencode-directory` 请求头，T26/T33 的 in-process mock/断言仍查旧查询。处理：**仅测试对齐**——两个 mock 记录 `x-opencode-directory` 头，四处断言改查该头（保留“上游确实看到配置 worktree”意图）；ProxyHandler 产品行为未改。对齐后 app 套件全绿。基线 worktree 已移除；T12a 的临时 stash 已完整 pop（`git stash list` 为空，主线程核对工作区完整）；该 stash 使用属流程偏差，已记录。
- **例行进展汇报**：`last_progress_report_at=2026-12-17T19:20:00+09:00`（已汇报 T01–T04/T10/T11 完成、T12a 收尾、基线 T26/T33 漂移与对齐）。

## 1. 任务状态总览

| 任务 | 状态 | 实际路由 | 证据摘要 |
| --- | --- | --- | --- |
| T01 D1 签署 | PASS | owner + 主集成者 | PLAN §4.1.1；owner 全部 APPROVE |
| T02 Portal 设计源 | PASS | docs/design `kimi-cn/k3.1-pro`；独立 worktree 完成后由主线程合并 | `docs/plans/fix-issue139/design/portal-process-scope.figcraft`（25,649 B，sha256 `e94cfd91…a84e`）；见 §2 |
| T03 重开并导出四张 PNG | PASS | docs/design `kimi-cn/k3.1-pro`；主线程独立 info 复核 | 四张 PNG 实际导出；`info` 1 页/4 画面/missingFonts=[]；见 §2 |
| T04 仲裁审批设计 | PASS | arbiter `kimi-cn/k3.1-pro`（owner 委托） | **APPROVE**；T04-01 证据隐私阻塞已关闭；正式档 `ui/portal-process-scope/`；T21 门禁开启 |
| T10 每进程 token store | PASS（lead 复核；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | `.task-issue139-evidence/t10/`；`go test ./internal/config/` 31 PASS；见 §3 |
| T11 绑定实例的 authn loader | PASS（lead 复核；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | `.task-issue139-evidence/t11/`；`go test ./internal/authn/` 101 PASS；见 §3 |
| T12 daemon 认证接线与凭据分离 | PASS（实现完成；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | **T12a PASS**（六包测试绿，app 132.8s）+ **T12b PASS**（app 113.4s、portal 35.2s，lead 独立复跑）；见 §3 |
| T13 空 token 与读失败 gate 语义 | PASS（实现完成；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | 三包全绿（app 106.8s/portal 35.3s/dsh 29.9s）；lead 复跑 T13 focused PASS；见 §3 |
| T14 config 命令实例寻址 | PASS（实现完成；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | `go test ./internal/cli/` 24 PASS（14 新）；lead 复跑 24 PASS；见 §3 |
| T15 `mw start` 参数分派 | PASS（实现完成；批测试待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | `go test ./internal/cli/` 34 top-level PASS/44 subtest；lead 复跑通过；见 §3 |
| T20 Portal typed DTO | PASS（T20a/T20b 完成；Portal 批评审待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | portal 105 PASS（T20b，含 T21）；见 §3 |
| T21 Portal 页面与安全 Open | PASS（语义/安全/真实浏览器；视觉差异 P2 接受；像素/390px 未验证） | builder + 主集成者 | 6 源测试 92 PASS；真实 Chrome self/external/Open/A-B 登录通过（T52）；与 PNG 的视觉/文案差异显式接受（T50/§8） |
| T22 holder 迁移/logout/Cookie 边界 | PASS（实现/自测完成；Portal 批评审待做） | builder `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | portal 106 PASS（44.3s）；T22 app focused 30.8s；零生产改动；见 §3 |
| T30 双 daemon token/轮换/Cookie 矩阵 | PASS（tester-c 审计） | tester `studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S` | focused app 26 PASS/60s、config 8/authn 10/cli 15 PASS；无缺口 |
| T31 生命周期/Shutdown/重启矩阵 | PASS（tester-c 审计） | tester | T12b 全套、portal Stop、T52Restarted 等映射全过 |
| T32 Portal 泄漏与入口安全专项 | PASS（tester-c + reviewer2-c；reviewer1-c 待） | tester + reviewer | focused 49 PASS + 独立 overlay 探针 PASS；T32 安全结论 PASS |
| T40 PRD 契约与验收同步 | PASS | docs `kimi-cn/k3.1-pro` + 主集成者 | docs-auth + docs-portal 已合并；双评审核对；未虚称浏览器验收；T42 补端口边界；见 §5 |
| T41 ARCHITECTURE 与 API 同步 | PASS | docs `kimi-cn/k3.1-pro` + 主集成者 | ARCH/API 认证/start/Portal §6.4；旧全量列表/`?directory=` 清零；见 §5 |
| T42 README/AGENTS/CHANGELOG/注释同步 | PASS | docs `kimi-cn/k3.1-pro` + 主集成者 | 8 文件文档已合并；T42 注释/隐私清扫 `5ce1dc7`（14 文件）；dashboard 既有路径中性化+CSP 重生成；见 §5 |
| T50 针对性测试、race 与设计对照 | PASS（设计语义对照；像素/窄屏未验证） | tester + 主集成者 | gofmt/build/portal+cli/race 绿；桌面真实渲染对照；差异 P2 接受；见 §6 |
| T51 授权与双 daemon 沙盒 | PASS | 主集成者 | 授权已取得；登记/端口/配置根例外/基线见 §6 |
| T52 真实浏览器验收 | PASS（真实 Chrome；窄屏/像素未验证） | 主集成者 | self A/external B/Open/ A token fail/B token success/A Portal 仍有效；见 §6 |
| T53 沙盒轮换/清空隔离 | PASS（B 终端 WS 未验证） | 主集成者 | regen/clear A；旧 A 401/登录墙、新 A 200、B 200、实例 PID/端口保留；见 §6 |
| T54 沙盒清理与基线复核 | PASS | 主集成者 | 进程/端口/worktree/临时根清理；生产基线逐字段相等；见 §6 |
| T60 最终全仓门禁 | PASS | 主集成者 | `go test -count=1 ./...` 131s 全 ok；`go build ./...` 0；gofmt 空；见 §7 |
| T61 隐私与原子性检查 | PASS | 主集成者 | 5 提交原子；提交/证据扫描分类记录；历史遗留不回溯；见 §7/§8 |
| T62 DoD 最终评审 | REVIEW_DONE（待 owner 验收/收口） | owner + 主集成者 | 主集成者评审完成；技术项 PASS；未验证项列明；待用户接受；见 §7/§8 |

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



### T12a — Config 拆分、进程 token 初始化、凭据分离与启动接线（PASS，待批测试）
- **实际修改**：`internal/app/app.go`、`auth_lifecycle.go` 及 16 个 app 测试文件；`internal/cli/cli.go` 启动 flags/横幅与测试；`internal/instance/dsh_web/proxy.go` + 测试删除 `ProxyConfig.AuthToken`；`internal/portal/portal.go` 仅更新启动横幅；`internal/authn/poller.go` 注释；新增 `t12a_process_auth_test.go`（TestMain 临时进程认证根）、`t12a_new_token_test.go`。
- **API/行为**：`Config` 改为 `ClientAuthToken` / `ClientAuthTokenSet` / `OpencodeAuthToken`；`New` 在启动 goroutine 前 `SaveProcessAuth`（未提供 --auth 生成 32-hex；显式空写合法空文件；失败静态错误并清理自身资源）；`authLoader = authn.ProcessConfigLoader(daemonID)`，无全局回退；opencode 凭据独立于内存、不落盘、不通过 client gate；dsh/Portal 不再读启动快照；CLI 新增 `--opencode-auth`、`--auth` 用 `fs.Visit` 区分未提供/显式空；横幅只显示 daemonID + 本地查询命令，不含 token 或其片段。
- **测试**：T12a 自测六包全绿（app 104.8s、cli、dsh_web、portal、authn、config）；主线程独立复跑 `gofmt -l` 干净、六包 `go test -count=1` 退出 0（app 132.8s、portal 24.1s、dsh_web 30.1s、authn 4.2s、cli 0.4s、config 0.04s）。证据：`.task-issue139-evidence/t12a/`（NOTES、final_sweep、first_pass_app）；证据中本机路径/账户名已脱敏并复扫 0 命中。
- **基线测试对齐**：T26/T33 为基线预存在失败（issue159 query→header 漂移），已仅对齐测试 mock/断言，未改 ProxyHandler；详见 §0。
- **未闭合**：Shutdown 清理/长连接/T12b；空 token gate/T13；Portal `Config.AuthToken` 字段删除/T20；config 子命令与 `mw start`/T14/T15。残留旧注释（auth_lifecycle/app 测试个别 auth.json 措辞、revocation.go `cfg.AuthToken`）留 T42 注释清扫；T12a 的一次 `git stash push/pop` 仅用于基线取证，已完整恢复。



### T12b — Shutdown 生命周期、Start 失败清理与 token 保留/删除（PASS，待批测试）
- **实际修改**：新增 `internal/app/shutdown_lifecycle.go`；`internal/app/app.go`（shutdown 字段/两测试 seam、Start 失败清理、`startedOK`、SSE shutdown 分支、`/__opencode/` shutdown 取消包装）；`internal/portal/portal.go`（`Stop() error`、`shutdownTimeout` 默认 5s）；新增 `internal/app/t12b_shutdown_test.go`（9 测试）、`internal/portal/portal_stop_error_test.go`（3 测试）。
- **Shutdown 顺序**：stopAuthPoller join → beginShutdownSignal（先于宽限；SSE/opencode 长流退出）→ 并发 main `httpSrv.Shutdown(5s)`（超时记录 error + best-effort Close）与 `Portal.Stop()`（错误回传，Portal 自身 5s）→ 同线程 dsh/watch/samplers/runtimeHealth join → `ln.Close`（忽略已关闭）→ `finishProcessAuthCleanup`：仅在 `processAuthFileReady` 且 `errors.Join(httpErr,portalErr)==nil` 时 `DeleteProcessAuth(daemonID)`；任何错误/超时保留 0600 文件并输出 token-free/path-free 警告；删除失败仅警告。
- **Start 失败清理**：validateSecurity/startAuthPoller/后续 listen 失败均 rollback poller 并尽力删除自身 token 文件；`startedOK` 守卫防止第二次失败 Start 删除运行中 listener 的文件；不触碰其他 daemon/legacy。
- **测试**：T12b 9 测试（未 Start 删自己文件/其他文件不变/幂等；活跃 SSE+opencode 流下 Shutdown <2s 且删文件、loader 删除后不再增长；在途普通请求宽限内被等待并删文件；超宽限保留+警告；默认宽限实测 4.5–8s 且保留；Portal 停止错误保留+警告；删除失败仅警告；Start 失败两形态清理；第二次失败 Start 不删运行中文件）；Portal 3 测试（Stop 超时回传 DeadlineExceeded 且 unlink 注册、安静关闭 nil、零值回落 ~5s）。builder 自测 `go test ./internal/app/ ./internal/portal/` 退出 0（124.9s / 37.9s）；主线程独立复跑 `gofmt` 干净、`go test -count=1 ./internal/app/ ./internal/portal/` 退出 0（113.4s / 35.2s）。
- **证据**：`.task-issue139-evidence/t12b/`（RUN、raw）；全量证据扫描本机路径/账户/工作区/项目名 0 命中。
- **偏差/边界**：`/__opencode/` abort 在客户端可表现为 unexpected EOF；`ln.Close` 错误有意忽略（Shutdown 已关闭）；Portal app 侧错误用 seam 注入，真实超时由 portal 包测试；`/tmp/mw-t12a-auth-*` 由 T12a TestMain 遗留，主线程将在最终清理。
- **未闭合**：空 token gate/T13；Portal DTO/T20；CLI T14/T15；独立 tester 与双评审待批次执行。



### T13 — 空 token fail-closed 与读失败语义（PASS，待批测试）
- **实际修改**：`internal/app/app.go`（`withAuth` 空 token 分支、`handleLogin` 空 master 400 固定文案 `auth token not configured on server`）；`internal/app/auth_lifecycle.go` 仅注释；新增 `t13_empty_token_test.go`（4 测试）；更新 `auth_lifecycle_test.go`、`auth_expiry_test.go`、`auth_lease_test.go` 旧 empty 断言；dsh/Portal 生产代码经读码与既有测试确认已符合，未改。
- **状态码矩阵**：main withAuth：读失败 503｜空 token API 401/浏览器 302（非根带 next，无 cookie）｜非空错凭据 401/超限 429（既有）｜正确凭据/lease 200｜loopback 200。POST /login：503｜空 master 任意表单 400（固定文案、无 lease）｜错 token 401｜正确 302+main lease。dsh：503｜401｜401｜200｜loopback bypass。Portal：503｜401（`/api/auth` 400）｜401｜200。空 token 不计失败限流；25 次空 token 请求均 401/302 无 429，该 IP 失败预算保持完整；非空错 token 的 429 保留。
- **验证**：`gofmt` 空、`go vet` 0；builder `go test -count=1 ./internal/app/ ./internal/portal/ ./internal/instance/dsh_web/` 退出 0（app 106.8s、portal 35.3s、dsh 29.9s）；主线程 focused `-run '^TestT13'` 4 PASS（0.023s）并复跑 gofmt。首轮有 2 个 T13 测试自身 bug（已修）与 T46 既有 lease 时限 flake（4.986s/5s，单独复跑 4.4s 过、最终全绿），记录为时序波动。
- **证据**：`.task-issue139-evidence/t13/`（REPORT、gotest-raw/final）；REPORT 工作目录名已脱敏；全量证据扫描仅剩 docs-auth.diff 公共 GitHub handle（允许）。
- **未闭合**：`internal/authn/registry.go:590` 旧 pass-through 注释留 T42 注释清扫；T14/T15、Portal T20–T22、独立批测试/双评审待做。

### T14 — config auth 命令实例寻址（PASS，待批测试）
- **实际修改**：`internal/cli/cli.go` 仅 config 区（`configCmd`、严格 `--instance` 扫描、get/set/clear/regen 改为 per-process `config.LoadProcessAuth`/`SaveProcessAuth`、`configInteractive` 要求显式 daemonID、unexported `readSecretInput` seam）；`internal/cli/cli_test.go` 删除 4 个 legacy 全局 regen 测试与旧 helper；新增 `internal/cli/cli_config_test.go`（14 测试）。
- **契约**：五命令语法 `get-auth --instance [--reveal]`/`set-auth`/`regen`/`clear-auth`；恰好一个合法 64-hex `--instance`（缺失/重复/空/路径/非法/未知 flag/多余位置参数均 error、Run 退出 1、静态文案不回显被拒值、解析零 FS）；get 只读掩码默认/`--reveal` 全量/短 token 全 `****`/空不伪造；set 隐藏输入+确认，不一致返回 error 且零写入；clear 保留/创建合法空 JSON 0600 不删除；regen 读已存在目标（缺失/损坏报错不创建）、非空确认 y/Y、空不确认、写 32-hex 并显式输出新值；A/B/legacy 全局文件不变；交互不猜目标。
- **验证**：builder `gofmt` 空、`go vet` 通过、`go test ./internal/cli/` 24 PASS/0 FAIL（14 新）、`./internal/config/` 回归通过；lead 独立 `gofmt -l internal/cli` 空、`go test -count=1 ./internal/cli/` 通过（24 PASS）。证据 `.task-issue139-evidence/t14/RUN.md`（grep 模式中的本机账户名已符号化脱敏；证据扫描 0 命中）。
- **文档对齐**：已在 `docs/API.md`、`README.md`、`docs/ARCHITECTURE.md` 补记“get/regen 读已存在目标、缺失/损坏报错不创建；set/clear 仅写目标、缺失时创建”，与本轮选择一致；set 不一致改 error、clear 缺失创建、regen 缺失报错均记录。
- **fix1（评审 P1-A1/P2-A3/F-02）**：`configGetAuth` 仅 `len>=12` 时 `前4****后4`，短于 12 全 `****`；`configCmd` 未知子命令静态错误不回显；`cli_config_test.go` 扩 5/7/8/9/11/12/24 边界并新增未知子命令测试；`docs/API.md` 补 token 文件精确 `0600`（F-06）。builder 自测 `go test ./internal/cli/` ok（0.377s）；主线程复跑 `go test -count=1 ./internal/cli/` ok、`gofmt` 空、`go run ./cmd/mw --help` exit 0 打印静态帮助；证据 `.task-issue139-evidence/t14-fix1/`。
- **未闭合**：增量复评/复测；`mw start` T15；Portal T20+。


### T15 — `mw start` 参数分派（PASS，待批测试）
- **实际修改**：`internal/cli/cli.go` 仅 `Run` 的 start 分派（精确小写 `start` 剥离、其余裸 flags）、纯解析 `parseStartConfig`、静态 usage/错误 helper 与测试 hook `startCmdFn`；新增 `internal/cli/cli_start_test.go`（10 top-level/44 subtest）；未改 T14 config 区、banner、app.Config 字段、其它子命令。
- **契约**：`mw start <flags>` 与 `mw <flags>` 解析同一 `app.Config`；`mw start`/`mw` 默认等价；`--auth` 显式空标记保留；`startfoo`/`Start`/未知首参不当作 start；未知 flag/缺值/非法值/多余位置参数（含 `--` 后）→ 静态错误、Run 返回 1、stdout/stderr 零写入、不回显任何用户值；`--help`/未知 flag 退出码由 2 变 1（已记录）；已知 `version/worktree/tag/instance/config` 分派不变；不启动真实 daemon 的 hook 测试验证 prog/args 与 `parseStartConfig` 一致性。
- **验证**：builder `gofmt` 空、`go vet` 0、`go build ./...` 0、`go test ./internal/cli/` 34 PASS/0 FAIL；主线程独立 `gofmt -l internal/cli` 空、`go test -count=1 ./internal/cli/` 通过。变异健全性：去剥离 2 FAIL、去位置参数检查 13 FAIL，已还原。证据 `.task-issue139-evidence/t15/`（README 本机账户/工作区模式已符号化脱敏）。
- **fix1（评审 P1-B1/F-01）**：恢复 `mw --help`/`-h`/`mw start --help` 基线退出 0 + 静态 flag 帮助（8 flags 与真实默认值，含 `--open` 按 prog basename 说明），在 `app.New` 前返回、不启动 daemon；未知 flag/缺值/非法值/位置参数仍静态错误 exit 1；`ErrHelp` 用 sentinel 区分。新增 4 个测试（help sentinel/漂移防抖/真实 Run help exit 0 无 daemon/未知 flag+help 仍 1）；builder 自测 CLI 38 top-level PASS、`go run` 端到端 exit 0/1 与 `gofmt`/`vet`/`build` 全过；CHANGELOG `fix(cli)` 补一句。`tester-b` 的 `--help exit 1` 记录为旧批观测，fix1 待增量复测。证据 `.task-issue139-evidence/t15-fix1/`。
- **未闭合**：批测试/双评审；T15 代码 hunk 与 T14 的拆分在提交时按 builder 给出的行号范围执行（或整批冻结后分片）；Portal 等后续。

### 批 B 冻结与独立验证（进行中）
- 冻结对象：T10–T15 代码/测试 + 8 个认证/start 文档（48 文件）；基线 `e2ff8f4`；证据 `.task-issue139-evidence/batch-b/{FREEZE.md,files.txt,FILES.sha256,batch-b.diff,untracked-code.tar.gz}`；冻结时间 20:39 JST。切片 A=token 认证（提交 2），切片 B=`mw start`（提交 3）；T15 代码依赖 T12a 新 Config，故提交顺序 A→B。
- 独立测试 `tester-b`（studio 本地链）：**PASS**（无 FAIL、无产品改动）。冻结哈希 48/48；gofmt/vet/build exit 0；六包 `go test -count=1` 退出 0（config 0.078s、authn 4.386s、app 124.041s、portal 33.193s、dsh 30.210s、cli 0.615s）；`go test -race ./internal/authn/` 10.234s ok；探针覆盖空 token 矩阵（401/302/login 400/读失败 503/loopback 200/无 cookie/25 次无 429）、A/B/legacy/opencode 隔离、T12b 9 项、T14/T15 focused 与真实 CLI 二进制（临时 XDG 根、假 ID）等；未验证真实浏览器/双 daemon 端到端（后续 T51–T54）；证据 `.task-issue139-evidence/tester-b/`（已脱敏，0 命中）。
- 评审 2 `reviewer2-b`（minimax-cn/MiniMax-M3.1-Flash）：**Slice A APPROVE；Slice B CHANGES_REQUIRED**（1 条 P1）。P0 0 命中；P1 F-01：`mw --help` 基线为 exit 0，当前被 `ContinueOnError` 折成 `startFlagError()` → exit 1（且 FREEZE 把基线误记为 2、CHANGELOG 未记退出码变化）；建议对 `flag.ErrHelp` 打印静态 flag 清单/默认值并 exit 0，其余语法错误维持静态错误。P2（不阻断）：F-02 `mw config <未知子命令>` 回显用户值；F-03 `Portal.Stop` 二次调用丢失首次错误；F-04 `shutdown_lifecycle.go` 注释与 `httpSrv.Close()` 不符；F-05 旧注释/`?directory=`（T42）；F-06 `docs/API.md` 未写明 token 文件须精确 `0600`。证据 `review2-b/VERDICT.md`（已脱敏）。
- 评审 1 `reviewer1-b`（opencode-go/deepseek-v4.1-flash）：**Slice A CHANGES_REQUIRED；Slice B CHANGES_REQUIRED**（各 1 条 P1，无 P0）。P1-A1：`get-auth` 默认掩码对 8–11 字符 token 泄露全部/过多字符（8 字符 `abcd****efgh` 显示全部 8 位），与“仅 `--reveal`/`regen` 输出完整 token”冲突；修复为 >=12 才 `前4****后4`，更短全 `****`，补 7/8/11/12 边界测试与注释。P1-B1：同 reviewer2 F-01（`--help` 0→1）。P2：TASK T10/T11 未勾选（已补）；二次成功 Start 覆盖 listener（既有行为，记录）；未知 config 子命令回显（与 reviewer2 F-02 合并修）；中间 `myworktree` 符号链接未检（P2 残余风险）；shutdown 告警 logger==nil 未守卫（P2，记录）。已核对 0 命中：凭据边界/store/T12b/T13/T15 其余/文档相关章节/测试质量。证据 `review1-b/VERDICT.md`。
- 解冻修复（`batch-b-fix1`，冻结 21:07 JST）：T15 恢复 `--help`/`-h`/`mw start --help` exit 0 + 静态 flag 帮助（8 flags 与真实默认、`--open` basename 说明、无 daemon、无用户值/路径/token）+ 4 个新测试；未知 flag/位置参数仍 exit 1（P1-B1/F-01）。T14 掩码门槛 >=12、<12 全 `****`、边界测试；`configCmd` 未知子命令静态错误不回显 + 测试（P1-A1、F-02/P2-A3）。lead 补 `docs/API.md` token 文件精确 `0600`（F-06）、TASK T10/T11 勾选与状态、FREEZE 偏差记录；`CHANGELOG.md` fix(cli) 补退出码/help 说明。仅 5 文件变化（cli.go、cli_config_test.go、cli_start_test.go、CHANGELOG.md、docs/API.md），其余 43 文件与 batch-b 逐字节相同；证据 `.task-issue139-evidence/batch-b-fix1/{DELTA.md,delta.diff,FILES.sha256,old/}`。未修 P2（F-03/F-04/F-05/P2-A2/A4/A5）在 DELTA.md 留档。
- 增量复评 `reviewer2-b`：**Slice A APPROVE / Slice B APPROVE**（P0/P1 0 剩余；F-01/F-02/F-06/P1-A1 均关闭；实跑 `--help` 5 形式 exit 0、stderr 0；未知 flag/位置参数 exit 1、stdout 空；`go test ./internal/cli/ ./internal/config/ ./internal/authn/` 全过；48/48 hash；旧 43 文件不变；仅记录 P2：测试注释 “under 8 chars” 应更新为 12（并入 T42 注释清扫）、help 走 stdout 风格、CHANGELOG 未列 `-help`/门槛细节、未修 P2 留档可接受）。证据 `review2-b/VERDICT-fix1.md`。
- 增量复评 `reviewer1-b`：**Slice A APPROVE / Slice B APPROVE**（P0/P1 0 剩余；48/48 hash；P1-A1/P1-B1/F-02/F-06 独立探针关闭；未修 P2 留档可接受；新增 cosmetic：`myworktree --help` usage 仍写 `mw`、帮助漂移测试手工枚举 flag 名；测试注释 “under 8 chars” 应改 12——并入 T42 注释清扫）。证据 `review1-b/VERDICT-fix1.md`。
- 增量复测 `tester-b`：**PASS**（无 FAIL；48/48 hash；仅 5 文件变化、43 文件同；`go test ./internal/cli/` 39 PASS/0 FAIL；真实 `--help`/`-h`/`start --help` exit 0 + 23 行静态帮助 + stderr 0 + 无 daemon/无 token 文件；`--bogus`/`start ... extra`/`startfoo` exit 1 不回显；掩码 7/8/9/11→`****`、12→`前4****后4` 无完整/隐藏中段、`--reveal` 逐字；`config frobnicate` 静态、零写；未重跑全量六包，理由记录）。证据 `tester-b/DELTA.md`。
- 总结：fix1 通过双评审与独立复测；已按 PLAN §8 拆分并提交：
  - **Slice A `f55d036`** `feat(auth)!: scope client credentials to each daemon process`（47 files, +5580/-1198）：T10/T11/T12a/T12b/T13/T14 代码/测试 + 认证/CLI/生命周期/沙盒文档（认证-only 文档版由 docs-auth 生成，`slice-a/docs/`、`start-docs.diff`）；`internal/cli/cli.go` 为 T15 之前版本（sha256 `61e3b97f…`）；不含 `cli_start_test.go` 与 start 文档。提交前在独立临时树 `/tmp/slice-a-check` 验证：gofmt 空、`go build ./...` 0、`go test ./internal/cli/ ./internal/config/ ./internal/authn/` 全过（0.417s/0.047s/4.128s）、app focused T12/T13 6.42s（临时 git init 后）。
  - **Slice B `cfa7e82`** `fix(cli): parse mw start <flags> exactly like bare mw <flags>`（9 files, +719/-6）：T15 cli.go（sha256 `61ecebe8…`，与 fix1 冻结一致）+ `cli_start_test.go` + start-only 文档 hunk（PRD 目标 8/§6/§7/§8、API dispatch、ARCH dispatch、README/zh 标题段、CHANGELOG `fix(cli)`、copilot parsing）。
  - 提交后 `sha256sum -c batch-b-fix1/FILES.sha256` 48/48 OK；工作区仅余 `TASK.md`/`VALIDATION.md`（流程台账，待最终随验证记录提交）。未 push、未建 MR。
- **T21 合并**：已把 T21 worktree 的 `dashboard.html`/`csp_gen.go`/`portal_lease_test.go`/`dashboard_scope_test.go` 合入主工作区（未提交），移除 worktree；T20a 开始前 `go test -count=1 ./internal/portal/` 34.6s 通过（含 T21 6 新测试与既有 92 顶层）。T21 证据 `.task-issue139-evidence/t21/`（hash 4/4）。
- **T20a**（list DTO/白名单/畸形/去重/探测/no-store；保留 `Config.AuthToken` 待 T20b 删）由 builder 在主工作区进行；T20b 随后删字段并更新 fixtures。
- T21（dashboard 两行/安全 Open）：builder 在独立 worktree `fix-issue139-t21` 完成 `dashboard.html`、由 `go generate` 重新生成的 `csp_gen.go`、`portal_lease_test.go` 1 行 `p.open_port`、新 `dashboard_scope_test.go`（6 源切片测试）；worktree 内 `go test -count=1 ./internal/portal/` 92 PASS/0 FAIL（跑两次）；证据 `.task-issue139-evidence/t21/`（hash 核对 4/4；证据已脱敏）。**已合入主工作区**（合并后 portal 测试 34.6s 通过），worktree 已移除；待 T20a/T20b 后端完成后跑 T20+T21 合并套件；真实渲染/窄屏几何留 T50/T52。

### T20a — `/api/list` typed DTO、畸形/去重、探测与 no-store（完成；T20b 收尾）
- **实现**（`internal/portal/portal.go`，仅 list 面）：`listSelfRow`（9 键，无 omitempty）/`listExternalRow`（仅 `scope,repo_name,open_port`）/`listResponse`；无 `port` 响应字段；空列表 `processes: []`。解析严格顺序：JSON 坏/非对象、`instance_id` 缺失/非法（`config.ValidateDaemonID`）、`repo_name` TrimSpace 空、`port` present 非整数（null/str/float/bool/obj/array）跳过；`port` 缺失/0/负/>65535 保留但入口无效；`pid` 非整数类型跳过、null/缺失→0(dead)。随后按内容 `instance_id` 跨文件名计数：重复 external 全跳，重复 holder → 整个 list 503（静态 `Service unavailable`，无名称/ID/详情）；再要求文件名 `== <id>.json`，唯一匹配才进 DTO。`alive=pidAlive(pid)`；`open_port` 仅 1..65535 且 PID 存活且 `tcpProbe(port,tcpProbeTimeout)==nil`；每行≤1 次；死 PID/无效端口/畸形/重复/文件名不符零探测；self alive 与 open_port 独立、stale 保留；死亡 external 保留 `open_port=0` 无 alive。排序 repo_name→self 优先→内容 ID→open_port 降序。`listHandler()` 在 `withAuth` 前设 `Cache-Control: no-store`，`newServer` 路由与测试 helper 共用；覆盖 200/401/withAuth 503/重复 holder 503；错误 body 无注册详情。`isProcessAlive` 保留给 cleanup；`Config.AuthToken` 暂留待 T20b。
- **测试**：新增 `portal_list_scope_test.go`（9 测试 + 14 子测试）；`portal_shared_token_test.go` 2 行 helper 走 `listHandler`；`portal_test.go` 7 处走 `listHandler`；`internal/app/multi_daemon_test.go` 仅 list 解码适配（恰一个 self=holder/alive/pid>0；external 无 instance_id/alive）。builder 实跑：gofmt 空、vet 两包 0、build 0、`go test -count=1 ./internal/portal/` ok 32.3s（含 T21 合并）、`TestList` 9+14 全 PASS、`TestT52PortalRecognisesOnlyItsHoldersAudience ./internal/app/` ok 16.9s。证据 `.task-issue139-evidence/t20a/`（隐私 0 命中）。
- **已知偏差**：`repo_hash/started_at/path` 类型错→置空保留（§2.4 未列跳过，external 永不输出）；超出 Go int 范围的端口字面量按类型错跳过；t52 双 daemon 绑非 loopback 而 probe 拨 127.0.0.1，该测试不断言 open_port 数值（portal 内 openPort/closedPort 覆盖）。
- **T20b（完成）**：删除 `portal.Config.AuthToken` 字段与全部 `AuthToken:` fixtures/旧注释；`newTestPortal` 改为显式 `ClientToken`/`staticTokenBridge`（无桥=confirmed empty 而非快照）；新增结构性测试 `TestConfigCarriesNoTokenSnapshotField` 断言 Config 唯一 Token 字段为 `ClientToken` func、无 `AuthToken`；nil-bridge/load-failure/rotation/empty 语义保持；同时修复 T20a `TestListProbeMatrix` 探测调用顺序的潜在 flake（改比对 multiset，仍钉 count/timeout；无生产改动）。builder 实跑：gofmt 空、vet 0、build 0、`go test -count=1 ./internal/portal/` ok 32.831s、105 顶层 PASS；`TestList` count=2 通过；`TestT52PortalRecognisesOnlyItsHoldersAudience ./internal/app/` ok 13.665s。证据 `.task-issue139-evidence/t20b/`。剩余 `AuthToken` 字面量仅注释/结构断言/`TestRegistration_NoAuthTokenInFile` 名称。
- **T22（进行中）**：holder 同端口 A→B 迁移、唯一 self 切换、旧 A Portal lease/跨 token 失效、B 侧 logout 只清当前 Portal+legacy Cookie 的 Portal/app 测试矩阵；随后 Portal 批评审与测试者（T30–T32 审计）。

### T22 — holder 迁移、唯一 self、logout 与 Cookie 边界（完成，待 Portal 批评审）
- **实现（仅测试，零生产改动）**：新增 `internal/portal/portal_migration_test.go`（`TestT22PortalHolderMigrationSelfSwitchSamePort` + 轮询 `t22WaitHolder`）：temp registry/自由端口 P；A holder→CSRF 登录→list 200/no-store/恰一 self=A/9 键；`A.Stop()` 释放 P/unlink（断言）；预置按 A 身份的 dead-PID+invalid-port external 行（零探测，不依赖残留）；B ≤15s holder；真实 socket P 上 A lease（A/B 名 cookie）/A token Bearer/query 全 401；B token Bearer 200 零 Cookie（stateless）；B CSRF 登录→B lease；B list 200/no-store/恰一 self=B（open_port=P）+external 仅 3 键、body 无 A id/hash/path；`authn.VerifyLease` 交叉 audience 双向 401；A 停止后 handler 对 B lease 两 cookie 名 401。`internal/app/multi_daemon_test.go` 追加 `TestT22PortalSelfSwitchAndBLogoutMatrix`（A/B 视图各恰一 self=holder、external 原始键集恰三键、互发 lease 401、B `/api/auth` 无 CSRF 403/A session lease 401/B 凭据 200、B 重登 self=B、A Portal 仍 self=A、旧 A lease 在 B 401；B 侧 logout Set-Cookie 名 ⊆ {mw_token,B portal,mw_csrf}、jar 保留 A main/dsh/portal+B main/dsh 五值、B list 401、A Portal/A/B main/A/B dsh 200、重登 cookie audience 验证通过）。
- **验证**：`gofmt` 空、`go vet` 两包 0；`go test -count=1 ./internal/portal/` ok 44.3s、106 PASS/0 FAIL；`go test -count=1 -run 'TestT22|TestT52PortalRecognisesOnlyItsHoldersAudience|TestT52SixDaemonCookiesCoexistInOneHostJar' ./internal/app/` ok 30.8s（SixDaemon 3.5s / Audience 16.4s / T22 10.9s，另次 12.4s）；新 portal 测试单跑 7.5s。证据 `.task-issue139-evidence/t22/`（0 markers）。
- **偏差（记录）**：app 级两 daemon 共享一个合成 master token，异 token 的 A→B 401 由 Portal 级覆盖；B 旧 lease 401 按 jar cookie 已清→登录墙（显式重放已签发 lease 仍 200 是 T51 已钉 stateless 设计）；未新增断言；真实浏览器/双进程未测（T51–T54）。
- **批 C 冻结**：18 文件（Portal 代码/测试 + 8 Portal 文档；T20a/b+T21+T22+docs-portal），基线 `cfa7e82`；证据 `.task-issue139-evidence/batch-c/{FREEZE.md,files.txt,FILES.sha256,batch-c.diff,untracked-tests.tar.gz}`。独立测试 `tester-c`（含 T30–T32 矩阵/泄漏审计）与双评审 `reviewer1-c`（opencode-go/deepseek-v4.1-flash）/`reviewer2-c`（minimax-cn/MiniMax-M3.1-Flash）进行中。
- **评审 2-c**：**APPROVE**（P0=0/P1=0；18/18 hash；T32 PASS）。核对通过：external 由 Go 类型层恰 3 键、省略非 null/空/CSS；错误 body 静态无名称+no-store 覆盖 200/401/withAuth 503/dup holder 503；Open 仅 protocol/hostname/open_port `/`、无凭据/handoff/postMessage/SSO、target/rel/referrer、host 不来自 registry；scope 唯一判定/未知 scope 安全；全页 textContent-only、CSP 独立复算一致、nosniff/#118 响应式未回归；残余同 host Cookie/open_port 非保密/`-portal-port 0` 与 PLAN §3 第 9 条一致。P2 留档（不阻断）：`Config.DataDir` 写而不读；`isProcessAlive` 生产已死（仅测试）；排序末位分支不可达；repo_name trim 判空但存原值；Open 用当前页 protocol（PLAN §2.5 第 3 条要求，HTTPS 前置残余）；app 级共用合成 master token（FREEZE 偏差 #3）；`dashboard.html:309` **既有** CSS 注释含本机绝对路径（非本批新增，T42 注释/隐私清扫处理）；Portal.Stop 二次 nil；5s 轮询 × N×1s 探测可重叠（计划已接受）。focused：`TestList|TestT22|TestDashboard` 9.15s、T22/T52Portal 25.3s、CSP 独立复算一致。证据 `review2-c/VERDICT.md`。
- **tester-c**：**PASS**（无 FAIL、无矩阵缺口；18/18 hash）。全量六包 139s 绿（app 134.023s、portal 42.872s、dsh 29.906s、cli 0.410s、authn 4.236s、config 0.026s）；`-race authn` 10.3s；T46 flake 未再现。T30 PASS：focused app 26 PASS/60s、config 8/authn 10/cli 15 PASS；A/B token+legacy、轮换隔离、clear 空 JSON fail-closed、缺失/损坏 503 不重建、Cookie 共存/audience、config focused 全过（app HTTP 级轮换为双 daemon 同值+代际独立断言，“只轮 A、B 不变”由 authn/portal 层覆盖——无缺口）。T31 PASS：T12b 全套（5s/长流/Start 失败/成功删/超时保留）、portal Stop 三测、config/authn 冻结快照、T52Restarted。T32 PASS：portal focused 49 PASS + 独立 overlay 探针（401 no-store 零名称；200 self 9 键/external 3 键、external 标记 raw body 0 命中、死 PID/负端口 0 探测、仅 self 合法端口 1 次；dup holder 503 no-store 不点名；bridge 失败 503 no-store）；代码审查 DTO tags 9/3、listHandler 先 no-store 后 withAuth、无 innerHTML/postMessage、Open href/rel/referrer、scope 唯一判定；文档与实现逐键一致、旧全量/`?directory=` 主文档 0 命中（残余历史 plans/注释=F-05/T42）、无虚假浏览器验收。**未验证**：真实浏览器/双进程 T51–T54、T21 PNG 像素/390px 几何。证据 `tester-c/{REPORT.md,logs/}`（已脱敏 0 命中）。
- **评审 1-c**：**APPROVE**（P0=0/P1=0；P2=7；18/18 hash；T32 PASS）。核对 T20 DTO 类型层 3 键/9 键、no-store 在 withAuth 前（200/401/withAuth 503/dup holder 503）、解析→内容 ID 去重→文件名、探测单次/零探测/串行、`Config.AuthToken` 已删、`ClientToken` 唯一；T21 scope 唯一判定/未知 scope 安全/external 零 self 字段/Open 仅 open_port>0、protocol/hostname/open_port `/`、`_blank`+`noopener noreferrer`+no-referrer、无 innerHTML/postMessage/window.open、CSP 独立复算一致、#118 机制保留；T22 同端口迁移/旧 lease/A token 401/B 重登/唯一 self/跨 audience；app B 侧 logout 只清 B portal、A portal+A/B main/dsh 不变；文档与代码一致、旧全量/`?directory=` 清零、CHANGELOG 独立、未虚称浏览器验收。P2 留档：T22 迁移测试失败输出可能带合成 query token（仅失败、合成值；T42 已列修正）；端口 `>Go int`/指数按类型错跳过而 API/ARCH 表述“>65535 保留”——T42 补文档一句；T21 文案/布局与 PNG 额外差异（Alive/Dead vs Running、认证说明措辞、无 ↗、窄屏多 Separate login/子注；Open 文案已知偏差）——T52/T50 核对或显式接受；静态守卫盲区；既有/T42 事项（dashboard:309 既有绝对路径、app 注释、DataDir 未用、isProcessAlive 死代码、sort 末位不可达、Stop 二次 nil）；app 共用合成 master token；残余设计/负载边界。
- **Portal 批提交**：`6adb39c` `feat(portal)!: expose only shared external metadata and safe Open links`（18 files, +2380/-171）：T20a/b + T21 + T22 测试 + Portal 文档批；hash 18/18 前后一致；工作区仅余 TASK/VALIDATION（流程台账，最终提交）。
- **T42 清扫（进行中）**：注释/隐私清扫 + P2 小修（dashboard 既有本地路径注释中性化并 `go generate` 重生成 CSP；T22 测试失败输出去 query token；API/ARCH 端口类型边界一句）；不改行为/T21 文案；T42 提交后 T50→T51–T54。

## 4. 集成回归与安全专项（T30–T32）

独立测试者 `tester-c`（`studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S`，批 C 冻结 18 文件；证据 `.task-issue139-evidence/tester-c/{REPORT.md,logs/}`，已脱敏 0 命中）结论 **PASS**，无 FAIL、无矩阵缺口：

- **T30 PASS**：A/B per-process token 与 legacy 全局无效、A 轮换不影响 B、A clear 保留合法空 JSON 且 fail-closed、运行期缺失/损坏 503 不自动重建、同 host Cookie 共存/不串用、实例/listener 保留。focused app 26 PASS（60s）、config 8/authn 10/cli 15 PASS；映射 T12a/T13/T14/T52/config/loader 等测试。注：app HTTP 级轮换为两 daemon 同值+代际独立断言，“只轮 A、B 不变”由 authn/portal 层覆盖，无缺口。
- **T31 PASS**：T12b 全套（5s 有界、长流不等待、Start 失败只清自身、成功删自身、超时/错误保留+警告）、portal Stop 三测、config/authn 冻结快照/不建文件、T52Restarted（旧 main/dsh/portal lease 401、B 全 200）。
- **T32 PASS**：Portal focused 49 PASS（TestList*/TestDashboard*/TestT22*/Open/logout/tampered）+ 独立 overlay 探针（临时 /tmp，不落盘仓库，已删）：401 no-store 零名称；200 self 恰 9 键/external 恰 3 键，external 的 ID/hash/path/started_at/端口标记 raw body 0 命中；死 PID/负端口 0 探测、仅 self 合法端口 1 次；dup holder 503 no-store 不点名；bridge 失败 503 no-store。代码审查 DTO tags 9/3、listHandler 先 no-store 后 withAuth、dashboard 无 innerHTML/postMessage、Open href=protocol//hostname:open_port/、rel/referrer 齐、scope 唯一判定。评审 1-c 与 2-c 的 T32 安全结论均 PASS（源码+focused 级；真实浏览器见 §6）。
- **未验证（当时）**：真实浏览器/双进程 T51–T54、T21 PNG 像素/390px 几何（T52–T54 见 §6；视觉像素/390px 仍未验证，见 §8）。

## 5. 文档与最终一致性（T40–T42 / T50）

### docs-auth 批（认证 + `mw start` 文档；PASS，Portal/注释清扫待后续）
- **执行方式**：docs agent（`kimi-cn/k3.1-pro`，chain DOCS-AUTH-001）在独立 docs worktree `fix-issue139-docs`（基线 e2ff8f4）工作；主线程将 8 个文件复制回主工作区，`git diff` 与证据 `docs-auth.diff` 逐字节一致（`diff` exit 0），docs worktree 已移除。
- **合并文件（8）**：`docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`、`README.md`、`README.zh-CN.md`、`CHANGELOG.md`、`AGENTS.md`、`.github/copilot-instructions.md`；合计 266+/145-（8 files）。证据：`.task-issue139-evidence/docs-auth/`（diff、added-lines、verification-summary、diff-stat、readme-command-check）；verification-summary 中本机账户/路径模式已符号化脱敏，全量证据扫描仅剩 `docs-auth.diff` 的公共 GitHub handle URL（允许保留）。
- **内容**：每进程 token store/权限/原子写与只读 Load、`--auth` / `--opencode-auth` 分离、空 token fail-closed 与读失败矩阵、per-daemon lease/Portal 认证与同 host 风险、实例寻址 config 命令与 `--reveal`/隐藏输入、`mw start` 参数分派、升级停旧/legacy 边界、Shutdown 生命周期、沙盒 token 禁令与双 daemon 例外；Portal self/external DTO、Open 安全与 holder 迁移尚未声明（保留当前完整列表合同；`/s/` 标未实现）。
- **提交拆分**：`mw start` 文案单独 hunk（PRD §2/§6/§7/§8、ARCH dispatch 段、API dispatch 小节、README/zh 的 flag parsing 小节、CHANGELOG 顶部 `fix(cli)` 条目、copilot parsing 规则）；认证/CLI 部分随 token 认证提交，start hunk 随 T15 提交（或按最终 diff 拆分）。T14 实现须与已合并文档一致（主登录 400 文案已对齐 `auth token not configured on server`）。
- **文档待办**：Portal 文档批已完成（见下）；源码旧注释清扫（如 `internal/authn/registry.go:590`、`internal/authn/revocation.go:51`、`portal.go` 旧 `cfg.AuthToken` 注释等）留 T42 注释清扫；T40–T42 最终一致性审查待 Portal 批评审后执行。

### docs-portal 批（Portal 最小元数据/安全 Open/holder 迁移；完成，已合并）
- **执行方式**：docs agent（`kimi-cn/k3.1-pro`）在独立 worktree `fix-issue139-docsportal`（detached `cfa7e82`）工作；只读主工作区 T20a/T20b/T21/T22/T30–T32 代码与测试；仅改 8 个文档；主线程将 8 文件复制回主工作区，diff 统计 80+/32- 与证据 `docs-portal.diff` 一致（8 files, 80 insertions, 32 deletions），worktree 已移除；证据 `.task-issue139-evidence/docs-portal/` 隐私扫描 0 命中。
- **内容**：`docs/API.md` 重写 `/api/list`（self 9 键/external 3 键、no-store 覆盖 200/401/withAuth 503/重复 holder 503、error body 静态无详情、open_port/alive 独立、N×1s 串行上界、畸形/内容 ID 去重/文件名矩阵、holder 迁移、安全 Open、logout/portal-port 0）；`docs/ARCHITECTURE.md` 新增 §6.4 Portal 数据流与威胁模型并更新注册表描述/沙盒段；`docs/PRD.md` 术语/安全/当前实现/验收（不宣称真实浏览器验收）；README/zh 用户行为；`CHANGELOG.md` 新增独立 `feat(portal)!` 条目；AGENTS/copilot 补 external 白名单/无凭据 Open/跨 daemon Cookie/logout 规则；并把 `?directory=`（issue159 遗留）改为 `x-opencode-directory` 头（API/PRD/ARCH）。
- **验证**：docs agent `git diff --check` 0、恰好 8 文件、API 示例与 Go struct JSON tags 逐键一致、旧完整列表声明清零、`?directory=` 三文档零命中、中英文 README 命令各 18 条一致、fence 平衡、新增行隐私 0 命中；T20b 已确认删除 `Config.AuthToken`。**未运行 Go 测试/真实浏览器**（留 tester/矩阵/T51–T52）。

### T42 注释/隐私清扫（PASS，提交 `5ce1dc7`）
- 14 文件（含 docs/API、docs/ARCHITECTURE 各 1 句端口类型边界）：`authn/registry.go`（pass-through 已移除）、`authn/revocation.go`（空 token fail-closed、去 `cfg.AuthToken`）、`app/app.go`（T20b、ProcessConfigLoader、`x-opencode-directory`、handleLogin 进程 token 状态）、`app/shutdown_lifecycle.go`（Close 强关/保留原因 F-04）、`portal/portal.go`（无 AuthToken 快照/空 token state）、`instance/dsh_web/proxy.go`（main 亦 fail-closed、RequireToken=false）、`instance/opencode_web/{proxy,driver}.go`（未绑定类、`x-opencode-directory`）、`cli/cli_config_test.go`（<12 阈值注释）、`portal/dashboard.html`（既有本地路径注释→`<workspace>/myworktree-`）+ `go generate ./internal/portal` 重生成 CSP（style hash `Q2v6GlsOYpDWgQihpmKjF938UWxCi+CQSMluHY0uKgc=`；script 不变；`gen.go` 未动）、`portal/portal_migration_test.go`（`t22URLSafe` 去掉含 query token 的 `*url.Error`；断言零改动）。行为/错误字符串未变（除 test-only 失败输出与注释）。
- 命令（全 exit 0）：`gofmt` 六包空；`go build ./...`；`go vet` 六包；portal `-count=1` ok 47.177s、-v PASS=133；authn ok 4.185s、cli ok 0.401s；app focused `TestT13|TestT12b|TestT52Portal…` 20.113s。证据 `.task-issue139-evidence/t42/T42.md`（已脱敏 0 命中）。

### T50 设计对照（PASS；视觉差异显式接受；像素/390px 未验证）
- T50 测试见 §6/`t50/t50.log`；对照见 `.task-issue139-evidence/t50/T50.md`。桌面 1213×744 真实 Chrome 渲染与批准 `scene-holder-self-and-external.png` 在 self/external 语义、数据边界、Open 安全上一致；生产壳保留、`Alive/Dead` vs `Running`、认证说明措辞、无 `↗`、窄屏外卡子注、无底部 JSON 等视觉/文案差异按 reviewer1-c P2-3 由主集成者显式接受；**像素级一致与 390px 真实窄屏几何未验证**。

## 6. 真实沙盒与浏览器验收（T51–T54）

- **授权与登记**：用户已专项授权 T51–T54（真实沙盒/轮换/浏览器）；`.task-issue139-evidence/sandbox/REGISTRATION.md` 登记 owner=主集成者、沙盒 worktree `<workspace>/fix-issue139-sandbox`（HEAD `5ce1dc7`）、二进制 `/tmp/issue139-sandbox/bin/mw`、固定非生产端口 48131（A main）/48132（Portal）/48133（B main）、共享任务临时配置根例外（A/B 同 `XDG_CONFIG_HOME=/tmp/issue139-sandbox/config`，理由：Portal registry 由配置根派生；与生产根隔离；每 daemon 独立 `auth/<daemonID>.json`）、日志/清理命令、生产基线。启动前生产基线：`auth.json` 存在 size=54/mode=0600/sha256=`880c6173…`；`auth/` 不存在（仅记录元数据/哈希，未读值）。
- **T51**：两 daemon 使用独立 daemonID/固定假 token（token 仅 0600 文件，经 stdin/文件写入；不进 argv/日志/证据）；A 先启动成 Portal holder，B 同 Portal 端口非 holder；A/B main 绑 `0.0.0.0`（使 Portal 的 127.0.0.1 探测可成功、真实 Open 可用），浏览器以非回环主机 IP 访问（远程认证路径）。启动/停止/清理命令与日志见 `sandbox/`。
- **T52 真实浏览器**（`sandbox/T52.md`）：因 Orca 嵌入窗口在 GNOME Wayland 最小化、`orca-ide screenshot` CDP 超时，关闭本轮新建的 2 个 Orca test tab 后改用系统 **真实 Chrome 159（非 headless，`--app` 模式）** + CDP 完成；浏览器并发 1；token 经 Node 读 0600 文件后 `Input.insertText`（不进 argv/日志/截图/证据）。A token 登录 Portal → self A（9 键）完整、external B 仅 3 键（`list-A-raw-keyproof.json` 原始键集；raw body 无 B 详情；`Cache-Control: no-store`、零 Set-Cookie）；点击 external Open → 新窗口 `.../login` 无凭据 URL；A token 在 B 失败（`Invalid token. Try again.`，无 `mw_token`、Cookie 仍 `mw_csrf`+A Portal lease）；B token 成功进 B 主页面；A Portal 仍显示 2 行/有效（`screens/a-portal-still-valid-after-b-login.png`）；Cookie 只记名称/归属（`browser/cookies-*.json`）。A Portal 截图 self path/meta 以中性灰块脱敏；B 登录/主页面截图无账户/路径/IP；证据中 token/lease 0 命中。**未验证**：390px 窄屏、像素级 PNG 一致。
- **T53 轮换/清空**（`sandbox/T53.md`）：A、B 各建 PTY 实例（`t53-a` PID 2919830、`t53-b` PID 2919833；共享配置根使两 daemon 同见实例）。`regen --instance A`（y 确认；stdout 0600 文件私有解析，值未打印/未进证据；新≠旧）→ A Portal 旧 A token 401 no-store、新 A token 200 no-store；A main 旧 A token→登录墙（无数据）、新 token 200 JSON；A Portal 浏览器旧会话→登录墙；B API/B 页面/B 会话继续 200；A/B/实例 PID 与三端口存活；B auth 文件未变。`clear-auth --instance A`→A 文件 17 字节合法空 JSON/0600；A Portal 旧/新 token 均 401；A main 登录墙；B API/页面继续 200；实例 PID/端口存活。限制：B 页对共享实例显示 `Terminal connection unavailable`（未验证终端 WS 附着；非认证失败）。
- **T54 清理**（`sandbox/T54.md`/`T54-cleanup.log`）：仅按本任务 profile 停 Chrome（CDP 9223 free）；A/B SIGTERM 退出、三端口 free、实例 PID 随 daemon 退出；`git worktree remove --force` 沙盒；删除 `/tmp/issue139-sandbox`；`/tmp/issue139.json` 为 16:12 既有文件未动；生产基线复核 `baseline_equal=True`（`production-auth-{baseline,after}.json` 逐字段相等，`auth/` 仍不存在）；未触碰生产 token/daemon/Portal。
- **T50 设计对照**：见 §5；真实桌面渲染语义通过，视觉/文案差异 P2 显式接受，像素级/390px 未验证。

## 7. 最终门禁与交付（T60–T62）

- **T60 最终全仓门禁**（`t60/t60.log`，HEAD `5ce1dc7`，工作区仅 TASK/VALIDATION）：`gofmt -l internal cmd` 空；`go build ./...` exit 0（1s）；`go test -count=1 -timeout 600s ./...` **全部 ok**（131s；app 125.674s、authn 7.037s、authq 0.012s、cli 0.676s、config 0.033s、framework 7.941s、gitx 0.373s、dsh_web 29.944s、opencode_web 106.003s、pty 0.221s、isolation_check 0.016s、llm 0.022s、mcp 0.009s、monitor 0.474s、portal 44.557s、redact 0.006s、store 0.010s、tag 0.008s、ui 16.222s、version 0.005s、worktree 0.771s、ws 1.780s）。无失败/复跑。
- **提交清单（本地原子提交；用户授权，无 push/MR）**：
  1. `e2ff8f4` docs(issue139): sign D1 and approve Portal process-scope design（PLAN/TASK/设计源/PNG）
  2. `f55d036` feat(auth)!: scope client credentials to each daemon process（47 files，T10–T14 + 认证文档）
  3. `cfa7e82` fix(cli): parse `mw start <flags>` exactly like bare `mw <flags>`（9 files，T15 + 文档）
  4. `6adb39c` feat(portal)!: expose only shared external metadata and safe Open links（18 files，T20a/b+T21+T22 测试+Portal 文档）
  5. `5ce1dc7` docs(issue139): sweep stale auth comments and redact baseline path（14 files，T42 注释/隐私/CSP/P2 文档）
  6. 台账提交：TASK/VALIDATION 最终状态（仅流程文档；无产品改动）。
- **T61 隐私与原子性**（`t61/T61.md`）：逐提交 added-lines 扫描 8,191 行（`/home/`、账户名、`192.168.*`、`10.*`、`172.16-31.*`、`Bearer `、`sk-`、私钥、邮箱）：命中分类 = 合成测试字面量（`192.168.1.5/1.9`、`/secret/home/linletian`、`strings.Contains(out, "/home/")` 隐私守卫）、公开 GitHub handle `linletian`（仓库/安装 URL，允许保留）、文档/测试中的 `Bearer`/`sk-` 描述（非真实凭据）；无真实 token/私钥/邮箱/私网实际地址。真实沙盒 IP/账户/认证 token/lease/daemonID 在提交与 evidence **0 命中**；证据中仅保留非凭据的实例 ID/PID/端口与 legacy `auth.json` 哈希基线。`dashboard.html` 既有本地路径位于基线历史（`6adb39c` 文件内容继承；`5ce1dc7` 已中性化当前文件），按 AGENTS §9 记录不回溯改写历史。原子性：每个提交只承载一个可解释行为（认证/start/Portal/注释清扫/台账），未夹带无关改动；测试与证据未提交；无 amend/rebase/filter-branch。
- **T62 最终评审**：主集成者对照 PLAN §11/DoD、实际 diff、自动测试、真实浏览器、双进程轮换/清空、文档与清理证据完成评审；所有技术任务 PASS。**待 owner（用户）验收/收口确认**；无 push/MR。未验证项见 §8。
- **交付物/临时产物**：主工作区仅 TASK/VALIDATION 台账（提交后干净）；沙盒 worktree/临时根/假 token/Chrome profile/日志已删除；无自建进程/监听端口；Orca 本轮 test tabs 已关闭；生产认证文件未变。

## 8. 保留的 FAIL / BLOCKED / 未验证项

- **FAIL/BLOCKED**：无。
- **未验证/已缩小范围（均已披露，不宣称通过）**：
  1. **视觉像素级一致与 390px 真实窄屏几何**（T21/T50/T52）：桌面 1213×744 真实 Chrome 语义/数据边界通过；与四张批准 PNG 的像素级一致、真正的 390px 窄屏布局未验证（仅源测试/既有 #118 响应式机制）。生产壳保留与文案差异（`Alive/Dead` vs `Running`、认证说明措辞、无 `↗`、窄屏外卡子注、无底部 JSON、无 holder badge）按 reviewer1-c P2-3 由主集成者显式接受为生产壳适配；若要求严格像素一致，需另开 T21 视觉返工。
  2. **B 页共享实例终端 WS 附着**（T53）：共享配置根使两 daemon 同见实例；B 页对共享实例显示 `Terminal connection unavailable`，未验证终端 WebSocket 附着；B 认证/API/页面会话继续正常，非认证失败。
  3. **真实 Tailscale/HTTPS 前置与多用户主机**：T51–T54 使用本机非回环 IP + 真实 Chrome；未验证 Tailscale Serve/HTTPS、外部 HTTPS 前置下 Open 的 protocol 取舍（PLAN §2.5 设计限制）、IPv6。
  4. **P2 留档（不阻断）**：`Portal.Stop()` 二次调用返回 nil（F-03）；`Config.DataDir` 写而不读；`isProcessAlive` 生产已死（仅测试）；排序末位 tiebreak 不可达；T21 静态守卫盲区（大小写/字段名/直接 Ident）；app 级 T22 共用合成 master token（异 token 由 Portal 级覆盖）；`-portal-port 0` 不可见；同 host Cookie 重放残余（PLAN §3 第 9 条）；`/api/list` registry 目录不可读返回空 200；5s 轮询可与 N×1s 探测重叠；`myworktree --help` usage 仍写 `mw`（cosmetic）；T22 app 级 B 旧 lease 401 按 cookie 已清→登录墙（显式重放 stateless lease 仍 200 属 T51 设计）。
  5. **历史遗留**：既有 `dashboard.html` 本地路径注释出现在基线及 `6adb39c` 文件内容，当前文件已在 `5ce1dc7` 中性化；不回溯历史。T14 测试中的合成 `192.168.1.5/1.9` 与 `/secret/home/linletian` 为测试字面量（公开 GitHub handle），保留并由评审记录。
- **生产影响**：未操作生产 token/配置/daemon/Portal；生产 `auth.json` 基线未变、`auth/` 仍不存在；无 push/MR；无未提交产品改动。

## 9. 追加：登录页项目提示（2026-12-18，用户确认后实施）

- **需求确认**：后台长期运行的 daemon 重启/远程登录后需认出是哪个项目；用户选择只显示**脱敏项目名**一句，不显示 daemonID、复制按钮或取 token 命令（token 应由用户自行预存）；Portal 与 daemon 登录页都写，英文，区别仅为“本 Portal 属于”与“当前登录项目”；演示确认后**去掉**原 `Enter your auth token to continue` 副标题。演示证据 `.task-issue139-evidence/login-hint-demo/`（临时 worktree `/tmp/ABC-project-XYZ`，当时主分支未动，演示已清理）。
- **实现（提交 `cae483a`，16 文件，+179/-9）**：
  - `internal/redact.ProjectLabel`：去首尾空白后按 Unicode rune 脱敏——≥9 前 3 + `***` + 后 3；5–8 前 1 + `***` + 后 1；≤4/空/纯空白 `***`；不暴露完整名。
  - Portal 登录卡片：`This Portal belongs to <masked repo_name>.`（`Config.RepoName`，HTML 转义）；daemon `/login`：`Currently signing in to project <masked project>.`（当前 daemon worktree basename，HTML 转义）。两页移除 `Enter your auth token to continue`；无 daemonID/复制/get-auth/token/其他 daemon。
  - 两页新增 `Cache-Control: no-store`（防 holder 迁移/daemon 重启后缓存旧身份）；Portal CSP style 哈希经 `go generate ./internal/portal` 重生成（`sha256-0U3dN+i4+mOZ4nzy+uAp1Ha830/+GvxyT1LehfNqX4U=`；script 不变，`gen.go` 未动）。
  - 登录失败文案、401/503 错误 body、POST /login 语义、Portal `/api/*`、Open URL 均不变；提示不是认证输入。
- **测试/门禁**（`login-hint/gate.log`、`login-hint/REPORT.md`）：新增 redact `TestProjectLabel`；Portal `TestPortalLoginProjectHint`（5 子测试：正常/短名/中文/`<`/`&`，HTML 转义、无占位符、无旧副标题、无完整项目名/daemonID/get-auth、no-store/CSP）；daemon `TestLoginPageProjectHint`（3 子测试同上）。Portal full 38.7s ok；app full 149.0s ok；redact ok。全仓：`gofmt -l internal cmd` 空、`go vet` 三包 0、`go build ./...` 0、`go test -count=1 -timeout 600s ./...` **154s 全部 ok**，无失败/复跑。
- **真实浏览器**：从改动后的临时 worktree `/tmp/ABC-project-XYZ` 构建单 daemon 沙盒（48131/48132，独立临时配置根）；真实 Chrome 159 非 headless 截图为 `login-hint/screens/portal-login-hint.png`、`daemon-login-hint.png`：两页均只显示标题 + 对应英文提示，无旧副标题；HTTP 复核 hint 正确、`no-store`、旧副标题不存在。清理：Chrome/daemon 停止、端口 48131/48132/9223 释放、worktree/临时根删除；生产认证基线与 `sandbox/live-baseline.json` 相等（`login-hint/production-auth-after.json`）。
- **文档同步**：`docs/PRD.md`（当前实现 + 验收条目）、`docs/ARCHITECTURE.md` §6.4（登录页提示边界/no-store/不泄露项）、`docs/API.md`（Portal Dashboard 页头与 `GET /login`）、`README.md`/`README.zh-CN.md`（Portal Dashboard 小节）、`AGENTS.md` §8 Portal 边界、`.github/copilot-instructions.md`、`CHANGELOG.md`（Unreleased 顶部 `feat(portal)`）。
- **未验证/边界**：未在 390px 窄屏重截新增提示（登录页既有响应式/字号变量未改；两页由完整单测/CSP 保护）；未改老版运行中 daemon/生产进程，升级重启后生效；其余 §8 残余边界不变。
- **提交**：`cae483a`（产品/测试/文档）+ 本台账提交；无 push/MR；工作区干净。

## 10. 推送与 PR（2026-12-18，用户明确要求）

- **授权变更**：此前仅授权本地原子提交（§0：不 push、不建 MR），§7/§8/§9 中“无 push/MR”为当时状态；2026-12-18 用户明确要求“推送并创建 PR 到 develop”，据此执行。
- **推送**：`git push -u origin fix/fix-issue139` → 新远端分支 `origin/fix/fix-issue139`（HEAD `cae483a` 起，含后续台账提交）。
- **PR**：**#170** — https://github.com/linletian/myworktree/pull/170；base `develop`（`0923a3c`），head `fix/fix-issue139`，状态 OPEN；标题 `feat: per-process auth, Portal metadata minimization, and login project hints (issue #139)`。PR 正文汇总每进程认证/CLI/Portal/登录提示、验证（全仓 154s 全绿、Portal/app/登录 hint 测试、真实 Chrome 截图）与残余未验证项；使用 `Refs #139`，不自动关闭 issue（T62 owner 验收待确认）。
- **最终预览沙盒清理**：登录页实时预览 daemon 停止、48131/48132 释放、`/tmp/ABC-project-XYZ` worktree 注销、`/tmp/i139-hint-live` 删除；生产认证基线与启动前相等；登记见 `.task-issue139-evidence/login-hint-live/LIVE.md`。
- **此后状态**：工作区干净；`T62` 保持未勾选（owner 验收/合并/issue 收口待用户）；无其它未推送改动。

## 11. PR #170 评审意见评估与处理（2026-12-18）

- **评审输入**：`gh pr view 170 --json reviews` — `linletian` **COMMENTED**（2026-12-18T07:57:56Z）；P0=0、P1=0，确认两条非阻断 P2；reviewer 另报告 Node 20 下 `internal/instance/opencode_web` 的 `TestBuildInjectScriptSingleServer` 因 `navigator is not defined` 失败，并已在 base `0923a3c` 单独复现，判定基线/环境问题。无 inline review comments（`pulls/170/comments` count=0）。
- **P2-1 评估：正确，已修（`2acc6f2`）**
  - 原 `internal/cli/cli.go:833` 启动横幅提示 `mw config get-auth --instance <daemonID>`；`get-auth` 默认掩码，首次浏览器登录需要完整 token，该命令不能直接取得可用值；Portal 启动日志已带 `--reveal`。
  - 处理：`startupAuthTokenBanner` 改为 `mw config get-auth --instance <daemonID> --reveal`；注释说明“显式 reveal 才能取完整 token，横幅自身仍不打印 token”；`TestStartupAuthTokenBanner_NamesInstanceCarriesNoToken` 增加“命令可直接使用（含 `--reveal`）”断言，保留 token 窗口泄露穷举与 AST 护栏；PRD/ARCHITECTURE/API/CHANGELOG 同步。未在横幅中打印 token 或片段，未改变 get-auth 掩码默认行为。
- **P2-2 评估：正确，已修注释（`2acc6f2`）**
  - 核实接线：`internal/app/app.go:851` `instanceMgr.AuthToken = opencodeToken`（`opencodeAuthToken` = `--opencode-auth` 或独立内存默认）；`opencode_web/driver.go:135/167` 用 `params.AuthToken` 作为上游 `OPENCODE_SERVER_PASSWORD`/Basic Auth；main/dsh/Portal 客户端 gate 不读它。`t12a_new_token_test.go:168` 已有 `instanceMgr.AuthToken == opencodeAuthToken` 断言，实现接线正确。
  - 原 `framework.Manager.AuthToken`（`manager.go:63-66`）与 `SpawnParams.AuthToken`（`kind.go:41`）注释仍称 “myworktree bearer token / reused as upstream password”，会误导后续 kind 把上游凭据当客户端 bearer；`driver_smoke_test.go:87` 注释同步澄清。处理：仅更新三处注释，明确字段只承载 opencode 上游凭据、绝不作为 main/dsh/Portal 客户端 gate 凭据；不改字段名/行为/接线（reviewer 也建议重命名可另做）。
- **Node 20 `TestBuildInjectScriptSingleServer`**：属 reviewer 已复现的 base/环境问题；本次未改 `BuildInjectScript` 或 `opencode_web` 运行代码；当前 Node 24 环境此前全仓门禁通过；不纳入本次修复。
- **修复后验证**（`.task-issue139-evidence/pr-review-170/`）：`go test -count=1 ./internal/cli/` ok 0.398s（含新 banner 断言）；`./internal/framework/` ok 4.546s；`gofmt -l internal cmd` 空；`go vet ./internal/cli/ ./internal/framework/ ./internal/instance/opencode_web/` exit 0；`go build ./...` exit 0。修复后一次全仓 `go test -count=1 ./...` 中 `TestStartOpencodeWebEndToEnd` 在全仓并发负载下报 `port not populated within 15s`（`pr-review-170/gate.log`）；该失败项单独复跑 **PASS**（V1 5.94s / V2 5.86s，`opencode-rerun.log`），与本次 banner/注释改动无代码路径关系；改动前 `945ef02` 的全仓门禁为 154s 全绿。未无条件重跑全仓。
- **回复**：已在 PR #170 发表评论逐条确认评估、修复 commit `2acc6f2`/台账 `778a60e`、文档/测试与上述基线/超时说明，并请求 re-review：https://github.com/linletian/myworktree/pull/170#issuecomment-7834426312（`linletian`，2026-12-18T08:07:05Z）。T62 仍待 owner 验收/合并/issue 收口。

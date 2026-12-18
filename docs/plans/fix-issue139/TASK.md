# Issue #139 开发任务清单

> **配套计划**：[PLAN.md](PLAN.md)<br>
> **日期**：2026-12-17<br>
> **状态**：D1 已签署（2026-12-17，见 PLAN §4.1.1）；T02–T04 设计门禁进行中；产品实现与验证任务未开始<br>
> **目标**：把每进程 token/Cookie、Portal self/external 最小元数据、独立新窗口认证和相关验收拆成可独立派发、可核实的窄任务。

## 0. 执行规则

### 0.1 派单与依赖

- 每个任务必须连同 PLAN 对应章节、本任务卡和仓库 `AGENTS.md` 一起派发；执行者不得仅凭任务标题扩大范围。
- 依赖按任务 ID 判断，卡片物理顺序不代表可以并行。无依赖任务也不得在同一工作区并发修改相同文件。
- 需要并行时使用独立 worktree，由主集成者串行合并并审查实际 diff；子 agent 报告不是验收证据。
- 任务不等于 commit。只有用户明确要求时才提交，且按 PLAN §8 保持原子行为，不自行 amend/rebase。
- 发现范围外问题只记录现象、影响和最小复现，不顺手修复。

### 0.2 主集成者职责

1. 核对前置任务证据和实际文件后再派下游任务。
2. 为执行者明确基线、工作区、允许文件、验证预算和清理责任。
3. 统一维护本清单状态和实施后的 `VALIDATION.md`；普通实现 agent 不改这两个状态文件。
4. 对照实际 diff 和命令输出登记证据，敏感原始材料不进入 Git。
5. 返工回到拥有该行为的任务，只重跑直接受影响检查；最终交付再执行一次全仓门禁。
6. 未执行、环境不可用或证据不足时标为 BLOCKED/INCONCLUSIVE，不能写成 PASS。

### 0.3 全局禁止事项

除非任务明确列出沙盒例外，所有执行者均不得：

- 读取、输出、轮换、清空或删除真实认证 token；不得对生产配置执行 `mw config set-auth/clear-auth/regen`；
- 把 token、lease、签名材料放进 argv、日志、截图、测试失败输出、设计稿、VALIDATION 或提交；
- 使用生产 daemon、生产端口或生产 Portal 做试验；不得启动 Headless Chrome 替代要求的真实浏览器；
- 新增 Portal 批量 token 校验、跨 daemon SSO、handoff、代签 lease 或目标实例反代；
- 改变 #143 的 Cookie TTL、purpose/audience 结构、长连接关闭协议或实例存活语义；
- 修改冻结的 iPadOS 主 UI 兼容机制、设计稿、诊断或验收口径；
- 新增第三方依赖、通用框架、诊断系统或无关重构；
- 自动导入、迁移或删除 legacy 全局 token，也不回溯改写历史提交。

### 0.4 FigCraft 约定

- 默认使用 `figcraft-cli mcp --headless`，确定性批处理用 `run`，导出用 `render`/`export`；GUI 只在确需观察当前窗口时使用。
- 本机直接调用 Flatpak 内 `figcraft-cli` 时必须指定已存在的 automation read/write roots，写根只覆盖本目录设计输出，不另改 Flatpak override。
- T03 必须实际 `info` 重开并导出四张 PNG；工具失败时任务保持 BLOCKED，不能手写“已验证”。

### 0.5 统一完成证据

每个任务至少返回：

```text
任务 ID：
基线 / 工作区：
实际修改文件：
实现或决策摘要：
执行的验证命令与结果：
逐项完成判据：
未验证 / 风险 / 范围外发现：
进程、端口、缓存与临时资源清理：
```

## 1. 依赖总览

| 阶段 | 任务 | 开始前提 |
| --- | --- | --- |
| 产品签署与设计 | T01–T04 | T01 解锁后端；T04 解锁 Portal UI |
| token store 与 daemon | T10–T13 | D1 已签署，按 store → loader → 接线 → 空 token 顺序 |
| CLI | T14–T15 | T14 依赖 store；T15 可独立修复但不得与 T14 混提交 |
| Portal | T20–T22 | T20 依赖 daemon token 接线；T21 另需设计批准 |
| 集成回归 | T30–T32 | 对应实现完成后 |
| PRD、架构/API 与当前文档 | T40–T42 | 行为已确定；按 PRD → ARCHITECTURE/API → 用户与协作文档顺序收口 |
| 针对性验证 | T50 | 实现、集成回归和文档完成 |
| 独立沙盒 | T51–T54 | 专项授权后串行执行，T54 必须清理 |
| 最终交付 | T60–T62 | 沙盒返工已收口，最终门禁和隐私检查完成 |

## 2. Phase 0：产品与设计

- [x] **T01 — 签署 D1 产品语义并记录实施基线**
  - **执行者**：产品 owner + 主集成者。
  - **依赖**：无。
  - **允许修改**：仅 PLAN 的 D1 签署记录、必要的契约同步修订和本任务状态。
  - **执行**：逐项确认 PLAN §4.1 的九项默认决策，重点包括进程生命周期 token、重启换 audience/默认换 token、0600 每进程文件、空 token fail-closed、强制 `--instance`、显式 reveal、external 最小字段、`-portal-port 0` 不出现在列表、状态码/无 `WWW-Authenticate` 取舍和升级重启。
  - **禁止**：不得由计划作者或实现 agent 代签；不得在此任务修改产品代码。
  - **验证**：PLAN §2、§4.1、任务卡和验收矩阵一致；记录实际 HEAD、分支和工作区状态，不虚构“干净基线”。
  - **完成判据**：owner 明确 APPROVE 或给出已同步落盘的修订版；此后 T10–T15、T20 才可开始。
  - **状态（2026-12-17，主集成者登记）**：owner 在本任务会话逐项确认 PLAN §4.1 九项默认决策，结论 **APPROVE**（按原文、无修改）；实施基线 `bdf72d2`，工作树干净；同时授权按 PLAN §8 做原子本地提交，以及 T51–T54 独立沙盒/真实浏览器验收。签署记录见 PLAN §4.1.1。T04 的 Portal 设计批准仍待完成。

- [x] **T02 — 制作 Portal self/external 设计源文件**
  - **执行者**：设计工程师/agent。
  - **依赖**：T01。
  - **允许修改**：只新增 `design/portal-process-scope.figcraft`。
  - **执行**：制作 PLAN §4.2 的 notes、桌面 self/external、新窗口独立认证、窄屏 external 四个画面；标明后端字段白名单和普通无凭据 Open。
  - **禁止**：不得改 `dashboard.html`；不得使用真实 token、主机名、本机路径、私网 IP 或项目名；不得修改冻结的主 UI 设计。
  - **验证**：逐画面核对所有状态和决策标注；本任务不宣称 info 重开或 PNG 导出通过。
  - **完成判据**：源文件和四画面清单交 T03。
  - **状态（2026-12-17，主集成者登记）**：设计 agent（docs 路由 `kimi-cn/k3.1-pro`）在独立 worktree 完成 `docs/plans/fix-issue139/design/portal-process-scope.figcraft` 与四画面；经主线程合并，worktree 已移除。

- [x] **T03 — 重开设计并实际导出四张 PNG**
  - **执行者**：设计工程师/agent。
  - **依赖**：T02。
  - **允许修改**：设计源文件为重开/导出所必需的修正，以及 PLAN §4.2 指定的四张 PNG。
  - **执行**：使用 headless FigCraft `info` 重开，再实际 `render`/`export`；检查文件非空、尺寸合理、画面与源文件一致。
  - **禁止**：工具不可用时不得假报 PASS；不得启动浏览器替代导出。
  - **验证**：记录工具、命令、退出码、重开结果、PNG 清单和尺寸；敏感信息扫描为零。
  - **完成判据**：info PASS 和四张真实 PNG 全部存在，交 T04 审批。
  - **状态（2026-12-17，主集成者登记）**：`info` 退出 0（1 页、topLevel=4、missingFonts=[]、四 FRAME 匹配）；四张 PNG 实际 `export --format png --scale 1` 退出 0，尺寸 1400×1580 / 1440×1080 / 1600×1120 / 390×844，非空；主线程独立重开 `info` 通过；详见 VALIDATION §2 与 `.task-issue139-evidence/design/`。

- [x] **T04 — 仲裁审批 Portal 设计并开启 UI 门禁**
  - **执行者**：仲裁（owner 委托）+ 主集成者；owner 保留最终接受权。
  - **依赖**：T03。
  - **允许修改**：仅 PLAN/TASK 的设计确认记录、`ui/portal-process-scope/` 正式设计档与 `ui/README.md` 登记；视觉返工回到 T02/T03。
  - **执行**：仲裁逐张确认 self 详情、external 遮罩、独立认证说明、Open 入口和窄屏行为，对照 PLAN §2.4/§2.5/§4.2 与源文件/实际 PNG；通过后主集成者把正式档放到 `ui/` 下。
  - **禁止**：agent 自审不能替代仲裁；不得借审批扩大 iPadOS 范围；不得在通过前修改 `dashboard.html`。
  - **完成判据**：仲裁对四张 PNG/源文件明确 `APPROVE`，正式档在 `ui/` 下；T21 才可开始。
  - **状态（2026-12-17，主集成者登记）**：仲裁 `kimi-cn/k3.1-pro` 结论 **APPROVE**（四画面 PASS；T04-01 导出证据隐私阻塞已关闭，设计交付物 hash 未变）；正式档已落 `ui/portal-process-scope/` 并登记 `ui/README.md`；T21 门禁开启（仍待 T20）。

## 3. 每进程 token store 与 daemon 接线

- [x] **T10 — 实现安全的每进程 token 文件 store**
  - **执行者**：后端工程师/agent。
  - **依赖**：T01。
  - **允许修改**：新增 `internal/config/process_auth.go` 和 `process_auth_test.go`；如需调整既有 config 文件，仅限复用原子写原语。
  - **执行**：实现与 mint 完全一致的 64 位小写 hex 实例 ID 校验、`<config>/myworktree/auth/<daemonID>.json` 路径、0700 `auth/` 目录、Load、0600 原子 Save 和仅自身 Delete；启动/显式写入对预存在过宽目录执行 `Lstat` + `Chmod(0700)`，失败则拒绝，运行 Load 不自动 chmod；Load/Save/Delete 拒绝符号链接和非普通文件，Save 使用同目录唯一 `O_CREATE|O_EXCL` 临时文件并清理失败残留；区分启动创建与运行缺失。
  - **禁止**：不得读取或修改真实配置；不得让 Load 自动生成 token；不得提供按目录批量删除。
  - **验证**：临时目录覆盖空/`.`/`..`/分隔符/超长 ID、目录与文件权限、预存在 0755 目录的启动收紧和运行 Load 拒绝/不改权限、符号链接、非普通文件、唯一临时文件清理、原子写、缺失、损坏和删除边界；process Load 缺失必须返回错误，不得沿用 legacy `config.Load()` 的“缺失=空”。
  - **完成判据**：`go test ./internal/config/` 通过，测试失败输出无 token 值。
  - **状态（2026-12-17，主集成者登记）**：T10 实现与 23 个新测试完成（`go test ./internal/config/` 通过）；批 B 独立 tester-b 回归与 **Slice A 评审 2 APPROVE / 评审 1 无 P0/P1-A1 归属 T14** 已核对 store 权限/原子写/符号链接/只删自身；P2 残余（中间 `myworktree` 符号链接未检）记录为同用户威胁模型下加固项。

- [x] **T11 — 提供绑定明确实例 ID 的认证 loader**
  - **执行者**：后端工程师/agent。
  - **依赖**：T10。
  - **允许修改**：`internal/authn` 中 loader 适配文件和直接测试；本任务不改 Revocation/Poller/Lease 算法。
  - **执行**：新增 process config loader，保持原始 token 字符串和错误分类；为后续删除无参数全局 loader 做准备。
  - **禁止**：不得在 loader 内写文件、自动初始化或回退到另一个实例；不得新增文件 watcher。
  - **验证**：fake filesystem/临时目录证明同值、异值、空值、缺失和损坏投影正确；两个 loader 不共享状态。
  - **完成判据**：`go test ./internal/authn/` 通过，现有代际测试不回归。
  - **状态（2026-12-17，主集成者登记）**：T11 `ProcessConfigLoader(daemonID)` 与直接测试完成、旧 `ConfigLoader` 移除；`go test ./internal/authn/` 与 `-race` 通过；批 B tester-b 回归通过。

- [x] **T12 — 分离启动凭据并把 daemon 认证中心绑定本进程**
  - **执行者**：后端工程师/agent。
  - **依赖**：T11。
  - **允许修改**：`internal/app` 的 Config、进程初始化、auth lifecycle、validateSecurity、Start/Shutdown 及直接测试；`internal/cli/cli.go` 的启动 flags；opencode driver 的字段接线；`internal/instance/dsh_web/proxy.go` 与直接测试仅删除已无读取者的 `ProxyConfig.AuthToken` 启动快照及过时注释；`internal/portal/portal.go` 仅更新启动横幅的认证措辞（`Config.AuthToken` 字段的删除移交 T20 并随其测试一起做，避免在 T12 撕裂 Portal 测试面）。
  - **执行**：按 PLAN §6.B 区分客户端初始 token 与 opencode token；生成 daemonID 后初始化自己的 store；main/dsh/Portal 共用该 loader；删除生产全局 fallback 和无读取者的 Portal/dsh 快照；opencode 默认独立内存随机凭据。Shutdown 停止新请求和后台 loader 使用方，普通请求沿用 5 秒上限，长连接不等待自然结束；仅在成功关闭且所有 loader 使用方退出后删除自己的 token 文件，超时/错误保留文件并警告。
  - **执行拆分（2026-12-17 主线程）**：T12a = Config 拆分、进程 token 初始化、loader 注入、opencode/dsh/Portal 接线、CLI 启动 flags/横幅与直接测试；T12b = Shutdown 生命周期（停新请求、5 秒普通请求等待、长连接不等待自然结束、成功才删自身文件、超时/错误保留并告警）与直接测试。两小批同属 per-process token 行为提交。
  - **启动 flags 口径**：`--auth` 显式提供时按原值初始化（含显式空值，须能区分“未提供”与“显式空串”，如 set 标记/指针）；未提供时生成 32 字符 hex 并写入本进程文件。`--opencode-auth` 未提供或为空时生成独立内存随机凭据，不写任何客户端 token 文件。
  - **失败清理**：`New` 在自身 token 文件创建后若后续初始化失败、或 `Start` 失败，清理本实例自建的 poller/文件等资源（不触碰其他 daemon/legacy 文件）；清理失败输出 token-free 警告。
  - **主线程接缝决定（2026-12-17）**：保留现有公开 `Shutdown()` 调用兼容性，可在 `internal/app` 内增加 unexported 的关闭结果/长连接关闭信号；5 秒等待只约束普通 HTTP 请求，TTY/SSE/WebSocket 等已建立长连接不得让其自然结束拖延删除；删除自身 token 文件前确认 loader 使用方已退出，任何关闭错误或普通请求超时均保留 0600 文件并输出 token-free 警告。
  - **禁止**：本任务不修改 Portal list DTO 或 dashboard；不得保留启动写 legacy 全局 token 的路径。
  - **验证**：两个 Server 使用不同文件和 token；显式/自动初始化只写本进程文件；legacy 全局文件内容、mtime 不变；opencode token 不通过任何客户端 gate。
  - **完成判据**：受影响 app/cli/opencode 测试通过，启动横幅无 token 值或片段。
  - **状态（2026-12-17，主集成者登记）**：T12a 与 T12b 实现/自测完成；主线程独立复跑 `gofmt`、`go test -count=1 ./internal/app/ ./internal/portal/`（113.4s / 35.2s）及此前六包均通过；T26/T33 基线漂移已仅做测试对齐。详见 VALIDATION §3；独立 tester/双评审待批次执行。

- [x] **T13 — 将每进程空 token 与读失败语义接入所有 gate**
  - **执行者**：后端工程师/agent。
  - **依赖**：T12。
  - **允许修改**：`internal/app`、`internal/portal`、`internal/instance/dsh_web` 的认证决策与直接测试。
  - **执行**：实现 PLAN §2.2：空 token 撤销本进程旧连接并拒绝所有非 loopback 新会话；读失败保持旧连接、新会话 503；loopback 和 401/400/503 入口差异按契约处理。
  - **禁止**：不得改变 Cookie TTL、WS/SSE 协议或实例生命周期；不得把读失败当作 token mismatch。
  - **验证**：main 无凭据 200 反回归、POST login 的空 token 400/错误 token 401/读失败 503、Portal auth/list、dsh gate 和 A/B 隔离矩阵。
  - **完成判据**：受影响包测试通过，#143 撤销/到期直接测试保持通过。
  - **状态（2026-12-17，主集成者登记）**：实现与自测完成（app 106.8s/portal 35.3s/dsh 29.9s 全绿；主线程 T13 focused 4 PASS）；空 token 不计失败限流；T46 首轮 flake 已单列记录。详见 VALIDATION §3；独立 tester/双评审待批次执行。

## 4. CLI 行为

- [x] **T14 — 将 config auth 命令改为显式实例寻址**
  - **执行者**：后端工程师/agent。
  - **依赖**：T10、T12。
  - **允许修改**：`internal/cli/cli.go`、必要的 CLI 辅助文件和 `internal/cli` 测试。
  - **执行**：为 get/set/regen/clear 增加严格 `--instance`；get 增加显式 `--reveal`；set/regen 只写目标 process store；clear 必须原子保留合法 `{"auth_token":""}` 文件，不得删除文件；交互式配置给出明确目标选择。
  - **禁止**：缺少 ID 时不得默认当前 repo或唯一进程；不得写 legacy 全局 token；错误和日志不得泄露真实路径或 token。
  - **验证**：缺失/重复/非法 ID、默认掩码、显式 reveal、隐藏输入、确认、clear 后文件仍存在且为合法空 token JSON，以及操作 A 时 B 和 legacy 文件不变。
  - **完成判据**：`go test ./internal/cli/` 通过，命令帮助与 PLAN 语法一致。
  - **状态（2026-12-17，主集成者登记）**：实现与 14 个新测试完成；主线程独立复跑 `go test -count=1 ./internal/cli/` 24 PASS。文档已补记 get/regen 读已存在目标、set/clear 缺失时创建；set 不一致返回 error、clear 缺失创建、regen 缺失报错均为已记录口径。详见 VALIDATION §3；独立 tester/双评审待批次执行。

- [x] **T15 — 修复 `mw start <flags>` 参数分派**
  - **执行者**：后端工程师/agent。
  - **依赖**：T01；与 T14 串行修改 CLI。
  - **允许修改**：`internal/cli/cli.go` 的 start 分派/参数校验和直接测试。
  - **执行**：单独剥离 `start`，裸 flags 形式保持兼容；多余位置参数明确报错。
  - **禁止**：不得在此任务改变 token 语义或其他子命令解析；不得与 T14 混成一个行为提交。
  - **验证**：表驱动覆盖 `mw --listen ...`、`mw start --listen ...`、portal/open/opencode flags 和非法位置参数；可用窄解析 seam 避免启动长期进程。
  - **完成判据**：两种形式解析结果相同，非法输入非零/返回错误，直接测试通过。
  - **状态（2026-12-17，主集成者登记）**：实现与 10 个新 top-level 测试完成；主线程复跑 `go test -count=1 ./internal/cli/` 通过；`--help`/未知 flag 退出码 2→1 已记录；T15 代码 hunk 与 T14 分离信息见证据。详见 VALIDATION §3；独立 tester/双评审待批次执行。

## 5. Portal 最小元数据与新窗口

- [x] **T20 — 用 typed DTO 实现 self/external 服务端字段白名单**
  - **执行者**：后端工程师/agent。
  - **依赖**：T12。
  - **允许修改**：`internal/portal/portal.go` 和 Portal 后端测试；本任务同时删除已无读取者的 `portal.Config.AuthToken` 字段及其测试 fixture，不改 `dashboard.html`。
  - **执行**：以当前 holder instanceID 判定唯一 self；external 只序列化 `scope`、`repo_name`、`open_port`；在 `/api/list` 的 `withAuth` 入口、任何认证提前返回前设置 `Cache-Control: no-store`；按 PLAN §2.4 先按内容 ID 去重再校验文件名，并实现 alive 与 open_port 分离、无效端口零探测和每行至多一次 1 秒 TCP 探测。
  - **禁止**：不得输出 external 的 PID、path、repo hash、instance ID、started_at、alive 或认证状态；不得新增 Portal→daemon 认证 RPC。
  - **验证**：真实注册 fixture + 敏感标记值检查响应 body；allowed-keys、handleList 成功及 withAuth 401/503 no-store/无名称详情、同 repo 多进程、文件名/内容 ID 不一致、内容 ID 去重后 holder 重复 503、空名称、非整数/越界端口、PID 死亡/TCP 失败 open_port=0、self stale 详情保留、无效端口零探测和每行至多一次探测；全程无 panic 或多 self。
  - **完成判据**：`go test ./internal/portal/` 通过，响应证明后端省略字段而非置空。
  - **状态（2026-12-17，主集成者登记）**：T20a（typed DTO/畸形/去重/探测/no-store）+ T20b（删除 Config.AuthToken 与 fixture 迁移、结构守卫）完成；builder 实跑 portal 105 PASS（32.8s）、T52 focused 13.7s；见 VALIDATION §3。批测试/双评审待 Portal 批。

- [x] **T21 — 按批准设计实现 Portal 两种行和安全 Open**
  - **执行者**：前端工程师/agent。
  - **依赖**：T04、T20。
  - **允许修改**：`internal/portal/dashboard.html`、`internal/portal/csp_gen.go`（inline JS/CSS 变更后由 `go generate ./internal/portal` 重新生成，必须随改动提交）和直接 UI/source 测试；不得修改 `gen.go` 的哈希生成逻辑。
  - **执行**：self 保持现有详情；external 只显示名称、固定隐藏占位、独立认证说明和 Open；以当前页面 protocol/hostname + open_port 构造 `/` URL；加入 noopener、noreferrer 和 no-referrer。
  - **禁止**：不得从 registry 使用任意 host/URL；不得附 token、lease、query、fragment 或 postMessage；不得只加 CSS 遮罩而后端仍全量下发。
  - **验证**：真实 served source/现有测试模式覆盖两种行、URL、rel、textContent、空列表、不可用入口和窄屏。
  - **完成判据**：Portal 直接测试通过，实际渲染与四张批准 PNG 一致。
  - **状态（2026-12-17，主集成者登记）**：独立 worktree 实现并合入主工作区（`dashboard.html`/由 `go generate` 重生成的 `csp_gen.go`/`portal_lease_test.go` 1 行/`dashboard_scope_test.go` 6 源测试；92 PASS）；合并后 Portal 34.6s 通过。**真实渲染/窄屏几何与四张批准 PNG 的视觉核对待 T52/T50**。T52/T50 后：桌面 1213×744 真实 Chrome 语义/数据边界通过；视觉/文案与 PNG 的差异（生产壳保留、Alive/Dead vs Running、认证说明措辞、无 ↗、外卡 extra 子注、无底部 JSON）按评审 P2-3 由主集成者显式接受为生产壳适配；像素级一致与 390px 窄屏几何**未验证**（见 VALIDATION §6/§8）。

- [x] **T22 — 验证 Portal holder 迁移、logout 和 Cookie 边界**
  - **执行者**：后端工程师/agent。
  - **依赖**：T20；UI 相关断言另依赖 T21。
  - **允许修改**：`internal/portal`、`internal/app` 的 Portal bridge/multi-daemon 直接测试；仅在测试暴露接线错误时回到 T12/T20。
  - **执行**：覆盖 holder A→B 后只接受 B token、唯一 self 切换、旧 A Portal lease 失效；logout 只清当前 Portal/legacy Cookie。
  - **禁止**：不得为通过测试引入跨 daemon SSO 或清除其他 main/dsh Cookie。
  - **验证**：双 Portal/双 Server 和同 host CookieJar 测试。
  - **完成判据**：迁移和 logout 矩阵全绿，其他 daemon 会话不受影响。
  - **状态（2026-12-17，主集成者登记）**：`portal_migration_test.go` + `TestT22PortalSelfSwitchAndBLogoutMatrix` 完成；portal 106 PASS（44.3s），app focused 30.8s；零生产改动；见 VALIDATION §3。批 C 双评审/独立测试进行中。

## 6. 集成与回归

- [x] **T30 — 建立双 daemon token、轮换和 Cookie 隔离矩阵**
  - **执行者**：测试工程师/agent。
  - **依赖**：T13、T14、T20、T22。
  - **允许修改**：`internal/app`、`internal/authn`、`internal/portal` 的直接集成测试；发现生产缺陷时返工原任务，不在本卡顺手改实现。
  - **执行**：覆盖 PLAN §7.1 的 A/B token、legacy 全局无效、A 轮换不影响 B、A clear 保留合法空 JSON 且 fail-closed、运行期文件缺失为 503 且不自动重建、同 host Cookie 共存和实例/listener 保留。
  - **禁止**：不得使用真实用户配置或在测试失败时打印 token。
  - **验证**：真实 `httptest`、双 Server/Authority、现有 TTY/SSE/opencode/dsh 撤销测试；认证核心 race。
  - **完成判据**：矩阵逐项有结果，无 A/B 交叉代际或会话影响。
  - **状态（2026-12-17，主集成者登记）**：tester-c 独立审计 PASS（focused app 26 PASS、config/authn/cli focused、T52 矩阵映射）；见 VALIDATION §3/批 C。

- [x] **T31 — 覆盖损坏、丢失、启动失败、Shutdown 和重启生命周期**
  - **执行者**：测试工程师/agent。
  - **依赖**：T13、T14。
  - **允许修改**：config/authn/app/cli 的直接测试；生产返工回到 T10–T14。
  - **执行**：证明运行中文件缺失/损坏不自动重写，新会话 503、旧连接继续；Start 失败只清自身资源；Shutdown 普通请求 5 秒有界等待、长连接不等待自然结束且无后续 loader，成功路径最后删文件，超时/错误路径保留文件且不因删除制造 503；A 重启新 ID/token 使旧 token/lease 失效而 B 不变。
  - **禁止**：不得自动删除外部或异常退出残留文件来简化测试。
  - **验证**：注入 RNG/loader/clock 和临时目录，检查文件内容、权限和代际。
  - **完成判据**：生命周期矩阵全绿，无跨实例文件删除。
  - **状态（2026-12-17，主集成者登记）**：tester-c 独立审计 PASS（T12b 全套、portal Stop、T52Restarted、config/authn 冻结快照）；见 VALIDATION §3/批 C。

- [x] **T32 — 做 Portal 数据泄漏与入口安全专项回归**
  - **执行者**：安全评审 + 测试工程师/agent。
  - **依赖**：T21、T22、T30。
  - **允许修改**：Portal/app 直接测试和 VALIDATION；产品缺陷回到 T20/T21。
  - **执行**：对原始 JSON、HTML、JS 状态和 Open URL 做字段/敏感标记审查；验证未登录无名称、external 无详情、handleList 成功和 withAuth 401/503 均 no-store 且错误无详情、文件名/内容 ID 不一致及重复 holder 不产生多 self、无凭据 handoff、无任意外部 host。
  - **禁止**：不能只用截图判断安全；不能读取生产 registry 作为测试 fixture。
  - **验证**：自动化 allowed-keys + body 标记扫描 + 真实 served source；记录残余共享字段仅为名称、scope、open_port。
  - **完成判据**：所有禁用字段和凭据标记零命中，Open 安全属性有实际断言。
  - **状态（2026-12-17，主集成者登记）**：tester-c 独立 overlay 探针 + focused 49 PASS（T32 PASS）；reviewer2-c T32 安全结论 PASS；见 VALIDATION §3/批 C。

## 7. PRD、架构、API 与当前文档

> **文档提交归属（2026-12-17 主线程决定，依据 PLAN §6.F/§8）**：PRD/ARCHITECTURE/API 的认证章节随每进程 token 行为提交；`mw start` 章节随独立 CLI 修复提交；Portal 章节随 Portal 行为提交。T40–T42 仍执行最终一致性审查并补齐剩余章节，不以“未到 T40”为由让行为提交缺失其直接契约。

- [x] **T40 — 更新 PRD 的产品契约与验收标准**
  - **执行者**：产品 owner + 文档工程师/agent。
  - **依赖**：T15、T21、T30、T31、T32。
  - **允许修改**：仅 `docs/PRD.md` 的直接相关认证、opencode/dsh 凭据、Portal 和验收条目。
  - **执行**：同步文首定位、§2 目标、§4 术语、§6 安全、§7 当前实现状态和 §8 验收标准；明确每进程 token 文件、lease Cookie、实例化 CLI、空 token fail-closed、A/B 轮换隔离、opencode/dsh 凭据归属、self/external 数据边界、无凭据 Open 和 holder 迁移；保留同 host Cookie 残余风险、`-portal-port 0` 不可见性和状态码/无 `WWW-Authenticate` 取舍。
  - **禁止**：不得只追加 issue #139 链接而保留冲突正文；不得修改无关产品条目；对应行为尚未实现时不得提前写成“已实现”。
  - **验证**：重点检查现有 `docs/PRD.md:3`、`:45-48`、`:75-82`、`:111-119` 的旧全局 token、`mw_token`、统一 opencode token、Portal 全量列表和旧验收描述均已按最终行为更新；与 PLAN §2 和实际代码逐项一致。
  - **完成判据**：PRD 产品规则与验收可独立指导本次交付，不再要求读者从计划文档推断当前产品契约。
  - **状态（2026-12-17，主集成者登记）**：docs-auth（认证/start）+ docs-portal（Portal，80+/32-）两批已合并；docs 评审核对与实现/状态码/字段一致，未虚称浏览器验收；T42 补端口类型边界。见 VALIDATION §5。

- [x] **T41 — 更新 ARCHITECTURE 与 API 主文档**
  - **执行者**：架构负责人 + 文档工程师/agent。
  - **依赖**：T40。
  - **允许修改**：仅 `docs/ARCHITECTURE.md` 和 `docs/API.md` 的直接相关章节。
  - **执行**：ARCHITECTURE 记录 process store 权限/符号链接/临时文件规则、daemonID/loader 接线、opencode 分离、撤销作用域、legacy 配置边界、5 秒 Shutdown/超时保留文件边界、同 host Cookie 残余风险和 Portal alive/open_port、typed DTO/no-store/内容 ID 去重与文件名校验数据流；API 记录 login 状态码、list schema、字段白名单、withAuth no-store、1 秒×有效行数的串行探测上界、Cookie/audience、holder 迁移和普通 Open。
  - **禁止**：不得复制 PRD 代替技术细节；不得记录尚未实现的字段或状态码；不得改其他 API 契约。
  - **验证**：对照实际 struct、route、loader 和状态码逐项核对；`GET /api/list` 示例中的 external 只含 `scope`、`repo_name`、`open_port`，禁用字段不出现在示例正文。
  - **完成判据**：架构和接口主文档足以让维护者理解数据边界并实现客户端，不再与代码冲突。
  - **状态（2026-12-17，主集成者登记）**：ARCH/API 认证、start、Portal §6.4、Open/迁移/logout 已同步；旧全量列表与 `?directory=` 主文档清零；双评审逐键核对；见 VALIDATION §5。

- [x] **T42 — 同步用户文档、协作规则与受影响旧注释**
  - **执行者**：主集成者 + 文档工程师/agent。
  - **依赖**：T41。
  - **允许修改**：`README.md`、`README.zh-CN.md`、`CHANGELOG.md`、`AGENTS.md`、`.github/copilot-instructions.md` 和受影响源码注释；同步 TASK 状态。
  - **执行**：记录用户可操作的实例化 CLI、重启换 audience/默认换 token、升级停旧 daemon 和独立 Open；README/CHANGELOG 明确 `--auth`/`--opencode-auth` 的 argv 暴露和崩溃残留 token 文件由操作员确认进程退出后清理；更新 AGENTS §8 沙盒认证规则和 copilot 安全说明；扫描并修正现行代码中的旧语义注释。
  - **禁止**：不得用 README 更新替代 T40/T41；不得回写 #143 历史计划/证据制造当时已支持的假象；不得保留“全局 token 热读”“-auth 仅 opencode”或“空 token 放开 main”的现行说明。
  - **验证**：逐项搜索旧措辞并核对实际代码；中英文 README 命令一致，AGENTS 沙盒步骤不会操作生产或错误的认证域。
  - **完成判据**：PRD、架构、API、用户文档、协作规则和代码注释形成一致交付，历史文档未被改写。
  - **状态（2026-12-17，主集成者登记）**：8 文件文档两批已合并；T42 注释/隐私清扫（14 文件，`5ce1dc7`）完成：旧 auth.json/ConfigLoader/pass-through/gate-off/?directory= 注释更新、dashboard 既有本地路径中性化+CSP 重生成、T22 失败输出 sanitize、端口类型边界补注；`go test` 验证；见 VALIDATION §5。
  - **追加（2026-12-18，用户确认）**：登录页项目提示（Portal `This Portal belongs to <masked>.` / daemon `Currently signing in to project <masked>.`，移除 `Enter your auth token to continue`，`redact.ProjectLabel` 脱敏，两页 no-store）实现并同步 PRD/ARCHITECTURE/API/README/AGENTS/copilot/CHANGELOG；提交 `cae483a`；全仓门禁 154s 全绿 + 真实浏览器截图；见 VALIDATION §9。
  - **PR #170 评审追加（2026-12-18）**：reviewer 两条 P2 均确认成立并已修（启动横幅 `--reveal` 可直接取 token；framework `AuthToken` 注释明确为 opencode 上游凭据，非客户端 bearer）——提交 `2acc6f2`；PRD/ARCH/API/CHANGELOG 同步；见 VALIDATION §11。

## 8. 自动验证与独立沙盒

- [x] **T50 — 执行针对性测试、race 和设计对照**
  - **执行者**：主集成者 + 测试执行者。
  - **依赖**：T42。
  - **允许修改**：VALIDATION 和为修复本计划缺陷回到原任务产生的返工。
  - **执行**：运行 PLAN §7.2 的 gofmt、受影响包测试和 `go test -race ./internal/authn/`；对照批准 PNG 检查实际 Portal；复核 PRD、ARCHITECTURE、API 的主文档一致性证据，不能只确认文件有改动。
  - **禁止**：不得无条件重复同一失败；不得用全仓测试代替失败归因。
  - **验证**：记录命令、退出码、测试数量和未执行项；只单独复跑失败项。
  - **完成判据**：所有直接相关检查通过，失败已归因并返工，无未解释红项。
  - **状态（2026-12-17，主集成者登记）**：PASS（`t50/t50.log`：gofmt 空、build 0、portal 41.719s/cli 0.377s、race authn 10.347s；T42 portal 47.177s/133 PASS、app focused 20.113s；tester-c 六包 139s 绿）。设计对照：桌面 1213×744 真实渲染语义/数据边界通过；与批准 PNG 的视觉/文案差异显式接受为生产壳适配（P2-3）；**390px 窄屏真实几何/像素级一致未验证**（tester-c、reviewer1/2 同记）。见 VALIDATION §6。

- [x] **T51 — 取得专项授权并建立双 daemon 隔离沙盒**
  - **执行者**：主集成者。
  - **依赖**：T50；用户专项授权真实沙盒轮换。
  - **允许修改**：独立沙盒 worktree/临时配置根、外部脱敏证据目录和 VALIDATION；主工作区只更新证据状态。
  - **执行**：记录所有者、基线、两个二进制、两个固定端口、日志和清理命令；预置隔离 fake token；记录生产 `auth.json` mtime/长度/哈希基线但不读取值。
  - **禁止**：不得使用生产 token、token argv、生产端口或额外长期服务；不得启动第二个浏览器。
  - **验证**：确认两个 daemon 使用预期隔离配置根，端口空闲且配置不指向生产。
  - **完成判据**：专项授权和完整沙盒清单存在；未获授权则 T52–T54 保持 BLOCKED，issue 不得宣称完整验收。
  - **状态（2026-12-17，主集成者登记）**：用户已专项授权 T51–T54 真实沙盒/轮换/浏览器验收；`sandbox/REGISTRATION.md` 登记 owner、沙盒 worktree/二进制、固定端口 48131/48132/48133、共享临时配置根例外、日志/清理命令、生产基线。见 VALIDATION §6。

- [x] **T52 — 真实浏览器验证 Portal self/external 与独立新窗口**
  - **执行者**：主集成者 + 真机/浏览器操作者。
  - **依赖**：T51。
  - **允许修改**：VALIDATION 和脱敏外部证据；产品返工回到对应任务。
  - **执行**：按 PLAN §7.3 用 A token 登录 Portal，检查 A 完整、B 最小、原始响应无 B 详情；打开 B 新窗口，验证无凭据 URL、A token 失败、B token 成功、A Portal 仍有效。
  - **禁止**：截图、URL、日志和证据不得包含 token/lease、本机账户、hostname 或私网地址；不得用 Headless Chrome 代替。
  - **验证**：记录每个用户可见结果和原始响应的脱敏检查；Cookie 只记录名称/归属，不记录值。
  - **完成判据**：真实浏览器完整走通，A/B 会话独立且 Portal 无数据泄漏。
  - **状态（2026-12-17，主集成者登记）**：PASS（真实 Chrome 159 非 headless，CDP；非 Headless）。A token 登录 Portal→self A 9 键/external B 仅 3 键→原始 `/api/list` no-store/键集证明→点击 Open 新窗口无凭据 URL→A token 在 B 失败（`Invalid token`，无 mw_token）→B token 成功→A Portal 仍有效；Cookie 只记名称/归属；截图/证据已脱敏。Orca 嵌入浏览器因 Wayland 最小化截图超时，改用系统真实 Chrome（T52.md 记录）。未验证：390px 窄屏、像素级设计一致。见 VALIDATION §6。

- [x] **T53 — 沙盒验证 A 轮换与清空只影响 A**
  - **执行者**：主集成者。
  - **依赖**：T52。
  - **允许修改**：沙盒临时配置和 VALIDATION。
  - **执行**：通过新实例化 CLI 或等值测试驱动轮换 A，再清空 A；验证 A 撤销/断连/fail-closed，B 请求与连接继续，实例进程和 listener 保留。
  - **禁止**：不得操作生产 `auth.json`；不得记录新旧 token 或片段；不得为了“恢复”重启生产 Portal。
  - **验证**：记录代际、状态码、连接关闭原因和实例 ID/PID 存续，不记录凭据值。
  - **完成判据**：A/B 隔离和实例保留均有真实证据；失败则回到对应实现任务，T50 重跑受影响项。
  - **状态（2026-12-17，主集成者登记）**：PASS（`sandbox/T53.md`）：`regen` A→旧 A token/旧 Portal 会话 401/登录墙、新 A token 200、B API/页面/会话 200、两实例 PID 2919830/2919833 与三端口存活；`clear-auth` A→A 文件合法空 JSON、A Portal 401/主站登录墙、B 不变、实例/listener 存活；B 文件未变。限制：B 页对共享实例显示终端连接不可用（共享配置根导致两 daemon 同见实例；未验证终端 WS 附着，非认证失败）。见 VALIDATION §6。

- [x] **T54 — 清理沙盒并复核生产认证基线**
  - **执行者**：主集成者。
  - **依赖**：T52/T53 已完成或明确终止。
  - **允许修改**：只清理本任务创建的进程、端口、配置、临时辅助程序、缓存和沙盒 worktree；更新 VALIDATION。
  - **执行**：停止两个 daemon 的进程树，确认端口释放，删除临时 fake token 和配置根，注销沙盒 worktree，复核生产 `auth.json` mtime/长度/哈希未变。
  - **禁止**：不得误杀其他任务进程或删除其他沙盒；不得触碰生产 token。
  - **完成判据**：本任务资源全部释放，真实认证文件基线不变，清理结果已登记。
  - **状态（2026-12-17，主集成者登记）**：PASS（`sandbox/T54.md`/`T54-cleanup.log`）：Chrome profile/Orca test tabs 关闭；A/B SIGTERM 停止、实例 PID 随退出；三端口 free；sandbox worktree 注销；`/tmp/issue139-sandbox` 删除；生产 `auth.json` 基线逐字段相等、`auth/` 仍不存在；`/tmp/issue139.json` 为 16:12 既有文件未动。见 VALIDATION §6。

## 9. 最终交付

- [x] **T60 — 执行最终全仓门禁并检查交付物**
  - **执行者**：主集成者。
  - **依赖**：T54；若沙盒 BLOCKED，则只能登记中间交付，不能完成 T62。
  - **允许修改**：为修复本计划问题回到原任务的返工、VALIDATION/TASK 状态。
  - **执行**：最终运行一次 `go test ./...` 和 `go build ./...`；检查 `git status`、实际文件清单、设计/PNG/文档和本任务生成的临时产物；清理自建 Go/临时缓存。
  - **禁止**：不得修复无关红测试；不得删除无法确认归属的用户文件。
  - **完成判据**：标准测试/build 通过，交付目录只有计划需要的文件和证据，无关问题已单列。
  - **状态（2026-12-17，主集成者登记）**：PASS（`t60/t60.log`，HEAD `5ce1dc7`）：`gofmt -l internal cmd` 空；`go build ./...` exit 0（1s）；`go test -count=1 -timeout 600s ./...` 全部 ok（131s，含 app 125.674s/opencode_web 106.003s/portal 44.557s/dsh 29.944s/ui 16.222s）；仅 TASK/VALIDATION 台账脏、无临时产物。见 VALIDATION §7。

- [x] **T61 — 对本次交付做隐私和原子性检查**
  - **执行者**：主集成者。
  - **依赖**：T60。
  - **允许修改**：仅移除本次新增敏感信息或拆分越界改动所需的返工；不改写历史。
  - **执行**：按 PLAN §9 逐文件检查拟提交 diff、新增文件和拟用 commit message；确认 PLAN §8 各提交只含一个独立行为。
  - **禁止**：不得靠 `.gitignore` 掩盖已暂存敏感文件；不得 filter-branch/rebase/amend 清理历史；未解决命中不得提交。
  - **完成判据**：记录扫描范围、命中处理、零命中类别和历史遗留项；提交动作仍等待用户明确要求。
  - **状态（2026-12-17，主集成者登记）**：PASS（`t61/T61.md`）：用户已授权本地原子提交（不 push/不 MR），按 PLAN §8 完成 5 个产品/文档/清扫提交（`f55d036`/`cfa7e82`/`6adb39c`/`5ce1dc7` + 台账提交）；提交与 evidence 隐私扫描分类记录（合成测试值/公开 GitHub handle/通用 `/home/` 守卫）；真实沙盒 IP/账户/token 0 命中；历史遗留（6adb39c 中既有 dashboard 路径，5ce1dc7 已中性化当前文件）记录不回溯。见 VALIDATION §7/§8。
  - **追加（2026-12-18）**：用户后明确要求 push + PR 到 develop；已推送 `origin/fix/fix-issue139` 并创建 PR #170（见 VALIDATION §10），不改变本项隐私/原子性结论。

- [ ] **T62 — 对照 DoD 完成最终评审并决定 issue 收口**
  - **执行者**：产品 owner + 主集成者。
  - **依赖**：T01–T04、T10–T15、T20–T22、T30–T32、T40–T42、T50–T54、T60–T61 全部适用项完成。
  - **允许修改**：PLAN/TASK/VALIDATION 最终状态；功能返工回到原任务。
  - **执行**：逐项核对 PLAN §11、实际 diff、自动测试、真实浏览器、双进程轮换/清空、文档和清理证据。
  - **禁止**：不得把 agent 报告、单纯编译或部分自动测试当成完整用户行为通过；任何必需项 BLOCKED 时不得关闭 issue。
  - **完成判据**：owner 接受交付，所有必需证据齐全，未验证项为零或已明确缩小范围并重新签署；最终回复说明实际改动、验证和残余边界。
  - **状态（2026-12-17，主集成者登记）**：主集成者 DoD 评审完成（实际改动/验证/残余边界见最终回复与 VALIDATION §7/§8）；所有技术任务 PASS，**待 owner（用户）验收/收口确认**（本会话无 push/MR）。未验证项已列：按批准 PNG 的像素级一致与 390px 真实窄屏几何（T21 视觉/文案差异已显式接受为生产壳适配）、B 页共享实例终端 WS 附着、真实 Tailscale/HTTPS 前置。
  - **追加（2026-12-18）**：用户确认并实施的登录页项目提示（`cae483a`）已通过全仓门禁与真实浏览器检查；其余结论不变，T62 仍待 owner 验收/收口确认；见 VALIDATION §9。
  - **追加（2026-12-18 16:25 JST）**：用户明确要求“推送并创建 PR 到 develop”；已推送 `origin/fix/fix-issue139` 并创建 PR #170（base `develop`）——覆盖此前“无 push/MR”的记录（原授权仅本地提交，本次由用户明确扩大）；T62 的 owner 验收/issue 收口仍待 review/merge 确认；见 VALIDATION §10。
  - **追加（2026-12-18 17:08 JST）**：PR #170 reviewer 给出 COMMENTED（P0/P1=0，2 条非阻断 P2）已评估/处理/回复；修复提交 `2acc6f2` + 台账提交已推送；T62 仍待 owner 最终验收/merge/issue 收口；见 VALIDATION §11。

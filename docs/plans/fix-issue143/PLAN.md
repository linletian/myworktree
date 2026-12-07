# Issue #143 开发计划：认证撤销后主动断开所有远程长连接

> **日期**：2026-12-06；**最近修订**：2026-12-07（FigCraft 迁移与评审修订）  
> **状态**：计划草案；尚未实施产品代码、设计稿或运行时验证  
> **来源**：[issue #143](https://github.com/linletian/myworktree/issues/143)、[#137 现有认证失效显示](../../../internal/ui/static/index.html)  
> **分支**：`fix/fix-issue143`  
> **本目录当前交付物**：本计划与[详细任务清单](TASK.md)；后续设计稿和实现必须按本文门禁另行执行

## 0. 目标、默认范围与完成边界

### 0.1 用户结果

当全局客户端认证 token 被成功撤销、替换、重新生成或清空时，myworktree 服务端应主动断开依赖该认证域的所有非 loopback 长连接：

- PTY TTY WebSocket；
- PTY 日志 SSE；
- opencode-web iframe 内经同源反代的 WS/SSE；
- dsh-web 独立 origin 上的直连 WS、WS↔SSE bridge 及其他流式代理连接。

失效后旧凭证不能继续读取输出或发送输入。重新认证后，客户端应能重新连接**原来的实例**，不得为了断链而停止 PTY、opencode 或 dsh 进程，也不得新建重复实例。

### 0.2 默认实施范围与自然到期边界

本计划默认先完整交付“**token 值变化导致撤销**”。`authGen` 能表达代际变化，但不能从现有 Cookie 请求中推导 cookie 的自然到期时刻，因此：

- **cookie 自然到期不与撤销实现捆绑，也不得被伪称为已覆盖**；
- 原 issue 的 cookie 自然到期验收项必须经 §4.3 的 D2 决策处理；未实施或未验证时，issue #143 不得标记全部完成；
- issue 三情形表中的“登出”也不在本批交付范围：当前主站没有 logout 路由，Portal logout 只清自身 Cookie 且没有长连接。D1 必须把此项登记为明确范围偏差；若 owner 要求本页登出断本页传输，应另立客户端任务；
- Bearer / `?token=` 与 cookie 凭证的寿命不同，不能在未签署新会话语义前一律按 24 小时切断。

### 0.3 一句话方案

建立一个 daemon 级、可注入的认证状态与撤销中心：成功加载到 token 值变化时递增代际并发布撤销；直接 TTY/SSE 由各自 handler 发送明确的协议终止信号，反代与 hijack 连接由连接登记和底层关闭兜底；主站、dsh、Portal 使用同一动态客户端 token 来源，前端复用 #137 遮罩并停止所有重连。

## 1. 已核实的现状与问题

| 通道/入口 | 当前事实 | 本计划必须改变的行为 |
|---|---|---|
| 主站 `withAuth` | 每次远程请求调用 `config.Load()`，只在入口验证一次；读失败返回 503 | 保留新请求失败语义；成功发现值变化时发布代际撤销，并把本次代际交给下游长连接 |
| TTY WS | Upgrade 后没有认证复核；现有心跳只处理活性 | 撤销时服务端发送 close code `4401`，随后关闭 socket，输入与输出都停止 |
| 日志 SSE | 1 秒 ticker 只等待请求结束并继续读日志 | 撤销时发送 `auth_expired` 事件并结束响应，不再发送日志帧 |
| opencode-web | `/__opencode/` 由主站认证后进入 `httputil.ReverseProxy`；已建立流式通道不消失 | 取消本次代理请求并拆除下游、上游两侧通道；不修改上游进程生命周期和 Basic Auth 凭证 |
| dsh-web | 独立 listener；客户端 gate 和 `iframe_src` 使用启动时 token 快照；bridge 会 hijack 下游并持有上游 WS | gate 改用动态来源；撤销时关闭普通反代和 bridge 两侧连接；重认证时使用新 token 建立新通道 |
| Portal | 使用启动时 `AuthToken`；当前没有主要 WS 传输面 | 登录、校验和 Cookie 刷新使用同一动态 token 来源；不虚构不存在的 Portal 长连接；脱敏启动横幅中明文输出的 remote access token（T50 执行） |
| Web UI | #137 的 401/429 遮罩会停止轮询，但不会主动断开所有本地 WS/SSE；TTY `onclose` 默认会重连 | 明确认证撤销事件先置 `state.authExpired`，再关闭所有本地传输并禁止重连；保留现有登录出口 |

相关实现锚点：[app.go](../../../internal/app/app.go)、[opencode proxy.go](../../../internal/instance/opencode_web/proxy.go)、[dsh proxy.go](../../../internal/instance/dsh_web/proxy.go)、[dsh bridge.go](../../../internal/instance/dsh_web/bridge.go)、[portal.go](../../../internal/portal/portal.go)、[index.html](../../../internal/ui/static/index.html)。

## 2. 产品契约与完成定义

### 2.1 认证状态矩阵

| 成功加载到的状态 | 代际与已有远程长连接 | 新请求语义 |
|---|---|---|
| token 与上次成功值相同 | `authGen` 不变；连接继续 | 保持现状 |
| 非空 token → 不同非空 token | `authGen + 1`；撤销旧代际全部远程长连接 | 旧 token 401，新 token 可按各入口原规则认证 |
| 非空 token → 空 token | `authGen + 1`；撤销旧代际全部远程长连接 | **保留现状：空 token 表示关闭主站远程 token 认证，不是把所有新用户锁在门外** |
| 空 token → 非空 token | `authGen + 1`；包括关闭认证期间建立的远程长连接也必须撤销 | 主站开始要求新 token；dsh/Portal 从 fail-closed 不可用恢复为接受新 token |
| 读取或解析失败 | `authGen` 不变；已有连接不断流 | 主站 `withAuth` 与 `POST /login` 均返回 503（`POST /login` 为本计划目标值，现状为 401，见 §4.2 第 4 条）；dsh/Portal 在已观察到刷新失败后也不得签发新会话。不得把“暂时不知道”当成“凭证无效” |
| loopback 请求 | 维持当前信任模型，不登记为远程 token 会话 | 保持 loopback bypass，不因全局轮换踢掉本地页面 |
| 正常 logout | 不属于全局 token 撤销；本批不断开该页传输 | 登出不在本计划交付范围；若需“本页登出断本页传输”，另立客户端任务（§4.2 第 5 条） |

文件不存在目前由 `config.Load()` 成功返回空配置，因此按“成功加载到空 token”处理；不能与权限、I/O 或 JSON 解析错误混为一谈。

**空 token 的入口差异必须保留并明示**：空 token 只关闭主站远程 token gate；dsh 远程 `RequireToken=true` 时继续拒绝新会话（401），Portal 受保护路由继续 401、`/api/auth` 保持现有“未配置 token”400。不得为了形式一致而把正在运行的 dsh/Portal 远程入口改成无认证放行。非空 → 空仍撤销全部旧远程连接，dsh 在 token 为空时生成的远程 `iframe_src` 不带 token且不可用；重新设置非空 token 后才允许新会话。

**显式 `-auth` 的默认新语义**：客户端认证统一以 `auth.json` 成功加载值为准；`-auth` 不再覆盖主站、dsh 或 Portal 的客户端 token，只保留为 opencode 上游进程凭证来源。主站原本就读取文件，dsh/Portal 的覆盖行为发生变化，必须写入 README/CHANGELOG。非 loopback 启动安全校验也必须使用同一初始客户端 token，不能让 `-auth` 非空而文件为空时通过校验后暴露无认证主站。

### 2.2 撤销 DoD

1. 一个 daemon 内只有一个认证撤销发布源；主站、dsh 和 Portal 不再各自持有相互漂移的客户端 token 真源。
2. token 文件由外部 `mw config` 进程修改时，即使没有新的主站 API 请求，也能由单个后台轮询器发现；默认轮询周期为 **1 秒**。
3. 撤销发现后立即发布，不等待 TTY 的 10 秒或 slow-link 心跳。**检测与投递分开计量**：检测上界为一个轮询周期加少量调度时间；已建立的 TTY（成功 Upgrade 后）和已开始响应的 SSE，其终止上界还包括至多一次在途写。TTY 沿用 `ttyWriteTimeout()`（默认 15 秒、可由现有环境变量调整），且写超时必须在 ready 之前启用并在每次握手回放 chunk 间检查撤销；SSE 使用新的固定 15 秒逐次写 deadline，不新增配置项。健康可写连接收到 `4401` / `auth_expired`，停滞对端可能只观察到超时或异常断开。尚未完成 Upgrade 的 TTY 握手不属于“已建立长连接”的投递上界。
4. 不在每帧、每条终端消息或每个连接的心跳里读取 `auth.json`；除主站为保留现有热加载、Portal 为低频同步校验而执行的请求级刷新外，仅有一个后台文件轮询器。dsh 高频代理请求读取内存快照，不新增每请求文件 I/O。
5. TTY 使用私有 WS close code `4401`，reason 固定为不含凭证的 `authentication revoked`；日志 SSE 使用 `event: auth_expired`。
6. 所有撤销回调必须幂等、非阻塞，不得持全局锁执行网络写、等待客户端或调用实例 `Stop`。
7. 建连与撤销并发时不得漏断：登记必须核对当前代际；旧代际若在撤销后登记，应立即拒绝/关闭。
8. token、Cookie、上游会话凭证不得进入日志、close reason、SSE data、测试失败输出、设计稿或证据。

### 2.3 实例存活与重认证 DoD

“拆除代理客户端和上游两侧连接”仅指：

```text
浏览器 iframe ⇄ 下游连接 ⇄ myworktree 代理 ⇄ 上游连接 ⇄ opencode/dsh 进程
                  关闭上述数据通道；保留监听器、实例记录与进程
```

必须同时满足：

- 不调用 `Manager.Stop/Delete`、dsh `closeProxy`、代理 `http.Server.Shutdown/Close` 或任何进程信号来响应 token 撤销；
- dsh 每实例代理 listener 继续监听，opencode/dsh 的实例 ID、PID、上游端口和工作目录保持不变；
- 原 WS/SSE 不“原地复活”；重新登录后通过页面重载/iframe 重载建立新连接；
- dsh `iframe_src` 的服务端 token 注入读取当前动态 token，不再读启动快照；
- 原实例的服务端会话列表和历史仍由其自身提供；不得自动启动第二个实例；
- 浏览器未提交草稿、纯前端临时状态不保证保留；正在运行的 Agent 任务是否被上游在 WS 断开时取消，必须单列为上游行为，不得仅凭 PID 存活宣称任务无感续跑。

### 2.4 客户端 DoD

- `4401`、主站 SSE `auth_expired`、API 401 都进入同一认证失效入口；
- 入口必须先设置粘性 `state.authExpired`，再关闭所有 PTY WS/SSE、清理所有 session 可达的重连/活性/input/resize 定时器并停止新拨号。`connectTimeout`、`handshakeTimeout` 和 startSSE 匿名 retry 等闭包局部定时器必须列出清单，并证明触发后被 latch/入口守卫拦截；不得为了字面“全部 clear”重构 `connectTTY` 闭包。
- 对隐藏的多个 terminal session 同样生效，不只处理当前 tab；
- 原生 EventSource 不得在认证终止后自动重连；WS `onclose` 不得把 `4401` 当普通断线重试；
- dsh 跨 origin iframe 不依赖父页面直接操作其内部 WS，服务端断链是最终安全边界；
- 独立 429 只证明限流，不证明 token 已撤销。保留 #137 的停止轮询/禁止新拨号语义，但不得调用传输撤销清理、不得仅凭一次 429 关闭仍有授权证据的现有传输；若此前已有 401/4401，传输已由该事件关闭；
- 重新登录沿用 #137 的 token-free `next`，成功后整页重载并清除旧前端认证状态。

## 3. 允许修改的范围与明确非目标

### 3.1 后续实现允许触及的文件/模块

| 范围 | 建议文件 | 限定内容 |
|---|---|---|
| 认证核心 | 新增 `internal/authn/revocation.go` 与直接测试 | 仅 token 快照、代际、轮询、登记/注销和撤销发布；不建设通用事件框架 |
| 主站 | `internal/app/app.go`，必要时拆一个 `internal/app/auth_lifecycle.go` 及直接测试 | `withAuth`、登录、长连接登记、TTY/SSE 终止、Start/Shutdown 接线、dsh 当前 token 注入 |
| CLI 说明 | `internal/cli/cli.go` 中 `-auth` flag/直接注释及必要测试 | 只同步客户端真源和 opencode 上游用途，不改 CLI 配置写盘行为 |
| opencode 反代 | `internal/instance/opencode_web/proxy.go` 及直接 proxy 测试 | 仅请求取消、hijack/流式连接拆除所需改动；保留上游 Basic Auth |
| dsh 反代与 bridge | `internal/instance/dsh_web/proxy.go`、`bridge.go`、必要的 driver 配置接线及直接测试 | 动态客户端 gate、代际登记、两侧连接关闭；不动上游 relay 凭证规则 |
| Portal | `internal/portal/portal.go` 及直接测试 | 登录、校验、Cookie 刷新的动态 token 来源；无新传输协议；脱敏启动横幅中明文输出的 remote access token（D1 签署记录的范围决定，T50 执行） |
| Web UI | `internal/ui/static/index.html`、必要的 `kinds/opencode_web.js` / `kinds/dsh_web.js` 和直接 UI 测试 | 认证失效入口、传输清理、iframe 恢复；复用现有遮罩 |
| 设计 | `docs/plans/fix-issue143/design/auth-revocation.figcraft` 及对应 PNG | §4.1 的失效与恢复状态，不改冻结的 iPadOS 设计 |
| 当前产品文档 | `docs/ARCHITECTURE.md`、`docs/API.md`、`README.md`、`README.zh-CN.md`、`CHANGELOG.md` | 撤销语义、时延上界、close/event 契约、进程保留和行为变更说明 |

实现前应再次核对实际 diff；若某个文件不需要改动，不为对齐清单而改。若必须超出上述模块，先回到计划评审，不顺手扩大。

### 3.2 明确不做

- 不做单设备/单 tab 登出，不引入“只踢某个会话”的设备管理表；
- 不把普通 logout 清当前 Cookie 提升为全局 token 撤销；
- 不轮换 opencode 上游 Basic Auth、dsh launch token 或 `dsh-auth-*` relay 凭证；
- 不改变实例的 Stop/Restart/Delete、PTY ring buffer、WS 压缩、resize、cursor 或 overflow 协议；
- 不引入 fsnotify 等新第三方依赖，不做每帧认证文件 I/O；
- 不顺带重构 #139 的所有历史凭证问题；只统一本 issue 必需的客户端认证来源，并明确隔离上游进程凭证；
- 不修改冻结的 iPadOS UI 兼容机制、样式、诊断、测试、设计稿或验收口径；
- 不在本计划中默认实现服务端会话表、签名 lease 或 Bearer/API 寿命改革；这些只属于 §4.3 D2-B 的另行授权范围。

## 4. Phase 0：设计与语义门禁

### 4.1 必须制作并验证 `.figcraft` 原型（Web UI 编码前置门禁）

虽然计划复用 #137 的现有全屏认证遮罩、不新增按钮和视觉体系，本次仍改变 Web UI 的连接与恢复行为，必须提交并评审：

- 源文件：`docs/plans/fix-issue143/design/auth-revocation.figcraft`；
- 导出 PNG 至少包括：
  1. `notes-decisions.png`：区分“token 已撤销”“认证配置暂时不可读”“普通网络断开”“429 限流”四态；标明撤销才断传输，独立 429 只置 latch、停止轮询/新拨号而不主动关闭现有传输；同时标明只断连接、不停实例；
  2. `scene-terminal-expired.png`：TTY 收到 `4401` 后，现有 `Session expired` 遮罩与重新登录按钮，终端不再显示 retrying；
  3. `scene-web-ui-expired.png`：opencode 与 dsh 两种 iframe 的失效状态矩阵；父页面遮罩一致，iframe 不自行提供第二套登录框；
  4. `scene-reauth-resume.png`：重新登录后复用同一实例 ID/PID、原 tab 重新加载、传输重新建立，不新增实例；
  5. `scene-narrow-expired.png`：窄屏下复用现有遮罩和至少 44px coarse-pointer 登录动作，不改变现有布局层级。

设计要求：

- 只使用占位实例名、占位路径和掩码，不出现真实 token、主机名、IP、账户名或会话内容；
- 不新设计“Retry”按钮，不以转圈或自动重连表示已撤销状态；
- 设计稿确认前不得开始 Web UI 行为编码；后端纯函数测试可先行；
- Agent 读写 `.figcraft` 默认使用 `figcraft-cli mcp --headless`（MCP over stdio），不以 GUI 点击作为常规接口；确定性批处理用 `run`，整页或分层导出用 `render` / `export`；
- 本机直接调用 `${HOME}/.local/share/flatpak/app/ai.storyteller.figcraft/x86_64/stable/active/files/bin/figcraft-cli` 时，不得为项目路径另改 Flatpak override；脱离 Flatpak 隔离运行必须同时指定已存在的 `--automation-read-root` 与 `--automation-write-root`，写根尽量只覆盖设计输出目录；
- 只有需要观察当前窗口时才使用 `figcraft --control <port>` 配合 `figcraft-cli mcp --attach <port>`；否则不额外启动 GUI 或长期进程；
- 交付前至少用 `figcraft-cli info` 重新打开并检查源文件；本次有视觉输出，必须实际执行 `render` / `export` 验证五张 PNG。工具不可用或重开失败则标记未完成，不得手写“已验证”；
- 设计评审若确认零视觉变化，实现不得借设计稿顺手调整 #137 的颜色、位置、文案或冻结的响应式规则。

### 4.2 D1：撤销语义签署

默认采用以下口径，Phase 0 评审需明确确认：

1. 只主动撤销非 loopback 连接；loopback 保持既有信任域。经本机反向代理访问时 daemon 看到的 `RemoteAddr` 仍为 loopback，也属于该信任域，本计划不改用 `X-Forwarded-For` 重新分类。Portal 现有 `getIP` 对 `X-Forwarded-For` 的用法用于 CSRF/登录限流（portal.go:862-864、902-904），不参与主站 loopback 信任分类，本计划不改其行为；
2. `set-auth` / `regen` / 非空与空 token 之间的成功变化都撤销旧代际；
3. `clear-auth` 断旧连接，但空 token 只关闭主站远程认证；dsh 远程 gate 与 Portal 继续 fail-closed，具体 401/400 按 §2.1，不把它们改成无认证放行；
4. 配置读失败只影响新会话，不踢已有连接；主站 `withAuth` 返回现有 503，`POST /login` 则由现状 401 明确改为 503，无效 token 仍 401；dsh/Portal 在观察到失败后也不能继续用最后成功 token 签发新会话；
5. 正常 logout 不是全局撤销。issue 原文“登出”一行不在本计划交付范围；主站无 logout，Portal logout 只清自身 Cookie 且无长连接。本页登出若需断本页传输，是独立客户端行为；
6. 默认 1 秒轮询是检测机制，文档不得写成绝对零延迟。选择集中轮询/推送而不是只搭载 TTY 心跳，是因为 opencode/dsh 代理流没有共同心跳 tick 可复用；
7. 显式 `-auth` 按 §2.1 的新默认语义处理：客户端 gate 统一读 `auth.json`，`-auth` 仅保留 opencode 上游进程凭证用途；启动安全校验也使用初始客户端 token。该行为变更必须进入 README 和 CHANGELOG。
8. 现状注记：`clear-auth` 清空文件后，daemon 重启会经 `resolveGlobalAuthToken` 隐式生成并持久化新 token；该现状行为不在本批修改范围，沙盒与验收按既有“避免隐式生成”约束执行。

### 4.2.1 D1 签署记录（T01）

- **决策**：产品 owner 于 2026-12-07 逐项确认 §4.2 第 1–7 条默认口径，结论为 **APPROVE**（按原文签署，未修改任何一条口径）。第 8 条为签署时补录的现状事实注记，不是新增产品决策，随第 3 条一并生效。
- **实施基线**：分支 `fix/fix-issue143`，HEAD `477a495`（docs(issue143) 计划提交），签署时工作树干净，无未提交改动。该 commit 作为 T90 冻结核对与回退点。
- **随签署生效的澄清**（已同步落入正文）：§1 与 §2.1 补 Portal 明文 token 修复项与“正常 logout”行；§2.1 读失败行注明 `POST /login` 现状 401 → 目标 503；第 1 条注明 Portal `getIP` 的 XFF 用法仅用于 CSRF/登录限流、不参与 loopback 信任分类；新增第 8 条 clear-auth 重启隐式生成 token 的现状注记。
- **范围决定（owner 裁定）**：portal.go 启动横幅明文打印 remote access token 的现状，**纳入本 issue 修复**，实现时彻底移除 token 值输出，并验证完整值及片段均不残留；由 Portal 任务 T50 执行；已同步扩展 §1/§3.1 Portal 行。

任何一项需要改变，都先修订本计划和验收矩阵，不由实现者自行猜测。

### 4.3 D2：cookie 自然到期必须单独选择

Phase 0 必须明确选择下列一种结果：

- **D2-A（默认、小范围）**：本批只完成 token 撤销；cookie 自然到期列为未覆盖，保留原 issue 或另开后续 issue，不能宣告 #143 全部关闭。
- **D2-B（完整自然到期）**：另行授权服务端可验证的会话寿命设计，并补充计划后再实施。至少需要解决：
  - 请求 Cookie 不含服务端可信任的到期时刻；
  - 主站固定 24 小时与 Portal 滑动续期语义不同；
  - 当前 TTY 仍可能把地址栏 master token 放在 WS query 中，从而绕过“cookie 到期”；
  - Bearer / query API 客户端是否继续采用“直到撤销前有效”的兼容语义；
  - 服务端 session/签名 lease 的存储、签名密钥、注销和重启语义。

不得以“WS 建连后再给 24 小时”冒充原 cookie 到期，也不得只靠客户端 timer 作为安全边界。

## 5. 实施步骤

### A. 建立窄小的认证代际与撤销中心

1. 在 `internal/authn` 内实现 daemon 级状态：当前成功加载的 token、`authGen`、最近加载结果、当前代际的撤销通知和连接登记。
2. 将文件读取抽象为窄测试 seam；生产使用 `config.Load`，单测使用 injected loader，避免测试触碰真实 `auth.json`。判空沿用主站 `TrimSpace`，代际的“值是否变化”沿用原始字符串精确比较，不做 trim、大小写或等价规范化。
3. 初始化只建立基线，不向尚不存在的连接发送撤销。成功同值不变，成功异值递增；错误保留最后成功代际。
4. 提供原子化的“登记并复核代际”：登记与撤销在同一互斥域内完成；回调复制到锁外执行，但回调本身只允许 close channel、cancel context、幂等 `Close` 等非阻塞操作。
5. 每个连接必须有对称注销；正常断开、实例停止、撤销和 daemon Shutdown 交错时不得重复 close panic 或泄漏登记。
6. `Server.Start` 启动唯一的 1 秒轮询器，`Server.Shutdown` 停止并 join；测试以手动刷新和压缩周期为主，不用真实睡眠堆时长。
7. 日志只记录代际变化/连接数量等无敏感信息；不得记录新旧 token 或其片段。

### B. 主站认证、TTY 与日志 SSE 闭环

1. `withAuth` 和 `POST /login` 通过同一认证中心刷新/读取 token。除明确列出的状态码修正外，保留现有 token 提取优先级、Origin 检查、限流、Cookie 和 redirect 行为：`withAuth` 配置错误仍 503；`POST /login` 配置错误由现状 401 改为 503，无效 token 仍 401。这是显式行为变更，必须补测试并进入 API/CHANGELOG。
2. 远程请求通过认证后绑定本次代际；空 token 放行时也绑定，以便之后 `set-auth` 能撤销认证关闭期间建立的连接。loopback 提前放行路径不绑定。
3. TTY handler 在主 select 中增加独立撤销分支：
   - 成功 Upgrade 后、写 ready 之前就启用既有逐次写超时，消除 ready 当前位于超时保护之前的缺口；不改变超时数值或环境变量；
   - `completeHandshake` 的每个回放 chunk 写前检查撤销，不能把整段回放当作一次不可中断操作；心跳的 ping/text/overflow 连续写、output 的 notice/binary 连续写等其他多写路径也必须在每次非撤销写之前检查，使“至多一次在途写”覆盖整个 handler，而不只覆盖主 select；
   - 主循环收到撤销后先停止接受新的输入/输出，使用既有有界写超时 best-effort 写 `4401 authentication revoked`；
   - 返回并走现有 defer，关闭 socket、唤醒读 goroutine、注销输出订阅；健康可写连接应收到 4401，停滞对端允许在写超时后直接异常断开；
   - 不复用 `1013`，不改变其他关闭原因。
4. 日志 SSE 在现有 select 中增加撤销分支：写 `event: auth_expired`、空/固定非敏感 data、flush 后返回；不得再推进 cursor 或发送日志。使用 `http.ResponseController.SetWriteDeadline` 给初始帧、ping、日志和认证事件逐次设置固定 15 秒写 deadline；设置失败必须结束连接，不得忽略错误继续无限写。不设置全局 HTTP Server 超时，不新增环境配置。
5. 直接 TTY 的关闭顺序由 TTY handler 拥有；通用代理“立即底层 Close”不得抢在 `4401` 写入之前把它变成无原因网络错误。
6. 保留正常客户端断开、慢消费者、实例停止和服务端 Shutdown 的既有路径，不新增第二套终端生命周期。
7. 非 loopback `validateSecurity` 使用认证中心的初始客户端 token：文件值为空或不可读时不得被显式 `-auth` 非空掩盖；`-auth` 只继续提供给 opencode 上游进程凭证。补充“文件与 flag 不同”“flag 非空而文件为空”的启动测试。CLI flag 帮助由最终代理/Portal 批次同步，不提前描述尚未落地的行为。

### C. opencode / dsh 代理全通道撤销与重连

#### C1. 先证明取消对 hijack 的实际作用

用一个最小真实 TCP/WS 测试分别验证：请求 context cancel 后，普通流式响应、Upgrade 后的下游、上游连接哪一侧仍会阻塞；另验证“下游写阻塞且对端不读时，cancel 能否让 handler 返回”。测试结果决定是否需要 ResponseWriter/hijack 包装；不得凭标准库假设直接宣称全覆盖。沙盒探针只承担方案选择，T32/T42 必须把相同场景沉淀为仓库内真实代理永久回归测试，Go 升级后可复验，不能只留文字结论。

#### C2. opencode-web

1. 主站传入的认证代际贯穿 `/__opencode/` 请求生命周期；撤销取消请求并使 ReverseProxy 停止复制。
2. 若 Upgrade/hijack 后仍有阻塞，增加窄小的认证感知 ResponseWriter/连接登记：保存实际 hijacked `net.Conn`，撤销时幂等关闭；同时保留 `Flush`、`Hijack`、`Unwrap` 等现有能力。
3. 上游代理连接也必须退出，不能只让浏览器看不到数据而保留一条仍有客户端语义的 upstream tunnel。
4. `ProxyHandler` 用于上游 Basic Auth 的实例进程凭证保持不变，不能用新客户端 token 替换它。

#### C3. dsh-web

1. `proxyHandler.checkToken` 改读共享动态 token；稳定后的非空新 token 认证和旧 token 401 与主站一致，动态源检测延迟不超过约定的轮询上界。动态 token 为空时，`RequireToken=true` 的非 loopback 新会话继续 401，不得镜像主站的空 token 放行。共享状态已观察到配置刷新失败时，新会话返回 503 而不是 401，也不能回退到最后成功 token 放行；已有连接不受影响。
2. `handleInstanceDshInfo` 生成远程 `iframe_src` 时读取同一当前 token，保留现有“首次导航带 token → proxy 验证并种独立 origin Cookie → 302 去除 query”的凭证边界。动态 token 为空时不附加 token，远程 iframe 保持不可用/401，直到重新设置非空 token。
3. 普通 ReverseProxy WS/SSE 采用与 C1/C2 相同的实测关闭策略。
4. `muxBridge` 的每条 `bridgeConn` 登记到当前代际；撤销调用其幂等 close，关闭 hijacked downstream 和 upstream WS，并唤醒 `pump/keepAlive/watchDownstream`。
5. 不调用每实例 proxy listener 的 `closeFn`，不触发 `markProxyDead`，不把认证撤销误记为实例 failed。
6. dsh 上游 `upstreamAuth` relay 的 mint/cache/invalidate 规则不变；重新认证 myworktree 不等于轮换 dsh 上游凭证。

#### C4. Portal

1. Portal 登录、`checkAuth` 和 Cookie refresh 使用共享 `auth.json` token 状态，不再接受显式 `-auth` 覆盖；避免主站已换新 token、Portal 仍只认启动快照。配置刷新失败与凭证不匹配必须分别返回 503 和 401，不能把暂时不可读当成无效 token，也不能用最后成功 token 继续签发新会话。动态 token 为空时保持 fail-closed：受保护路由 401，`/api/auth` 维持现有“未配置 token”400。
2. 保留 Portal CSRF、logout 和滑动 Cookie 的现有语义；本计划不为 Portal 新增长连接 registry。

### D. Web UI 传输清理与恢复

1. 在 `index.html` 建立一个幂等认证撤销入口，复用 `showAuthExpired` 的遮罩、token-free 登录链接和粘性 latch。
2. 顺序固定为：**置 `state.authExpired` → 停止轮询/新拨号 → 对所有 terminal session 调用现有传输清理 → 显示遮罩**。清理覆盖 WS、EventSource 以及所有 session 可达的重连、活性、pending input/resize 定时器。另列出 `connectTimeout`、`handshakeTimeout`、startSSE 匿名 retry 等闭包局部定时器，以 latch 和拨号入口守卫证明它们即使到期也不会新建传输；不得为满足字面清理而重构 `connectTTY`。
3. TTY `onclose` 首判 `ev.code === 4401`，转认证撤销入口，不进入普通 backoff；其他 close code 的既有处理不变。
4. 主站 SSE 监听 `auth_expired`，立即 `close()` 后转同一入口；普通 `error` 的既有重连语义不变。
5. opencode/dsh renderer 停止 scope 轮询和 iframe 自动恢复动作；父页面不跨 origin 访问 iframe 内部对象。重新登录后的整页加载负责创建新 iframe 和新传输。
6. 扩充 `connection_overlay_auth.test.mjs`，从真实 served source 切片验证调用顺序和清理，不复制一套平行状态机；必要时新增窄测试文件覆盖 TTY close/SSE event。
7. 对照 §4.1 `.figcraft` 和 PNG 做桌面、窄屏及两种 Web kind 评审；不改变冻结的 iPadOS 机制。

### E. 同步当前文档

- `ARCHITECTURE.md`：记录代际条件、1 秒检测与在途写投递上界、ready/回放/SSE 写 deadline、读失败不断流、loopback（含本机反代）边界、代理双端关闭、进程保留、重认证流程、空 token 的入口差异和 `-auth` 新语义；
- `API.md`：记录 TTY `4401`、日志 SSE `auth_expired` 均为健康可写连接的 best-effort 通知，旧凭证 API 401、`POST /login` 配置错误 503/dsh/Portal 配置错误 503，以及 dsh 空 token 401 和动态 gate 行为；
- 两份 README 与 CLI flag 帮助：在现有 hot auth reload 说明旁明确“轮换会断开远程活跃页面，实例进程不停止”；同步显式 `-auth` 不再覆盖客户端 gate、空 token 不开放 dsh/Portal 的行为；
- `CHANGELOG.md`：写明撤销与恢复、`POST /login` 401→503、`-auth` 客户端覆盖移除、dsh/Portal 空 token fail-closed，以及尚未覆盖的自然到期和登出偏差，不能用“所有认证寿命问题均已解决”的宽泛表述；
- 不回写历史计划、历史评审或旧证据来制造当时已支持的假象。

## 6. 验证计划与停止条件

所有实际验证结果由主集成者统一登记到 `docs/plans/fix-issue143/VALIDATION.md`，该文件是唯一证据账本；agent 报告只有经实际文件与输出核实后才可写入。账本尚未创建或某项没有记录时，对应结论一律视为未验证。

### 6.1 最小自动验证矩阵

| 假设 | 必须证据 |
|---|---|
| 代际条件正确 | 同值 +0；非空互换、非空↔空 +1；读/解析错误 +0；初始化无误撤销 |
| 登记无竞态 | 登记前撤销、登记中撤销、撤销后旧代际登记、重复注销/撤销均不漏断、不 panic |
| 轮询有界且可停止 | 无新 API 请求也能发现变化；Stop 后无 tick/goroutine；错误不连续刷敏感日志 |
| TTY 双方向终止 | 健康远端真实 WS 收到 `4401`；之后输入不到 PTY、输出不再下发；ready 前、回放进行中、心跳/notice 连续写之间、对端停滞均在约定写上界内退出，读 goroutine 和订阅释放 |
| SSE 终止 | 健康连接收到 `auth_expired` 后无后续 log frame；初始写/日志写停滞在固定写 deadline 内退出；普通网络错误不伪装成认证撤销 |
| 配置暂不可读 | 已建立 TTY/SSE/代理连接继续；新主站请求保持现有 503；恢复同值后无额外代际 |
| opencode 双端关闭 | 真实 fixture 的 downstream/upstream WS 与 SSE 都退出；proxy/上游进程不死；无 goroutine/FD 残留 |
| dsh 双端关闭 | 普通 WS 与 `mwbridge=1` 都关闭；listener 仍接受新连接；实例不进入 failed |
| 动态 dsh 重认证 | 轮换后旧 token 不能新建，新 token 可获得有效 `iframe_src` 并连接原 listener，不需重启 daemon |
| 进程与实例保留 | 撤销前后实例 ID、PID、端口、worktree 不变；重连不创建第二进程；原会话历史可见 |
| UI 无重连风暴 | `4401`/SSE event/401 后所有本地传输关闭，观察多个旧重连周期无新 WS/SSE/401/429；独立 429 不调用传输撤销清理 |
| 既有语义不回归 | 其他 close code、403/5xx/network、独立 429、loopback、正常 Stop/Restart/Delete 保持原契约 |

优先新增纯函数和真实 `httptest`/TCP fixture；不为覆盖率另建通用测试框架。认证核心至少运行一次针对性 race 测试。

### 6.2 针对性命令

实现后按受影响阶段运行，而不是本轮计划阶段执行：

```sh
gofmt -l internal/authn internal/app internal/cli internal/instance/opencode_web \
  internal/instance/dsh_web internal/portal internal/ui

go test ./internal/authn/
go test -race ./internal/authn/
go test ./internal/app/ ./internal/cli/ ./internal/instance/opencode_web/ \
  ./internal/instance/dsh_web/ ./internal/portal/ ./internal/ui/
node --test internal/ui/testdata/connection_overlay_auth.test.mjs
```

若新增独立 UI 测试文件，只运行该新增文件及直接受影响旧套件。所有针对性检查通过、最终 diff 完整后，交付门禁再执行一次 `go test ./...`；同一失败不无条件反复重跑。

### 6.3 独立沙盒端到端验收

实际执行真实 token 轮换属于专门敏感操作，**实施时必须另行确认该验收授权**。未获授权前只允许 injected loader/fake token 自动测试，不得操作真实认证文件。

获授权后的沙盒约束：

- 独立 worktree、二进制、临时配置根、固定空闲端口和日志路径；`-portal-port 0`；同时只起一个 sandbox daemon；
- Linux 用 `XDG_CONFIG_HOME`、macOS 用 `HOME` 把 `os.UserConfigDir()` 重定向到临时根；同一变量会同时搬走 tags 与 Portal 注册目录，属于预期。沙盒 owner 在启动前预置权限 0600 的临时测试 `auth.json`，避免 `resolveGlobalAuthToken` 隐式生成并持久化 token；
- 默认复用既有 token 的规则与本次“必须验证轮换”的例外要书面记录；绝不修改生产 `~/.config/myworktree/auth.json`，不执行指向真实配置的 `mw config set-auth/clear-auth/regen`；
- token 不放 argv，不使用 `-auth`，不进日志、截图、PNG、提交或证据；沙盒测试 token 只存在于临时配置根并在清理时删除；
- 沙盒前后各记录真实 `auth.json` 的 mtime、长度和哈希，只报告基线是否不变，不读取或展示 token；
- 默认最多一个受控浏览器，不启动 Headless Chrome 代替所需真实页面；不安装新的 opencode/dsh，仅使用环境已有版本或可控 mock；
- 记录所有者、worktree、二进制、端口、日志和清理命令；结束后停止自己启动的进程树、注销 worktree、确认端口释放，不碰生产及其他任务资源。

最小端到端序列：

1. 以非 loopback 地址打开同一页面的两个 PTY session、opencode 和 dsh；确认 WS/SSE 均活跃并记录实例 ID/PID。
2. 在沙盒临时配置根轮换为非空新 token；在一个检测上界加合理调度与至多一次在途写的上界内验证全部旧通道终止。健康可写 TTY 收到 `4401`，旧凭证输入/API 为 401；停滞连接按写 deadline/异常断开记录，不要求必达 close frame。
3. 验证所有实例进程和 listener 仍存活，页面只出现现有认证遮罩，无自动重连请求。
4. 通过新 token 重新登录；验证同一实例 ID/PID、原 Web UI 会话历史、新的 WS/SSE 和无重复进程。
5. 另起一轮模拟配置读取失败：已有全部长连接继续，页面不进入认证撤销状态；恢复同值配置后仍无撤销。
6. 清理全部沙盒资源并复核真实认证文件基线。

真实 opencode/dsh 对“正在执行的任务在 WS 断开后是否继续”的结果单独记录为上游行为 PASS/FAIL/INCONCLUSIVE，不阻塞 myworktree 的进程保留判定，也不缺证宣称无感续跑。

### 6.4 停止条件

满足以下条件即停止实现，不继续扩展会话系统或诊断工具：

- D1 范围内 TTY、SSE、opencode、dsh 撤销与重认证验收完成；
- 针对性测试、一次最终全仓测试和 UI/设计对照完成；
- `.figcraft`、PNG、当前产品文档与实现一致；
- 未执行项明确标记，尤其 D2 cookie 自然到期和上游任务连续性；
- 所有沙盒进程、浏览器、端口和临时认证材料已清理，真实 token 未变。

## 7. 原子交付、回退与隐私

建议在同一 issue 分支保持三个可独立解释的原子变更，最终作为一个完整范围评审：

1. **计划与 `.figcraft` 设计**：无产品行为变化；
2. **认证核心 + 主站 TTY/SSE + Web UI + 主站直接协议文档**：形成主站撤销闭环；ARCHITECTURE/API 中 4401、SSE event、login 503 和主站写 deadline 段落随本提交，可独立 revert；
3. **opencode/dsh/Portal + 对应协议/架构文档 + README/CLI 说明/CHANGELOG**：形成所有 Web UI 代理与重认证闭环，可独立 revert，不影响第 2 步的主站安全修复。

T60/T61 必须按主站与代理行为拆分交付批次；主集成者可在提交时用选择性暂存分开文档 hunks，但不得改写既有提交。T62/T63 不得在主站单独提交里提前宣称代理行为已完成。

若第 3 步回退，主站 TTY/SSE 修复仍保留；若第 2 步回退，不得宣称 issue 已修复。不得把自然到期实验、上游凭证轮换、iPadOS 改动或无关重构混入这些提交。

每次提交前只检查当次 staged diff 和新增文件：

- 扫描完整及片段化 token、`Bearer`、`sk-…`、密码、私钥；
- 扫描私网/VPN IP、主机名、本机账户名、含用户名路径、邮箱/手机号；
- 浏览器 URL、PTY 捕获、日志、截图、`.figcraft`/PNG 和 `VALIDATION.md` 同样检查；
- 测试固定假 token 可以使用，但真实 token 及其前后缀一律不得进入提交；
- 公开 GitHub handle、仓库和 issue 链接可保留；不确定内容先剥离或请示；
- 不回溯、rebase 或改写已有历史来清理旧内容。

## 8. 风险登记

| 风险 | 控制方式 |
|---|---|
| 只加心跳代际比较，代理仍然存活 | C1 的真实 Upgrade/hijack 实验证明；普通 WS、SSE、bridge 全部逐项验收 |
| 只记录检测上界，handler 卡在 ready/回放/SSE 写 | ready 前启用既有 TTY 写超时、回放逐 chunk 查撤销、SSE 逐次写 deadline；健康通知与停滞异常断开分别验收 |
| 显式 `-auth` 与文件真源混用 | D1 明确客户端只读文件；validateSecurity 同用初始客户端 token；README/CHANGELOG 记录行为变化 |
| 空 token 导致 dsh/Portal 无认证暴露 | 空 token 只放行主站；dsh/Portal 保持 401/400 fail-closed，专项测试 |
| 通用底层 Close 抢先于 TTY `4401` | 直接 TTY 由 handler 拥有关闭顺序；代理才使用强制底层关闭 |
| 撤销回调串行阻塞，连接越多断得越慢 | 回调非阻塞、锁外执行、TTY/SSE 各自处理协议写；测试多连接场景 |
| 建连/撤销竞态留下旧授权连接 | 登记与代际比较同一互斥域；撤销后旧代际登记立即失败 |
| dsh 只改 gate、不改 `iframe_src` | C3 明确两处都使用动态来源，重认证端到端验证 |
| 客户端把撤销当断线重连，触发 401/429 | latch 先行、全传输清理、`4401`/SSE 特判、多个退避周期无请求验证 |
| 为撤销误停实例或 listener | DoD 禁止调用实例 Stop 和 server close；PID/端口/历史重连验收 |
| 客户端 token 与上游凭证耦合 | opencode Basic Auth 和 dsh relay 明确不改，新增实例/原实例分别回归 |
| 配置抖动踢掉全部终端 | 只有成功加载且值变化才递增；错误场景专项测试 |
| 空 token 被误解为全部拒绝 | 状态矩阵和 README 明示现有语义；不借本 issue 改产品认证开关 |
| cookie 自然到期被漏报 | D2 门禁和 issue 关闭条件；未覆盖就明确未完成 |
| 轮询漏掉两次采样间完整 A→B→A | 不宣称捕捉未观察到的瞬时历史；常规 regen 的值变化以成功采样为准。如需要审计每次写操作，应另立事件通知设计，不在本计划扩张 |

## 9. 当前任务清单

### Phase 0

- [x] D1 撤销语义确认（2026-12-07 owner APPROVE，见 §4.2.1）
- [ ] D2-A / D2-B 自然到期范围选择
- [ ] `design/auth-revocation.figcraft` 与五张 PNG 完成并评审
- [ ] FigCraft `info` 重开与 `render` / `export` 验证有实际证据

### 实现与验收

- [ ] A：认证代际、轮询、登记、Shutdown join
- [ ] B：主站 TTY/SSE 撤销闭环
- [ ] C：opencode/dsh 双端关闭、动态 gate 与 Portal 同源
- [ ] D：Web UI 全传输清理、禁止重连、原实例恢复
- [ ] E：ARCHITECTURE/API/README/CHANGELOG 同步
- [ ] 针对性测试、认证核心 race、最终一次全仓测试
- [ ] 经专项授权的独立沙盒轮换与重认证验收
- [ ] 自然到期及上游任务连续性按证据标注最终状态

**当前仅完成计划草案；上述实现、设计稿和验证均未执行。**

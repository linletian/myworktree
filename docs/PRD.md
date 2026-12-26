# myworktree — PRD (v0.1)

> 定位：单人使用的 **git worktree + coding CLI instance** 管理框架；提供 Web UI 做管理与输出回放；Portal 仪表板全局入口，支持跨仓库运行实例自动发现；默认本机安全运行，可选远程访问（每 daemon 进程 Token 文件与 lease Cookie、默认继承全局 Token、可选内置 HTTPS；Portal `/s/` 反向代理与 Tailscale Serve 自动化仍未启用）。

## 1. 背景
在同一项目中并行多个 AI coding 任务时，常见痛点：
- 多任务共享一个工作区会相互污染（分支/依赖/临时改动）
- 同一任务往往需要多个终端/agent 并行（改代码/跑测试/查询/Review）
- 需要把“正在运行的 CLI”统一可视化、可重连、可回放

## 2. 目标（Goals）
1. 基于当前项目 git 主工作区管理多个 **worktree**（隔离目录）。
2. 每个 worktree 下可启动多个 **instance**（独立终端/CLI 进程）。
3. 前端 UI 可关闭/刷新/断网：后端 instance **持续运行**；重连可列出全部 worktree 与 instance，并支持输出回放。
4. 支持 **Tag（启动模板）**：启动命令、preStart 脚本、env、cwd。
5. 单用户远程访问：非 loopback 必须认证；可选内置 HTTPS。
6. 每个 daemon 进程拥有独立客户端 master token、token 文件和 lease audience；一个进程的启动、轮换、清空、损坏、重启或关闭不得改变其他进程的认证结果。
7. 客户端 token 与 opencode/dsh 上游凭据分离，配置命令必须显式指定目标 daemon。
8. `mw start <flags>` 与 `mw <flags>` 等价，多余位置参数明确报错。
9. 预留扩展为 MCP server 的接口形态。
10. **agent 实例与终端语义一致**：web 类 agent 实例的会话/历史按项目（worktree）组织，同一项目内与终端直接运行的 agent CLI/TUI **互通**（共享同一会话池，可互相切换）；myworktree 仅做工作区与实例管理，**不介入 agent 的会话/项目/分支产品逻辑**。

## 3. 非目标（Non-Goals）
- **不解决**同一 worktree 内多 instance 并发写文件导致的冲突/竞态。
- 不处理任何项目具体内容：不解析代码、不做索引、不做质量分析。
- 不管理非 myworktree 启动的进程/终端实例。
- 不做多人协作权限体系。
- **不实现 agent 的会话/项目/分支管理**：项目隔离、历史会话切换、会话并发（lease 争用）等语义全部由 agent 自身负责（如 reasonix 按 cwd 组织 `~/.reasonix/projects/<slug>/sessions`）；myworktree **不复制、不隔离、不代管** agent 会话状态。

## 4. 术语
- **Worktree**：`git worktree` 创建的独立工作区目录。
- **Instance**：myworktree 托管启动的一个进程（通常运行 zsh + 某个命令）。
- **Window**：前端对 instance 的渲染视图；Window 关闭不影响 instance。
- **Tag**：启动模板（command/env/preStart/cwd）。
- **daemonID**：每次 daemon 进程启动生成的 64 位小写 hex 随机身份（`^[0-9a-f]{64}$`），是本进程 token 文件名、Portal 自身归属及 main/dsh/Portal lease audience；不同于 repo 的稳定配置 ID 和受管 instance ID，进程重启即更换。
- **客户端 master token**：主站、dsh 与当前进程 Portal 共用的进程生命周期凭据，存于 `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json`；不是 opencode 上游密码。
- **opencode 上游凭据**：仅用于 `opencode serve` 的 `OPENCODE_SERVER_PASSWORD` 与 Go 反代 Basic Auth；由 `--opencode-auth` 显式提供或独立内存随机生成，不写入客户端 token 文件，也不通过任何客户端 gate。
- **lease Cookie**：以本进程当前 master token 签发的有期限浏览器会话，名称为 `mw_main_<daemonID>_lease`、`mw_dsh_<daemonID>_lease`、`mw_portal_<daemonID>_lease`；purpose、audience 或签名不符均不能认证。
- **legacy 全局 `auth.json`**：升级前的全局配置文件，也是未显式指定 `--auth` 时的默认 Token 来源。启动继承其中的 Token，全局值为空时生成并持久化；显式 `--auth` 与实例配置写入不修改该文件。全局 Token 不会被自动清空或删除，`log_buffer_bytes` 等既有非 auth 全局配置仍从该文件读取；运行期进程 loader 不回退到该文件。
- **self / external**：Portal `/api/list` 的进程作用域。内容 `instance_id` 等于当前 holder daemonID 的唯一行是 self，保留完整详情；其余进程（包括同 repo 的其他进程）均为 external，只共享名称、scope 与入口端口。
- **open_port**：Portal 服务端计算的入口元数据，不是 registry 原样端口。只有端口在 `1..65535`、PID 存活且 TCP 探测成功时才等于目标端口，否则为 `0`；self 的 `alive` 与入口可达性独立判断。

## 5. 关键规则
- 后端必须保持：worktree 与 instance 的生命周期独立于前端。
- 删除 worktree：若 `git status --porcelain` 非空（含 untracked），**拒绝删除**。
- 分支命名：
  - 分支名直接使用用户在表单中输入的值（手动输入或 LLM 生成）。
  - LLM 模式：调用 LLM 将任务描述转换为分支名（如 `fix/auth-bug`），保留 `/` 分组前缀（如 `feature/auth` → `feature/auth`）。
  - 自定义输入：用户在 Branch Name 输入框直接输入时，直接使用该值作为分支名。
  - 命名冲突：如目标分支已存在，自动给 `<name>` 加 `-2/-3` 后缀避免冲突；并支持将既有 worktree **纳入管理（import）**。
- **agent 实例语义边界**：agent 实例的会话数据归属 agent 自身的状态根，myworktree **不设独立的 home 覆盖、不绑定固定会话文件**来改变 agent 语义；实例生命周期（启停/重启/删除）只作用于自己启动的子进程与其管理文件，**不改动共享会话池**。并行冲突由 agent 自身的会话机制处理（例如拒绝式 lease，不静默双写），myworktree 不额外加锁。历史上为专用 `kind=reasonix` 实例写下的 `REASONIX_HOME` / `REASONIX_STATE_HOME` 剥离与 tag `env` 自定义 home 规则，随该功能由 issue #160 移除一并失效——当前产品不再启动也不再代理 `reasonix serve`。

## 6. 安全
- 默认监听 `0.0.0.0:0`，自动选择端口并持久化；非 loopback 启动必须有成功加载的非空本进程 token，空 token 或读失败时 `validateSecurity` 拒绝监听。loopback 可启动，但不因此放开非 loopback 新会话。
- **每进程 token 文件**：启动初始化 `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json`；未提供 `--auth` 时继承 legacy 全局 `auth.json` 的 Token，全局值为空时生成并持久化，再写入当前进程文件；显式 `--auth` 按原值初始化（包括显式空值），不修改全局文件。`auth/` 初始化/写入目标为 0700、文件必须为 0600；运行期 Load 也接受不含 group/other 权限位的 owner-only 目录（如 0500），但拒绝任何过宽权限。目录与文件须为真实目录/普通文件，拒绝符号链接。启动初始化和显式写入会收紧过宽目录，Save 使用同目录唯一 0600 临时文件原子替换并清理失败残留。
- **运行期只读与失败关闭**：loader 只读本进程文件；缺失、损坏、权限过宽、链接或非普通文件均报错，不自动生成、修复或回退到 legacy 文件。非 loopback 新会话统一 fail-closed：main API `401`、浏览器导航 `302` 到 `/login`；`POST /login` 在空 master token 下 `400`、非空下错误 token `401`、读失败 `503`。dsh `RequireToken=true` 时空 token `401`、读失败 `503`；Portal 受保护路由 `401`，`POST /api/auth` 空 token `400`、读失败 `503`。空 token 不签发 lease、不提供服务；保留既有 `401/429/403/400/503` 分流，不新增 `WWW-Authenticate`。
- **凭据分离**：`--auth` 仅是本进程初始客户端 token；`--opencode-auth` 仅设置 opencode 上游凭据，缺省为独立内存随机值，不落盘。opencode 的 `OPENCODE_SERVER_PASSWORD` 与客户端 master token 不再相等；dsh 上游会话凭据与客户端 token 同样分离。dsh 远程 gate 与 Portal 只读取本进程 authn 中心的当前快照，不保留启动 token 快照。
- **显式 token 操作**：`mw config get-auth --instance <daemonID> [--reveal]`、`set-auth --instance <daemonID>`、`regen --instance <daemonID>`、`clear-auth --instance <daemonID>` 只作用目标文件；缺少、重复或非法 `--instance` 是用法错误，不猜测当前 repo 或唯一进程。默认掩码，`--reveal` 与 `regen` 输出完整 token；`set-auth` 保持隐藏输入和二次确认。`clear-auth` 原子写入合法 `{"auth_token":""}` 并保留文件，不以删除代替清空；legacy 全局文件不变。
- **启动横幅与 argv**：daemon 与 Portal 的启动横幅从本进程 authn 中心读取并直接输出当前客户端 Token；`get-auth --instance <daemonID> --reveal` 仍可用于后续本地显式查询。显式 `--auth` / `--opencode-auth` 会把凭据暴露给同机可见的 argv，仅为兼容和自动化初始化保留；客户端 token 推荐自动初始化后通过隐藏输入的 `set-auth --instance` 设置，沙盒与证据禁止 token argv。
- **lease 与撤销**：main/dsh lease 固定 24 小时，Portal 当前 holder lease 滑动 24 小时。成功轮换只增加目标进程代际并撤销其旧 token、lease 与远程连接，不停止实例或 listener，也不影响其他 daemon；重启换 daemonID，未显式指定 `--auth` 时重新继承全局 token，旧 lease 即使 master token 相同也因 audience 改变而失效。
- **Portal 认证**：受保护路由只接受当前 holder 所属 daemon 的当前进程 Token 或 `mw_portal_<daemonID>_lease`（purpose=portal、audience=holder daemonID），默认启动继承的全局值也会先写入该进程文件；不使用 legacy `mw_token` 建立会话，portal purpose lease 本身仍不能访问 main/dsh。登录/登出保留 double-submit CSRF。holder A→B 迁移后，A 的旧 Portal lease 因 audience 不符在新 holder 处失效，B 必须用自己的 token 重新登录并重新计算唯一 self，新 holder 登录只签 B 自己的 portal/main lease。登出只清当前 Portal lease 和 legacy `mw_token`，不清任何 daemon 的 main/dsh Cookie 或其他 daemon 的 Portal Cookie。legacy `mw_token` 仅清理、不迁移。
- **Portal self 单次登录（issue #189）**：显式 Portal 登录在当前 holder token 与 CSRF 均通过后，同时建立两个独立会话：该 holder 的 `mw_portal_<daemonID>_lease`（滑动 24h）和同一 holder daemon 的 `mw_main_<daemonID>_lease`（固定 24h、不滑动），均 HttpOnly、`SameSite=Lax`、`Path=/`、HTTPS 下 `Secure`，master token 不进入 Cookie。self main lease 复用 `app.Server` 现有 `authIssueMainLease` 窄回调签发，audience 在 `portalConfig` 接线时固定为本 holder Server 的 daemonID，不由 registry 行、`open_port` 或浏览器输入决定；self 进入主站也不以 registry 行作为授权证据。普通 Portal 认证请求只续 Portal lease，**不得顺带续 self main lease**；main lease 到期或撤销后按主站既有规则重新登录。Portal 登录不单独签发 dsh lease，非 loopback 下 dsh 仍在实际加载 iframe 时走既有 main lease → 一次性 dsh lease 流程。token 轮换、daemon 重启和 holder 迁移继续按既有 audience/代际规则使旧会话失效。self main 回调返回 false 时仍返回 200 与 portal lease，并由 `handleAuth` 额外输出一条不含 token/lease 的静态告警日志（即使回调自身不打日志也不静默失败）；回调实现方严禁记录、持久化、回显或以其他方式暴露 `masterToken` 或签出的 lease。生产两 issuer 共享同一 `master`、同一 audience（`portalConfig` 绑定）与 `MaxLeaseTTL` 守卫，失败条件一致。
- **Portal 最小元数据与缓存**：self 保留九个详情字段；external 在服务端只序列化 `scope/repo_name/open_port`，PID、路径、repo hash、instance ID、启动时间、alive、raw port/host 与认证状态整字段省略，不能靠 CSS 遮罩代替。`/api/list` 在任何认证或提前返回前设置 `Cache-Control: no-store`，覆盖 200/401/withAuth 503/重复 holder 503，错误 body 不含注册名称或详情。
- **Portal Open 与目标授权**：Open 只用当前页面 protocol/hostname 和数值 open_port 构造固定 `/` URL，不带 query、fragment、token、lease、handoff、postMessage 或自动 SSO，并使用 `noopener noreferrer` 与 no-referrer。目标 daemon 是最终授权者，self 是旧“目标一律按需登录”规则的唯一例外：holder Portal 登录已种下有效 self main lease 时，self 主端口通过同 host Cookie 校验该 main lease 直接进入主页面、不再要求第二次 token；该 main lease 缺失/过期/被撤销时主站仍显示自己的登录页。external 完全不变：Portal 不替 external 登录、不获取或验证其他 daemon 的 token、不代签 external lease；external 已有自己的目标 main lease 时可按现有规则直接进入，否则显示目标 daemon 自己的登录页。`-portal-port 0` 不注册也不监听，因此该进程不会出现在其他 Portal 列表中。
- **Cookie 残余风险**：Cookie 按 host 而非端口发送；同 host 其他端口的恶意 HTTP 服务仍可能收到 `mw_*` lease 并重放给原 daemon。per-daemon 名称与 purpose/audience 只防覆盖、误用和跨 daemon 认证，不提供跨端口保密；更强隔离需要独立 hostname 等部署边界。
- **速率限制**：实例端认证失败限流 20 次/分钟/IP；Portal 端 CSRF token 生成限流 1 req/s/IP，认证尝试限流 20 次/分钟/IP。
- **`mw start` 参数分派**：`mw start <flags>` 与裸 `mw <flags>` 等价；`start` 先单独剥离再解析 flags，多余位置参数明确报错，不得静默忽略。
- **Shutdown 与残留文件**：graceful Shutdown 先停止 main/Portal/dsh 新请求并 join poller 等 loader 使用方；普通 HTTP 在途请求最多等待 5 秒，TTY/SSE/WebSocket 等长连接不等待自然结束。仅正常关闭成功且 loader 使用方全部退出后才删除本进程 token 文件；超时或任何错误保留 0600 文件并记录不含 token/本机路径的警告。异常退出残留不由其他 daemon 自动删除，操作员确认进程退出后再清理。`--portal-port 0` 只关闭 Portal 注册和监听，不改变本进程 token 初始化、读取与轮换语义。
- **升级边界**：升级前停止旧 daemon 与旧 Portal，不承诺新旧版本混跑时认证域兼容；不自动迁移或删除 legacy token。每进程 token 不是同 OS 用户之间的安全沙箱，同用户恶意进程仍可能读取其拥有的文件。
- 可选内置 HTTPS：`--tls-cert/--tls-key`；Portal 可绑定 `0.0.0.0`，远程登录使用当前 holder 的 Portal lease 与 CSRF，而非 legacy `mw_token`。
- **Tailscale HTTPS**：~~当 Tailscale 可用时，Portal 持有者自动配置 `tailscale serve` 提供 `https://<machine>.ts.net` 域名访问（Let's Encrypt 证书）。~~ **（暂未启用）** 在 macOS 下测试发现 tailscale 1.98 CLI 的 `serve` 命令存在 bug：`tailscale serve --bg <port>` 返回成功但实际未配置代理、`tailscale serve status` 始终报告 No serve config。相关代码（`tailscaleServeLoop`、`ensureTailscaleServe` 等）已封存不调用，待 tailscale 修复后恢复。Tailscale WireGuard 隧道本身提供网络层加密，仍可通过 `http://100.x.x.x:PORT` 安全访问。
- 涉及宿主机图形界面的快捷动作（例如从侧栏直接打开 Terminal / Finder）只在浏览器通过 `127.0.0.1` / `localhost` 访问时展示；远程访问时隐藏，避免误导用户在远端会话里触发本机 GUI 行为。
- 对应后端接口也强制仅接受 loopback 客户端请求，不能只依赖前端隐藏来形成安全边界。
- Loopback 判断仅支持 IPv4（`127.x.x.x` / `localhost`）；IPv6 地址（含 `::1`）不被识别为 loopback，需走完整的 Token 认证流程。
- 日志/回放脱敏：
  - env 键名包含 `TOKEN/SECRET/KEY/PASSWORD` 的值写入状态时替换为 `***`。
  - 输出回放中按模式脱敏主流 AI key（如 `sk-***`）。

## 7. 当前实现状态（与愿景差异）
- **已实现：桌面端 worktree 侧栏折叠 / 展开（v0.6.0，来源 issue #99；计划与分期见 `docs/plans/feature-v0.6.0-webui-sidebar-responsive/`）**：折叠态为 `#app` 上的单一 `.collapsed` CSS 类（`#sidebar` `width: 0` + `overflow: hidden` + `visibility: hidden`（后者把折叠态侧栏按钮移出 Tab 焦点序列，`width:0` 只裁剪不移出），`#main` 因 `flex: 1` 自动吃满，JS 不做任何宽度计算）；开关为 `#header` 左侧（实例 tab 之前）常驻的双尖括号 chevron 按钮（`<<` 展开态 / `>>` 折叠态，`toggleAttribute("hidden")` 翻转，且因 UA 的 `[hidden]` 提示规则仅限 HTML 命名空间，配套显式消费规则 `#sidebar-toggle-btn svg[hidden] { display: none !important; }`；按钮带 `aria-label` / `aria-controls` / `aria-expanded`），`#sidebar` 与 `#main` 的同级层级不变；状态持久化于 `localStorage` key `mw.ui.sidebarCollapsed`（默认值按视口分派——key 缺失 / 解析失败 / 抛异常一律降级为按视口分派的默认值（R14）且不持久化）；`Ctrl/Cmd+B` 经首个全局 keydown 切换（忽略 `event.repeat`，拒绝 `event.altKey`（AltGr 布局），`key.toLowerCase() === 'b'` 兼容 Caps Lock / Ctrl+Shift+B，target 有 `dialog` 祖先（modal 前台防盲切，PR #110 评审）或落在 input / textarea / `[contenteditable]` 内不触发且放行事件本身——守卫的真实职责是保护不自行截断的输入宿主即 modal 表单字段）。R16 的真实机制（终稿，经 vendored 源码核实）：终端不是 iframe（pty 渲染器把 xterm 画在同文档 div），且 xterm 的 `_keyDown` 经 `evaluateKeyboardEvent` 求值后对**产生数据的路径**（Ctrl+B → `\u0002` 原样到达 TUI）或置 cancel 标记（Tab/Enter/Escape）的按键调 `cancel(e, !0)` 自行 preventDefault + stopPropagation——这些按键死在 xterm 内、到不了父文档监听器；**不产生数据也无 cancel 标记的组合（Ctrl+Shift+B、Ctrl+Alt+B、macOS Cmd+B）不被 cancel**，照常冒泡到父文档，由守卫兜底（Ctrl/Cmd+Shift+B 即刻意保留的切换路径）；跨 frame 隔离仅对 opencode / reasonix / dsh 的 web UI iframe 成立（其按键确实到不了父文档，不做 postMessage 绕过）；折叠 / 展开后按固定顺序（先切 class、下一动画帧再 fit）重排活动 xterm（xterm-addon-fit），无滚动条 / 错位；与 `toggleGitSection()` 的 staged / unstaged 折叠状态完全正交（行为用例双向驱动验证）。触屏交互已落地（PR4，issue #100 L3，见下）。**视口与高度（PR2，issue #100 L1）**：`#app` 高度基准 `100vh`（旧 Safari fallback，声明在前）经 `@supports (height: 100dvh)` 渐进增强为 `100dvh`（跟随移动端地址栏收展、零 JS）；宽度 `100%` 取代 `100vw`（`vw` 计入滚动条槽导致横向溢出）；viewport meta 补 `viewport-fit=cover`，`#app` 以 padding 消费全部四个 `env(safe-area-inset-*)`（刘海与 Home Indicator，border-box 内缩子元素，桌面端四值全 0 零变化）。iOS 软键盘：不引入 `interactive-widget=resizes-content`（仅 Chromium/Android，§3.5/§8 显式排除），改由 `window.visualViewport` 的 `resize`/`scroll` 监听把 `#app` 内联高度钉在可视底边（`offsetTop + height`，布局坐标系），遮挡判定哨兵用 `document.documentElement.clientHeight`（`vv.height` 与 clientHeight 均排除滚动条，而 `window.innerHeight` 不排除经典滚动条槽——CSSOM View 两处规范事实）；捏合 / 双击缩放（`vv.scale ≠ 1`，此时 `vv.height` 随缩放收缩并触发 resize）显式退出钉高并清除既有钉高；`scroll` 仅在已钉高时重钉，纯平移不引入钉高（body 不滚，平移移出顶部的内容不可达，不应把布局钉死到该几何）；遮挡消失即清除内联高度交还 CSS 级联；高度收窄经 flex 列下传、终端宿主既有 ResizeObserver 触发 xterm 重排，保证输入区在键盘上方；无 `visualViewport` 的环境（旧浏览器）优雅降级为无操作。与 PR1 折叠同场验证（R12）：折叠管 `.collapsed` 类、本层管内联高度，`#app` 上两处不相交的状态写入同时生效不跳动。**断点与 drawer 形态（PR3，issue #100 L2）**：三档断点——窄屏 `≤768px`（drawer）、中间档 `769–1024px`（收窄侧栏并排，768 归窄屏，两档不重叠）、宽屏 `>1024px`；仍由 PR1 的单一 `.collapsed` 类驱动两种渲染形态（§3.1 单一状态机，无第二个状态变量），PR1 的零宽折叠规则整体限定进窄屏块的补集 `@media not all and (max-width: 768px)`（`all` 匹配全部媒体类型、取反后恰为 width > 768px 含分数宽度，与 `(max-width: 768px)` 无缝互补——不能用 `min-width: 769px`：媒体查询接受分数宽度，(768, 769) 死区（如桌面 200% 缩放 1537px 物理宽 = 768.5 CSS px）下两条查询都不命中，折叠规则失效、toggle 按钮视觉惰性（class 与 aria 照翻但渲染不变），这是 PR3 相对 PR1 全局规则会引入的回归缝；选择器与四声明逐字保留）。窄屏下 `#sidebar` 改 `position: absolute` 覆盖于 `#main` 之上（`#app` 补 `position: relative` 作定位包含块，已核实对既有 absolute/fixed 元素——connection overlay 为 fixed、其余各有更近的 positioned 祖先——零影响；**PR #110 评审修复（B2）**：绝对定位的包含块是 `#app` 的 padding box，`top:0/bottom:0` 本会跨越安全区条带——刘海机 drawer 顶部的 `.sidebar-title` 曾整体落入状态栏带内不可见不可点，现窄屏块 `#sidebar` 规则以与 `#app` 相同的四值 `env(safe-area-inset-*)` padding 内缩内容（盒保持全出血、宽度仍 `var(--sidebar-width)`，横屏左右 inset 同覆盖；遮罩无内容、刻意不内缩以保持点任意处关闭）——PR2「刘海与 Home Indicator 不再遮挡内容」的表述对 drawer 曾不成立，此修复后成立），`#main` 保持全宽在下方；关闭态 `transform: translateX(-100%)` 移出画布 + `visibility: hidden` 把抽屉按钮移出 Tab 焦点序，打开态继承基础规则的 `var(--sidebar-width)` 宽度与初始 `visibility: visible`——§3.1 的「不可见抽屉」陷阱由折叠规则的断点限定关闭而非覆盖修补；无 transition / 动画（明确非目标，与桌面折叠同为瞬时翻转）。遮罩 `<div id="sidebar-mask">` 为 `#app` 子元素、全局 `display: none`，仅窄屏且 drawer 打开（`#app:not(.collapsed)`）时 `display: block` + `position: absolute; inset: 0` + `var(--modal-backdrop)` 底色，盖住 `#main` 与 tab 区、点遮罩走 `closeSidebarDrawer()`（`applySidebarCollapsed(true)` + 持久化，与开关按钮 / `Ctrl/Cmd+B` 同一条单一状态路径）；z-index 分层按钮 40 > drawer 30 > 遮罩 25 > `#main` 内容（含 terminal-controls 20），全部低于模态层 9999，且按钮的 position/z-index 提升仅限窄屏媒体查询内（桌面 connection-overlay 覆盖关系不变）。**PR #110 设计变更**：窄屏 drawer **打开态**下开关按钮脱离 `#header` 流，成为 drawer 右缘外侧的 fixed tab（`#app:not(.collapsed) #sidebar-toggle-btn`——`left: calc(var(--sidebar-width) - 1px)` 压住 drawer 1px 右边框贴合无缝、表面色与右缘圆角成 tab 形态；原浮于 `#header` 左侧与 drawer 标题行重叠为用户实测报障的由来；按钮祖先链无 transform/filter/perspective，fixed 相对视口成立——drawer 全出血左缘即视口 x=0、宽 `var(--sidebar-width)`；DOM / chevron 翻转 / aria / 单一状态机零改动，关闭态提升规则保留）。窄屏 tab 栏补 `scroll-snap-type: x proximity` + `.tab { scroll-snap-align: start }`（`proximity` 只在停驻接近吸附点时吸附，小幅度滑动不橡皮筋；`start` 把半露 tab 的左缘对齐滚动口拉全），隐藏滚动条规则族原样复用不动。R14 默认值按视口分派：key 缺失或解析失败 / 抛异常时 `defaultSidebarCollapsedByViewport()` 经 `window.matchMedia("(max-width: 768px)")` 分派（窄屏首访 drawer 默认关闭不遮挡终端；无 matchMedia 或 matchMedia 抛异常一律降级宽屏默认展开）；显式持久化值永远优先、从不咨询视口——桌面收起过的用户窄屏 drawer 亦默认关闭，这是共享 key 的自然结果而非特判（§5.3-5）；默认值仅在首次加载分派，会话中跨越 768px 不重算（`.collapsed` 类按当前断点自然呈现两种形态）。**触屏交互（PR4，issue #100 L3）**：侧栏分栏拖拽从 mouse 事件迁到 Pointer Events——handle 内联 `onpointerdown="startSidebarResize(event)"`，`startSidebarResize` 对 handle 调 `setPointerCapture(e.pointerId)`（capture 把该指针后续事件重定向到 handle，拖出窗口不丢事件；调用 try/catch 守卫 NotFoundError——pointerId 非活动指针（合成事件 / 时序边缘）时抛，而非「无 capture 支持的引擎」——抛出时降级为 document 监听器路径），document 级 `pointermove`/`pointerup`/`pointercancel` 监听，`pointercancel` 同 stop 处理（iOS 在 UA 接管手势时触发）；函数首行重入守卫 `if (isResizingSidebar) return;`（拖拽中第二指针 pointerdown 不重置基线、不重复 capture——DOM 规范对相同 type/callback/capture 去重，真实危害是基线劫持与双指针争用而非监听器泄漏）；钳制数学一字未动（minTop 120 / minBottom 100，`Math.max(minTop, Math.min(sidebarContentHeight - minBottom, newTopHeight))`）；`e.preventDefault()` 保留。`touch-action: none` 常驻 handle（手势起始即求值，拖到 pointerdown 才设对已晚；4px 条带下无可滚内容，常驻无损失）；`user-select: none` / `-webkit-touch-callout: none` 按 `.dragging` 拖拽态作用域（PRD「拖拽时」字面），原 `:hover, .dragging` 组合拆分——`.dragging` 半支全局、`:hover` 半支入 hover 媒体块。触控目标：`@media (pointer: coarse)` 下 `.icon-btn` 与 `.term-ctrl-btn` 得 `min-width: 44px; min-height: 44px`（min-* 非固定尺寸，used = max(content, min-*)；`.icon-btn` 基础规则零 width/height 声明的护栏入测试；`--term-ctrl-btn-size` 变量驱动基础值不变；44 写 px 不写 pt）；40px `#header`（border-box，减去 1px border-bottom 后内容盒 39px）中 44px `.icon-btn` 盒居中即 [-2.5, 41.5]，触屏上溢出虽不可见（`.icon-btn` 无边框无底色、R11 使 hover 底色不渲染）但不可见≠可命中——`body, html` 的 `overflow: hidden` 会裁掉 `env(safe-area-inset-top)=0` 设备（iPad / Android / 无刘海机 / 桌面触屏）header 顶边（即视口 y=0）之上的 2.5px，裁剪区不参与命中测试（违反 ≥44 字面；刘海机不受影响），故 coarse 块内 `#header .icon-btn` 规则 `top: 3px` 把盒下移到 [0.5, 44.5] 完整落入视口、越过 header 底缘的约 4.5px 以 `z-index: 40` 压过 `#workspace` 顶缘保证命中（特异性 (1,1,0) 高于窄屏块 `#sidebar-toggle-btn` 的 (1,0,0)，故 z-index 取与窄屏规则相同的 40，窄屏+coarse 同场时 drawer 分层逐字节不变；glyph 视觉近乎居中）；`.icon-btn` 的另一使用点 `.sidebar-actions`（新建 / 导入按钮）同受 44px 地板影响，侧栏标题行高触屏下约 43→68px，属 R10 本意的接受后果。hover：全文 22 处 `:hover` 全部包进 `@media (hover: hover)`（原位包裹保持级联顺序；scroll-bar thumb 的 `:active` 半支与 handle 的 `.dragging` 半支作为非 hover 交互态全局保留；dark-scheme 内的 remote-access hover 覆盖将 hover 查询嵌套进颜色查询内；不支持 hover 媒体的古老浏览器整块丢弃 = 无 hover 样式，可接受降级）。§5.4-2 范围：R10 的字面范围是 `.icon-btn` + `--term-ctrl-btn-size`，其余可见控件审计后维持原尺寸并附理由（worktree 行 / git section 头 / git change 行 = 全宽行，一维远超 44；`.wt-action-btn` 为 hover 门控形态——桌面上是既有形态；**触屏上显形原经粘滞 hover 实现（点按行 latch :hover），R11 的移除使不可达成为 PR4 新增（§8 ④）的接受后果**（此前文档误记为「既有行为非 PR4 新增」，PR #110 评审已修正定性）；且 `opacity: 0` 不拦命中测试，若不留防护将成为永久隐形仍可点的陷阱——`@media (hover: none)` 下 `.wt-actions { pointer-events: none; }` 关闭该隐形命中区（恢复常驻显形 / 长按属 §8 ④ 暂缓的产品决策）；`.tab` / `.new-tab-btn` / modal 与 `#instance-actions` 通用按钮 / `.modal-close-btn` / `#status-bar` 带不透明盒，44px 化会在 40px header 或 dialog 内可见溢出，留作产品决策；4px 拖拽条带属 R9 手势范畴）。
- **已实现：终端快捷按键输入面板（v0.6.0，PR1+PR2 已落地——计划与分期见 `docs/plans/feature-v0.6.0-terminal-quick-keys/`；来源 issue #100 输入缺口——软键盘无 Esc/Ctrl、无系统粘贴气泡；R18–R22）**：`#terminal-controls` 首子元素为键盘图标入口按钮（DOM 序在 Refresh 之上，复用 `.term-ctrl-btn`；桌面同显功能等价，title 无 aria，动作绑 `pointerdown`+`preventDefault()` 不监听 click——保终端焦点与软键盘）；单一面板 DOM 为 `#terminal-controls` 子节点、`position: absolute; top: 0; right: calc(100% + 8px)` 贴按钮列左展、顶缘对齐入口（设计评审修订①），容器补 `bottom: 20px`（双向偏移确定高，扣 ~17px 状态行带）+ `pointer-events: none`（按钮与面板各自 `auto`），面板 `max-height: 100%; overflow-y: auto`（超高内部滚动，评审 M-1）+ `max-width: calc(100vw - 88px)`；可见性 = 活动 pty 会话存在 && `session.quickKeysOpen` 旗标，`syncQuickKeysPanel()`（读旗标 + `classList.toggle` + 隐藏复位内容态）挂 `renderWorkspace` 与开关处理器两处、幂等——切实例只隐藏不改旗标、回切恢复，删实例 / 切 worktree / web kind 同归「无活动会话即隐藏」，无第二面板 DOM / 全局面板变量 / 点外关闭（手动收起唯一入口 = 再点入口 toggle）；键网格 11 键（Esc `\x1b` / Tab `\t` / ⇧Tab `\x1b[Z` / 方向四键按 `term.modes.applicationCursorKeysMode` 发送时分支 SS3 `\x1bOA-D` vs CSI `\x1b[A-D` / ^C `\x03` / ^D `\x04` / Copy / Paste），列数显式分档 `repeat(3, 1fr)`、`@media (max-width: 480px)` 退 `repeat(2, 1fr)`（禁 auto-fit/auto-fill，§3.1 警戒③），coarse 键 ≥44px（R10/R11 约定），**Copy/Paste 两键 PR1 曾为 disabled 占位，PR2 已解除并接管剪贴板逻辑（R21/R22）**：粘贴按能力分派（无 UA 嗅探）——`navigator.clipboard.readText` 存在（安全上下文）走路径 A：pointerdown 瞬态用户激活内读取，thenable 拒绝 = 反馈 + 自动落路径 B（§7 缓解条款落地）；不存在（局域网裸 HTTP 主场景）走路径 B：同一面板 DOM 切「粘贴兜底态」（在屏 textarea——离屏则 iOS 粘贴 callout 锚到屏外，与终端本身无法 summon paste 同构；提示长按→系统粘贴；`paste` 事件取文本后自动切回键网格；取消切回不关面板；期间终端失焦为预期 §4-2）。两路径汇合同一管线（各段为可切片纯函数）：`normalizePasteNewlines`（`/\r?\n/g`→`\r`，孤立 `\r` 不动，镜像 vendored xterm 自带粘贴）→ `stripBracketedPasteMarkers`（剥离内嵌 `\x1b[200~`/`\x1b[201~`，注入防护 Orca 纪律）→ 256Ki 码元上限截断（`QUICK_KEYS_PASTE_MAX_CHARS`，先于包装使收尾 `\x1b[201~` 永不断裂；空剪贴板 / 超限经既有 `updateStatus` 反馈）→ `maybeWrapBracketedPaste`（iff `term.modes.bracketedPasteMode`，与 vendored xterm 同规则、不做 altScreen 排除）→ `sendQuickKeyBytes`（IME 队列与 onData 闸门与字节键同路，见下文发送契约）。客户端系统归属天然成立（剪贴板 API 为浏览器侧能力，remote 读写恒为浏览器所在机器，无 `isRemoteAccess` 分支、无后端通道，禁词测试钉死）。复制选区优先 / 视口兜底：`term.hasSelection()` 非空 → `getSelection()`（桌面选区；TUI mouse 上报态维持 xterm Shift+drag 惯例）；否则 `extractViewportText` 取 `term.buffer.active` 的 `[viewportY, viewportY+rows)` 行（`buffer.active` 身份即 pty 普通缓冲 / TUI alt screen 分态，一套代码两态自动正确——TUI 帧复制可用），逐行 `translateToString(true)` 去尾、丢尾部空行；写入 `navigator.clipboard.writeText()`，否则 `execCommand('copy')` 兜底（readonly、屏外但 display 可见、selected 的临时 textarea，用户手势链内同步执行，iOS Safari deprecated 但可用【beta 实测项】）；成功 / 拒绝 / 无内容均 `updateStatus` 反馈。触屏拖选复制不做（三条结构性证据 + Orca 旁证，§3.5/§8）；发送一律 `term.input(bytes)` 走既有 onData 闸门（终态拒发 / 查询应答过滤 / WS-HTTP 传输，零新传输代码）；IME 组合态旗标与字节队列按会话挂载，compositionend 后向产生组合的那个会话 flush（不重取活动会话，会话销毁随弃）；web kinds 无等价能力（入口随 `oc-hidden` 隐藏，R15）。
- **专用 Reasonix Web 实例由 issue #160 移除（当前决策）**：`kind=reasonix` 的专用 web 聊天实例（`reasonix serve` 子进程、`/rx/<id>/` 反代、iframe renderer、创建页签、独立 loopback listener 与上游契约脚本 / CI 步骤）已退出当前产品。当前行为：创建对话框只有 Terminal / OpenCode-Web / DSH-Web；`POST /api/instances` 的 `kind=reasonix` 走既有 unknown-kind 拒绝路径返回 `400`，不生成记录、不启动进程；`GET /rx/<id>/…` 返回 `404`；实例响应不再带 reasonix 的 `web_url`；启动不再注册该 kind、不再探测 reasonix 版本。移除前持久化的 `kind=reasonix` 记录在下一次 daemon 启动时一次性退休（先做本机 `state.json.reasonix-removal.backup`，只对自身 pid+port 校验通过的存活 serve 有界停止，只删除已知管理文件），机制详见 `docs/ARCHITECTURE.md` §4.2。
  - 不受影响：`~/.reasonix`、自定义 Reasonix home、旧 `home/` 与其中的会话/配置/凭据、上游 reasonix CLI/Studio 的安装与卸载，以及 PTY / OpenCode Web / DSH Web 与通用 Tag 能力——自行安装的 Reasonix CLI/TUI 仍可作为普通终端实例运行，但产品不再提供专用 Web 集成。
  - 历史决策与当时的取证保留在 `docs/plans/reasonix-native-ui/` 与本 issue 的计划目录，本次移除不重写那些当时事实，也不回溯 Git 历史；移除记录见 `CHANGELOG.md`。
- **每进程认证（issue #139，本批交付契约）**：token store/loader 与启动凭据分离按 §6 的独立进程边界接线；空 token fail-closed、实例化 config 命令和 Shutdown 收尾须由对应实现与验收全部落地后才算整批完成，不能仅凭先行接线宣称验收通过。运行时文件缺失/损坏只产生新会话 `503`，既有连接保持；`clear-auth` 则产生成功加载的空 token 并关闭新会话。
- **`mw start` 参数分派（issue #139，独立 CLI 修复）**：两种启动形式的 flags 等价与多余位置参数报错须由独立解析测试验证，不与 token 认证行为混作同一完成项。
- 已实现：worktree/instance 管理、Web UI、API、输出回放、脱敏、认证与可选 HTTPS、MCP tools 列表接口。
- 已实现：侧栏主工作区/各 worktree 项提供两个快捷入口，可一键在宿主机打开对应目录的 Terminal（zsh）与 Finder 窗口，便于在 Web UI 与本机 GUI/CLI 间快速切换。
- **已实现：Start Instance 的 Template 并排按钮选择（issue #191）**：Start Instance 弹窗 Terminal 页签的 Template 由下拉框改为 `#tagButtons` 内并排可换行的按钮（`flex-wrap: wrap`），每个 PTY 模板一个按钮，主标签为模板 `id`（`opencode-web`/`dsh-web` 仍在各自页签启动，不出现在按钮组）；桌面悬停端悬停 `title` 显示完整命令与 `cwd`/`preStart`/env 摘要，触摸/无 hover 设备（`@media (hover: none)`）在按钮内额外显示一行可见命令副文案（超长省略号截断，无命令模板不显示该副行），保证 iPadOS 点选前可见命令；`aria-label` 统一提供完整未截断的 `id — command`（无命令时为 `id`）供读屏使用。点选按钮即回填 Custom Command（`tag.command`）与 Name（`tag.id`）并以该模板作为提交 `tag_id`；再次点击已选按钮取消选中（`tag_id` 回到 `""`，输入框文字保留）。打开弹窗默认不选中任何模板（`tag_id` 为空时按现有规则走临时命令或普通交互 shell），按钮带 `aria-pressed` 与键盘 `:focus-visible` 焦点框，选中态使用主题 `--active-bg`/`--active-color` 变量并区分明暗主题。2s 轮询触发的 `renderModals()` 在模板列表签名未变时不重建按钮 DOM（保焦点与选中态），已选模板被删除时自动清空选中 `tag_id`；OpenCode-Web / DSH-Web 页签与后端 `/api/tags`、`POST /api/instances` 契约不变，iPadOS 冻结兼容性机制不涉及本弹窗表单区。
- **已实现：顶栏实例按钮 v2 纯按钮状态机与 busy spinner（button-busy-ux PR1）**：顶栏按钮区（`#instance-actions`）删除 `#instance-state-text` 节点与全部 `Starting…`/`Stopping…` 状态文字，只由 4 个固定 `<button>`（`restart-btn` 固定文字 `Start`、`stop-btn` 固定 `Stop`、`retry-stop-btn` 固定 `Retry Stop`、`delete-btn` 固定 `Delete`）的显隐、`disabled` 与 `aria-busy`（CSS `::before` 12×12 `currentColor` 缺口弧，`margin-right: 6px`，`0.8s` 旋转，`prefers-reduced-motion` 下 `animation: none` 静态环）覆盖状态机；四按钮 `textContent` 永不因 busy 改变，`disabled` 与 `aria-busy` 在可见时同源于 `busy`，任一时刻最多 1 个按钮旋转，不摆非 busy 灰占位按钮，按钮 class 与配色 token 不变（`restart-btn` 保持 `instance-action-start` 默认浅底深字、`delete-btn` 保持 `.danger` 红字浅底）。
  - **Start 两段式（O7/O8）**：终态点 `Start` 后同步建立本地 `startIntent`，在快照仍停留旧终态卡的窗口（P4）或 `starting` 未达进度/2s 的 Stage 1 只显示转圈禁用的 `Start`（`Delete` 隐藏、绝不在旧卡出指向旧 ID 的 `Stop`）；当目标 `status==='starting'` 可见且满足进度信号（`pid>0` 或 Start POST 成功返回记录的 `localSpawnDone`）或满 `START_STOP_REVEAL_MS`（2000ms，由一次性 `setTimeout` 到点重投影兜底）时进入 Stage 2：显示可点不转的 `Stop`，同时 `Start` 继续转圈禁用；外部/跨标签页 `starting`（无本地 `startIntent`）按快照 `created_at`（无效时用本地首次观察时间）计算已存在时长并配一次性 timer。后端 `status` 离开 `starting`（ready 到 `running`/`unhealthy`，或失败/取消落终态）立即停转收起 `Start` 切稳态（`running`/`unhealthy` 只留 `Stop`，终态给 `[Start][Delete]`），Web iframe 后续加载交给主面板既有 Loading。restart POST 在飞窗口（含 dsh missing 直接调 `restartOperation`）在旧终态卡同样显示 `Start` 旋转禁用；pre-commit 明确失败且目标未进入 `starting` 时立即清 `startIntent` 恢复原错误提示；`startIntent` 本地窗口最长保留 `PENDING_CONFIRM_TIMEOUT_MS`（30s）。
  - **Stop 方案 C（O9，取代 #167 T02 “attempt 进行中恒禁点”的前端规则）**：点 `Stop` 后先进入 S1（P2c），只显示转圈禁用的 `Stop`（`STOP_RETRY_UNLOCK_MS=2000`ms）；后端 1s 有界等待返回 `409 stop_in_progress` 释放 HTTP pending 后也不提前解锁（本地 `stopIntent.phase==='active'` 独立于 HTTP pending）。满 2s 仍未停完且未失败转 S2a（P2b）：`stop-btn` 恢复可点不转（文字仍 `Stop`），再点回 S1 重计 2s（常见情况下 1s 409 已释放旧 HTTP，会发新 POST join 后端 attempt；若旧 HTTP 异常挂起超过 2s，`acquirePending` 同 key 合入原 promise 不发并发第二个 POST，且旧请求 settle 不改新 entry 的 `phase`、不提前解锁）；后端 `Manager.Stop` 对 `stopping` 仍按 `lookupStop` join 活跃 attempt 或开新 sequenced attempt。若 `stop_attempt_failed=true` 则不等 2s 立即进 S2b（P2a）只显示可点不转的 `Retry Stop`（提前失败优先于本地 timer；刚点 `Retry Stop` 时对快照尚未清掉的旧失败标记用 `priorFailureCleared` 短暂掩蔽，保证首帧即切 S1 旋转，待标记清除后再遇新失败仍立即回 S2b）。未满 2s 落到终态立即清 `stopIntent` 回 `[Start][Delete]`，实例回 `running`/`unhealthy` 且本次点击 HTTP 已结束时也清 `stopIntent` 回稳态 `Stop`；旧 timer 回调校验 Map entry 引用相等后失效。Start Stage 2 点 `Stop` 取消立即只转 `Stop`（`Start` 隐藏不双转）。
  - **边界与保留项**：`Delete` 保留原生 `confirm`（取消零锁零请求），确认后 P1 只显示旋转 `Delete`（`Start` 隐藏），同页同 key 防重由模型与 `acquirePending` 合并承担，`instanceActionInFlight` 完全退出顶栏并删除声明与全部引用；`unknown`/无活动实例/非七态/pendingReplacement 四按钮全隐藏；30s `Result unconfirmed` notice（`#instance-pending-notice`）保留原显示条件并做单行省略（`max-width:min(360px,26vw)`）+ `title` 全文；全局 `button:hover` 原位改为 `@media (hover: hover)` 内 `button:hover:not(:disabled)`（`:hover` 计数仍为 26）；焦点仅在聚焦按钮变为 `hidden` 时回落 `.tab.active`（`tabIndex=-1, preventScroll:true`）→ `blur()`。**不变**：后端七态、`CanStart`/`CanStop`/`Manager` 规则、HTTP API/状态码与 payload、Web 主面板状态卡/横幅文案与“Only starting spins”/stopping 静态方环、底部 Transport 文案、tab `title`/`aria-label`、冻结 iPadOS 几何与 `#terminal-controls`（终端 `Refresh & Scroll to Bottom` 按 O4 排除）。（本条为 PR1 顶栏范围记录；Start 弹窗与 DSH missing 的 PR2 落地见下条。）
- **已实现：Start Instance 弹窗 `Start` 与 DSH missing 弹窗 busy 一致化（button-busy-ux PR2）**：
  - **Start 弹窗 `Start`（`#start-instance-btn`）**：标签恒为 `Start`（不改文字）；新增共享纯函数 `isCreatePendingActive()`（直接 `for (const p of pendingActionsByKey.values())` 遍历检查 `p.createPending && !p.timedOut`，不展开数组）；`syncPendingButtons` 先对匹配 `doStartInstance` 的提交按钮同步写 `disabled = createPendingActive` 与 `aria-busy` 字符串，再委托 `renderInstanceActions()` 更新顶栏（带 `typeof` 守卫）。`updateDshStartAvailability` 所有非能力阻断的出口（非 remote/非 dsh 分支与探测通过分支）改为 `btn.disabled = isCreatePendingActive()`，探测在飞与探测失败/缺失/不支持的 `true` 分支保持禁用（非 busy 时不带 spinner）；因此 `createPending` 在飞期间即使 remote dsh 版本探测晚返回 `remote_capable:true` 也不会把 Start 误解锁。`createPending` 通过 `acquirePending` 原合同在 dsh 能力检查或 create POST 首个 `await` 前同步建立、30s 有界确认与 ambiguous create 不自动重发规则不变；busy 时由 `.form-actions button[aria-busy="true"]::before` 出 spinner，`button:disabled[aria-busy="true"]` 在该作用域用 `opacity: 0.85; cursor: progress`（非 busy 的 `.form-actions button:disabled` 仍 `.55`），reduced-motion 停转名单同步加入该选择器。**L2 关窗合同保留**：Start 弹窗 Cancel/✕/modal tabs 在 `createPending` 期间保持可用（已有 generation/selection 守卫兜底），只锁提交入口。
  - **DSH missing 弹窗（`kinds/dsh_web.js` `DshWebRenderer._chooseMissingAction` 与内部 `setBusy`）**：构造函数初始化 `_missingActionInFlight = false` 与 `_missingOpToken = 0`；`_chooseMissingAction` 首行 `if (this._missingActionInFlight) return;` 在任何 `await`、install 二次确认或 Cancel 分支之前防重入。局部 `setBusy(busy, text, busyButtonId)` 同步写 `_missingActionInFlight = busy`，遍历弹窗全部按钮写 `b.disabled = busy` 且仅 `busy && b.id === busyButtonId` 的触发按钮 `aria-busy="true"`（其余含 `✕`/Cancel/兄弟按钮恒 `"false"`，由 `.form-actions` 规则只为触发按钮出 spinner）；`progress.hidden = !busy`（有 `text` 时更新进度文字）；**只在 `busy === true` 时隐藏 `errorEl`**；`setBusy(false)` 额外恢复 `#dsh-missing-install` 的 idle 文案 `Install now (npm install -g)` 且不触碰 `errorEl`。`npx` 分支首行 `setBusy(true, 'Launching with npx…', 'dsh-missing-npx')`（补齐此前漏调的 busy）→ `POST /api/instances/dsh/launch` 成功后 `setBusy(true, 'Restarting the instance…', 'dsh-missing-npx')` → 共享 `restartOperation(id)`；`install` 分支首击只改原确认长文案并设 `_installConfirmFor = id` 后 return（零 busy 零请求），第二击清 `_installConfirmFor`/`_dismissedMissingFor` 后 `setBusy(true, 'Running npm install -g @deepseek-ai/dsh …', 'dsh-missing-install')` → `POST /api/instances/dsh/install` → `resolved_bin` 有值时更新原进度文案 `'Installed: … — restarting the instance…'` → 共享 `restartOperation(id)`。结果非 `ok` 或 `catch` 只记录 `failed`/`failureText` 不提前解锁，`finally` 在 `this._missingOpToken === opToken`（防旧操作迟到 settle 清新操作 busy）时统一先 `setBusy(false)` 再写 `errorEl.textContent = failureText` 并设 `errorEl.hidden`（弹窗仍打开则为 `false` 保证可见，被外部关闭则保持 `true`）；成功路径先 `_closeMissingDialog()` 再经 `finally` `setBusy(false)` 把内部标志、按钮 `disabled`/`aria-busy`、progress 与 install idle 文案全部复位供下次打开。未给 dsh launch/install/restart 新增短于后端的客户端 abort（busy 持续到请求 settle，避免 npm 后台仍在安装而 UI 误报失败）；后端路由、`restartOperation` 与 `acquirePending` 均未改。（本条为 PR2 范围记录；Worktree/tags 的 PR3 落地见下条，LLM/replacement `Retry` 见后续 PR4 记录。）
- **已实现：Worktree 创建/导入/删除/强制删除与模板目录按钮 busy（button-busy-ux PR3）**：非实例 L1 按钮统一复用既有 `loadingActions` Set 加新增 `buttonBusyRuns` 令牌表（`runWithButtonBusy(key, { timeoutMs, onChange }, task)`）：同 key 在飞重入直接返回原 promise 不执行 task；同步写锁并同步 `onChange(true)` 投影（首个 `await` 前完成）；`timeoutMs > 0` 用 `AbortController` + `setTimeout` 到点 abort（`fetchAPI`/`api` 原样透传 `opts.signal`）；`finally` 清 timer，仅当 Map 中仍是本次 run/token 才删 Map 项与 `loadingActions.delete(key)`，再幂等 `onChange` 从当前锁表重算按钮 `disabled`/`aria-busy`（不粗暴写死 false 盖掉新锁）。超时预算：Create/Import/Delete/Force delete 30s，Import 扫描 15s（`IMPORT_SCAN_TIMEOUT_MS = 15000`），`openTagsDir` 10s。非幂等写请求超时（`AbortError`）或无 `status` 的网络/未知错误由 `isButtonBusyTimeoutOrNetwork` 识别：**绝不自动重发**，先 `try { await refresh(); } catch (_) {}` 对账再给用户统一英文对账提示（Dirty Force delete 写入已有 `errorEl`）；带 `e.status` 的明确 HTTP 错误走原有 `alert(e)`/`body.message`/`worktree_dirty` 弹窗分支（409/400 等响应契约不变）。L1 表单写 busy 期间通过 `syncL1DialogCloseBusy` 禁用对应弹窗 Cancel/✕ 并用只绑一次的 `cancel` 监听 `preventDefault()` 拦 Esc（监听器内按 `isBusyNow()` 实时判断，解锁后 Esc 恢复；只读 Import 扫描不调用它、不锁关闭）。
  - **Create `Create`**：HTML 加 `id="wt-create-submit"`（保留 `class="primary"` 与 `onclick="doCreateWorktree()"`，标签恒 `Create`，spinner 走 PR2 已加的 `.form-actions button[aria-busy="true"]::before`）；`doCreateWorktree` 入口先同步快照表单 body（改输入不影响在飞请求体），取 `"wt-create"` 锁，`syncCreateBusy` 只锁 Create 提交与弹窗 Cancel/✕/Esc，**`AI Generate` 与 `LLM Settings` 保持各自独立锁不被误伤**；成功保持 `closeModal` → `await refresh()` → `selectWorktreeByID(res.id)` 原顺序。
  - **Import `↓` 与 Import 提交**：`openModal` 只在 `modal-import-wt` 分支内加已 `el.open` 守卫（通用 `openModal` 顶部不加 `if (el.open) return`，不影响 `promptStartInstance` 先清字段流程）：未打开时先设 `#import-candidates` `display = 'block'` 与 `'Scanning...'`，**同步 `el.showModal()` 后**才 `await api("/api/worktrees/unmanaged", { signal })`（15s 超时）；`importScanSeq` 序号 + 只绑一次的 `close` 监听（关闭时递增序号并 abort 当前 controller）；响应/错误写 DOM 前检查 `seq === importScanSeq && el.open`（关闭重开后旧响应即使序号已过也不会覆盖新弹窗），扫描阶段 Cancel/✕/Esc 可用（关闭即取消扫描）；失败用 `escapeHtml` 转义写 `'Error: ...'`，空候选写原 `'No unmanaged worktrees found'`。候选按钮设 `className = "import-row-submit"` 与 `btn.dataset.importKey = c.path`；底部按钮加 `id="wt-import-submit"`、`data-import-key="manual"`；`doImportWorktreePath(path)` 写输入框后调 `doImportWorktree(path)`，`doImportWorktree(sourceKey = "manual")` 供底部无参 `onclick`；共用 `"wt-import"` 锁与 `importBusySource`，`syncImportButtonsBusy()` 经 `querySelectorAll` + `dataset.importKey` 只给来源按钮 `aria-busy="true"`（触发按钮 spinner，其他行与底部只 `disabled` 不转），不重建候选列表；成功仅当 `wtImportName.value === name` 才清空输入再 `closeModal`/`refresh`/`selectWorktreeByID`；写 busy 期间锁本弹窗 Cancel/✕/Esc。
  - **行尾 `✕`（`deleteWorktree`）与 Dirty `Force delete` / 模板铅笔**：`renderSidebar` 保持 `✕` 仅 active 行显示（`@media (hover:none)` 规则不动），`"wt-delete:" + id` 锁在飞时把 `✕` 换成固定 18×18 占位盒内 12×12 `.spinner` SVG + `aria-busy="true"`（行高与右缘不跳），所有 busy 引起的重绘走 `safeRenderSidebarForBusy`（带 `!state.renamingWT` 守卫，#122）；`deleteWorktree` 保留 `ev.stopPropagation()`、先查锁再 `confirm("Delete worktree?")`（取消零锁零请求），body 仍为 `{ id }`，`worktree_dirty` 结构化拒绝在锁释放后走原 `showWorktreeDirtyDialog(id, e.body)`，`ignored_destroyed > 0` 英文提示原文保留。Dirty `Force delete` 保留 `TestWorktreeDirtyDeleteDialog` 全部锚点（`Confirm force delete?`、`btn.dataset.confirm = ""`、`{ id, force: true }`、`(e && e.body && e.body.message) || (e && e.message)`、`.addEventListener('cancel', () => {` 等）：首击仍只改确认文案 return，第二击经 `runWithButtonBusy("wt-force-delete", ...)` 置 `btn.disabled` 与 `aria-busy="true"`，**busy 时保留原确认长文案只加 CSS spinner**并锁 Cancel/✕/Esc（原 dirty `cancel` 监听加锁内早退守卫防止 Esc 把 `dirtyDeleteID` 置空）；成功在 `dirtyDeleteID === id` 时 `closeWorktreeDirtyDialog()` 并按原逻辑清 `activeWT`/`refresh`，失败/超时先复位确认态、`disabled`/`aria-busy` 再写 `errorEl`（明确 HTTP 错误用原 `body.message` 表达式，超时/无 `status` 写英文对账提示并 refresh），所有收尾核对当前 `dirtyDeleteID`。模板铅笔 `#template-edit-btn` 的 `openTagsDir` 改用 `"tags-open"` 锁 + 既有 10s 预算：`onChange` 切换 `.loading`（既有 `pointer-events:none`）、`aria-busy` 与原铅笔 SVG ↔ 12×12 `.spinner` SVG（缓存 `btn.innerHTML` 原样恢复），保留原 catch 文案 `alert("Failed to open tags directory: " + e.message)` 与 `console.error`，不加 `refresh()` 对账（只打开本机目录，非 Worktree 数据写操作）。`openTerminal`/`openFinder` 的既有 10s 手动锁路径零改动。LLM 按钮与 replacement `Retry` 属 PR4，不在本条内。
- **已实现 Git Changes 面板暂存/未暂存分离**：侧栏底部 CHANGES 区域拆分为 Staged 和 Unstaged 两个互锁折叠 section。默认展开 Unstaged，点击任一标题栏展开当前 section 并自动折叠另一个。每个 section 独立显示暂存/未暂存的文件列表和行数汇总。
  - 后端 `/api/worktree/status` 并发执行 `git diff --cached --numstat`（暂存）和 `git diff --numstat`（未暂存），复用同一解析器，响应中分别返回 `staged` 和 `unstaged` 两个字段。
- **已实现 PTY + Web TTY**：instance 通过 PTY 启动，支持真正的交互式终端（vim/htop/less 等 TUI 程序）。
  - Fullscreen TUI 退出体验：TUI 从 alternate screen 返回主屏并写回整段 transcript 时，Web UI 必须在可接受时间内重新返回 shell，不得把已经到达浏览器的历史输出变成几十秒的小 chunk 串行回放阻塞。浏览器在 awaited `term.write` 之前进行有界合批，但不得因此丢弃或重排用户历史、改变终端模式，或牺牲既有 reconnect、cursor 与 scrollback 语义；该能力只覆盖 fullscreen transcript 洪峰，不代表 regular backlog/reset/tail replay 已解决。
  - WebSocket 握手协议：服务端发送 `{"type":"ready"}`，客户端等待后发送 resize 开始数据流。
  - 窗口尺寸传递：前端监听窗口 resize 并通知后端 PTY，确保 TUI 程序正确重绘。
  - 智能重绘：前端在收到第一条数据后延迟 50ms 再次发送 resize，确保 TUI 完整刷新。
   - 超时降级：客户端若在 5 秒内未收到 WebSocket `ready` 握手消息，则自动关闭 WebSocket 并回退到 SSE 方案。
  - 运行中的实例在前端按实例维护各自的终端会话；切换标签时隐藏非活动终端，而不是强制断开其 PTY 连接。
  - 终端配置：Web TTY 的缓冲区（scrollback）、主题、字体等参数由前端灵活配置，以适应不同的调试和使用场景。
- **opencode-web 实例类型**（已实现；设计详见 `docs/plans/opencode-native-ui/WORKTREE-ISOLATION.md`；威胁模型与评审检查表见 `docs/ARCHITECTURE.md` §8）—— 跳过 PTY/xterm.js，直接内嵌 opencode 官方 web UI。每个 opencode-web instance = 1 个独立的 `opencode serve` 进程（命令、`--hostname 127.0.0.1`、`--port 0` 由 myworktree 硬编码；`OPENCODE_SERVER_PASSWORD` 使用独立的 `OpencodeAuthToken`（`--opencode-auth` 或缺省独立内存随机值，不落盘），不再与客户端 master token 共用，全部实例共享该上游凭据且**不允许关闭**）。非安全 env 通过 `tag.Env` 合并。浏览器通过 `/__opencode/<id>/` iframe 加载 opencode **完整页**（HomeRoute；反向代理路径 `/__opencode/<id>/*`，myworktree bearer token 校验 → Go 端注入 Basic auth，并为无显式 directory 来源的 GET/HEAD API 请求设置 `x-opencode-directory=<worktree>` 请求头（保留显式来源））。为防跨 worktree 误操作：proxy 层监测请求 directory 并记录越界状态（越界时 iframe 上方常驻警告），注入脚本隐藏跨 worktree 切换入口（项目/目录切换 + server 切换/添加，仅保留当前 worktree 入口），并以 `opencode --version` 版本门 + DOM 锚点检测兜底隐藏失效。前端按 instance kind 分支：PTY 仍显示 xterm.js，opencode-web 显示 iframe。多 session 切换复用 myworktree instance tab。
- **dsh-web 实例类型**（已实现；设计详见 `docs/plans/dsh-native-ui/FEASIBILITY.md`，实施计划见同目录 `PLAN.md`/`TASK.md`；威胁模型见 `docs/ARCHITECTURE.md` §9）—— 内嵌 DeepSeek Harness 官方 web UI（`dsh web` = 无头 HTTP server + 内嵌 SPA，形态与 `opencode serve` 同构）。每个 dsh-web instance = 1 个独立的 `dsh web --patch <restrict.yml> --host 127.0.0.1 --port 0 --no-open` 子进程（launcher 选项必须前置，见 PLAN.md §踩坑 11）（命令与 flags 由 myworktree 硬编码，**恒带 `--port 0`**——dsh 端口冲突无回退、fail-loud——**和 `--no-open`**：dsh 0.2.x 默认每次启动拉起宿主默认浏览器，而 SPA 是 iframe 内嵌的，每个 Start 都会多开一个游离标签页，issue #84）。**数据面**：共享 `DSH_HOME`（凭据/设置/profiles 免重配），restrict overlay 仅重述 `storage-json.root` → `<dataDir>/dsh/<worktree-hash>/storages`（工作区注册表按 worktree 隔离），sessions 保持共享（终端同 cwd 裸跑 dsh 与 web 实例会话**可见、可打开、可读快照**——实时刷新仅限写入者进程，跨进程打开活跃会话会损坏日志，属 dsh 上游问题，见 `docs/plans/dsh-native-ui/CROSS-PROCESS-SESSION.md`；跨 worktree 会话以「未分组」组可见不可点）。**嵌入形态**：每实例一个独立 loopback origin（SPA API base 硬编码 `location.origin + '/api'`，同源子路径挂载不可行），iframe src = `http://127.0.0.1:<proxyPort>/`；代理删 Origin、Host 设上游、透传 WS Upgrade（事件通道 `/api/remote.mux`；透传按路径通用，代理不特判该路径）。**工作区自举**：就绪后直连上游打 `POST /api/workspace/create`，body `payload:{args:{request:{path:<worktree>}}}`（幂等 adopt，失败仅告警）。**防误操作**：restrict overlay 停用 `directory-picker` 自动组合器并裸挂 `-browse` host 后端行（保留 api-gateway 依赖的 `directoryPicker` 服务、不挂 client 表面 → Add workspace 入口不渲染；实施修正见 PLAN.md §踩坑 12）；代理观察 `session/create`（`payload.args.request.{cwd|workspaceId}`）/ `workspace/create`（`payload.args.request.path`）body，越界只 Record 不拦截，iframe 外常驻警告条三态；`dsh --version` 版本硬门（< 0.2.0 fail-fast，**0.1.x 已停止支持**：0.2 起 RPC 换成 `<namespace>/<method>` 斜线端点 + `payload.args.request` 嵌套，0.1 wire 不可寻址）+ advisory 区间 `[0.2.0, 0.3.0)` + Spawn 时 `--dump-config` 校验 overlay 生效（`overlay_verified`）兜底行 id 漂移。**缺失依赖**：未装 dsh 时前端对话框三选（npx 启动 `@deepseek-ai/dsh@<pin>`（Setpgid 杀进程组）/ 立即安装 `npm install -g` 后绝对路径 Spawn / 取消）。**远程访问**：非 loopback 场景代理绑主监听同 host 并强制 myworktree token 门（dsh 0.2.x 自带浏览器会话认证：launch token → `dsh-auth-*` cookie，由每实例反代中继，浏览器全程不接触 dsh 凭据）。
- 规划增强：**Portal Dashboard MVP**（已实现当前版本）：
  - 每进程 Token 配置（`mw config ... --instance <daemonID>`，文件 `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json`，`0600` 权限）
  - Portal 仪表板（共享入口端口，自动发现所有仓库的运行实例，当前 holder 的 HttpOnly lease Cookie 认证，CSRF 防护）
  - `/api/list` 使用服务端 typed DTO：self 精确九键（`scope/repo_name/open_port/instance_id/pid/repo_hash/started_at/path/alive`），external 精确三键（`scope/repo_name/open_port`）；external 的详情不由后端下发，死行也保留为 `open_port=0`
  - self 的 stale 行保留详情，`alive` 与 `open_port` 分离；每行至多一次 TCP 探测，沿用 1 秒串行超时，N 个有效注册行最坏 N×1 秒。畸形行先跳过，按内容 ID 去重后再核对文件名；重复 external 全跳，重复 holder 返回无名称详情的 503
  - Portal 页面区分 self/external 两类行：self 显示既有详情，external 只显示名称、固定“详情未共享”占位、独立认证说明和可用时的 Open；这些行为是当前实现契约，不等同于已经完成真实浏览器验收
  - Portal 登录页与 daemon 登录页各显示一行英文项目提示：Portal 为 `This Portal belongs to <masked project>.`，daemon 为 `Currently signing in to project <masked project>.`；原先的 `Enter your auth token to continue` 副标题已从两页移除。脱敏只展示当前 holder / 当前 daemon 自身项目目录名（≥9 字符前 3 + `***` + 后 3，5–8 前 1 + `***` + 后 1，≤4 或空值 `***`，Unicode 按字符，HTML 转义）；不显示完整项目名、路径、daemonID、复制按钮、取 token 命令、token 或其他 daemon。提示仅用于长期运行后识别项目，不是认证输入，不改变登录失败/错误响应语义；两页均 `Cache-Control: no-store`
  - ~~反向代理（通过 Portal 统一入口访问各实例，解决跨域 Cookie 问题，支持 WebSocket）~~ **（暂未实现）**：`/s/<repo-hash>/` 路由未注册，当前仪表板链接直接指向实例端口
  - ~~Tailscale Serve 自动管理（自动配置 `tailscale serve` 提供 `https://<machine>.ts.net` 域名访问）~~ **（暂未启用，见 §6 安全说明）**
  - 双层认证架构（Portal 层当前 holder lease + CSRF，实例层本进程 token/lease 与 loopback 既有信任模型）
- 浏览器关闭保护：前端在 `beforeunload` 事件时，无论是否存在运行中实例，均触发浏览器原生确认对话框，防止误操作关闭页面。
- **Main workspace 分支查询**：`GET /api/main` 返回 `{name, branch, github_url}`。branch 字段实时查询（`git rev-parse --abbrev-ref HEAD`），在 detached HEAD 场景（如 CI 浅克隆）下返回空字符串而非错误。github_url 字段基于 `git remote` 推算（优先 origin，回退到 `git remote` 列表），规范化 SCP / HTTPS / ssh:// 三种形式，仅识别 `github.com`，返回 `https://github.com/<owner>/<repo>`，其它情况返回空串。
- **已实现侧栏主工作区 GitHub 链接**：侧栏主工作区项目名右侧条件渲染 GitHub 图标，链接到 `state.mainRepo.github_url`（来源：`/api/main` 的 github_url 字段，由 `gitx.GitHubURL` 计算）。点击在新窗口打开，使用 `<a target="_blank" rel="noopener noreferrer">` 并通过 `event.stopPropagation()` 避免触发 `selectWorktree`。非 GitHub remote、无 remote 或解析失败时不渲染图标。仅识别 `github.com`，不含 GitHub Enterprise。
- **已实现：instance PTY 日志内存化（彻底取消磁盘日志）**：
  - 旧实现：每条 PTY chunk（1024 字节）写入 `logs/<instanceId>.log`，并在文件达到 10MB 后做"读 10MB + 截断 + 写 10MB"，造成约 10 万倍磁盘写放大；OpenCode 等 TUI 高频重绘场景下数据目录写入量可达 280MB+。
  - 新实现：每个 running instance 拥有一个进程内的 **有界 ring buffer**（`internal/framework/ringbuffer.go`）。HTTP/SSE/WS 日志回放端点与 MCP `instance_log_tail` 全部从该 buffer 读取，磁盘 I/O 完全消除。
  - 容量策略（与 bounded-but-adaptive 原则一致：硬上限防 OOM、富裕时适度放大）：
    - 单实例下限 16 MB、默认 32 MB、上限 256 MB（硬天花板，永不超过）。
    - 自适应：未配置时 `clamp(available_memory / 16, 16 MB, 256 MB)`；用户可通过 `~/.config/myworktree/auth.json` 的 `log_buffer_bytes` 字段覆盖。
    - 全局预算：所有 live buffer 容量合计上限为系统 RAM 的 25%。
  - 当新实例会突破全局预算时，`POST /api/instances` 返回 `503 Service Unavailable` + 结构化 `log_buffer_budget_exceeded` body，UI 弹出专用对话框提示已用/上限字节并给出处置建议。
  - 守护进程启动时，`Manager.PurgeOrphanLogFiles()` 一次性清理旧版本遗留的 `.log` 文件（幂等）。
  - **破坏性 schema 变更**：`state.json` 的 `log_path` 字段已移除；旧文件继续可加载（被 JSON 解码静默忽略），外部读取 `state.json` 的工具应去掉对该字段的依赖。
  - 守护进程重启会清空所有 buffer，与既有的 `ReconcileRunningOnStartup` 语义一致（重启后日志原本就不能回放，运行中实例会被标记为 stopped）。
  - 详情见 `docs/ARCHITECTURE.md` §4.1、`docs/API.md` *Start* 端点错误段。

### 7.1 Web instance 生命周期展示与接续（issue #167 Phase C）

`dsh-web` 与 `opencode-web` 共用后端七态事实源和前端展示/操作矩阵。实例 tab 显示经典 8px 状态圆点、kind 徽章与实例名（不附文字状态标签），英文状态文本保留在 `title` 与 `aria-label`；主面板标题明确写出状态文字，主面板状态卡图标统一为同一圆环线条家族（loading 转弧、静态终态图标不转且无背景盒），图标位置相对页面高度锁定在固定网格行轨、不随下方文字行数增减上下跳动，不只靠颜色区分；每次状态重绘完整更新标题、说明、计时和按钮。（2026-12-24 owner 设计修订，见 `docs/plans/fix-issue167/design/status-icon-family.png` 与 PLAN §5.1 修订记录。）

| 后端状态 | Web 主面板 / tab 用户可见表现 | 后端能力与 Web 状态面操作（顶栏按钮组合见表后 v2 映射） |
|---|---|---|
| `starting` | tab 蓝色圆点＋实例名；主面板显示 Starting/Restarting、同一圆环旋转弧图标和从 `created_at` 计算的经过时间 | Stop（即取消启动）；禁止 Start/Delete |
| `running` | tab 绿色圆点＋实例名；iframe 文档就绪后直接显示，文档仍在加载时显示同一圆环弧加载提示 | Stop；禁止 Start/Delete |
| `unhealthy` | tab 琥珀色圆点＋实例名；保留 iframe，上方为左图标右文字（含 `last_error`）的琥珀警示横幅 | Stop；禁止 Start/Delete |
| `stopping` | tab 蓝色圆点＋实例名；保留旧页时上方为左图标右文字横幅、下方旧页压暗不可交互（无旧页时居中状态卡），失败时显示 `last_error` | 禁止 Start/Delete；停止尝试失败后可 Retry Stop |
| `stopped` | tab 灰色圆点＋实例名；已停止面板配静态空心圆环图标（不转圈、无底座） | Start、Delete |
| `failed` | tab 红色圆点＋实例名；失败面板配静态环＋叉图标与失败原因；保留缺失 dsh 的恢复流程 | Start、Delete |
| `exited` | tab 深灰圆点＋实例名；退出面板配静态环＋箭头图标，显示自行退出及包括 `0` 在内的退出码 | Start、Delete |

- **顶栏按钮区（`#instance-actions`）v2 纯按钮状态机映射（button-busy-ux PR1，owner 2026-12-26 批准）**：上表描述后端能力边界与 Web 主面板/tab 状态面；顶栏按钮组不再用 `lifecyclePresentation().actions` 直接决定显隐，也不显示 `Starting…`/`Stopping…` 文字，而由纯函数 `getInstanceActionModel(inst, ctx)` 输出的 `{show, busy}` 统一投影（`disabled` 与 `aria-busy` 同源于 `busy`，最多 1 个 busy）：
  - `stopped`/`failed`/`exited` 稳态：`[Start][Delete]`（`restart-btn` 文字恒为 `Start`）；本页点 `Start` 后 P4 窗口或 restart POST 在飞且快照仍在旧终态卡时只转 `Start`；Delete confirm OK 后只转 `Delete`。
  - `starting`：未达条件（Stage 1，含 P4 切到 `starting` 但 `pid=0`、无 `localSpawnDone`、未满 2s）只显示转圈禁用的 `Start`；进度信号（目标 `pid>0` 或 Start POST 成功返回）或 2s 倒计时到（P3 Stage 2）显示 `[Start 续转禁用] + [Stop 可点不转]`；后端 `status` 离开 `starting` 立即切稳态（取消若回到 `running` 则只留可点 `Stop`，落终态给 `[Start][Delete]`）。外部 `starting` 同规则（按 `created_at` 或首次观察时刻计时）。
  - `running`/`unhealthy`：仅可点 `Stop`（本地点击后快照尚未切到 `stopping` 且 HTTP 仍在飞的 pre-transition 窗口内显示转圈禁用的 `Stop`）。
  - `stopping`：前 2s（S1/P2c）只显示转圈禁用的 `Stop`（1s `409 stop_in_progress` 不提前解锁）；满 2s 未停完未失败转 S2a（P2b）可点不转的 `Stop`（再点回 S1，前端 `instanceActionAllowedForId` 允许 `stopping` 在此阶段点 `Stop`，明确取代 #167 T02 前端恒禁点规则；后端 `CanStart`/`CanStop` 与 join/attempt 仲裁不变）；`stop_attempt_failed=true` 立即转 S2b（P2a）可点 `Retry Stop`；未满 2s 落终态立即回 `[Start][Delete]`。
  - `unknown`/无活动实例/非七态/pendingReplacement：四按钮全隐藏。30s `Result unconfirmed` notice 保留（非进行时文字，单行省略 + `title`）。
- **启动取消与慢启动**：`starting` 的 Stop 进入有界停止/取消流程，正常同 daemon 路径完成回收后收敛为 `stopped`。第一次 Create/Start/Restart/Stop 点击同步建立浏览器本地 pending 并禁用对应提交入口，同一页面同一操作的重复提交合并；普通新建即使在 dsh 能力检查或响应 deferred 期间也不重复 POST。后端仍为 `starting` 时持续显示启动中和经过时间，不以前端独立计时伪造失败或百分比，也无需第二次点击来让就绪页面出现。Create 网络结果不确定时只做有界刷新确认并显示“结果未确认”，不自动重发 Create。不同浏览器标签页分别点击普通 Create 仍是两个独立创建意图，不跨页面合并。
- **`running` 不等于 iframe 文档已加载**：进程状态与页面 `loading/ready/error` 相互独立。文档加载较慢只提示加载时间较长并提供 Reload；Reload 使旧导航事件失效，不把实例改为失败。`ready` 仅表示当前导航触发 load，不证明上游应用内部 WebSocket 正常；iframe error 也不被扩展解释为所有 HTTP 失败均可识别。
- **实例 tab 与跨浏览器标签页接续**：Restart 使用响应中的新 ID；本页或其他浏览器标签页造成替换后，下一次列表快照先把旧 ID 接续到当前 ID，再做普通自动选择，并销毁旧 renderer/frame。目标暂时缺失时保留旧 ID 占位，进行一次自动复核并提供手动 Retry，不跳到无关实例；迟到的替换响应不会把已手动切换的用户强制带回旧实例。
- **再次 Start 的安全承诺**：仅限同一 daemon 的正常受管路径，请求停止/取消完成回收后进入 `stopped`，可能已有进程的失败完成 teardown 后进入 `failed`，自然退出确认后进入 `exited`；只有这些终态可再次 Start，因此此时不会与该代已回收的旧受管进程并存。该承诺不代表缩短启动耗时，也不延伸到下述 daemon crash 未覆盖窗口。
- **daemon crash 恢复边界**：daemon 重启会把无法续接的旧 `starting/running/unhealthy/stopping` 记录收敛为带“重启前最终结果未确认”诊断的 `stopped/failed`；`stopping` 按持久化终止意图决定结果。该诊断只说明管理记录已恢复，**不证明 OS 进程已回收**。若 daemon 在 `cmd.Start` 成功后、Manager 注册句柄前崩溃，残留子进程仍是未覆盖风险；之后再次 Start 也不能保证该 crash 窗口没有留下其他存活 OS 进程。

- **规划新增：分支落后检测**：
  - 侧栏每个 worktree 分支名旁显示红色标签（如 `m↑3` / `d↑1`），标识当前分支是否落后于主分支或集成分支 develop。
  - 如果当前 worktree 就是主分支自身，则不显示标记。
  - 判断逻辑：计算当前 HEAD 到上游 effective head（本地和远端中更领先的一方）的 ahead 数量，结果 `> 0` 即落后。
  - 远端发现优先 `origin`，其次取其他 remote 中领先最多的；无远端则仅用本地判断。
  - 标签常驻显示，60 秒定时刷新；切换 worktree 时立即刷新。
  - 详情见 `docs/plans/git-commit-history-graph/DESIGN.md`。

## 8. 验收标准（MVP）
- 可创建/列出/删除 worktree（dirty 删除被拒绝）。
- 可启动/列出/停止 instance，且前端关闭后 instance 仍继续运行。
- UI 重连可看到所有已管理对象，并能回放 instance 近期输出。
- **Web instance 生命周期（issue #167）**：§7.1 是用户行为合同；真实验收入口为 `docs/plans/fix-issue167/PLAN.md` §8.2 与同目录 `TASK.md` T26–T29 的单浏览器沙盒矩阵。
  - 必须分别验收约 20 秒慢启动一次点击后自动出现页面、启动各窗口取消、重复操作与连续/多标签 Restart、`running` 与 frame loading、正常停止/失败重试、健康异常、自行退出、daemon 恢复和删除接续，并记录实际状态序列。凡声称“已回收”或“无第二进程”，必须同时记录 old/new PID、端口或进程树证据，不能只根据 UI 推断。
  - Phase D 已在独立沙盒按 T26–T29 完成上述覆盖项的真实浏览器、实际启动耗时与 OS 进程/PID 证据（命令、序列与截图见 `docs/plans/fix-issue167/VALIDATION.md` 与 `design/validation/README.md`）；Node 源码合同只证明展示、pending、接续、导航代际和清理逻辑，不替代这些真实证据。外部条件不可无侵入注入的 `Not verified` 子项（见 `VALIDATION.md` 与 `TASK.md` 未勾选项）仍不得用承接单测冒充端到端通过，crash-after-`cmd.Start` 句柄注册前残留进程窗口继续保持未覆盖风险、不写成已通过验收；因此也不以局部通过宣称 issue #167 无保留整体验收通过。
- **Fullscreen TUI 退出洪峰（issue #154 Track A）**：
  - 产品验收要求：fullscreen TUI 退出写回整段历史时，输出内容和顺序保持完整，终端模式、reconnect/cursor 与 scrollback 语义不因合批改变；不得用几十秒的全量串行绘制阻塞 shell 返回，也不得以丢弃历史换取耗时达标。
  - 同一独立沙盒的 24,000 行 fullscreen pi 用例（24 条 bash 各 1000 行）要求 Ctrl+D→外层 shell 标记 **≤3s**、xterm write **≤300 次**、24/24 bash 标记和 shell 标记完整且无 reset。最终 HEAD `3284c02` 带埋点运行的候选实测 **1,775.6ms / 235 writes**，基线为 **26,862.9ms / 3,979 writes**；候选 reset=0、WS=1，24/24 bash 与 shell 标记均到达。
  - regular 小对照要求退出标记 **≤250ms** 且不新增 transcript 洪峰；同口径候选 **94.8ms**、基线 **91.9ms**。该对照不覆盖也不关闭 regular backlog/reset/tail replay（Track B）。
  - 聚合证据、纯调度埋点口径和未验证项见 `docs/plans/fix-issue154/VALIDATION.md`；Track A 结果不得用于关闭 issue #154。
- 本机访问 Web UI 时，可从侧栏一键打开所选主工作区/worktree 的 Terminal 与 Finder；远程访问时不展示这两个快捷入口。
- **每进程认证与启动**：
  - A/B 两个 daemon 使用不同 daemonID、token 文件与 lease audience；A 的启动、set/regen/clear、文件损坏/缺失、重启或 Shutdown 不改变 B 的 token、代际、Cookie、连接、实例或 listener。
  - token 文件路径与权限符合 §6；运行期缺失/损坏/权限过宽/链接/非普通文件不自动修复，新会话 `503`；Save 原子且只作用目标，Delete 仅在自身成功 Shutdown 后执行。
  - 空 token 下 main API `401`、浏览器 `302→/login`、`POST /login` `400`，dsh `401`，Portal 受保护路由 `401` 与 `/api/auth` `400`；读失败均按入口返回 `503`，loopback 信任模型不变，不新增 `WWW-Authenticate`。
  - `mw config get-auth --instance <daemonID>` 默认掩码，`--reveal` 与 `regen --instance <daemonID>` 才显示完整 token；`set-auth` 隐藏输入并二次确认，`clear-auth` 保留合法空 token JSON；缺少/重复/非法 ID 均失败，B 与 legacy 全局文件不变。
  - opencode 上游密码不通过 main/dsh/Portal 客户端 gate；dsh 与 Portal 不保留启动 token 快照。daemon 与 Portal 启动横幅输出当前进程 token，其他日志与证据不输出 token。
  - 普通 Shutdown 5 秒有界等待、长连接不等待自然结束；成功且 loader 使用方退出后才删自身文件，超时/错误保留并警告。
- **`mw start` 参数分派**：`mw start <flags>` 与 `mw <flags>` 的 listen/Portal/open/opencode 等 flags 解析结果相同，多余位置参数非零报错；不得静默忽略 `start` 后的 flags。
- **Portal Dashboard MVP**：
  - `mw config` 的认证操作必须显式指定 `--instance <daemonID>`，可完成目标进程 Token 的设置、查看（默认掩码/显式 reveal）、清除与重新生成
  - `mw start --listen 0.0.0.0:0` 自动启动 Portal 仪表板，多实例中仅一个持有 Portal 端口
  - Portal 仪表板可通过 LAN IP 和 Tailscale 域名访问：holder self 保留九键详情，external 仅含 `scope/repo_name/open_port`；原始响应不得含 external 的 PID、路径、hash、instance ID、启动时间、alive、raw port/host、token、lease 或认证状态
  - Portal 登录页与 daemon 登录页各显示当前 holder / 当前 daemon 的脱敏项目提示（`This Portal belongs to <masked>.` / `Currently signing in to project <masked>.`），不含完整项目名、路径、daemonID、取 token 命令或 token；不再显示 `Enter your auth token to continue`；登录页 no-store，错误 body 仍不带名称详情
  - `/api/list` 的成功 200、401、withAuth 503 与重复 holder 503 均为 no-store 且错误无名称详情；坏 JSON/非法 ID/空名称/类型错误、内容 ID 去重和文件名不符按 §7 矩阵处理
  - `open_port` 只在端口合法、PID 存活且 TCP 成功时非零；self stale 详情保留且 alive/open_port 独立，external 死行保留 open_port=0；探测每行至多一次、1 秒串行上界为 N×1 秒
  - Cookie 认证流程：获取 CSRF token → 提交当前 holder 所属 daemon 的 token → 同时获得该 holder 的 `mw_portal_<daemonID>_lease`（滑动 24h）与 `mw_main_<daemonID>_lease`（固定 24h）HttpOnly Cookie 并清理 legacy `mw_token` → 访问实例列表；self Open 复用该 main lease 免二次登录，external Open 仍由目标 daemon 独立判定；空 token/读失败按 §6 状态码拒绝，不签发任何 lease
  - Open URL 固定 `/` 且无 query/fragment/token/lease/handoff，使用当前页 protocol/hostname、`noopener noreferrer` 和 no-referrer；self 在持有有效 holder main lease 时直接进入，main 缺失/过期/被撤销后回主站登录；external 目标 daemon 独立授权，A 的 portal/main lease 不能为 B 建立会话，B 已有自己的有效 main lease 时不强制重复登录
  - holder A→B 后 A 旧 Portal lease 在新 holder 处失效，B 用自己的 token 重新登录且唯一 self 切换到 B、只种 B 自己的 portal/main lease；Portal logout 只清当前 Portal lease 与 legacy `mw_token`，不清任何 daemon 的 main/dsh Cookie（含 self main lease）或其他 daemon 的 Cookie，同 host Cookie 共存但不串用
  - `-portal-port 0` 的进程不出现在其他 Portal 列表中；不得把 `/s/` 反代或 Tailscale Serve 自动化写成已实现
  - ~~实例通过 Portal 反向代理访问时，loopback 请求自动绕过实例端 auth 中间件~~ **（暂未实现）**
  - ~~反向代理支持 WebSocket 升级转发~~ **（暂未实现）**
  - ~~Tailscale 可用时自动配置 `tailscale serve`，提供 HTTPS 域名访问~~ **（暂未启用）**
  - Portal 持有者崩溃后，其他实例在 10~15 秒内完成故障转移接管
## 9. LLM 智能分支命名

在 Create Worktree 时，可选使用 LLM 将任务描述转换为简洁、规范的分支名。

### 9.1 模式选择
- **正则模式**（默认）：使用 `slugify()` 正则转换，不调用任何 LLM API
- **LLM 模式**：调用 LLM API（支持 OpenAI / Anthropic 两种协议，由配置决定）

### 9.2 配置方式
配置文件：`~/.config/myworktree/config.json`（0o600 权限），示例：
```json
{
  "protocol": "openai",
  "api_address": "<provider_api_address>",
  "api_key": "<api_key>",
  "model": "<model_name>"
}
```

支持的 protocol：
- `openai`：OpenAI API 格式（适用于 OpenAI 及 DeepSeek 等兼容 OpenAI 格式的服务）
- `anthropic`：Anthropic API 格式（适用于 Anthropic 及 DeepSeek 的 Anthropic 格式端点）

同时支持环境变量（优先级更高）：`OPENAI_API_KEY` / `ANTHROPIC_API_KEY`。

### 9.3 分支名规范（由 LLM 遵守）
1. 长度不超过 100 个字符
2. 只包含小写字母、数字、连字符和斜杠（用于 git 分支分组，如 `feature/auth`）
3. 符合 git 规范（以字母开头）
4. 使用英文，可包含数字

### 9.4 前端交互
- **AI Generate 按钮**：在创建 worktree 弹窗中，输入任务描述后，点击 "AI Generate" 按钮调用 LLM 生成分支名，填入 Branch Name 输入框。
- **Branch Name 输入框**：始终可见，用户可直接编辑 LLM 生成的结果，或手动输入自定义分支名。
- **LLM Settings 按钮**：位于创建表单左下角，点击打开 LLM 配置对话框（仅在 localhost 或 HTTPS 环境下可见）。
  - 支持配置：协议类型、API 地址、API Key、模型名称。
  - 提供"测试连接"功能验证配置是否正确。
- LLM 调用失败时显示错误提示，用户仍可手动输入或修改 Branch Name 输入框。

### 9.5 资源占用
- 仅在调用 LLM 时产生网络请求，无本地资源占用
- 不开启 LLM 时行为与现有版本完全一致

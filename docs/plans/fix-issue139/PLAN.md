# Issue #139 开发计划：每进程认证与 Portal 最小元数据

> **日期**：2026-12-17<br>
> **状态**：D1 已由 owner 于 2026-12-17 签署（见 §4.1.1）；Portal 设计（T02–T04）待完成并批准。后端每进程 token 与 `mw start` 修复可在 D1 后先行；`dashboard.html` 修改须待 T04 设计批准。<br>
> **来源**：[issue #139](https://github.com/linletian/myworktree/issues/139)及 owner 关于“每进程 token/Cookie、Portal 只展示自己的进程、其他进程仅显示名称与新窗口入口”的连续讨论<br>
> **分支**：`fix/fix-issue139`；起草基线 `0923a3c`<br>
> **配套清单**：[TASK.md](TASK.md)

## 0. 目标、结果与一句话方案

### 0.1 用户结果

1. 每个 `app.Server` 进程拥有独立的客户端 master token 来源；同机其他 daemon 的启动、设置、轮换、清空、损坏或重启不能改变本进程的认证结果。
2. 主站、dsh 和当前进程承载的 Portal 共用该进程的动态 token；opencode 上游进程凭据与客户端 token 分离。
3. 浏览器继续使用 #143 已有的 per-daemon、lease-only Cookie；token 轮换只撤销所属进程的远程连接，实例进程和 listener 保留。
4. Portal 只接受当前 holder 所属 daemon 的 token。登录后，holder 自己的进程显示现有完整信息，其他进程只显示名称和独立入口。
5. 其他进程的路径、PID、repo hash、实例 ID、启动时间等字段不由 Portal 后端下发；前端遮罩不是数据保护手段。
6. 新窗口入口不携带 token、lease、handoff 或自动 SSO。目标 daemon 只接受自己的 master token 或自己的有效 main lease。
7. `mw start <flags>` 与 `mw <flags>` 等价，不再静默忽略子命令后的 flags。

### 0.2 一句话方案

把 #143 的 daemon 级认证中心从“绑定全局 `auth.json`”改为“绑定本进程 `daemonID` 对应的 0600 token 文件”，保留其 lease、代际和撤销机制；Portal 用当前 holder 的同一认证中心登录，并通过服务端 typed DTO 把外部进程裁剪为最小名称与入口摘要。

## 1. 已核实的当前事实

- `app.New` 已为每个 `Server` 生成随机 `daemonID`，并同时注入 main、dsh 和 Portal，见 `internal/app/app.go:77-91`、`internal/app/app.go:528-569`。
- main、dsh、Portal 已共用一个动态认证中心，但生产 loader 仍是 `authn.ConfigLoader()`，最终读取全局 `auth.json`，见 `internal/app/app.go:778`、`internal/app/auth_lifecycle.go:97-129`、`internal/authn/revocation.go:47-68`。
- 显式 `--auth` 当前只作为 opencode 上游凭据；CLI 在缺少值时仍可能生成并写入全局 `auth.json`，见 `internal/cli/cli.go:88`、`internal/cli/cli.go:537-569`。
- Cookie 已按 purpose + 进程 audience 隔离，见 `internal/authn/lease.go:302-309`。本计划复用该机制，不新建第二套会话系统。
- Portal `/api/list` 当前对所有注册进程统一下发 `instance_id`、PID、port、repo hash、完整 path、启动时间和存活状态，见 `internal/portal/portal.go:1080-1125`。
- Portal 当前 Open 链接只带协议、浏览器 hostname 和端口，但 `rel` 只有 `noopener`，见 `internal/portal/dashboard.html:729-760`。
- `Run` 未单独分派 `start`，`flag.Parse` 会在位置参数 `start` 处停止，见 `internal/cli/cli.go:32-65`、`internal/cli/cli.go:94`。

以上是当前源码事实，不代表本计划已重新运行原 issue 的多进程复现。

## 2. 产品契约

### 2.1 进程身份、token 文件与生命周期

1. 现有随机 `daemonID` 是 master token 文件、Portal 自身归属和 main/dsh/Portal lease audience 的共同进程身份；不得改用稳定的 repo hash 或 `server.json` ID。
2. 每进程 token 文件固定为：

   ```text
   <os.UserConfigDir()>/myworktree/auth/<daemonID>.json
   ```

   文件只含 `auth_token`，权限 0600；`auth/` 目录权限为 0700，避免其他本机用户枚举实例文件。启动初始化和显式配置写入必须先以 `Lstat` 确认该目录是真实目录而非符号链接；目录已存在且权限过宽时主动 `Chmod(0700)`，不能只依赖 `MkdirAll(...,0700)`，收紧失败则拒绝初始化/写入。运行期 Load 发现目录权限过宽时返回错误，不在请求或轮询路径自动 chmod。`daemonID` 必须与当前 mint 格式完全一致，即 64 位小写 hex（`^[0-9a-f]{64}$`），空串、`.`、`..`、路径分隔符和超长输入一律拒绝。Load/Save/Delete 对目标执行符号链接和非普通文件检查并拒绝异常类型；Save 使用同目录唯一临时文件、`O_CREATE|O_EXCL`、0600、失败清理、rename 和最终权限复核。实例 ID、路径和错误日志不得回显 token、完整本机路径或账户名。
3. daemon 启动只初始化自己的文件：
   - 显式 `--auth <token>` 作为本进程初始客户端 token；
   - 未提供 `--auth` 时生成 32 字符 hex token；
   - 两种分支都只保存到本进程文件，不读取、导入、覆盖或删除 legacy 全局 `auth.json`；
   - 初始化失败必须明确报错，非 loopback 不得带着未知 token 状态启动。
4. 运行期间 loader 只读本进程文件。process Load 不得复用 legacy `config.Load()` 的“缺失=成功空配置”语义：运行中文件缺失或损坏都返回错误，不得自动重新生成或“修复”；只有新进程启动可以初始化新 `daemonID` 的文件。
5. master token 是进程生命周期凭据。daemon 重启生成新 `daemonID` 和新 token；即使操作员通过显式 flag 复用相同 master token，旧 Cookie 仍因 audience 改变而失效。
6. graceful Shutdown 先停止 main/Portal/dsh 新请求，停止并 join poller 及其他后台 loader 使用方；普通 HTTP 在途请求沿用现有 5 秒等待上限，不允许无限等待。TTY/SSE/WebSocket 等已建立长连接不纳入这 5 秒普通请求等待，也不等待其自然结束：由既有 Shutdown 连接/listener 关闭路径处理，删除文件前必须确认这些通道在建连后不再调用 loader。只有普通关闭成功且所有 loader 使用方均已退出时才最后删除自己的 token 文件；5 秒超时或任何关闭错误都保留 0600 文件、记录无 token/无本机路径的警告并交由操作员后续清理，不得提前删除制造 503。异常退出残留同样不得由其他 daemon 自动删除。
7. `-portal-port 0` 只关闭 Portal 注册和监听，不改变本进程 token 的初始化、读取和轮换语义。

### 2.2 动态 token 与撤销矩阵

| 本进程成功加载到的变化 | 本进程代际和连接 | 其他 daemon |
| --- | --- | --- |
| 同值刷新 | `authGen` 不变，连接继续 | 无影响 |
| 非空 A → 非空 B | 本进程 `authGen + 1`，旧 token 和旧 lease 失效，撤销本进程旧代际远程连接 | token、代际、Cookie 和连接均不变 |
| 非空 → 空 | 本进程 `authGen + 1` 并撤销旧远程连接；新远程会话 fail-closed | 无影响 |
| 空 → 非空 | 本进程 `authGen + 1`，按各入口规则恢复认证 | 无影响 |
| 已初始化后文件缺失、权限或解析错误 | 保持最后成功代际，已有连接继续；新 main/dsh/Portal 会话 503，不签发新 lease | 无影响 |

空 token 的新会话语义统一为：

- main：浏览器导航进入重新登录分流，API 401；任何 token 都不能在空 master token 下登录成功，不再出现“无凭据 200”。`POST /login` 在 master token 为空时返回 400“未配置 token”；非空下的错误 token 仍为 401，配置读失败仍为 503。
- dsh：非 loopback 新会话 401。
- Portal：受保护路由 401，`/api/auth` 保持“未配置 token”400。
- loopback：沿用现有信任模型，不新增 token gate。

启动时非 loopback 遇到成功加载的空 token 仍拒绝监听；loopback 可以启动，但所有非 loopback 新入口按上表 fail-closed。

### 2.3 CLI 与升级契约

1. 启动 flags：
   - `--auth` 改为本进程初始客户端 token；
   - 新增 `--opencode-auth`，只设置 opencode 上游进程凭据；
   - 未提供 `--opencode-auth` 时生成独立的内存随机上游凭据，不写任何客户端 token 文件；
   - 启动横幅可以显示本进程 `daemonID` 和本地查询命令提示，但不得输出完整 token 或其前后缀。
2. 配置命令必须显式指定目标进程：

   ```sh
   mw config get-auth   --instance <daemonID>
   mw config get-auth   --instance <daemonID> --reveal
   mw config set-auth   --instance <daemonID>
   mw config regen      --instance <daemonID>
   mw config clear-auth --instance <daemonID>
   ```

   缺少 `--instance` 时返回用法错误，不默认选择“当前 repo”或“唯一进程”。交互式 `mw config` 可以指导用户选择明确目标，但不能替用户猜测。
3. `get-auth` 默认保持掩码；只有显式 `--reveal` 才输出完整 token。`set-auth` 保持隐藏输入和二次确认；`regen` 保持显式生成结果显示。上述输出均不进入 daemon 启动横幅或服务日志。
4. `set-auth`、`regen` 只写目标进程文件；`clear-auth` 必须原子写入合法 JSON `{"auth_token":""}`，保留该文件并走“成功加载空 token”语义，绝不能以删除文件代替 clear。Delete 只用于本进程生命周期收尾。上述命令只撤销目标进程的远程连接；认证中心的请求级刷新和单轮询器继续提供热加载与撤销。
5. legacy 全局 `auth.json` 中的 token 不再被新 daemon 用作客户端认证来源；该文件仍可用于既有非 auth 全局配置。升级不自动导入、清空或删除它。
6. 新旧版本混跑会呈现不同 token 权威和旧版 Cookie 行为。升级指引要求停止旧 daemon/旧 Portal 后再启动新版本，不宣称跨版本认证域兼容。
7. `mw start` 单独剥离子命令后再解析 flags；多余位置参数必须报错。裸 `mw <flags>` 保持兼容。

### 2.4 Portal 自身与外部进程的数据边界

`/api/list` 继续受当前 holder 的 Portal lease 保护；未登录时不返回任何进程名称或列表元数据。Portal 不使用其他 daemon 的 token，也不向其他 daemon 发起认证验证 RPC。

返回统一使用 typed struct，并以 `instance_id == p.instanceID` 判定唯一 `self` 行；同 repo 的其他进程仍属于 `external`。

| 字段 | `self` | `external` |
| --- | --- | --- |
| `scope` | 必有，`"self"` | 必有，`"external"` |
| `repo_name` | 有 | 有，唯一对外显示名称 |
| `open_port` | 有，可进入时为本进程端口，否则 0 | 有，可进入时为目标端口，否则 0 |
| `instance_id`、`pid`、`repo_hash`、`started_at`、`path`、`alive` | 保持现有详情所需字段 | 整字段省略，不以 null、空字符串或遮罩值代替 |
| token、lease、认证状态 | 永不下发 | 永不下发 |

`open_port` 是入口元数据：它会在最终 URL 中暴露，因此不把它宣称为保密字段。除名称、入口端口和 `scope` 外，external 不允许增加字段。

“进程存活”与“入口可连接”分别判定。self 始终保留现有详情和 `alive` 字段，包括死进程的 stale 行；`alive` 延续现有 `isProcessAlive` 语义，即 PID 存活但 TCP 失败时仍可为 true。external 仍不返回 `alive`。无论 self/external，`open_port` 只有在端口为 1..65535、PID 存活且 TCP 探测成功时才等于目标端口；PID 退出、合法端口但 TCP 失败、无效/越界端口都为 0，不出现可点击 Open。无效端口不得调用 `tcpProbe`，self 此时只做 PID 存活判断；每行最多一次 TCP 探测，不能为 alive 和 open_port 重复拨号。

入口探测沿用现有 1 秒 `tcpProbeTimeout` 和串行列表路径，最坏延迟为有效注册行数乘 1 秒，本批不新增并发探测或第二个超时体系；API 文档必须记录该边界。该入口可达性判断不改变 registry cleanup 的既有矩阵。

Portal 仍可读取本地 registry 并执行现有存活清理，但不得把 registry 整结构序列化给浏览器。`/api/list` 必须在 `withAuth` 包装入口、任何认证判断和提前返回之前设置 `Cache-Control: no-store`，覆盖 handleList 成功响应以及 withAuth 的 401/503 等拒绝响应；所有错误 body 均不得包含注册名称或详情。

畸形注册行先完整解析、再统一判定：解析失败、缺失/非法内容 `instance_id`、空 `repo_name` 或端口 JSON 类型错误的行跳过；随后按**内容 ID**跨全部文件名做重复检测，包括文件名与内容 ID 不一致的行。任何重复 ID 的所有重复行都跳过，若重复的是当前 holder ID 则整个列表返回带 no-store 的 503，绝不选出多个 self。内容 ID 唯一但文件名不等于 `<instance_id>.json` 的行同样作为畸形行跳过，不参与 self 或 external；唯一匹配且未重复的行才进入后续 DTO 判定。端口必须是整数；缺失、0、负数、超过 65535 或其他不可用于入口的值统一令 `open_port=0`，不提供 Open，也不执行入口探测。上述分支不得 panic、误判 self 或泄露原始行内容。`repo_name` 继续只用 `textContent` 渲染。

入口端口必须来自合法注册记录和有效 TCP 端口范围；不得接受注册数据中的 `javascript:`、任意 URL 或外部跳转地址。`-portal-port 0` 保持现有语义：该进程不写 Portal 注册文件，因此不会出现在其他 Portal 的列表中；这是需要 D1 明确接受的可见性取舍。

### 2.5 Portal 页面与新窗口

1. self 行保持现有仓库、端口、路径、状态和 Open 信息。
2. external 行只显示名称、详情已隐藏的明确状态、需要独立认证的说明和 Open 入口；不显示“token 不匹配”，因为 Portal 没有检查过目标 token。
3. 前端继续使用 `window.location.protocol/hostname + open_port` 构造目标 URL，不采用 registry 提供的任意 host。目标 URL 只能是 `/`，不带 query 或 fragment。
4. Open 使用 `target="_blank"`、`rel="noopener noreferrer"` 和 `noreferrer` referrer policy。不得把 Portal token 写入 URL、DOM 隐藏字段、`postMessage` 或目标 Cookie。
5. 新窗口若已有目标 daemon 自己的有效 main lease，可以直接进入；否则目标 daemon 显示自己的登录页。A 的 Portal/main/dsh lease 不能为 B 建立会话。
6. Portal logout 只清自己的 Portal lease 和 legacy `mw_token`，不清其他 daemon 的 main/dsh Cookie。
7. Portal holder 迁移后，旧 holder 的 Portal lease 失效；新 holder 要求新 holder 所属 daemon 的 token，并重新计算唯一 self 行。

### 2.6 保留的 #143 机制

- main/dsh 固定 24 小时、Portal 滑动 24 小时的无状态签名 lease；
- Cookie 名中的 purpose + `daemonID`，签名密钥为所属进程当前 master token；
- 地址栏 token bootstrap 后清理、同源传输 cookie-only；
- token 代际撤销、Cookie 自然到期、TTY/SSE 和 opencode/dsh 双端连接关闭；
- 撤销只断连接，不停止实例进程或每实例 listener；
- Portal 无长连接 registry，不做跨 daemon 代签或 SSO。

## 3. 安全边界与威胁模型

1. **服务端最小化是硬边界**：测试必须检查 external DTO 的字段白名单和敏感标记值未出现在响应体中，不能只检查页面视觉遮罩。
2. **名称和入口是显式共享元数据**：只有通过当前 holder Portal 认证的用户可以读取；项目名和目标端口被视为可共享，其余字段不共享。
3. **Portal 不成为凭据代理**：不批量转发 token、不保存其他进程 token、不生成其他进程 lease，也不接受“任一 daemon token 都能登录 Portal”的规则。
4. **loopback bypass 不用于跨进程验证**：本方案没有 Portal→daemon token 验证请求，因而不需要新增绕开 loopback bypass 的内部认证端点。
5. **目标 daemon 是最终授权者**：Portal 行、存活状态和 Open 链接均不是授权证据；伪造注册记录最多造成入口误导，不能绕过目标认证。
6. **注册入口防伪**：后端只输出经过校验的端口，前端从当前 Portal 页面 hostname 构造地址，避免注册文件直接控制浏览器跳转 host。
7. **同 OS 用户不是隔离沙箱**：每进程 token 防止浏览器和网络凭据串用；同用户恶意进程仍可能读取用户拥有的文件。更强隔离需要不同 OS 用户或独立配置域，不在本批宣称解决。
8. **显式 `--auth` / `--opencode-auth` 的 argv 暴露**：这两个 flag 仅为兼容和自动化初始化保留；文档推荐客户端 token 使用自动初始化后隐藏输入的 `set-auth --instance`。沙盒和证据不得把任何 token 放进 argv。
9. **同 host Cookie 的残余保密风险**：Cookie 按 host 而非端口发送，同 host 其他端口的恶意 HTTP 服务仍能收到 `mw_*` lease，并可能把 bearer lease 重放给原 daemon。per-daemon 名称和 purpose/audience 只防止覆盖、误用和跨 daemon 认证，不能提供跨端口保密。单独更换端口或共用同 host 的普通路径反代不能消除该风险；更强隔离需要独立 hostname 等部署边界，不在本 issue 虚假承诺。
10. **状态码与 #137 边界**：保留浏览器导航 302→`/login`、API token mismatch 401、失败限流 429、CSRF 403和各入口 400/503 差异，本批不新增 `WWW-Authenticate`。当前 #137/#143 UI 已对 401 使用“Session expired”、对 429 使用“Too many failed attempts”，本计划不重做该 UI，也不把旧版“全部 Connection Lost”的描述当作当前缺陷。

## 4. Phase 0：决策与设计门禁

### 4.1 D1：产品语义签署

实现前由 owner 逐项确认 §2 的以下默认决策，并在本文件追加签署记录：

1. master token 按随机 `daemonID` 绑定进程生命周期；重启生成新 `daemonID`，未显式提供 `--auth` 时同时生成新 token，旧 Cookie 始终因 audience 改变而失效；
2. 启动只写本进程 0600 文件，legacy 全局 token 不自动导入或删除；
3. `--auth` 恢复为客户端初始 token，`--opencode-auth` 独立；opencode 默认使用独立内存随机凭据；
4. 空 token 对所有非 loopback 新会话 fail-closed，改变 #143 的 main 空 token 放行语义；
5. 配置命令强制 `--instance`；`get-auth --reveal` 与 `regen` 是仅有的完整 token 输出路径，启动横幅不输出完整 token 或任何片段；
6. Portal 列表只在 holder 自身认证成功后返回，external 只含名称、`scope`、`open_port`；`-portal-port 0` 进程不注册也不出现在列表中；
7. Open 无 token/lease/handoff/SSO，目标已有自己的有效 lease 时允许直接进入；
8. 新旧版本升级需重启旧 daemon，本批不承诺新旧认证域混跑兼容。
9. 保留浏览器 302、API 401/429、CSRF 403及各入口 400/503 的现有分流，不新增 `WWW-Authenticate`；本批不重做已经区分 401/429 的 #137/#143 UI。

任一决策改变，都必须同步修订 §2、设计、任务依赖和验收矩阵后再实施。计划作者和实现 agent 不得代签。

### 4.1.1 D1 签署记录（T01）

- **决策**：产品 owner 于 2026-12-17 在本任务会话中逐项确认 §4.1 第 1–9 项默认决策，结论为 **APPROVE**（按原文签署，未修改任何一条口径）。
- **实施基线**：分支 `fix/fix-issue139`，HEAD `bdf72d2`（docs(issue139): draft per-process auth plan and narrow task breakdown）；签署时工作树干净。
- **同时取得的授权**：owner 授权在每批双评审 APPROVE、证据齐备后按 §8 做原子本地提交（不 push、不建 MR）；并授权实现完成后按 §7.3/T51–T54 在独立沙盒启动两个测试 daemon、用真实浏览器验收并清理（不碰生产配置、端口或 token）。
- **设计批准委托**：owner 于 2026-12-17 将 T04 的 Portal 设计批准委托给仲裁（`kimi-cn/k3.1-pro`）；正式档落盘 `ui/portal-process-scope/`。仲裁通过前不得修改 `dashboard.html`。
- **口径说明**：本签署不改变 §2 的产品契约；若实施中发现契约疑点，按 §4.1 要求先修订 §2、设计、任务依赖与验收矩阵，不得由实现 agent 自行改口径。

### 4.2 Portal 设计门禁

新增 `design/portal-process-scope.figcraft`，实际导出并评审：

1. `notes-decisions.png`：token 进程边界、self/external 字段白名单、空 token fail-closed、普通 Open 链接和实例保留；
2. `scene-holder-self-and-external.png`：桌面 self 完整行与 external 最小行并存；
3. `scene-external-open.png`：新窗口进入目标登录或复用目标自己的有效 lease，Portal 不代签；
4. `scene-narrow-external.png`：窄屏 external 行的名称、遮罩字段、独立认证说明和 Open 操作。

设计只使用中性占位名称、端口和 RFC 5737 地址，不出现真实 token、主机名、本机路径或账户名。交付前必须用 `figcraft-cli info` 重开并实际 `render`/`export`。owner 逐张批准前不得修改 `dashboard.html`；后端 token store 和纯函数测试可在 D1 后先行。

**T04 审批委托与正式档位置（owner 于 2026-12-17 本会话指示）**：Portal 设计由仲裁（`kimi-cn/k3.1-pro`）逐张审核并给出 `APPROVE`/`REQUEST_CHANGES`，通过后即满足 T04 门禁；正式设计档（`.figcraft` + 四张 PNG）落盘在 `ui/portal-process-scope/` 并登记到 `ui/README.md`，`docs/plans/fix-issue139/design/` 保留为计划与评审记录。owner 保留最终接受权；仲裁未通过前不得修改 `dashboard.html`。

**T04 审批记录（2026-12-17）**：仲裁 `kimi-cn/k3.1-pro` 逐张审核四张 PNG 与源文件，结论 **APPROVE**（四画面视觉/契约/字段白名单/隐私均 PASS；唯一证据隐私阻塞 T04-01 已通过脱敏 `commands.txt` 与全量重扫关闭，设计交付物 hash 未变）。正式档已复制到 `ui/portal-process-scope/` 并登记 `ui/README.md`；T21 `dashboard.html` 门禁开启（仍受 T20 依赖约束）。

不修改冻结的 iPadOS 主 UI 兼容基线；Portal 自身已有响应式规则只按批准设计做必要调整。

## 5. 允许修改范围与明确非目标

### 5.1 允许范围

- 每进程 token store：`internal/config` 新增窄小的 process auth 文件实现与测试。
- 认证 loader：`internal/authn` 的生产 loader 适配、注释和直接测试；复用现有 Revocation、Poller、Registry、Lease。
- daemon 接线：`internal/app` 的 Config、初始化、loader、validateSecurity、Shutdown、dsh/Portal token source 与直接测试。
- CLI：`internal/cli` 的启动 flags、每进程 config 命令、`mw start` 参数分派与直接测试。
- opencode/dsh：`internal/instance/opencode_web`、`internal/instance/dsh_web` 仅在上游凭据字段或共享 token source 接线必须变化时修改，并更新直接测试。
- Portal：`internal/portal/portal.go`、`dashboard.html` 和现有测试文件；必要时新增同目录窄测试，不引入新前端框架。
- 当前主文档：`docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md`，以及 `README.md`、`README.zh-CN.md`、`CHANGELOG.md`、`AGENTS.md`、`.github/copilot-instructions.md` 中实际受影响的认证、Portal 与沙盒说明。PRD、架构和 API 更新均为必需交付物，不能用 README 或计划文档替代。
- 本目录计划、设计、PNG 和实施后的 `VALIDATION.md`。

### 5.2 明确非目标

- 不实现 Portal 批量 token 验证、单项目 token 验证、challenge/HMAC 验证协议或 Portal 会话代理。
- 不实现跨 daemon SSO、handoff ticket、代签 lease 或 Portal 反向代理目标实例。
- 不建设服务端设备/session 表，不改变 #143 的 Cookie TTL 和长连接协议。
- 不自动迁移、轮换或删除真实 legacy 全局 token，不回溯清理历史提交。
- 不修改实例 Stop/Restart/Delete、PTY ring buffer、WS 压缩、resize、cursor、overflow 或 opencode/dsh 上游认证协议。
- 不引入 fsnotify、新第三方依赖、通用配置框架或通用诊断系统。
- 不统一浏览器导航 302 与 API 401，不新增 `WWW-Authenticate`，不重做当前已区分 401/429 的 #137/#143 认证失效 UI。
- 不顺手修复与本计划无关的旧 bug；`mw start` 参数修复是 issue 原文明确包含的唯一附带 CLI 行为。

## 6. 实施步骤

### A. 建立每进程 token store

1. 在 `internal/config` 实现实例 ID 校验、process auth path、Load、0600 原子 Save 和仅限自身文件的 Delete。
2. 文件缺失在“启动初始化”和“运行加载”中有不同语义：启动可创建，运行加载返回错误，不能由 loader 隐式生成。
3. 在 `internal/authn` 提供绑定明确实例 ID 的 loader；生产代码不再无参数回退到全局 `config.Load`。
4. 用临时目录和假 token 覆盖路径逃逸、权限、原子写、缺失、损坏、删除边界；不得读取真实用户配置。

### B. 分离启动凭据并绑定 daemon 认证中心

1. `app.Config` 明确区分客户端初始 token 与 opencode 上游 token，移除含混的单一 `AuthToken` 用途。
2. `app.New` 在生成 `daemonID` 后初始化本进程 token store，并把同一实例 loader 注入认证中心；Start 失败和 Shutdown 按契约清理自己的资源。
3. main、dsh、Portal 继续使用同一个 `s.authRev`，但 token 来自本进程 loader；删除 dsh/Portal 已无读取者的启动快照字段。
4. validateSecurity 改读初始本进程 token；运行时空 token 改为 main/dsh/Portal fail-closed，读失败仍区分 503。
5. opencode 只使用 `OpencodeAuthToken`；未显式提供时使用独立内存随机值，不写全局或 process client token 文件。
6. CLI 删除 `resolveGlobalAuthToken` 的全局写盘职责，启动横幅只显示本进程认证已配置及实例定位信息。

### C. 配置命令按实例寻址

1. 为五个 config 子命令增加严格 `--instance` 解析，拒绝缺失、重复、未知和路径非法 ID。
2. 所有写操作只调用目标 process auth Save；get/reveal 只读目标文件。
3. 保留隐藏输入、确认、掩码和限定的显式完整输出；错误不泄露 token 或真实本机路径。
4. 测试证明操作 A 时 B 文件的内容、mtime 和代际不变，legacy 全局 `auth.json` 也不变。
5. 将 `mw start` 参数修复放在独立任务和独立原子提交，不与 token store 返工混在一起。

### D. Portal 服务端最小 DTO

1. 用明确的 self/external response struct 取代 `map[string]interface{}` 全量转发。
2. 在服务端完成 self 判定、external 字段白名单、有效端口、重复/缺失 ID 等畸形行规则和不可用入口处理。
3. `/api/list` 保持 holder Portal 认证、CSRF、限流和 sliding lease；成功与错误响应均设置 `Cache-Control: no-store`，未认证响应不包含列表。
4. 测试序列化真实响应，逐项断言 external allowed keys、no-store 和畸形行矩阵，并用敏感标记值证明其他注册字段没有泄漏。
5. 不增加 Portal→daemon 认证调用；现有 registry liveness 继续提供 self 的 alive 展示，open_port 则按“合法端口 + PID 存活 + TCP 成功”独立决定入口。

### E. Portal 页面和独立新窗口

1. 按批准设计渲染 self 与 external 两种行；external 的隐藏字段使用固定占位，不从响应中读取不存在的详情。
2. Open 只使用当前页面的 protocol/hostname 和 `open_port`，URL path 为 `/`，无 query/fragment。
3. 设置 `noopener noreferrer` 与 no-referrer；所有名称继续用 `textContent` 写入。
4. 验证 holder 迁移后的 self 归属、external 文案、空列表、不可用入口和窄屏布局。
5. 不修改主站或冻结的 iPadOS UI 机制。

### F. PRD、架构、API 等主文档与注释同步

1. **PRD 是必须更新的产品契约**：`docs/PRD.md` 至少同步文首定位、§2 目标、§4 术语、§6 安全、§7 当前实现状态和 §8 验收标准。把全局 `auth.json`/`mw_token` 的描述改为每进程 token 文件与 lease Cookie；记录 `--auth`/`--opencode-auth`、实例化 config CLI、空 token fail-closed、进程间轮换隔离和升级边界；更新 opencode/dsh 的凭据归属；把 Portal 条目和验收改为 self 完整、external 最小字段、无凭据 Open、holder 迁移及 A/B 独立登录。保留同 host 跨端口发送 Cookie 的残余风险、`-portal-port 0` 的列表可见性和状态码/无 `WWW-Authenticate` 取舍。不得只追加一条 issue 链接而保留冲突正文。
2. **ARCHITECTURE 是必须更新的技术契约**：记录 process auth store 路径与权限、启动初始化和运行加载差异、daemonID→loader→main/dsh/Portal 接线、opencode 上游凭据分离、撤销作用域、legacy 全局配置边界，以及 Portal registry→typed DTO→self/external 响应的数据流和威胁模型。
3. **API 是必须更新的接口契约**：记录 main 空 token 的 400/401 与读失败 503 差异、实例化 CLI 对运行进程的影响、`GET /api/list` 的 self/external response schema 和字段白名单、Portal holder 迁移、Cookie 名称/audience、无凭据 Open 及所有变更状态码。
4. README 中英文、CHANGELOG、AGENTS §8 和 `.github/copilot-instructions.md` 同步用户操作、升级重启和沙盒认证规则；README 不能替代上述三份主文档。
5. 扫描受影响 Go 文件和 Portal 页面中“global token”“`-auth` 只用于 opencode”“空 token 放开 main”“Portal 全量字段”等旧注释，更新为最终实现。
6. 历史 `docs/plans/fix-issue143` 计划和证据只作为历史记录，不回写伪造当时行为。PRD/ARCHITECTURE/API 的认证部分随每进程 token 原子提交更新，Portal 部分随最小元数据原子提交更新；各提交只写该提交已经实现的行为。

## 7. 验证计划

### 7.1 最小自动验证矩阵

| 假设 | 必须证据 |
| --- | --- |
| token store 安全 | `auth/` 0700、文件 0600、64 位小写 hex ID、原子唯一临时文件、符号链接/非普通文件拒绝、路径逃逸拒绝、只删自身；预存在 0755 目录在启动/显式写入时收紧，运行 Load 不自动 chmod；启动创建与运行缺失不混淆 |
| 进程 token 独立 | A/B 使用不同 token；各自 main/dsh/Portal 只接受自己的值；legacy 全局文件变化对双方无效 |
| 轮换隔离 | A 轮换只增加 A 代际并断 A 连接；B token、lease、请求和连接不受影响，实例/listener 均保留 |
| clear 与错误语义 | A clear 后保留合法空 token JSON，A 非 loopback 新会话全部拒绝，B 不变；运行期删除 A 文件则 A 新会话 503、旧连接继续且不自动重建；A 文件损坏同样 503 且不重写 |
| 重启隔离 | A 重启获得新 ID/token，旧 A token/lease 不可用；B 会话不受影响 |
| CLI 寻址 | 缺少/非法 `--instance` 失败；set/get/regen/clear 只作用目标；默认掩码，显式 reveal 才完整输出 |
| CLI 启动 | 两种启动形式 flags 等价；未知位置参数报错；opencode 上游凭据不控制任何客户端 gate |
| Portal 未登录 | `/api/list` 401/既有分流，body 不含任何注册名称或详情 |
| Portal self/external | self 详情和既有 alive 语义保留；open_port 只在 PID 存活且 TCP 成功时非零，无效端口零探测、每行至多一次探测；external 只含允许键；withAuth 401/503 与成功响应均 no-store 且错误无列表；内容 ID 去重先于文件名匹配，畸形行按契约处理；响应 body 不含禁用详情、token 或 lease |
| 关闭清理顺序 | 普通请求沿用 5 秒上限，长连接不等待自然结束且不得在建连后继续 loader；成功且 loader 使用方退出后才删文件，超时/错误保留文件并警告，不制造认证 503 或删除外部残留 |
| Open 安全 | URL 无 token/lease/query/fragment；host 来自当前页面；`noopener noreferrer` 和 no-referrer 存在；目标独立认证 |
| holder 迁移 | 新 holder 只接受自己的 token，唯一 self 行切换，旧 Portal lease 失效 |
| Cookie 共存 | 同 host CookieJar 中 A/B main/dsh/portal lease 不覆盖、不串用，Portal logout 不清其他会话 |
| 主文档一致 | PRD §6/§7/§8、ARCHITECTURE 认证与 Portal 数据流、API list/login schema 与实现逐项对应；受影响正文不再保留全局 token、`mw_token` 或全量 external 字段的旧契约 |
| 既有撤销不回归 | #143 的 4401、SSE、opencode/dsh 双端关闭、自然到期和实例保留测试继续通过 |

测试全部使用临时目录、注入 loader/clock/RNG 和固定假 token；失败输出不得打印完整 token。认证核心和跨进程竞态至少执行一次针对性 race。

### 7.2 针对性命令

实现后按实际受影响包运行：

```sh
gofmt -l internal/config internal/authn internal/app internal/cli internal/portal \
  internal/instance/opencode_web internal/instance/dsh_web

go test ./internal/config/ ./internal/authn/ ./internal/cli/
go test -race ./internal/authn/
go test ./internal/app/ ./internal/portal/ ./internal/instance/opencode_web/ \
  ./internal/instance/dsh_web/
```

返工只复跑失败包和直接相关测试。所有针对性检查、实际浏览器验收和最终 diff 完成后，交付门禁再执行一次 `go test ./...`。

### 7.3 独立沙盒与真实浏览器验收

1. 实施前另行取得真实轮换操作授权；使用独立 worktree、二进制、临时配置根、固定空闲端口和日志目录，绝不操作生产 `auth.json`。
2. 本 issue 必须验证两个同时运行的 sandbox daemon，这是全局“默认一个 sandbox daemon”的专项例外；执行前明确记录所有者、两个端口和清理命令。浏览器并发仍为 1。
3. 通过沙盒专用测试驱动初始化固定假 token，token 不进 argv、日志、截图或证据；不为了验收新增生产调试路由或认证绕过。
4. 记录真实 `auth.json` 的 mtime、长度和哈希基线，清理后复核未变；沙盒 token 只存在临时配置根。
5. 最小真实流程：
   - 启动 A（Portal holder）和 B，确认二者 token 不同；
   - 用 A token 登录 Portal，A 行完整，B 行只有名称、隐藏字段说明和 Open；
   - 检查 `/api/list` 原始响应，确认 B 详情未下发；
   - 打开 B 新窗口，确认 URL 无凭据，A token 不能登录 B；
   - 用 B token 登录 B，确认 A Portal 会话仍有效且 Cookie 共存；
   - 轮换 A，确认 A 旧远程连接撤销、B 页面和连接继续；
   - 清空 A，确认 A 非 loopback 新会话 fail-closed，B 不变；
   - 退出并清理两个 sandbox 进程、端口、临时配置和测试辅助材料。
6. Portal holder 迁移和重启换 audience 可优先用真实 `httptest`/双 Server 集成测试覆盖；只有自动测试无法证明真实浏览器跳转时才增加浏览器步骤。
7. 不使用 Headless Chrome 替代真实页面，不启动额外 daemon 或长期诊断服务。

### 7.4 证据账本

实施开始后由主集成者建立本目录 `VALIDATION.md`，记录任务 ID、实际 diff、命令、结果、未验证项和脱敏证据路径。agent 报告不能直接作为 PASS；未执行项标为 BLOCKED 或 INCONCLUSIVE。

## 8. 原子交付与回退

建议保持以下可独立解释和回退的行为提交：

1. **计划与设计**：PLAN、TASK、FigCraft 和 PNG，无产品行为变化。
2. **每进程 token 认证**：process store、daemon/main/dsh/Portal loader、opencode 凭据分离、实例化 config CLI、直接测试，以及 PRD 安全/验收、ARCHITECTURE 认证架构、API 认证契约和对应用户文档。回退后恢复前一版全局 token 权威。
3. **`mw start` 参数分派**：独立 CLI 修复与测试，可单独回退。
4. **Portal 最小元数据与 Open**：typed DTO、dashboard、直接测试，以及 PRD Portal/验收、ARCHITECTURE 数据流与威胁模型、API list schema 和对应用户文档。回退后不影响每进程 token 隔离。

每批只包含直接相关测试和文档，不混入其他重构。owner 已于 2026-12-17 授权按本节做原子本地提交（不 push、不建 MR）；执行者不得自行 amend、rebase 或 push。PRD/ARCHITECTURE/API 的认证部分随 token 认证提交、`mw start` 部分随 CLI 修复提交、Portal 部分随 Portal 提交；T40–T42 负责最终一致性审查与剩余章节。

## 9. 隐私与提交检查

每次提交前逐文件检查 staged diff、新增文件和 commit message：

- 完整 token 及前缀/后缀、lease、签名材料、`Bearer`、`sk-…`、密码和私钥；
- 私网/VPN IP、本机 hostname、账户名、含用户名绝对路径、邮箱和手机号；
- 浏览器 URL、PTY 捕获、日志、截图、FigCraft/PNG 和 VALIDATION；
- 测试固定假 token 必须明显为测试值，不能来自真实配置；
- 公开 GitHub handle、仓库和 issue 链接可以保留。

发现真实 token 泄漏只记录现象和影响并等待指令，不自行轮换生产 token，不通过改写历史清理旧提交。未解决的本次新增敏感信息不得提交。

## 10. 风险登记

| 风险 | 控制方式 |
| --- | --- |
| 用户拿不到自动生成的进程 token | 启动显示实例定位信息；本地显式 `get-auth --reveal`，默认仍掩码 |
| `--auth` / `--opencode-auth` 值出现在本机进程列表 | 保留兼容但文档推荐客户端 token 使用隐藏输入的实例化 `set-auth`；沙盒禁用所有 token argv |
| CLI 误轮换其他进程 | 强制 `--instance`，测试 B 文件和代际不变 |
| 运行中文件丢失后自动“自愈”再次换 token | loader 只读并返回 unknown；生成只发生在新进程初始化 |
| 空 token 重新开放 main | main/dsh/Portal 统一 fail-closed 测试，无凭据 200 作为反回归用例 |
| 前端遮罩但 API 全量泄漏 | typed DTO、allowed-keys 和敏感标记值双重测试 |
| Open 成为凭据 handoff 或开放跳转 | 只输出端口、固定 `/`、无 query、当前页面 hostname、noopener+noreferrer |
| Portal holder 迁移后 self 错位 | 以当前 holder `instanceID` 判定，迁移后重新登录并测试唯一 self |
| 新旧版本混跑重新产生权威分裂 | 升级文档要求停旧实例；不宣称跨版本认证域兼容 |
| 同 host 恶意服务收到并回放缓存 lease | 明确 Cookie 不按端口保密的残余风险；名称/purpose/audience 只防覆盖和串用，更强隔离需独立 hostname，不在本批虚假承诺 |
| 畸形注册造成多 self、panic 或错误 Open | 固定跳过/503/open_port=0 矩阵，holder ID 重复返回 503，no-store 覆盖成功和错误响应 |
| 大量死注册让 Portal 列表长时间阻塞或重复探测 | 沿用 1 秒逐行串行上界并记录 N×1 秒边界；无效端口零探测，每行至多一次 TCP 探测，alive/open_port 共用结果 |
| graceful/crash 后 token 文件残留或关闭期误删 | 普通请求 5 秒有界等待，长连接不等待自然结束；仅成功且 loader 使用方退出后删除自身文件，超时/错误保留 0600 文件并警告，由操作员后续清理 |
| #143 撤销机制被重写引入回归 | 复用 Revocation/Lease/Registry，保留现有传输测试，仅替换 token loader 和空 token 决策 |
| 只更新计划或 README，主文档仍描述旧产品 | T40/T41/T42 分别更新 PRD、ARCHITECTURE/API 和协作文档；T50 复核内容，§11 作为 issue 关闭门禁 |
| 旧注释和沙盒指引继续操作全局 token | F 阶段专项扫描并同步 AGENTS 与当前文档，历史计划不回写 |

## 11. 完成条件

满足以下条件才关闭本 issue 当前范围：

- D1 和 Portal 设计均已签署，实际实现与签署口径一致；
- 每进程 token、CLI 寻址、空 token fail-closed、opencode 分离和 `mw start` 修复全部完成；
- Portal 未登录保护、self/external DTO 白名单、独立 Open 和 holder 迁移通过自动及真实浏览器验收；
- A/B 轮换、清空、损坏、重启和 Cookie 共存证明彼此隔离，#143 既有撤销和实例保留语义不回归；
- 针对性测试、认证核心 race 和最终一次全仓测试通过；
- `docs/PRD.md`、`docs/ARCHITECTURE.md`、`docs/API.md` 的产品、架构和接口契约均已更新并通过一致性审查；README、受影响注释和 AGENTS 沙盒规则同步；
- 沙盒进程、端口、临时 token 与配置全部清理，真实认证文件基线未变；
- 所有适用任务有证据，未验证项已明确记录且未宣称完成。

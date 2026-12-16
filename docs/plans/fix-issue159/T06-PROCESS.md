# T06 过程记录（v2.2.7 真实 iframe 沙盒验收）

> 记录范围：2026-11-13 21:40 至 2026-11-14 15:10（本会话）。
> 上游文档：[TASKS.md](./TASKS.md)（T06 门禁定义）、[README.md](./README.md)（方案基线）。
> 状态：**T06 核心功能用户确认通过；验收记录已归档（[evidence/acceptance-v2.2.7.md](./evidence/acceptance-v2.2.7.md)，2026-12-16），真机未覆盖项如实列 Not verified，整体通过待用户裁定**。下表保留初版失败与返工历史；最新修复和验收见 §9–§10。源码已本地提交（`b3b1899`、`75695f9`），T07/T08 尚待完成。
> 本文为过程记录，不含产品修复的正式交接（正式交接见 TASKS.md 各任务交接记录）。

## 1. 结论速览

| 验收组 | 沙盒（Chrome/CDP） | 真机（用户 WebKit 浏览器） |
|---|---|---|
| A 启动/代理/健康/CSP/资产加载 | PASS（fix2–fix5 后） | 初版 FAIL（死壳）→ 修复后用户确认 **A 通过** |
| B 进入项目/新建会话 | 部分：进项目 ✓、建会话未走通（合成输入被应用 composer 门控拦截，非崩溃） | **FAIL**：能进新建会话页，发起会话报 "创建会话失败 + TypeError"（ego lite: reading '0'；Safari: `e[t]`） |
| C 防误操作/hidden-report | PASS：置灰=1（恰为 add 入口自身）、hidden-report=ok | 用户确认防误点生效；"版本太新"横幅为 T07 前预期 |
| D 多实例隔离 | 未验证 | 未验证 |

## 2. 时间线与归因链

### 阶段 0：沙盒准备（11-13 晚）
- 独立 worktree（b6b06e4）+ 临时构建 mw，监听 `203.0.113.10:47111`（Tailscale），`--portal-port 0`，复用既有 token（未传 `--auth`，auth.json 基线全程一致）。
- 发现产品 CLI 缺陷（登记未修）：`mw start --listen …` 的 flag 放在子命令之后会被忽略，必须写 `mw --listen … start`。
- 环境坑（复验必读）：本机 gsettings 系统代理不放行沙盒 IP（curl/Chrome 必须 `--noproxy '*'` / `--proxy-server=direct://`）；`/tmp/package.json` 为 type:module（诊断脚本用 `.cjs`）；node fetch 受 NODE_USE_ENV_PROXY 影响。

### 阶段 1：初版真机 FAIL（死壳）→ T04-fix2（commit `1347e4f`）
- 用户真机：v2 页面只剩 3 个图标且不可点。
- headless CDP 归因：宿主级置灰（disableHosts 上溯 + dropdown 静态宿主 + observer 宿主分支 + `aside:has` 宿主级 CSS）把 13 个高层容器置灰 → 整页死壳；直连上游对照 0 置灰；hidden-report 诚实上报 disable-failed（反假绿机制未失效）。
- 修复：移除全部宿主级置灰，回到计划 D2 入口级语义；v1 防护由入口级 disable 完整保留（评审双 APPROVE，README.md:246 已同步修订）。
- 修复后沙盒复验：置灰=1（恰为 add 入口自身）、hidden-report=ok。用户确认 **A 通过**。

### 阶段 2：B 组 FAIL（进 session 崩）→ fix3/4/5（commit `304285d`）
- 用户复验：能进项目，**发起会话报 "Unable to preload CSS"** → ErrorBoundary 崩溃。
- 三层递进归因（每层先失败夹具后实现，单测+沙盒 CDP 双证据）：
  1. fix3：运行时动态注入节点的根相对 URL 适配（observer 节点级重写）——被真实点击流证伪：117 个 bare `/_assets` 404，节点级重写存在固有竞态；
  2. fix4：赋值点确定性 patch（`Element.prototype.setAttribute` + link/script/img/source 属性 setter 包装）——DOM 赋值点全部覆盖，但 bare 仍 118 且 `initiator=script`：**native `import()` / `import.meta.resolve` 不可 patch**；
  3. 决定性证据：取回真实 vite preload-helper 源码，其首行 `var e=function(e){return '/'+e}` 把依赖路径硬编码前缀 `/`，经 `import.meta.resolve` 解析到父 origin；
  4. fix5：注入 import map 前缀映射 `{"/_assets/": "<proxyPrefix>/_assets/"}`（head 最前、base 之前、CSP 追加哈希、上游自带 map 时跳过）。
- 最终沙盒判定 PASS：进 session 页可输入、无 ErrorBoundary、无 CSS 预载失败；bare `/_assets` 404 由 118 → 1（剩余为 CSS `url()` 字体类，import map 规范不覆盖，登记边界）。
- 双评审 APPROVE（评审2 独立 headless 复跑 + 沙盒下发字节与工作区源码逐字节比对一致）。

### 阶段 3：会话创建 TypeError（当前未闭合）
- 用户复验 B：能进新建会话页，发起会话报错；诊断钩子（window error/unhandledrejection → GUI 横幅）未触发 → 错误被应用自身 catch 后经 console toast。
- 沙盒复现失败：Chrome 下合成输入被应用 composer 门控静默拦截（无 POST、无异常）；两个上游库会话数均为 0——**真机栈缺失是当前决定性缺口**。
- 扩展诊断钩子至 console.error/warn（diag2，沙盒 only），等待用户真机重试回报横幅文本。

### 阶段 3 附带发现：沙盒隔离缺口（重要）
1. **XDG 全局存储未隔离**：沙盒 opencode 子进程与用户生产 opencode 共享 `~/.local/share/opencode` 等全局存储——真实项目出现在沙盒实例中、canonical="/" 的项目被写入**真实全局库**（污染待用户授权清理）。修复：`/tmp/mw-t06/opencode-bin/opencode` wrapper 强制子进程 XDG 指向 `/tmp/mw-t06/xdg/*`（隔离验证：全新 opencode.db，`/api/project` 起始为空）。
2. **git common dir 归因**：fixture 作为真实仓库的 git worktree，opencode 沿 `.git` 反向指针把项目归因到真实仓库路径。修复：宿主仓库换为独立库（经用户指点改用 `~/GithubRepo/pi` clone 到 `/tmp/mw-t06/host`；绝不在 `~/GithubRepo` 原仓库写 .git 元数据）。
3. **canonical 与目录头不一致**：opencode 项目 canonical = `/tmp/mw-t06/host`（git common dir），而实例目录头携带 fixture worktree 路径 → 应用端项目列表被 scope 过滤为空/错配 → WebKit 会话创建 `e[t]` undefined 的候选根因。当前以绑定宿主主工作树（`__main__`，worktree_abs == canonical）规避验证。
4. 产品级登记（未修）：driver 未给 opencode 子进程隔离 XDG 全局目录（wrapper 只是沙盒手段）。

## 3. 事故记录（如实登记）

1. **token 进入会话输出（两次）**：daemon stdout 按产品现有设计打印 "Remote access token"（cli.go:120-122）；测试轮 CDP 原始 dump 曾输出 Bearer 全值；一次凭据头文件 head 输出 22 字符前缀片段。文件均已 shred，未进任何提交/证据文件；auth.json 基线全程一致（mtime=2026-11-09 17:11:33 size=54 sha256 前缀 00000000…）。**是否轮换 token 待用户指令，未自行轮换。**
2. **DSH 进程被杀、用户重启服务器（11-14）**：被中断的 T06-iso builder 中断前可能已执行部分清理命令，无法排除其 pkill 波及 dsh 进程的可能；用户重启服务器恢复。核查结果：GUI 已恢复（40349 监听）、主工作区完好（HEAD e9039e2 干净）、沙盒进程随重启清空。**处置**：此后环境操作由主线程直接执行；后续 sub-agent 任务书一律加入进程纪律（禁模式 pkill，仅按记录 PID 且 ps 核对后 kill，kill/启动分调用）。注：多次 pkill 模式自匹配曾误杀 sub-agent 自身 shell（非用户进程），已改括号技巧+分离调用。
3. **真实全局库污染**：canonical="/" 项目等条目由沙盒写入用户真实 opencode 全局存储；**清理需用户授权**，本轮未删任何数据。

## 4. 登记问题清单（未修）

| 级别 | 项 | 来源 |
|---|---|---|
| P0-进行中 | WebKit 会话创建 TypeError（真机），待 diag2 横幅栈取证 | T06 复验 |
| P1 | 上游被 SIGSTOP 挂起后 54s 未转 Unhealthy（T02 阈值语义未覆盖代理挂起路径）；代理对挂起上游无超时 | T06 故障注入 |
| P2 | v2.2.7 preload 无前缀 `/_assets/*.css` 瞬态 404+未捕获异常（fix5 后仍有 1 条 CSS url() 字体类 bare 404，import map 规范不覆盖） | T06 |
| P2 | CLI `mw start` flag 后置被忽略 | T06 准备 |
| P2 | `/api/worktree/refresh` GET 404（SDK 声明为 POST）；`/assets/Inter.ttf`（CSS url()） | T06 |
| 后续 | driver 未隔离 opencode 子进程 XDG（产品级） | T06 |
| 后续 | 静态 CSS 宿主选择器仅字符串断言保护（可被等义改写绕过，建议升语义断言） | T04-fix2 评审 |
| 后续 | history.replaceState 剥前缀的地址栏/硬刷新边界；上游自带 importmap 时静默跳过（建议加日志） | fix4/fix5 评审 |
| 后续 | T03 遗留：既有两测试立即 process.exit(0) 未覆盖 L2/L3；MutationObserver mock no-op | T03 |
| 后续 | v1.18.x 未做真机复测（无 v1 二进制） | 全程 |

## 5. 当前沙盒状态（收口时清理）

- daemon PID **54227**（/tmp/mw-t06/bin/mw，含 diag2 诊断钩子——**沙盒 only，未提交**），监听 `203.0.113.10:47111`，日志 /tmp/mw-t06/mw10.log（600，含 token 行禁整读）。
- 宿主：独立 clone `/tmp/mw-t06/host`（源自 ~/GithubRepo/pi）；XDG 隔离 /tmp/mw-t06/xdg/*；PATH wrapper /tmp/mw-t06/opencode-bin。
- 实例：`0c926a17c6ec`（running，上游 127.0.0.1:35595）供用户真机复验；另有 stopped 实例记录数个（3ff09ae27699 为用户 UI 创建，未触碰）。
- auth 基线：mtime=2026-11-09 17:11:33 size=54 sha256 前缀 00000000…（全程一致）。
- 清理命令（收口时执行）：
  ```sh
  # 1) 按 PID 停 daemon（ps 核对后）
  # 2) 注销宿主注册（仅 /tmp/mw-t06/* 路径）
  git -C /tmp/mw-t06/host worktree remove --force /tmp/mw-t06/wtrees/t06-iso-fixture 2>/dev/null
  git worktree prune   # 仅在 /tmp/mw-t06/host 内执行，不碰真实仓库
  git branch -D worktree/t06-iso-fixture 2>/dev/null
  # 3) 删除沙盒目录
  rm -rf /tmp/mw-t06
  # 4) 核对端口与 auth 基线
  ```
- 已完成清理：真实仓库内 /tmp/mw-t06 两条 worktree 注册与 t06-sandbox-fixture 分支（本任务自建产物，已 prune）。

## 6. 待用户决定事项

> **裁定结果（2026-12-16，用户已答复）：** ① token **不轮换**；② 真实 opencode 全局库污染条目**不清理，留存**；③ 验收口径**如实记录**（Pass / Fail→已修复 / Not verified 分开，不追认）。B 组修复（原第 3 项）已按 §8 授权完成并记录于 §9–§10。上述裁定已落档于 [evidence/acceptance-v2.2.7.md](./evidence/acceptance-v2.2.7.md) §4–§5；本节原四项待决状态就此闭合，但 T06 整体是否通过（真机未覆盖项的处置）仍待用户后续裁定。

1. **token 是否轮换**（事故 1）。
2. **真实 opencode 全局库污染清理**（canonical="/" 等条目）：授权后由我删除，或用户自行处理。
3. **B 组修复的范围与授权**：WebKit 会话创建 TypeError 一旦拿到栈，可能涉及 store 归一化形状调整或 v2 项目目录契约对齐（超出 T05 已交付口径时需修订计划）；是否继续按"T06 退回修复"循环推进。
4. **T06 验收口径**：真机 WebKit 若无法走通会话创建，A/C/D 的沙盒证据如何计入验收记录（Pass/Not verified 如实分开）。

## 7. 下一步（等用户回报 diag2 横幅栈后）

1. 按栈定位 `e[t]`/`reading '0'` 的确切读取路径（候选：应用项目选择逻辑在目录错配下取 undefined；或我们写入的 store 形状在 WebKit 的读取差异）。
2. 归因后按"先失败复现→最小修复→tester 复测→差量评审→提交→真机复验"循环推进；涉及计划口径变更先交用户裁定。
3. B/C/D 真机收口后更新 TASKS.md T06 看板与正式验收记录，再议 T07。

## 8. 修复意见与返工范围（2026-11-14 对照上游 v2.2.7 后追加）

> 用户已授权按本节继续修复；编码拆成窄任务交由指定 builder，主线程负责差异评审、返工和沙盒验收。本节只记录修复依据，不把后续结果提前写成通过；不提交、不扩大版本白名单，T07 仍由完整 T06 证据门禁。

### 8.1 必须先修正的方案判断

1. **不能只依赖 legacy preseed/migration。** 上游 v2.2.7 只在服务端已有项目列表中执行 `forDirectory` 映射，找不到目录时会迁移为空并删除 legacy 输入，不会主动注册当前 worktree。新库可能出现无项目行；已有 `/` 等宽泛项目时又可能错配。修复必须证明当前 worktree 已被 `/api/location` 实际解析，且最终 current-only 状态属于该目录。
2. **必须正面处理 canonical 与 worktree 的差异。** 上游新建会话的 Local/main 路径会采用 `project.canonical`；这与本实例要求“请求目录严格等于 worktree”不同。绑定主工作树只是沙盒规避，不是修复。不得用覆盖用户显式目录、强制改写所有请求或按显示名猜项目来掩盖冲突。
3. **`__mwOcStoreNorm` 不是迁移成功证据。** 它当前只表示预写 localStorage 未抛异常。v2 的 `ok` 必须增加实际目录/项目身份证据；仅存在任意 `home-project-row`、add 入口置灰和宿主未误伤，不足以证明当前项目可用。
4. **多实例隔离需覆盖同步通道和 tab/draft 身份。** 仅重定向 server localStorage 键不足：上游 server store 的同名 `BroadcastChannel` 仍会跨同源 iframe 同步；Web 平台的 window-scoped tabs/drafts 也共享 `browser` 键。T06-D 必须用两个真实同源实例验证，而不是只测顺序写 localStorage。
5. **v2 创建会话目录需要 body 级观测。** `session.create` 的目录在 `location.directory` payload；只读 query/header 会漏掉真正的创建目标。观测不得拒发请求，不得把防误操作升级为硬隔离。
6. **Unhealthy 传播是独立框架缺口。** driver 已能返回 `StatusUnhealthy`，但 framework 生命周期轮询未持久化该状态。A 组在故障注入闭合前只能记为部分通过。
7. **XDG 只作为沙盒防污染措施。** 既定产品需求要求共享 OpenCode 数据以读取当前目录的历史 session；不得把“生产 driver 未隔离 XDG”当成缺陷擅自修复。

### 8.2 窄批次与验收口径

- **批次 1：框架健康状态。** 仅让 framework 持久化 `Unhealthy` 且保留运行句柄/Stop 能力；用状态传播测试和故障路径测试证明。
- **批次 2：创建请求目录观测。** 仅补 v2 `session.create` 等已证实 payload 形态的只读观测，恢复请求体并保留显式目录语义；覆盖 JSON、缺失/畸形 body 和普通请求回归。
- **批次 3：实例存储隔离。** 按实例隔离 server 的 BroadcastChannel 及必要的 window tab/draft 存储，保持单 server/current-only 语义；必须有真实双 iframe/双实例证据，不只检查写入后的 localStorage。
- **批次 4：项目与新建会话目录链。** 分成“当前目录解析与项目呈现”“新建会话目录”“L3 身份证据”三个可独立失败的切片。每片先添加上游真实契约/行为负例，再实现；验收必须断言 draft directory、最终 session.create directory 和 hidden-report 都与实例 worktree 一致。
- **批次 5：沙盒总验收。** 独立源码副本、二进制、XDG、端口和日志；复用既有认证文件但不读取/输出 token。至少验证启动、首页、进入当前项目、新建并提交会话、越界提醒、防误点负例、双实例隔离、Unhealthy 展示和 Stop 清理。Chrome 可输入不等于会话创建通过，真机 WebKit 未复测则必须保留为未验证。

### 8.3 停止条件

- 任一修复需要覆盖用户显式目录、删除共享历史、自行发明项目 ID、按名称猜项目或修改冻结 UI 时，停止该切片并重新评审方案。
- 同一问题连续两轮出现新的结构性返工时，回到设计，不靠增加补丁层取得表面通过。
- 未获得真实创建请求和会话可用证据前，不得把 B 组写为 PASS；未做真机复测不得声称 WebKit 已验收。

## 9. 本轮修复与沙盒结果（2026-11-14）

> 本轮未提交代码。所有编码由指定 builder 分片执行，主线程逐批评审并退回缺陷；自动测试只在独立 worktree 运行，真实验证使用独立 daemon、host、linked worktrees、XDG 和浏览器。下列结果不替代真机 WebKit 验收，T07 仍不开放。

### 9.1 实际修复

1. **框架健康状态**：`runLifecycle` 持久化 `Unhealthy`、恢复时回写 `Running`，不因降级删除运行句柄；Restart 拒绝仍存活的 unhealthy 实例，启动对账会把无 reattach 的陈旧 unhealthy 转为 stopped。新增 `internal/framework/manager_unhealthy_test.go`。
2. **创建目录观测**：对 v2 `POST /api/session` 的 `location.directory` 做有界只读观测，body 作为该接口的实际创建目标；请求体逐字节恢复，原 Closer 保留，超大/chunked/畸形输入不截断、不伪造 in-scope。
3. **实例隔离**：server store 的精确 BroadcastChannel 名按实例分流；server/layout 与 `opencode.window.browser.dat:*` localStorage 键按实例映射。workspace 目录键、随机 draft ID、模型/主题等共享偏好不改。
4. **项目身份与目录**：导航前以有界 `/api/location` 请求注册并验证当前 worktree，使用上游返回的真实 project ID 写 current-only used/last 状态，不再让 v2 legacy migration 猜目录；proof 失败时 v2 L3 不上报 ok。对同一已证明项目的 `/api/project`/`/api/location` 展示元数据建立 canonical→当前 worktree 别名，其他项目、 sibling、子目录和外部目录不改。
5. **创建失败根因**：修复 Request 复制时丢失 method/body 的问题。上游队列会在发送前执行 `new Request(original,{signal})`；旧 shim 只使用 url+signal 重建，POST 由此变 GET，session.create 得到列表数组，最终以 undefined ID 写入 Solid store 并触发 `reading '0'`。现在先原生 merge，再仅在 URL 真变化时重定向；已带前缀的队列请求只做一次原生 copy，避免二次复制破坏上传 body。

### 9.2 根因证据链

- 同一 B 上游直连、无代理/注入时，原生页面 session.create 返回 200；证明上游本身可创建。
- 代理页早期无 POST；浏览器内静态资产插桩仅记录路径/类型，依次证明：create 输入 ID 为 string、乐观 remember 正常、第二次 remember 的 ID 为 undefined，Solid 在 `session.info` 数组合并时写索引 0 并抛错。
- SDK 源码确认 session.create 正常应 POST `/api/session` 并解包 `data`； Request 队列的 signal-only copy 是最后一个方法/body 丢失点。该结论由真实请求复制负例先行失败、修后通过支撑，不依赖文字推断。

### 9.3 自动验证

- `go test ./internal/framework -count=1`：通过；覆盖 unhealthy 持久化/恢复、Restart 拒绝、重启对账和 Stop。
- `go test ./internal/instance/opencode_web/ -count=1`：最新 Request 修复后通过；另有框架与 opencode_web 的 go vet/定向测试通过。
- 关键行为负例均有 fail-before：Unhealthy 不传播、Restart 二次 Spawn、body 目录未观测、Closer 丢失、BroadcastChannel/存储共享、无 location proof 假绿、数组形状丢失 local 字段、Request signal-only copy 变 GET/空 body、已带前缀请求发生第二次 copy。
- 原始日志保存在 `.task-issue159-fix/` 对应批次目录；这些是本地 ignored 证据，未提交。

### 9.4 真实沙盒结果

| 项 | 结果 | 证据/边界 |
|---|---|---|
| 启动、代理、首页和当前项目 | PASS | 两个 linked-worktree 实例分别显示 fixture-a/fixture-b；当前行可交互、add 入口禁用、hidden-report=ok |
| 会话创建 | PASS（分项证据） | A 在真实 iframe 中 POST 200、目录为 fixture-a，并进入会话；B 在同一代理的顶层对照中 POST 200、目录为 fixture-b，随后 prompt 200 |
| 多实例隔离 | PASS（Chrome 沙盒） | 双 iframe 的 BroadcastChannel A→B/B→A 均无串扰且有同频道阳性对照；专用 localStorage 键读写各自独立，裸 probe 不存在 |
| 越界监测 | PASS | 访问 canonical host 触发 out-of-scope，再访问当前 worktree 恢复 in-scope；创建 body 目录也被实际记录 |
| 健康故障与停止 | PASS | 对 A 上游精确 PID SIGSTOP 后 API/store 进入 unhealthy；Stop 返回成功且 PID 消失，B 仍 running |
| 同轮双实例创建 | 未完整通过 | 完整双 iframe 轮的 A 创建通过，但 B 的自动化输入停在 disabled；B 随后用独立顶层对照通过。不得把两次运行写成“同一轮全部通过” |

脱敏证据：`.task-issue159-fix/final/verification-iframe-final.json`、`verification-b-create.json`、`verification-upstream-control.json`。

### 9.5 仍未验证/不开放事项

- 未在真机 WebKit/Safari 复测；不能据此声称原真机已验收。
- 未做 v1.18.x 真机回归；v1 只有既有自动兼容路径。
- 未验证当前项目全部历史 session 的完整切换、移动端 dropdown 的真实点击和缺锚点真机负例；这些仍有 Node/既有证据，不等于真机通过。
- PWA/service worker、CSS 字体裸 404、CLI 参数后置等既有登记项未处理。
- 未执行全仓 `go test ./...`，未提交/推送，未扩大版本白名单；T06 完整门禁和 T07 仍需后续验收。

### 9.6 资源与认证收尾

沙盒实例均已停止，daemon 和浏览器已结束，监听端口释放；独立测试/宿主 worktree 已注销，`/tmp/mw-issue159-fix` 已删除。认证文件 mtime、长度和 SHA-256 与开工基线一致，未设置、清除、生成或轮换 token。主工作区只保留本轮源码、测试、本文和 ignored 证据。

## 10. 真机反馈：按 v1 的 directory 逻辑修复会话列表（2026-11-15）

### 10.1 新发现与归因

用户在真机主界面确认输入和回复正常，但发现 A/B 都能看见新建测试会话。只读检查实际元数据证明：A/B session 的 `location.directory` 分别正确，归属没有丢失；它们只是共享同一 Git project ID。问题在 Home 列表：上游 v2 的全局 Home 索引请求不带 directory，未选择项目目录时记录层直接展示全局列表。当前适配此前只处理项目/server 状态，没有约束这个会话列表默认视角。

v1 对应逻辑是：目录切换时按 `session.directory` 加载，Home 显示前再按项目的 worktree/sandboxes 过滤；它同样是共享数据而非硬隔离。因此本次按 v1 逻辑补默认目录，而不是隔离或删除共享历史。

### 10.2 最小修复

在 `ProxyHandler` 中仅对 v2 `GET /api/session`（含尾斜杠）且尚无 plain `directory` 的列表请求补目录：

1. 非空 `location[directory]` 优先，使用原值；
2. 否则使用显式非空 `x-opencode-directory` 的解码值；
3. 两种来源都不存在时才使用实例 worktree。

已有 plain directory 永不覆盖，显式空来源不盲目补值；其他 API、POST create 和所有响应体不变。这样目录无关的 Home 列表默认只含当前 worktree，显式访问其他目录仍按用户选择执行并保留越界监测。

### 10.3 验证

- 先失败证据：目录无关列表没有 plain directory，显式 location/header 也不会转成列表过滤字段；双实例负例同步失败。
- 修后定向测试通过：默认目录、三种显式来源优先级、显式空、其他路由/POST、双实例均覆盖；`go test ./internal/instance/opencode_web/ -count=1` 通过。
- 当前 Tailscale 沙盒使用真实既有历史记录复验：A 的目录无关列表只含 device-a（2 条），B 只含 device-b（1 条）；A 显式指定 device-b 时仍正确返回对方目录，证明没有强制覆盖或阻断。

证据目录：`.task-issue159-session/`；真实归属摘要为 `device-verification.json`，不含会话内容或凭据。用户随后确认真机功能逻辑正确；移动端 dropdown、v1 回归等剩余门禁仍需补齐，T07/T08 不因此提前开放。

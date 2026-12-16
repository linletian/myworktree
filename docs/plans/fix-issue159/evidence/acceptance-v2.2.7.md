# T06 验收终版记录：opencode v2.2.7 真实 iframe 沙盒

> 归档日期：2026-12-16  
> 验收执行区间：**2026-11-13 至 2026-11-15**  
> 上游问题：[myworktree#159](https://github.com/linletian/myworktree/issues/159)  
> 验收对象：**opencode v2.2.7**，myworktree `opencode-web` 真实代理与 iframe 场景  
> 门禁定义：[TASKS.md T06](../TASKS.md#t06v227-真实-iframe-沙盒验收)；过程原文：[T06-PROCESS.md](../T06-PROCESS.md)

## 1. 验收绑定与判定口径

### 1.1 commit 绑定

| commit | 角色 | 与本记录的关系 |
|---|---|---|
| `b6b06e4` | 初版沙盒基线 | 2026-11-13 初版验收基线；真机出现整页死壳，保留原始 FAIL，不以后续结果覆盖。 |
| `1347e4f` | 中间态：T04-fix2 | 2026-11-13 移除宿主级置灰后的修复轮；证明首页死壳已修复，不代表后续会话创建与最终代码已验收。 |
| `304285d` | 中间态：资产 URL 修复轮 | 2026-11-14 fix3/fix4/fix5 所在轮；fix3、fix4 的真实点击流失败与 fix5 的通过均按当时结果保留。 |
| `b3b1899` | 框架健康修复 | 最终代码所含的框架 `Unhealthy` 持久化、恢复及可停止性修复。 |
| **`75695f9`** | **最终实测代码绑定** | **本记录最终沙盒与真机反馈所绑定的代码，包含 `b3b1899`。** 2026-11-14 最终沙盒分项及 2026-11-15 会话目录修复/真机确认均归于此绑定。 |

归档任务输入所列分支为 `fix/fix-issue159`、HEAD `19c6895`；该 HEAD 只定位本次文档落档工作区，**不替代上述实测 commit 绑定**。

### 1.2 判定口径

- **Pass**：只表示该行明确写出的环境、范围和分项有直接证据，不外推到其他浏览器、版本或拓扑。
- **Fail→已修复**：同时保留初版失败、根因和修复后证据；不把历史 FAIL 改写成一开始即通过。
- **Not verified**：没有足够直接证据，或只有 Node/单元测试、目录计数等旁证；**不等于通过，也不计入 T06 全部门禁通过**。
- Node/Go 测试用于证明对应行为契约，不能单独替代真实 iframe 或真机结果。 ignored 证据只引用路径与脱敏摘要，不复制原始浏览器 URL、凭据或会话内容。
- 最终双 iframe JSON 的顶层 `verdict` 为 `FAIL`，原因是同轮 B 的 composer 输入门控未解除；本文只采用其中有明确 `pass` 状态的分项，并把“同轮双实例创建整体”单列为未通过/未闭合，绝不把该文件概括成整体验收 PASS。

## 2. 环境偏差声明

验收当时本机上游为 **opencode v2.2.7**。截至 2026-12-16 归档复核时，本机 opencode 已升级到 **v2.4.4**。

因此，本记录中的沙盒与真机结果绑定“当时 v2.2.7 上游 + §1.1 所列 commit”，**不可在当前 v2.4.4 环境按原版本直接复算**。如需复算，必须重建与当时相同的 v2.2.7 上游和代码环境；不得把当前版本的结果倒填到本记录。对 v2.4.4 的适配不在 issue159 范围内，与 [README.md 的版本范围及非目标](../README.md#6-文件边界非目标与回退)一致。

沙盒 Tailscale 地址在本文统一使用 RFC 5737 占位 **`203.0.113.10`**；端口记录保留为 `47111`。该占位地址不是可连接地址，本文不保存原始浏览器完整 URL。

## 3. A–D 四组验收表

### A. 启动与代理

| 项 | 结论 | 证据锚点（文件 + 测试/commit + 日期） |
|---|---|---|
| A1 创建 `opencode-web` 实例并进入 Running；host、port、iframe URL 写入 | **Pass** | [验收草稿 A 组](../../../../.task-issue159-t06/acceptance-draft.md)记录真实 v2.2.7 子进程进入 Running、host/port/iframe path 已写入（2026-11-13）；[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)的 `api.instance.fixture-a/b` 均为 `created status=running`（2026-11-14，最终绑定 `75695f9`）。辅助契约：[driver_test.go](../../../../internal/instance/opencode_web/driver_test.go#L714) `TestPumpAndWatch_V2ListeningLine`。 |
| A2 iframe 首页实际渲染，不因 port 为空返回 503；当前项目未被宿主规则误伤 | **Fail→已修复** | 初版 `b6b06e4` 真机死壳：13 个高层容器被置灰，直连上游对照为 0，`hidden-report=disable-failed`；根因为 T04 宿主级置灰误伤，见[验收草稿 A3](../../../../.task-issue159-t06/acceptance-draft.md)（2026-11-13）。`1347e4f` 后沙盒为置灰=1（仅 add 入口自身）、`home-project-row` 可见、aside 可交互、`hidden-report=ok`，证据为[fix2 CDP 摘要](../../../../.task-issue159-t06/tester-recheck/cdp5-out.json)及[注入页留存](../../../../.task-issue159-t06/tester-recheck/served-injected-page.html)（2026-11-13）。最终双 iframe 的 `ui.v2home.*`、`ui.rowNotInert.*` 均 Pass，且用户确认真机 A 通过，见[T06-PROCESS §1–§2](../T06-PROCESS.md)（2026-11-13 至 2026-11-14）。 |
| A3 静态资源和 `/api/*` 经代理加载；CSP 注入未被浏览器阻止 | **Fail→已修复** | fix3 的 observer 重写仍有 117 个 bare 资产 404；fix4 覆盖 DOM 赋值点后仍有 118 个 script 发起的 bare 请求并进入 ErrorBoundary，均保留为失败证据。fix5 以 import map 从源头映射后，真实点击流无 ErrorBoundary、无 CSS preload rejection，bare JS 404 降为 0，剩余 1 条为 CSS `url()` 字体；见[验收草稿 E/F/fix5-flow](../../../../.task-issue159-t06/acceptance-draft.md)、[fix5 CDP 结果](../../../../.task-issue159-t06/fix5-flow/cdp-flow-out.json)（`304285d`，2026-11-14）。辅助测试：[proxy_test.go](../../../../internal/instance/opencode_web/proxy_test.go#L2604) `TestInjectImportMapRemapsAssetsPrefix`、同文件 `TestFixProxyHTMLCSPHashesImportMap`（2026-11-14）。此项不宣称“全部资产零 404”。 |
| A4 `/api/info` 健康检查正常 | **Pass** | [验收草稿 A 组](../../../../.task-issue159-t06/acceptance-draft.md)记录代理 `/api/info` 返回 200 JSON、实例持续 Running（2026-11-13）；[driver_test.go](../../../../internal/instance/opencode_web/driver_test.go#L221) `TestHealthLoop_UsesV2APIInfoOncePerRound` 及同文件 `TestProbeHealth_RejectsSPAHTMLFallback` 为端点与 HTML 假阳性契约（最终代码 `75695f9`，2026-11-14 包测试记录见[T06-PROCESS §9.3](../T06-PROCESS.md)）。 |
| A5 故障注入后进入 Unhealthy；Stop 仍能终止并回收进程 | **Fail→已修复；最终沙盒分项 Pass** | 初版 SIGSTOP 后 54s 未自动转 Unhealthy，但当时 Stop 已返回 200、子进程消失、端口释放且无孤儿，见[验收草稿 A 组](../../../../.task-issue159-t06/acceptance-draft.md)（2026-11-13）。框架修复 `b3b1899` 后，[manager_unhealthy_test.go](../../../../internal/framework/manager_unhealthy_test.go#L144) `TestUnhealthyStatusIsPersistedAndInstanceStaysStoppable` 覆盖状态持久化与 Stop；[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)的 `stop.unhealthyAfterStopSig.fixture-a=pass`、`stop.api=pass`、`stop.pidGone=pass`，且 B 仍 Running（2026-11-14，`75695f9`）。早期 54s 现象仍按 P1 历史边界保留，不据最终分项外推所有挂起/代理超时场景。 |

**A 组补充归因：**初版 Document 502 / JSON 解析异常由沙盒浏览器沿用本机系统代理、未直连沙盒地址造成；改用直连后 Document 200 且应用完整渲染。它是沙盒网络配置问题，不是产品代理转发缺陷，也不涉及用户真机。原始内网代理地址不复制到本文；归因见[验收草稿 A2](../../../../.task-issue159-t06/acceptance-draft.md)（2026-11-13）。

### B. 当前 worktree 可用

| 项 | 结论 | 证据锚点（文件 + 测试/commit + 日期） |
|---|---|---|
| B1 当前 worktree 项目可见且可进入；当前项目没有因规则误伤而不可用 | **Fail→已修复** | 初版死壳及 fix2 修复同 A2；fix4 进入会话仍因资产解析崩溃，fix5 后进入 session、编辑器可输入且无 ErrorBoundary，见[验收草稿 fix4/fix5-flow](../../../../.task-issue159-t06/acceptance-draft.md)（`1347e4f`、`304285d`，2026-11-13 至 2026-11-14）。最终双 iframe 的 `ui.rowOwn.fixture-a/b` 各只显示自己的项目，`ui.newSessionDraft.*` 均 Pass（[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)，2026-11-14）。导航前项目身份契约见[proxy_handler_test.go](../../../../internal/instance/opencode_web/proxy_handler_test.go#L641) `TestProxyHandlerHTMLNavigationProvesLocationBeforeServingHTML`（`75695f9`）。 |
| B2 新建当前项目 session 的入口可用，并能实际创建/回复 | **Fail→已修复（真机核心功能由用户确认）** | 真机初版能进新建页，但创建报 TypeError；§9 根因为上游队列执行 Request signal-only copy 时，旧 shim 只复制 URL+signal，丢失 method/body，使 POST 变 GET、返回列表数组并触发读取错误。修复契约见[proxy_test.go](../../../../internal/instance/opencode_web/proxy_test.go#L956) `TestInjectRequestCopyMergesMethodAndBodyOnUpstreamOverride` 与同文件 `TestInjectRequestCopySingleNativeCopyWhenUrlAlreadyPrefixed`；body 目录观测见[proxy_handler_test.go](../../../../internal/instance/opencode_web/proxy_handler_test.go#L367) `TestProxyHandlerV2SessionCreateBodyObservation`（2026-11-14，`75695f9`）。沙盒 A 在真实 iframe 中 `POST /api/session=200` 且目录属于 fixture-a（[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)）；B 在**独立顶层对照**中创建 200、随后 prompt 200（[B 创建对照](../../../../.task-issue159-fix/final/verification-b-create.json)）；[直连上游对照](../../../../.task-issue159-fix/final/verification-upstream-control.json)也证明原生上游创建为 200。2026-11-15 用户确认真机主界面输入和回复正常，见[T06-PROCESS §9–§10](../T06-PROCESS.md)。 |
| B3 同一轮双 iframe 中 A、B 都完成创建 | **Not verified（同轮整体未通过，未追认）** | [最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)中 A 创建为 200，但 B 等待 20s 后 `composer-submit` 仍 disabled，`click.composerSubmit.fixture-b=fail`，文件顶层 `verdict=FAIL`（2026-11-14）。B 后来的 200 来自[独立顶层对照](../../../../.task-issue159-fix/final/verification-b-create.json)，拓扑不同，不能补写成同轮双 iframe 全部通过。该门控是自动化输入边界，不据此新增产品缺陷结论。 |
| B4 默认会话列表按实例目录隔离，显式目录不被覆盖 | **Pass（真机功能逻辑用户确认）** | 2026-11-15 修复后，[device-verification.json](../../../../.task-issue159-session/device-verification.json)仅记录：A 2 条且全属本目录、B 1 条且全属本目录、显式其他目录保留；用户随后确认真机功能逻辑正确，见[T06-PROCESS §10](../T06-PROCESS.md)（`75695f9`）。请求级契约为[proxy_handler_test.go](../../../../internal/instance/opencode_web/proxy_handler_test.go#L1196) `TestProxyHandlerV2SessionListPlainDirectoryDefault` 与同文件 `TestProxyHandlerV2SessionListTwoInstancesOwnWorktrees`，实际结果见[after-targeted.log](../../../../.task-issue159-session/after-targeted.log)（2026-11-15）。这里验证的是默认列表目录视角，不是强制安全隔离。 |
| B5 当前项目既有历史 session 可见并**完整切换** | **Not verified** | [device-verification.json](../../../../.task-issue159-session/device-verification.json)只证明会话计数与目录归属，不含逐条历史 session 的打开、往返切换和回复证据；[T06-PROCESS §9.5](../T06-PROCESS.md)也明确保留该缺口（2026-11-15）。不得由 B4 的列表计数推定完整切换通过。 |

### C. 防误操作与 hidden-report

| 项 | 结论 | 证据锚点（文件 + 测试/commit + 日期） |
|---|---|---|
| C1 外部项目入口不显示或不可误点，当前项目仍可用 | **Pass（最终沙盒及用户确认的主界面范围）** | fix2 沙盒置灰=1、当前行可见、`hidden-report=ok`；最终双 iframe 的 `ui.rowOwn.*`、`ui.rowNotInert.*`、`ui.addProjectDisabled.*` 均 Pass（[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)，2026-11-14，`75695f9`）。用户确认真机防误点生效见[T06-PROCESS §1](../T06-PROCESS.md)；该确认不外推至下列移动端 dropdown 或负向场景。 |
| C2 空 store、旧 store、含外部项目 store 三种初始状态分别在真实 iframe 覆盖 | **Not verified（真实 iframe 三态逐轮）；Node 契约 Pass** | [proxy_test.go](../../../../internal/instance/opencode_web/proxy_test.go#L385) `TestInjectStoreNormalizationCurrentWorktreeOnly` 覆盖 store 归一化，最终包测试结果见[T06-PROCESS §9.3](../T06-PROCESS.md)（2026-11-14，`75695f9`）。现有最终 iframe JSON 没有把三种初始 store 各自作为独立轮次记录，故不以 Node 结果替代真实 iframe 三态验收。 |
| C3 首页 `add-project` 不可误点 | **Pass** | fix2 复验为唯一置灰节点且恰为该入口（[fix2 CDP 摘要](../../../../.task-issue159-t06/tester-recheck/cdp5-out.json)，`1347e4f`，2026-11-13）；最终 A/B 的 `ui.addProjectDisabled.*` 均为 `none/0.45`（[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)，`75695f9`，2026-11-14）。 |
| C4 dropdown 动态弹出层的 `add-project` 不可误点；打开后没有未处理外部项目入口 | **Not verified（真实打开/点击）；Node 契约 Pass** | [proxy_test.go](../../../../internal/instance/opencode_web/proxy_test.go#L2280) `TestInjectV2DomCoverageAndVerdicts` 覆盖动态 DOM 规则（2026-11-14 包测试，`75695f9`）；但最终双 iframe 的首页摘要为 `add/no-dd`，没有真实展开 dropdown 的证据（[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)）。[T06-PROCESS §9.5](../T06-PROCESS.md)继续保留真实点击缺口。 |
| C5 移动端 dropdown 真实点击 | **Not verified** | 该项只能在真机对应形态补验；[README §7](../README.md#7-当前状态与剩余验证)与[T06-PROCESS §9.5、§10.3](../T06-PROCESS.md)均列为剩余门禁（截至 2026-11-15）。不以桌面 DOM、Node 模拟或主界面确认替代。 |
| C6 成功场景 `hidden-report=ok`，无红色异常横幅 | **Pass** | fix2 复验 `hidden-report=ok`（`1347e4f`，2026-11-13，[验收草稿](../../../../.task-issue159-t06/acceptance-draft.md)）；最终 A/B 的 `ui.hiddenReport.fixture-a/b` 均为 `ok`（[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)，`75695f9`，2026-11-14）。版本未验证横幅是 T07 前的预期，不等于 hidden-report 假绿。 |
| C7 缺锚点负向场景出现持久警告，不得假绿 | **Not verified（真实 iframe 负向）；Node 行为测试 Pass** | [proxy_test.go](../../../../internal/instance/opencode_web/proxy_test.go#L1329) `TestInjectHideReportRequiresVerifiableProjectAnchors` 以 Node 执行真实注入脚本并覆盖零项目锚点非 `ok`；最终包测试记录见[T06-PROCESS §9.3](../T06-PROCESS.md)（2026-11-14，`75695f9`）。没有在真实 v2.2.7 iframe 或真机中完成同负向场景，故本行不记 Pass。 |
| C8 负向 fixture/诊断只存在于沙盒，不进入产品提交 | **Pass** | [T06-PROCESS §5、§8、§9](../T06-PROCESS.md)记录诊断钩子为 sandbox only、未提交，自动测试和真实验证均使用独立环境；最终产品绑定为 `b3b1899` + `75695f9`（2026-11-14）。本文只归档脱敏结论，不带回诊断代码或原始输出。 |

### D. 多实例隔离

| 项 | 结论 | 证据锚点（文件 + 测试/commit + 日期） |
|---|---|---|
| D1 两个同源实例依次/并列加载，server/project store 不互相覆盖 | **Pass（Chrome 沙盒双 iframe）** | [最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)的 `ls.serverStoreIsolated.*`、`ls.writeReadIsolation.*`、`ls.noBareProbe` 均 Pass；`bc.crossBlocked.A-to-B/B-to-A` 均无跨实例投递，并有同频道阳性对照（2026-11-14，`75695f9`）。行为契约为[proxy_test.go](../../../../internal/instance/opencode_web/proxy_test.go#L2916) `TestInjectInstanceBroadcastChannelIsolated` 与同文件 `TestInjectInstanceStateKeysIsolatedAcrossInstances`。 |
| D2 切换实例后各自呈现自己的 worktree，不出现 last-writer-wins | **Pass（Chrome 沙盒双 iframe）** | 同一[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)的 `ui.rowOwn.fixture-a/b` 分别只含 fixture-a/fixture-b，`ls.writeReadIsolation.*` 均为 own=1、peer=0；A 的创建目录也属于 fixture-a（2026-11-14）。B 的创建 200 只作[B 独立顶层分项](../../../../.task-issue159-fix/final/verification-b-create.json)引用，不用于粉饰 B3 的同轮整体结果。 |
| D3 双 iframe 成功态的 `hidden-report` 各自为 `ok` | **Pass（成功态分项）** | [最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)的 `ui.hiddenReport.fixture-a/b` 分别为 `ok`（2026-11-14，`75695f9`）。本行只证明两个成功态各自上报，不证明警告负向不串扰。 |
| D4 主动使一个实例出现警告时，`hidden-report` 只影响当前活动实例且不串扰另一实例 | **Not verified（警告串扰负向）** | 现有[最终双 iframe 证据](../../../../.task-issue159-fix/final/verification-iframe-final.json)只有双方成功态 `ok`，没有“一侧制造持久警告、另一侧保持不变”的直接记录；BroadcastChannel 隔离证据不能替代该 UI 负向场景（2026-11-14）。 |
| D5 真机双实例 store/BroadcastChannel/hidden-report 隔离 | **Not verified** | [T06-PROCESS §9.5](../T06-PROCESS.md)明确最终修复轮未做真机 WebKit/Safari 复测；[README §7](../README.md#7-当前状态与剩余验证)仍列剩余真机门禁（截至 2026-11-15）。B4 的真机会话列表目录隔离是通过的独立分项，不能改写成 D5 全部通过。 |

### 版本回归补充

| 项 | 结论 | 证据锚点 |
|---|---|---|
| v1.18.x 真机关键回归 | **Not verified** | 本机没有 v1.18.16 二进制；按[README §5.2、§7](../README.md)及[T06-PROCESS §4、§9.5](../T06-PROCESS.md)的口径记录为 **“v1 未做真实浏览器复测”**。既有自动兼容路径不等于真实 v1 浏览器通过，也不据此宣称 v1 无回归。 |

## 4. 事件与用户裁定落档

### 4.1 token 两次进入会话输出：用户裁定**不轮换**

- **事实保留**：测试轮曾两次把认证材料带入会话输出：一次为 CDP 原始 dump 中的完整 Bearer 值，一次为凭据头文件预览中的 22 字符前缀片段。daemon stdout 按当时产品设计会输出 Remote access token，是相关暴露来源。本文不保存任何 token 值或片段，也不复制原始输出。
- **处置事实**：相关临时文件已 `shred`；token 全值及片段未进入提交或证据文件。`auth.json` 开工前后基线一致：mtime **2026-11-09 17:11:33**、长度 **54 字节**、SHA-256 前缀 **`880c61733153428d`**。
- **用户裁定**：**不轮换 token**。本文只落档该裁定，不执行也不建议以文档动作替代后续安全判断。
- 原始事故记录见[T06-PROCESS §3.1](../T06-PROCESS.md)，提交口径旁证见[TASKS.md T04 复验轮](../TASKS.md)。

### 4.2 沙盒污染真实 opencode 全局库：用户裁定**不清理，条目留存**

- **事实保留**：早期沙盒 opencode 子进程未隔离 XDG，全局存储与真实环境共享，`canonical="/"` 等项目条目被写入真实 opencode 全局库。后续使用沙盒 wrapper 隔离 XDG 只阻止继续污染，不回抹既有事实。
- **用户裁定**：**不清理真实全局库；`canonical="/"` 等污染条目留存。** 不删除、不改写、不把留存描述成隔离验证通过。
- 原始污染与隔离归因见[T06-PROCESS §2 阶段3附带发现、§3.3](../T06-PROCESS.md)。

### 4.3 验收口径及 §6 待决项闭合

- **用户裁定**：验收按实际证据如实记录，Pass、Fail→已修复、Not verified 分开；不追认、不用中间态通过覆盖历史失败、不把 Not verified 写成通过。
- 由此，[T06-PROCESS §6](../T06-PROCESS.md)原“待用户决定”的状态在本终版口径下闭合：B 组返工已按 §8 的用户授权执行并由 §9–§10 记录；token 不轮换；污染条目不清理；验收按本文分项判定。**§6 原文及看板同步由主线程另行处理，本文不改写那些文件。**
- §3 的 DSH 进程中断与用户重启恢复仍是过程事故事实；它不构成本文任何功能项的 Pass 证据，也不新增裁定。

## 5. 资源与认证收尾

以下为**主线程截至 2026-12-16 的复核结论**，本文按任务输入落档；本次文档编写未重启 daemon/浏览器、未运行测试、未重新读取认证内容。

| 项目 | 收尾状态 |
|---|---|
| 临时目录 | `/tmp/mw-t06`、`/tmp/mw-issue159-fix`、`/tmp/mw-issue159-session` 均已删除。被删除目录只作为清理对象记录，不作为现仍存在的证据路径引用。 |
| 进程与端口 | 沙盒实例、daemon 和浏览器均已停止；**47111 端口无监听**。 |
| 沙盒 worktree / 构建物 | 独立测试/宿主 worktree 已注销，临时二进制、profile 和日志按各轮收尾记录清理；过程依据见[T06-PROCESS §9.6](../T06-PROCESS.md)及主线程后续复核。 |
| 认证基线 | `auth.json` mtime **2026-11-09 17:11:33**、长度 **54 字节**、SHA-256 前缀 **`880c61733153428d`**，开工前、各轮结束后及 2026-12-16 复核均一致。 |
| token 操作 | 未设置、清除、生成或轮换；最终用户裁定为不轮换，见 §4.1。 |

## 6. 已知边界与登记项

本节只承接[T06-PROCESS §4](../T06-PROCESS.md)、§9.5 及[README 非目标](../README.md#6-文件边界非目标与回退)的既有登记，不新造产品问题。

| 级别/性质 | 登记项 | 本记录中的处置口径 |
|---|---|---|
| P1 历史边界 | 初版上游被 SIGSTOP 挂起后 54s 未转 Unhealthy；代理对挂起上游的超时语义未覆盖 | 最终 `b3b1899`/`75695f9` 沙盒已证明该次修复轮的 Unhealthy + Stop 分项，但保留初版现象，不宣称所有挂起与超时路径均已验证；不阻塞 A5 已证明的“可停止”判定。 |
| P2 | CSS `url()` 字体 bare 404，包括 `/_assets/*.woff2` 与 `/assets/Inter.ttf` 类别 | import map 按规范不覆盖 CSS `url()`；fix5 后仍有残留，未修，不宣称全量资产零 404。 |
| P2 | CLI `mw start` 的 flag 后置被忽略 | 登记未修；验收准备使用已验证的前置形式，不借本文改产品行为。 |
| P2 | `/api/worktree/refresh` GET 404（SDK 声明为 POST） | 沿用 §4 登记，未在本 issue 顺手修复。 |
| 后续/产品边界 | opencode 子进程 XDG 产品级隔离登记 | 本轮只以沙盒 wrapper 防继续污染；共享 OpenCode 数据以读取历史 session 是既定产品语义，不擅自把生产共享改为硬隔离。既有真实库污染按 §4.2 留存。 |
| 后续 | 静态 CSS 宿主选择器仅有字符串断言保护 | 沿用 T04-fix2 评审登记；字符串断言不等于语义级防回归。 |
| 后续 | `history.replaceState` 剥前缀的地址栏显示与硬刷新边界 | fix4/fix5 已登记，未因 session 主流程可走通而视为解决。 |
| 后续 | 上游自带 import map 时静默跳过 | 沿用 §4 评审建议登记，未新增日志或扩大修复范围。 |
| 后续/测试盲区 | T03 既有两测试立即 `process.exit(0)` 未覆盖 L2/L3；MutationObserver mock 为 no-op | 保留既有自动测试盲区，不用这些测试替代真实动态 DOM/iframe 证据。 |
| 未验证 | v1.18.x 未做真实浏览器复测 | 本机无 v1.18.16 二进制；保持 Not verified。 |
| 非目标 | PWA/service worker、主题和窗口外观跨实例串扰 | 按[README.md](../README.md)与[TASKS.md](../TASKS.md)的非目标保留；沙盒出现的 service worker 404 不转成本 issue 新修复项。 |

另：[T06-PROCESS §4](../T06-PROCESS.md)当时的 P0 WebKit 会话创建 TypeError 已在 §9 归因并修复，且有 §10 用户核心功能确认；本节不把该历史已修复项继续列为开放 P0，但 B3 的同轮双 iframe 创建整体仍未闭合。

## 7. 结论

**T06 状态 = “核心功能用户确认通过 + 沙盒证据齐备；真机未覆盖项如实列 Not verified，处置待用户裁定”。**

其中“沙盒证据齐备”指已执行核心场景的失败、修复与最终分项证据链齐备，**不表示 A–D 每个子项均 Pass**。本文不替用户宣布 T06 整体通过，不开放 T07/T08，也不把任何 Not verified 默认放行。

> **用户裁定（2026-12-16）：T06 整体通过**，真机未覆盖项保留为 Not verified 边界并登记于 §6，T07（精确 2.2.7 白名单）解锁。本裁定不改变上表任何分项判定，也不把 Not verified 追认为通过。

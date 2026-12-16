# T06b 验收记录：opencode v2.4.4 沙盒与真机用户裁定

> 归档日期：2026-12-16  
> 沙盒自动验收：**A–D 已执行，未发现产品缺陷，无修复轮**  
> 真机复验：**2026-12-16 用户以 WebKit 浏览器人工核验，整体确认通过**  
> T06b 整体门禁：**用户裁定通过，T07 解锁**  
> 上游问题：[myworktree#159](https://github.com/linletian/myworktree/issues/159)  
> 门禁定义：[TASKS.md T06b](../TASKS.md#t06bv244-最新版适配真实-iframe-沙盒验收)

## 1. 验收绑定与判定口径

### 1.1 代码、上游与沙盒绑定

| 项目 | 本轮绑定 |
|---|---|
| 产品代码 | 独立 worktree `/tmp/mw-t06b/src`，commit **`44908d4`**；其产品代码与 T06 最终绑定 **`75695f9`** 一致，两 commit 差异仅 docs。 |
| 测试二进制 | 独立二进制 `/tmp/mw-t06b/bin/mw`；不是主工作区中的 T07 半成品。 |
| 实际上游 | **opencode v2.4.4**；wrapper 强制 XDG 隔离到 `/tmp/mw-t06b/xdg/*`，并由 `/proc/<pid>/environ` 实证隔离生效。 |
| 沙盒宿主与 fixture | 独立 clone `/tmp/mw-t06b/host`；daemon 自管 worktree `t06b-fixture-a/b`。`canonical == worktree` 的宿主绑定避免重演 T06 §3 的 git commondir 归因问题。 |
| daemon / 浏览器入口 | 首轮 `127.0.0.1:47211` 已废；现役为 **`203.0.113.10:47111`**（RFC 5737 脱敏占位）。Portal 关闭，`-open=false`。本文不保存完整浏览器 URL。 |
| 认证基线 | `auth.json` mtime **2026-11-09 17:11:33**、长度 **54 字节**、SHA-256 前缀 **`880c61733153428d`**，全程一致；不读取或复制其内容。 |

本记录只绑定上述 **v2.4.4 + `44908d4`** 沙盒，不回填或替代 [T06 v2.2.7 终版记录](acceptance-v2.2.7.md)。T06 的 `75695f9` 绑定仍有效。T07 白名单口径已由用户裁定为 **2.4.4 + 2.2.7 两个独立点、各自绑定各自验收 commit**；T06b 整体已由用户裁定通过并解锁 T07，但这不表示 T07 代码已完成。

### 1.2 判定口径与证据索引

- **Pass**：仅表示该行所述沙盒环境、拓扑和分项有直接证据，不外推到真机、其他浏览器、其他宽度或其他上游版本。
- **Not verified**：本轮没有足够直接证据，或只有历史/Node 契约旁证；不等于通过，也不被“沙盒 A–D 无产品缺陷”自动放行。
- 主线程已核实的环境、健康与故障注入事实作为本记录输入；`out-*.json` 提供可定位的浏览器检查输出。若某探针没有独立 JSON，本文明确写出，不把相关 `out` 文件伪装成该字段的直接证据。
- ignored 原始证据只以相对路径引用；正文不复制完整 URL、认证材料、真实主机名、本机账户名或私网/VPN 地址。真实 Tailscale 地址统一替换为 `203.0.113.10`，主机名统一写作 `<user-host>`。

原始复现脚本位于 `../../../../.task-issue159-t06b/cdp/*.mjs`，截图位于 `../../../../.task-issue159-t06b/shots/*.png`。下文链接均以本文件所在目录为基准。

## 2. A–D 沙盒自动验收分项

### A. 启动、版本、代理与健康

| 项 | 结论 | 证据锚点与边界 |
|---|---|---|
| A1 实例进入 Running；`kind_blob` 写入 host/port/url_path/version=2.4.4 | **Pass（沙盒）** | 主线程复核实例状态与 Blob；[首页检查](../../../../.task-issue159-t06b/cdp/out-a.json#L50-L107)记录 iframe 已挂载、实例私有 server 键及 `plugin.updater.seen.version=2.4.4`。 |
| A2 首页实际渲染；import map 将 `/_assets/` 映射到代理前缀；0 console error、无 ErrorBoundary | **Pass（沙盒首页）** | [out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L70-L107)的 import map、`bodyErr=false`、`events.console=[]`；代理 HTML/JS/CSS 与 `/api/info` 响应见[网络记录](../../../../.task-issue159-t06b/cdp/out-a.json#L320-L360)。Log 中的 SVG/404 分类见 §3，不计作 Runtime console error。 |
| A3 `/api/info=200 JSON`；`/global/health=200 text/html` 仅作 SPA 兜底负向探针，未判健康 | **Pass（沙盒探针）** | `/api/info` 的 200 JSON 见[out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L878-L882)；`/global/health` 的 status/content-type 与“不判健康”来自主线程独立探针复核，本轮未另存该响应的独立 JSON。 |
| A4 SIGSTOP 上游后 ≤30s 转 Unhealthy；Stop 返回 ok、进程消失，另一实例不受影响 | **Pass（本轮沙盒故障注入）** | 主线程故障注入复核（2026-12-16）；运行基线见[out-a](../../../../.task-issue159-t06b/cdp/out-a.json)。本轮没有独立 SIGSTOP JSON。T06 登记的“SIGSTOP 54s 未转 Unhealthy” P1 在本轮代码态未复现，保留为历史观察，不改写 T06，也不外推所有挂起/超时路径。 |
| A5 T07 前版本横幅仍如实提示未验证 | **Pass（沙盒）** | [out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L80-L96)保留 `version too new…(1.18…` 横幅；这是 T07 前预期，不是 hidden-report 失败。 |

### B. 当前 worktree 与目录契约

| 项 | 结论 | 证据锚点与边界 |
|---|---|---|
| B1 `/api/location` 返回裸 `Location.Info` 形状，目录与项目身份正确 | **Pass（沙盒）** | 主线程复核实际响应顶层为 `{directory, project:{id,directory,canonical}}`，无响应包裹；`directory=…/t06b-fixture-a`，`canonical=/tmp/mw-t06b/host`。[out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L98-L105)的 proof/normMark 与[请求记录](../../../../.task-issue159-t06b/cdp/out-a.json#L961-L965)提供同轮定位；真实 project ID 不复制到正文。 |
| B2 当前项目在导航可见，`/new-session` 绑定当前项目与 worktree | **Pass（沙盒）** | [out-b](../../../../.task-issue159-t06b/cdp/out-b.json#L20-L48)记录进入 `/new-session` 且无 ErrorBoundary；[out-c](../../../../.task-issue159-t06b/cdp/out-c.json#L49-L77)显示 `prompt-project=t06b-fixture-a`、`prompt-worktree=worktree/t06b-fixture-a`。 |
| B3 新建 session 的 POST body 目录属于当前 worktree；创建、prompt 均为 200，session 页正常渲染 | **Pass（沙盒 HTTP 与渲染分项）** | **决定性证据**：[out-d](../../../../.task-issue159-t06b/cdp/out-d.json#L23-L61)记录 `POST /api/session` body 的 `location.directory=…/t06b-fixture-a`，session 与 prompt 均 200；同文件记录进入 session 路由且无 ErrorBoundary。此项不把 HTTP 200 外推为真机人工确认完整回复质量。 |
| B4 目录无关 `GET /api/session` 默认按实例目录过滤，未串到另一实例 | **Pass（沙盒）** | 主线程复核 B 实例默认列表为 0 行，未混入 A 的会话；[out-d](../../../../.task-issue159-t06b/cdp/out-d.json#L38-L61)记录 A 创建后的列表/创建/prompt 请求序列，作为 A 侧对照。该语义是默认目录视角，不是硬安全隔离。 |
| B5 既有历史 session 可见并实际往返切换 | **Not verified** | 本轮输出只有新建与当前 session 流程（[out-d](../../../../.task-issue159-t06b/cdp/out-d.json)），未显式复验历史 session 打开、往返切换与继续回复；不得由列表过滤推定通过。 |
| B6 `location[directory]` / header / plain `directory` 优先级矩阵，以及显式外部目录不覆盖与越界观察 | **Not verified（v2.4.4 真实浏览器完整矩阵）** | [out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L1022-L1067)含代表性 location 请求，但 11 份输出没有完整三源优先级及显式外部目录矩阵；本轮不以静态差异或旧版契约补写 Pass。 |

### C. 防误操作与 hidden-report

| 项 | 结论 | 证据锚点与边界 |
|---|---|---|
| C1 当前项目仍可用，首页 `home-add-project` 被既有规则禁用 | **Pass（沙盒）** | [out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L70-L79)为 `aria-disabled`；[out-g](../../../../.task-issue159-t06b/cdp/out-g.json#L33-L42)再次记录 `home-add-project.dis=true`，同时 `home-project-new-session` 可用。 |
| C2 1100px 视口的新增 `home-project-scope` 真实挂载；展开后仅当前项目，内部 add-project-row 禁用，无外部项目名 | **Pass（沙盒 1100px 形态）** | [out-h2](../../../../.task-issue159-t06b/cdp/out-h2.json)记录 scope=enabled；[out-i](../../../../.task-issue159-t06b/cdp/out-i.json)记录“所有项目”展开后只有 `t06b-fixture-a`，`home-add-project-row.dis=true`，`externalNamesVisible=[]`。同轮截图为[shot-h2](../../../../.task-issue159-t06b/shots/shot-h2.png)与[shot-i](../../../../.task-issue159-t06b/shots/shot-i.png)。 |
| C3 consolidated + vertical、其他宽度及移动端 scope 入口 | **Not verified** | [out-g](../../../../.task-issue159-t06b/cdp/out-g.json#L44-L49)与[out-h](../../../../.task-issue159-t06b/cdp/out-h.json)只证明 **900px 为 mobile-tabs 布局且无 scope 入口**；未测更多宽度，也不把 1100px 结果外推到 consolidated + vertical。 |
| C4 A/B 成功场景 `hidden-report=ok`，detail 含 `/api/location` proof 与真实 project ID | **Pass（沙盒成功态）** | A 见[out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L62-L67)；B 单独加载见[out-j2](../../../../.task-issue159-t06b/cdp/out-j2.json#L15-L19)。正文不复制完整 project ID 或 detail。版本未验证横幅不等于 hidden-report 假绿。 |
| C5 双标签页状态竞争导致某 iframe 未完成不变量验证时，上报 `structure-changed` 而非 `ok` | **Pass（本轮 fail-closed 实证）** | [out-f](../../../../.task-issue159-t06b/cdp/out-f.json#L19-L49)记录该 iframe 为 `structure-changed`，另一轮 A 保持 `ok`；这是真实的非 ok 结果，不作为产品功能失败，也不改写成假绿通过。 |
| C6 真实 iframe 缺锚点负向场景出现持久警告 | **Not verified** | 本轮未复做真实缺锚点场景；[out-f](../../../../.task-issue159-t06b/cdp/out-f.json)是状态竞争下不变量未完成，不是缺锚点注入。既有 Node 行为测试仍覆盖该代码路径，边界同 [T06 C7](acceptance-v2.2.7.md)，不能替代 v2.4.4 真实负向。 |
| C7 空 store、旧 store、含外部项目 store 三种初始状态分别进行 v2.4.4 真实 iframe 验收 | **Not verified（三态逐轮）** | [out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L84-L105)记录本轮最终 store/proof 状态，但 11 份输出未把三种初始 store 各自作为独立真实 iframe 轮次落档；不以既有 Node 契约补写通过。 |
| C8 负向 fixture/诊断只留在沙盒，不进入产品代码或提交 | **Pass（文档复核范围）** | 独立沙盒与脚本边界见 §1；本任务无产品修复轮。本记录只新增脱敏文档并引用 ignored 证据，不带回诊断代码或原始敏感日志。 |

### D. 多实例隔离

| 项 | 结论 | 证据锚点与边界 |
|---|---|---|
| D1 双实例 per-instance server 键各含自己的 displayName，project/server 状态不互相覆盖 | **Pass（沙盒，主线程复核）** | 主线程复核 `opencode.global.dat:server/<实例id>` 双实例各自身份；[out-e](../../../../.task-issue159-t06b/cdp/out-e.json#L12-L38)记录实例 ID 后缀键形、A 的 displayName 和当前视图归属。[out-j2](../../../../.task-issue159-t06b/cdp/out-j2.json)只用于 B 的页面归属，不用其 first-match `serverKey/serverName` 摘要扩证全部键值。 |
| D2 B 单独加载只呈现 fixture-b | **Pass（沙盒）** | [out-j2](../../../../.task-issue159-t06b/cdp/out-j2.json#L15-L19)明确 `textHasB=true`、`textHasA=false`，且 B 的 hidden-report 为 ok；同轮截图为[shot-j2](../../../../.task-issue159-t06b/shots/shot-j2.png)。先前无 iframe 的尝试保留在[out-j](../../../../.task-issue159-t06b/cdp/out-j.json)，不当作通过证据。 |
| D3 顺序切换后各自呈现自己的 worktree，无 last-writer-wins | **Pass（沙盒）** | [out-e](../../../../.task-issue159-t06b/cdp/out-e.json)记录 A→B→A 操作序列及回切 A 后 `textHasA=true/textHasB=false`；其中 B 激活尝试 `act2.ok=false`，故 B 的独立呈现由 D2 的[out-j2](../../../../.task-issue159-t06b/cdp/out-j2.json)补足，不把 out-e 单独描述成双实例全路径成功。 |
| D4 v2.4.4 新增 `tabs.info` / `tabs.recent` 等键按实例 ID 收敛 | **Pass（沙盒键级检查）** | 主线程复核双实例键值收敛；[out-e](../../../../.task-issue159-t06b/cdp/out-e.json#L18-L36)列出 `opencode.window.browser.dat:tabs.info/<实例id>`、`tabs.recent/<实例id>` 与 `tabs/<实例id>`，不是共享裸键。 |
| D5 server BroadcastChannel 在 v2.4.4 浏览器中按实例命名并有同频道阳性对照 | **Not verified（本轮浏览器重跑）** | 本轮未在 v2.4.4 浏览器重跑 BroadcastChannel；[T06 D1](acceptance-v2.2.7.md)的 e2e 与同页双 iframe 对照仍覆盖该未变代码路径，但只是历史旁证，不倒填本轮 Pass。 |
| D6 主动使一个实例出现持久警告时，另一实例的 hidden-report 保持不变 | **Not verified（专门负向）** | [out-f](../../../../.task-issue159-t06b/cdp/out-f.json)可证明竞争场景的 fail-closed 与 A/B 各自上报，但本轮没有“主动制造一侧警告并观察另一侧不变”的专门用例；不以成功态或 store 隔离替代。 |

## 3. 资产与既有边界

| 类别 | 本轮观察与处置 |
|---|---|
| CSS `url()` 字体 | bare 404 ×2：`/_assets/OpenMono-….woff2`、`/assets/Inter.ttf`。与 T06 已登记 P2 同类；import map 规范不覆盖 CSS `url()`，本任务未修，也不宣称全量资产零 404。证据：[out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L153-L173)。 |
| favicon | `/favicon.ico` 404，沿用 T06 P2 已登记类别，不新增修复轮。证据同[out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L153-L158)。 |
| 上游 SVG | headless 下上游自身 SVG path 渲染告警 ×2，属上游内部渲染，不是注入面失败；与 Runtime `console=[]` 分开记录。证据：[out-a](../../../../.task-issue159-t06b/cdp/out-a.json#L109-L151)。 |
| T06 P1 历史观察 | SIGSTOP 54s 未转 Unhealthy 在 T06 原样保留；本轮 ≤30s 转 Unhealthy 不改写历史，也不证明所有代理超时/挂起拓扑。 |
| CLI 既有边界 | `mw start` flag 后置忽略缺陷未修；§4 事故是其连带表现，不借 T06b 扩面修复。 |

## 4. 过程事故：复验 CLI 语法时误启 daemon

- 主线程复验 CLI 语法时执行 `mw start --help`，因没有 help 且 flag 后置被忽略而误启 daemon；运行约 **60s** 后停止。这是既有 CLI 缺陷的连带表现，不是本轮验收通过证据。
- 误启进程存活期间在本 repo 的共享配置命名空间写入 `server.json`（随机端口 **45819** 的死注册）与空 `state.json`；后续正式沙盒 daemon 启动已重写该注册。`auth.json` 基线未变。
- 两个既有生产 `mw` 进程均非本任务所有，未触碰。误启进程使用 `-open` 默认 true，**无法排除曾向已运行的 Firefox 发起开页请求**；检查时未发现新窗口进程。
- daemon 日志含产品设计的 token 行；文件权限为 **600**，全程未整读、未外传。本记录不保存 token 或其片段，也不执行设置、清除、生成或轮换。

## 5. 认证与资源收尾状态

| 项目 | 当前状态 |
|---|---|
| 认证 | 开工前后 `auth.json` 的 mtime、长度、SHA-256 前缀一致；未读取内容，未执行任何 token 变更。 |
| 现行沙盒 | 记录时现役 daemon 为 `203.0.113.10:47111`；首轮 `127.0.0.1:47211` 已废。 |
| 进程/端口与临时资产清理 | **由主线程在 T07 提交后执行**；本文不写成已停止、端口已释放或临时目录已删除。 |
| 本次 docs 写入 | 未启动进程或浏览器，未运行硬件操作，未修改产品代码，未执行 Git add/commit/push。 |

## 6. 真机复验与用户裁定

| 项目 | 状态 | 实际记录 |
|---|---|---|
| 真机人工核验 | **Pass（用户整体确认）** | **2026-12-16**，用户在真机使用 **WebKit 浏览器**人工核验后答复：“看过了，可以，继续”。核心场景包括进入实例、防误点、版本横幅符合预期与实例隔离；具体分项以用户整体确认为准，不逐项虚构。 |
| 真机证据粒度 | **人工整体确认，非逐项自动化证据** | 未逐项截图留档；本条不把 §2 的 Not verified 拆项追认为自动化 Pass，相关边界继续保留。 |
| 沙盒进程、端口、profile、日志、二进制、worktree 清理 | **待主线程在 T07 提交后执行** | 清理结果由主线程后续复核，本记录不预先写成已清理。 |
| T06b 整体门禁 | **用户裁定通过（2026-12-16）** | T07 解锁；所有 Not verified 作为已知边界保留，不等于逐项自动化证据已经补齐。 |
| T07 双点白名单实施 | **已解锁，待实施** | 用户裁定口径为 2.4.4 + 2.2.7 双点、各自绑定各自验收；本记录不实施版本代码修改。 |

## 7. 当前结论

**T06b 沙盒自动验收 A–D 已完成；在 §1 绑定范围内未发现产品缺陷，无修复轮。** 上表 Pass 只覆盖明确列出的沙盒分项；历史 session 切换、完整目录矩阵、真实缺锚点、store 三态逐轮、v2.4.4 BroadcastChannel 浏览器重跑及专门警告不串扰等仍为 **Not verified**，不因真机人工整体确认而改写成逐项自动化通过。

**用户裁定（2026-12-16）：T06b 整体通过，T07 解锁。** 白名单口径为 **2.4.4 + 2.2.7 双点，各自绑定各自验收**；沙盒资源清理由主线程在 **T07 提交后**执行。本记录不改变 T06 v2.2.7 的既有绑定与历史判定；Not verified 边界保留，不追认。

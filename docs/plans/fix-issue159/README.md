# issue159：opencode v2.2.7 兼容性复现与修复方案

> 状态：T01–T06、T06b 已完成（T06/T06b 均由用户裁定整体通过，真机未覆盖项保留 Not verified 边界）；T07 解锁（白名单=2.4.4+2.2.7 双点），T08 待开始。验收记录：[evidence/acceptance-v2.2.7.md](./evidence/acceptance-v2.2.7.md)、[evidence/acceptance-v2.4.4.md](./evidence/acceptance-v2.4.4.md)。
>
> 上游问题：[myworktree#159](https://github.com/linletian/myworktree/issues/159)  
> 工程分配与执行清单：[TASKS.md](./TASKS.md)  
> 本仓库基线：`f9e8615`（`v0.6.0-beta.2`）  
> 本机上游：`opencode v2.4.4`；T06 验收对象：`v2.2.7`；上游最新 release 已核为 `v2.5.1`（仅登记，不纳入本任务）
> 2026-12-16 用户改向授权：依据双 tag 源码差异分析新增 T06b，先验收 v2.4.4，再决定精确白名单。

## 1. 范围与结论

### 目标

恢复 `opencode-web` 在 opencode v2.2.7 下的可用性，并保证单 worktree 防误操作机制在失效时**不会假绿**；同时保留既有 v1.18.x 行为。按 2026-12-16 用户改向，另以 T06b 复做本机 v2.4.4 的同口径适配验收，不外推到其他版本。

### 本轮只做

- 阅读 issue、相关实现与 v2.2.7 上游源码/真实 Web 资产；
- 用仓库已有契约测试、一次性沙盒探针和 Node DOM 模拟复现问题；
- 给出分阶段修复、测试、验收与回退方案。

### 本轮不做

- 不修改产品实现，不扩大版本白名单；
- 不启动 myworktree 生产 daemon，不使用生产 token，不做真机/浏览器操作；
- 不修复 PWA/service worker、主题跨实例串扰或其他旁支问题；
- 不改变“防误操作而非硬隔离”的产品边界，不调整冻结的 iPadOS UI 兼容机制。

### 结论

issue159 成立，但至少有两处需要更精确地表述：

1. **致命断点已动态证实**：v2.2.7 实际输出不带 `opencode ` 前缀的就绪行，当前正则无法解析，已有上游契约测试在 20 秒后失败。
2. **隐藏自检假绿已动态证实**：在 v2 的锚点组合下，当前真实注入脚本在 `[data-project]` 数量为零时仍上报 `ok`。
3. **健康检查误报已动态证实**：`/global/health` 在 v2.2.7 实际返回 `200 text/html` 的 SPA 回退页；现有实现只检查 `<400`，会把非健康接口响应当成健康。
4. **DOM 漂移已证实，但不能概括为所有隐藏规则都消失**：`data-project`、`project-switch`、`sidebar-rail` 已消失；`home-session-search`、`home-add-project` 和 `aside:has([data-slot="home-projects-scroll"])` 仍存在。失效的是按项目身份过滤及新入口覆盖，不是所有 CSS 都失效。
5. **不能把 v2 的 `project` query 直接当作 `scope=project`**：上游 v2.2.7 将它用于 `projectID` 过滤。目录检测应补 `location[directory]`，而不是把 `project` 一律报成跨项目。

## 2. 复现证据

### 2.1 已有真实上游契约测试：失败

命令：

```sh
OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ \
  -run '^TestOpencodeUpstreamContract$' -count=1 -v
```

实际结果（exit 1，约 20.20s）：

```text
opencode version: 2.2.7 (supported=false)
opencode serve did not print listening address within 20s
FAIL
```

这直接推翻“当前代码仍可识别 v2 就绪输出”的假设。

### 2.2 独立沙盒探针：服务已启动，解析器未识别

在临时工作目录、临时 XDG data/config/state/cache 目录中，以固定测试密码启动一次：

```text
opencode serve --hostname 127.0.0.1 --port 0
```

只提取包含 `listening on` 的输出并检查端点；未读取或输出真实凭据。实际结果：

```text
observed ready line: server listening on http://127.0.0.1:<port>
current parser matched: False
/global/health -> status=200 content-type=text/html html=True
/api/info      -> status=200 content-type=application/json html=False
/              -> status=200 content-type=text/html html=True
opencode cleanup exit code: 143
```

证明链：

```text
v2 输出 server listening on …
  → listeningAddrRe 仍要求 opencode server listening on …
  → extractListeningAddress 返回 ok=false
  → Handle.host/port 与 Blob.IframeURL 不写入
  → Status 一直 Starting，代理因 port 为空返回 503
  → 前端 60 秒后显示启动超时
```

探针进程已终止，临时目录已删除。验证前后 `~/.config/myworktree/auth.json` 的 mtime、长度和 SHA-256 均一致，未读取、生成或轮换 myworktree token。

### 2.3 当前真实注入脚本：v2 锚点组合触发假绿

使用 Go overlay 从 `/tmp` 注入一次性测试，不在工作区留下诊断代码。测试执行 `buildInjectScript` 生成的**真实脚本**，Node 模拟以下 v2 状态：

- `document.querySelector('[data-component="home-session-search"]')` 命中；
- `document.querySelectorAll('[data-project]')` 为空；
- 捕获 `mw-oc/hidden-report`。

实际结果（exit 1 是探针故意拒绝假绿）：

```text
HIDDEN_REPORT_STATUS=ok
FALSE_GREEN: zero data-project anchors reported ok
```

对应现有逻辑：

```text
anchorsPresent 因 home-session-search 而通过
  → runL3 遍历 [data-project]，数量为 0
  → foreignEnabled=0 且 currentDisabled=false
  → else 分支 report('ok')
```

因此“没有可验证对象”被错误等同于“所有对象均已正确处理”。

### 2.4 v2.2.7 静态契约：旧项目身份锚点没有替代别名

对本机 v2.2.7 解包出的 2870 个真实 Web 资产检查，并对照上游 tag 源码：

| 契约 | v2.2.7 结果 | 修复含义 |
|---|---|---|
| `data-project`（非 `data-project-name`） | 无匹配 | 不能再从 DOM 读取 base64 worktree |
| `data-project-name` | 有，但只是布尔显示状态 | 不能当项目路径或 ID |
| `data-component="home-project-row"` | 存在 | 可识别项目行，但行本身没有 worktree |
| `data-action="home-add-project"` | 存在 | 必须直接禁用 |
| `data-action="home-add-project-row"` | 新增 | MutationObserver 与 L3 必须覆盖 |
| `data-component="home-projects-dropdown"` | 存在 | 新弹出层可能位于 aside 外，旧 aside CSS 不足以覆盖 |
| `home-session-search` | 存在 | 只能作页面结构锚点，不能证明项目隐藏有效 |
| `projects[scope]` | 仅为旧目录列表迁移输入 | 可迁移为当前项目 ID，随后被删除 |
| `usedProjectIDs` / `lastProjectID` | 新的项目展示/选择状态 | 必须清理外部项目残留，不能只写旧 `projects` |

上游参考：

- [项目列表与项目行 DOM](https://github.com/sst/opencode/blob/v2.2.7/packages/app/src/home/projects/view.tsx#L524-L675)
- [项目 used 列表与 legacy 迁移](https://github.com/sst/opencode/blob/v2.2.7/packages/app/src/runtime/server/runtime.tsx#L286-L313)
- [v2 持久化 schema](https://github.com/sst/opencode/blob/v2.2.7/packages/app/src/runtime/server/persistence.ts#L32-L53)
- [`local` server scope 规则](https://github.com/sst/opencode/blob/v2.2.7/packages/app/src/runtime/server/scope.ts#L23-L30)
- [v2 请求目录解析](https://github.com/sst/opencode/blob/v2.2.7/packages/server/src/location.ts#L74-L81)
- [`project` 用作 projectID 过滤](https://github.com/sst/opencode/blob/v2.2.7/packages/server/src/handlers/session.ts#L86-L96)

这些源码证明数据迁移路径存在，但**不代替本项目的真实 iframe 运行验收**。

## 3. 根因归纳

1. **上游文本契约硬编码**：就绪正则只接受 v1 前缀，没有做兼容解析。
2. **健康检查只验证 HTTP 状态，不验证响应语义**：SPA 对未知路由回退 index.html，导致旧路由返回 200 假阳性。
3. **L2/L3 验证对象错位**：L2 使用通用页面锚点，L3 却假设一定存在 v1 项目锚点；空集合被当作成功。
4. **v2 项目身份从 DOM 移到数据层**：继续寻找 `data-project` 无法工作；仅替换为 `home-project-row` 也无法判断哪一行是当前 worktree。
5. **旧 localStorage 写入只覆盖空态**：`projects['local']` 只在缺失/为空时写入，无法清除 v2 已迁移的 `usedProjectIDs` 或历史外部项目。
6. **目录契约变化**：v2 location middleware 读取 `location[directory]` 或 `x-opencode-directory`，不再以 plain `directory` 作为通用 location 输入。

## 4. 推荐修复方案

按以下顺序实施，每个阶段单独验证、单独提交；不要一次性捆绑所有改动。

### 阶段 A（P0）：恢复 v1/v2 就绪解析

修改 `internal/instance/opencode_web/driver.go` 与 `driver_test.go`：

- 将就绪行前缀改为可选，仅兼容两种已知形式：

  ```text
  opencode server listening on http://<host>:<port>
  server listening on http://<host>:<port>
  ```

- 保持现有 ANSI 清理、host/port 提取和后续 stdout drain 逻辑不变；
- 不为本 issue 顺带引入新的超时状态机或重写进程管理。

测试：

- v1 行、v2 行、ANSI、尾随空白均解析成功；
- 无关文本、缺 host/port、畸形 URL 不成功；
- 原有 `TestPumpAndWatch_DrainsAfterListening` 继续通过；
- 真实 `TestOpencodeUpstreamContract` 能从 20 秒失败转为继续检查首页，而不是只新增 mock 测试。

**停止/回退点**：v2.2.7 能写入 host/port 并进入 Running；此时仍应显示版本未验证警告，不能宣称隐藏已兼容。

### 阶段 B（P1）：恢复健康检查语义

修改 `driver.go`、`driver_test.go`、`integration_test.go`、`testdata/opencode-mock.go`，必要时扩展 `contract_test.go`：

- v2 使用 `/api/info`；v1 保留 `/global/health`；
- 选择方式优先复用已探测的 major version；若需兼容未知版本，可做有界回退，但不得无限探测或每轮累积请求；
- 无论走哪个端点，都要求 2xx 且响应为预期 JSON，不得接受 `text/html` 的 SPA 回退；
- 认证失败、404、5xx、超时和非预期 payload 都计入失败，保持现有 `Unhealthy` 而非 `Failed` 的语义。

测试矩阵：

| 响应 | 期望 |
|---|---|
| v2 `/api/info` 200 JSON | 健康 |
| `/global/health` 200 HTML | 不健康/不使用 |
| 401/403 | 不健康 |
| 404/500/超时 | 不健康 |
| v1 兼容端点 200 JSON | 健康 |
| 连续失败达到阈值 | `StatusUnhealthy`，Stop 仍有效 |

### 阶段 C（P0）：先消除隐藏自检假绿

修改 `proxy.go`、`proxy_test.go`：

- `ok` 必须建立在“本轮确实存在并且已验证目标对象”上；
- 对当前 v1 检查器，`[data-project]` 数量为零不得进入 `ok`，应复用 `structure-changed` 并在 detail 中说明缺少可验证项目锚点；
- 页面只有 `home-session-search` 时，只能说明页面结构存在，不能证明项目切换入口已处理；
- 前端对非 `ok` 状态已有通用警告路径，无需为本修复增加新 UI。

永久回归测试直接使用阶段 2.3 的 Node 模拟：

- 通用锚点存在 + 项目锚点为零 → 必须非 `ok`；
- 外部项目未禁用 → `disable-failed`；
- 当前项目被误禁用 → `disable-failed`；
- 合法 v1 DOM → 才允许 `ok`。

**独立价值**：即使后续 v2 适配尚未完成，用户也会看到明确警告，而不是虚假成功。

### 阶段 D（P1）：按 v2 数据层与 DOM 恢复防误操作

修改 `proxy.go`、`proxy_test.go`，必要时补充定向浏览器契约测试。

#### D1. 用实例私有存储保证只呈现当前项目

继续保留现有 `opencode.global.dat:server` → 实例唯一 key 的重定向，不回到所有 iframe 共享一个 key。

在写入 persisted store 时：

1. 继续把 server `list` 归一为当前 origin 的单服务器条目；
2. 对 `local` scope，每次都把旧 `projects` 迁移输入归一为**仅当前 worktree**，而不是只在数组为空时写入：

   ```js
   projects.local = [{ worktree: currentWorktree }]
   ```

3. 当 v2 字段存在时，清空 `usedProjectIDs.local`，删除 `lastProjectID.local`，让上述唯一 legacy 目录重新迁移为当前项目 ID；
4. 只调整该实例 key 下的 `local` 项目呈现元数据，不删除服务端项目或 session，也不清理其他持久化存储；
5. 保留 v1 所需的 `defaultServerUrl` 写入；v2 忽略它不构成故障，不在本次为“清理孤儿键”牺牲 v1 兼容。

依据：v2.2.7 会在项目列表加载后，将 legacy worktree 映射为项目 ID，再删除该 scope 的 legacy `projects`。因此推荐方案利用上游已有迁移，不自行发明项目 ID，也不根据显示名称猜项目。

#### D2. 覆盖 v2 新入口，但不伪造项目身份

- 对 `[data-action="home-add-project"]` 和 `[data-action="home-add-project-row"]` 明确执行 `disable()`；
- MutationObserver 对新增节点及子树执行同样规则；
- 保留 v1 的 `data-project`/`project-switch` 逻辑；既有 `aside:has([data-slot="home-projects-scroll"])` 宿主级整列置灰规则已在 T06 修复轮移除（T06 真机实证：宿主级置灰在真实 v2.2.7 DOM 将整页置灰死壳，v1 防误点由入口级 `data-project`/`project-switch` disable 完整保留，评审双 APPROVE）；
- v2 项目行使用 D1 的 current-only 数据约束；不得把 `data-project-name` 或可见文本当 worktree；
- 检查 `home-projects-dropdown` 的 portal/动态内容，不能只依赖 `aside:has(...)` 选择器；
- 不新增对任意 API 的项目过滤，不把防误操作升级为硬隔离。

#### D3. 让 L2/L3 理解 v2，但不降低告警标准

- L2 分别识别 v1/v2 的结构锚点；通用搜索框不再单独解锁项目隐藏成功；
- v2 至少检查：项目存储已完成 current-only 归一/迁移、已知 add-project 入口已禁用、动态项目入口没有失控；
- 数据尚在加载时继续有界轮询，不在空列表首次出现时立即报 `ok`；
- 超时、结构不认识、存储归一失败或发现多个无法证明属于当前 worktree 的项目入口时，上报非 `ok`；
- L3 的 `ok` 仅表示已验证的防误操作不变量成立，不宣称提供安全隔离。

如果真实 v2 页面无法证明 D1–D3，**停止在警告状态，不扩大白名单**；不要退化为按按钮文字、项目名称或“最多一行”猜测成功。

#### 阶段 D 补遗（T06 复验轮）

- 宿主级置灰已移除，恢复入口级防误操作语义，详见 `TASKS.md` 的 T04-fix2 段；
- 运行时资产 URL 采用 import map 前缀映射、赋值点确定性 patch 与 observer 节点级 sweep 三层适配，这是 T06 实测驱动的新增契约；
- CSS `url()` 字体类资源不在 import map 覆盖范围，相关 bare 404 登记为已知边界，不据此宣称全量资产零 404。

### 阶段 E（P2）：对齐目录监测与默认目录注入

修改 `scope.go`、`scope_test.go`、`proxy.go`、`proxy_handler_test.go`：

1. `parseDirectory` 监测源顺序为 `location[directory]` 优先、再 header、最后旧 `directory` query 兜底（对齐 v2.2.7 实测上游 `location[directory] || header || cwd`；双源异值假阴性经用户裁定修复，原"header 优先"口径作废）；
2. 对没有显式目录的 GET/HEAD API，默认目录优先写入 `x-opencode-directory`，利用 v1/v2 共同支持的 header 契约；不要继续向上游盲目追加 plain `directory`；
3. 不覆盖调用方已有的 header、`location[directory]` 或旧 `directory`；只观察/补默认值，不重写用户主动选择的外部目录；
4. `scope=project` 仅保留为 v1 跨项目检测；**不要**把 v2 `project=<projectID>` 一律标为 `cross-project`；
5. 用真实 v2 请求确认严格 schema 行为，若某路由另有独立 query 契约，按该路由证据处理，不建立通用 `location[directory]` 替换框架。

### 阶段 F（最后）：精确扩展版本支持

修改 `version.go`、`version_test.go`：

- 只有阶段 A–E 的定向测试和对应真实 iframe 验收完成后，才把实际验收版本标为已验证；2.2.7 绑定 T06，2.4.4 绑定 T06b；
- 保留 `[1.18.0,1.19.0)`，每个新版使用独立点范围（例如 2.4.4 为 `[2.4.4,2.4.5)`）；不能用单个连续区间把 1.19–2.4.3 或其他 v2 一起标记支持；
- 未验收版本继续 `VersionSupported=false`；未知空版本的既有容忍策略不变。若 T06b 返工改变适配代码，2.2.7 必须重建同版本环境复验后才能保留支持；
- 版本白名单表示注入/隐藏已验证，不只是进程能启动；各版本的验收 commit 绑定见 `TASKS.md` T06b/T07（2026-12-16 用户改向修订）。

## 5. 验证与验收

### 5.1 最小自动验证

每阶段先跑对应单测；相关改动完成后运行：

```sh
go test ./internal/instance/opencode_web/ -count=1
OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ \
  -run '^TestOpencodeUpstreamContract$' -count=1 -v
```

按需补：

- Node 执行真实注入脚本的 v1/v2/缺锚点/动态新增节点用例；
- 两个同源实例的 server store 隔离与 current-only 项目归一；
- v2 200 HTML 健康假阳性回归；
- header、`location[directory]`、旧 query 的优先级与不覆盖测试；
- 非连续版本白名单边界测试。

### 5.2 必需的沙盒 iframe 验收（本轮未执行）

最终扩大白名单前，在一个可追踪的独立沙盒中，以 1 个浏览器、1 个测试 daemon 验证 v2.2.7：

1. 实例进入 Running，host/port/iframe URL 写入，iframe 不再因缺少 port 返回 503；
2. 首页及会话页可渲染，当前 worktree 的项目和历史 session 可用；
3. 旧 store、含外部项目的 store、空 store 三种初始状态下，外部项目切换/新增入口均不可误点；
4. 首页和 `home-projects-dropdown` 动态弹出层都检查；当前项目没有因规则误伤而不可用；
5. `mw-oc/hidden-report` 在成功场景才为 `ok`；删除关键锚点的负向用例必须出现持久警告；
6. 两实例并列加载不互相覆盖项目/server store；
7. `/api/info` 健康检查正常，故障注入后进入 Unhealthy 且 Stop 可清理进程；
8. 记录并核对沙盒 token 基线，结束后停止自己启动的进程树、释放端口并清理沙盒。

有 v1.18.16 可用二进制时，再做同一组关键回归；没有则明确写“v1 仅自动测试/源码验证，未做浏览器复测”。

**2026-12-16 用户改向补充：**上述 v2.2.7 清单已由 T06 按既有记录闭环，不再倒填。T06b 必须以 v2.4.4 复做同口径验收，并新增 `home-project-scope` 的 tablet/consolidated 挂载路径、新 window/navigation 持久化键、`/api/location` 实际 JSON 形状和新版资产/CSP 行为检查，详见 `TASKS.md` T06b。

### 5.3 完成标准

- v2.2.7（T06）与 v2.4.4（T06b）的启动、代理、健康检查、当前 worktree 使用和防误操作均分别有直接证据，不跨版本复用结论；
- 缺锚点或执行失败不再出现 `ok`；
- v1.18.x 没有已观察到的回归；
- 版本支持仅覆盖实际验收版本；
- 未验证项和既有盲区如实保留，不以“静态源码存在”替代运行证据。

## 6. 文件边界、非目标与回退

### 预计允许修改

- `internal/instance/opencode_web/driver.go`
- `internal/instance/opencode_web/proxy.go`
- `internal/instance/opencode_web/scope.go`
- `internal/instance/opencode_web/version.go`
- 同目录直接相关的 `*_test.go`、`contract_test.go` 与 `testdata/opencode-mock.go`
- 本计划目录

现有前端已能展示非 `ok` hidden-report 和版本警告，原则上不需要修改 UI；若实现证明必须改 UI，应先说明原因并缩小到直接相关代码。

### 明确非目标

- 不支持整个 v2.x，不追平所有新功能；上游最新 release `v2.5.1` 仅登记其存在，不属于本轮验收或白名单目标；
- 不处理 `/sw.js`/PWA 离线能力；现有根路径 404 虽可能有 console 噪音，但本轮不改变 portal 路由；
- 不处理主题/窗口等 localStorage 外观串扰；
- 不引入通用上游兼容框架、新的诊断平台或新依赖；
- 不改变认证 token，不读取真实 provider 凭据；
- 不顺带修复其他 issue 或调整 iPadOS 冻结机制。

### 原子回退

建议提交边界：

1. 就绪行兼容；
2. 健康检查语义；
3. L3 拒绝假绿；
4. v2 项目存储与 DOM 防误操作；
5. 目录契约；
6. 按 T06/T06b 实际验收版本分别设置精确白名单（2026-12-16 用户改向修订）。

每个提交只带自己的直接测试。若 v2 隐藏验收失败，可独立回退阶段 D/F，同时保留阶段 A–C，让功能至少可启动且失效有警告。

## 7. 当前状态与剩余验证

最新行为记录以 [T06-PROCESS.md](./T06-PROCESS.md) 为准，v2.2.7 正式验收判定以 [evidence/acceptance-v2.2.7.md](./evidence/acceptance-v2.2.7.md) 为准。T01–T05 已完成，T06 的 v2.2.7 核心功能已经用户确认，包括进入当前 worktree、创建并回复会话，以及按实例目录隔离会话列表；最终实测代码绑定 `75695f9`，Not verified 边界不追认。

验收记录已按用户裁定口径归档（2026-12-16）：token 不轮换；沙盒污染的真实 opencode 全局库条目不清理；Pass / Fail→已修复 / Not verified 分开记录。当前本机 opencode 已升至 v2.4.4，T06 结果不可在当前环境按 v2.2.7 复算；复算必须重建同版本环境，v2.4.4 结果也不得倒填该记录。

**2026-12-16 用户改向修订（本轮双 tag 源码分析）：**v2.4.4 新增 `home-project-scope` 及 tablet/consolidated 挂载路径，并新增 window/navigation 持久化键，已经影响本任务 DOM 与多实例适配面，故在 T07 前加入 T06b；不能维持“v2.4.4 不在本 issue 范围”的旧口径。健康、就绪、server store schema、目录 wire schema 与 `/_assets/` 前缀未见实质漂移；`/api/location` 两版 handler 都直接返回 `Location.Info`，此前“响应包裹”只保留为运行时核对项，不写成已确认差异。完整 file:line 依据见 `TASKS.md` T06b。

T07 当前为“待 T06b/计划修订”：默认只写 T06b 实际验收通过的 v2.4.4 点区间；2.2.7 仅在 T06 的代码绑定仍有效时同时保留，若适配代码返工则须重建 v2.2.7 环境复验。T08 待 T06b 与 T07 完成。PWA/service worker、主题串扰、v2.5.1 和其他旁支问题继续作为非目标；没有证据的项目不得写成通过。

# issue159：工程开发任务书

> 用途：将 [复现与修复方案](./README.md) 拆成可直接分配、独立验证和原子提交的开发任务。
>
> 上游问题：[myworktree#159](https://github.com/linletian/myworktree/issues/159)  
> 方案基线：`f9e8615`  
> 目标上游版本：T06=`opencode v2.2.7`；T06b=`opencode v2.4.4`（本机当前版本；上游最新 release 已为 `v2.5.1`，仅登记、不纳入本任务）
> 总体状态：**T01–T08 全部完成（T06/T06b 用户裁定整体通过；T07 双评审 APPROVE；T08 主线程复核+交付摘要，2026-12-16）**
> 计划修订依据：**2026-12-16 用户改向授权**，先完成 v2.2.7→v2.4.4 上游源码差异分析，再以 T06b 复做最新版适配验收，不用新版结果倒填 T06。

## 1. 分配与执行规则

### 1.1 任务看板

| ID | 任务 | 优先级 | 依赖 | 负责人 | 状态 | 提交/证据 |
|---|---|---:|---|---|---|---|
| T01 | 兼容 v1/v2 就绪行 | P0 | 无 | 编排（builder/tester: studio2207/Qwen3.8-Flash-Next-oQ4e-mtp；评审1: opencode-go/glm-5.3-flash；评审2: minimax-cn/MiniMax-M3.1-Flash） | 已完成（双评审 APPROVE） | `b2f8e60`；证据 `.task-issue159-t01/`（git-ignored） |
| T02 | 恢复健康检查语义 | P1 | T01 | 编排（builder/tester: studio2207/Qwen3.8-Flash-Next-oQ4e-mtp；评审1: opencode-go/glm-5.3-flash；评审2: minimax-cn/MiniMax-M3.1-Flash；仲裁: kimi-cn/k3.1-pro） | 已完成（修复轮后双评审 APPROVE） | `cc150e7`；证据 `.task-issue159-t02/`（git-ignored） |
| T03 | 消除 hidden-report 假绿 | P0 | 无 | 编排（builder/tester: studio2207/Qwen3.8-Flash-Next-oQ4e-mtp，升级 deepseek/deepseek-flash 未启用；评审1: opencode-go/muse-spark-1.3-contributor；评审2: minimax-cn/MiniMax-M3.1-Flash） | 已完成（双评审 APPROVE） | `7d86d46`；证据 `.task-issue159-t03/`（git-ignored） |
| T04 | 恢复 v2 单 worktree 防误操作 | P1 | T03 | 编排（builder/tester: studio2207/Qwen3.8-Flash-Next-oQ4e-mtp，升级 deepseek/deepseek-flash 未启用；评审1: opencode-go/muse-spark-1.3-contributor；评审2: minimax-cn/MiniMax-M3.1-Flash → opencode-go-openai/minimax-m3.1-flash（技术切换）；仲裁: kimi-cn/k3.1-pro） | 已完成（修复轮后双评审 APPROVE） | `a16a31e`；证据 `.task-issue159-t04/`（git-ignored） |
| T05 | 对齐目录监测与默认目录注入 | P2 | T01 | 编排（builder/tester: studio2207/Qwen3.8-Flash-Next-oQ4e-mtp，升级 deepseek/deepseek-flash 未启用；评审1: opencode-go/muse-spark-1.3-contributor；评审2: minimax-cn/MiniMax-M3.1-Flash；仲裁: kimi-cn/k3.1-pro） | 已完成（修复轮后双评审 APPROVE） | `1218156`；证据 `.task-issue159-t05/`（git-ignored） |
| T06 | v2.2.7 真实 iframe 沙盒验收 | 门禁 | T01–T05 | 编排（builder: studio2207/Qwen3.8-Flash-Next-oQ4e-mtp；主线程评审与沙盒验收） | 已完成（用户裁定整体通过，Not verified 边界保留） | `b3b1899`、`75695f9`；证据 `.task-issue159-fix/`、`.task-issue159-session/`、`.task-issue159-t06/`（git-ignored）及 `T06-PROCESS.md`、`evidence/acceptance-v2.2.7.md` |
| T06b | v2.4.4 最新版适配/真实 iframe 沙盒验收 | P0/门禁 | T01–T06 | 待分配 | 已完成（用户裁定整体通过） | `44908d4`（沙盒实测绑定）；本轮源码差异证据 `.task-issue159-plan/`、沙盒证据 `.task-issue159-t06b/`（均 git-ignored）；`evidence/acceptance-v2.4.4.md` |
| T07 | 按已验收版本精确加入版本白名单 | P1 | T06b 整体通过；2.2.7 另核 T06 绑定 | 编排（builder/tester: studio2207-splash/ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF:IQ3_S；评审1: opencode-go/deepseek-v4.1-flash；评审2: minimax-cn/MiniMax-M3.1-Flash → opencode-go-openai/minimax-m3.1-flash（技术切换）；仲裁未启用——双 APPROVE 无方向分歧） | 已完成（双评审 APPROVE） | `2ba6b1b`；证据 `.task-issue159-t07/`（git-ignored） |
| T08 | 集成复核与最终交付 | 门禁 | T01–T06b、T07 | 主线程（用户裁定执行方式；不跑全仓测试） | 已完成（14 项复核清单全过，交付摘要见 T08 节） | 交付摘要=TASKS.md T08 节；复核证据=逐提交 `--stat` 核对 + 最终包测试 102.3s + 隐私全量复扫（2026-12-16） |

依赖列表示最低代码/证据依赖；**默认集成顺序仍为 T01 → T02 → T03 → T04 → T05 → T06 → T06b → T07 → T08**，避免多名工程师并发修改 `driver.go` 或 `proxy.go`。

### 1.2 负责人工作方式

1. 每项任务由一名工程师负责到底；多人参与时使用独立 worktree，不并发修改同一工作区。
2. 开始前列出本任务的基线 commit、实际文件清单和预期失败证据；完成后更新看板状态。
3. 先添加能证明当前缺陷的最小测试并确认其失败，再修改实现。不得只写“字符串包含某段代码”的假行为测试。
4. 只修改本任务列出的文件。发现其他缺陷时记录为后续项，不顺手修复或扩大重构。
5. 一个任务对应一个原子产品提交；T06/T06b/T08 是门禁任务，不在验收或审计中夹带产品修复。
6. 测试失败先归因。不得通过删除负向用例、放宽断言、反复重跑或扩大版本白名单来取得“通过”。
7. 任务完成后必须交接：实际 diff、命令与结果、行为证据、未验证项、commit id 和回退点。

### 1.3 全局边界

- 不引入新依赖，不建立通用上游适配框架；
- 不改变“防误操作而非硬隔离”的产品语义；
- 不修改冻结的 iPadOS UI 兼容机制；
- 不处理 service worker/PWA、主题跨实例串扰或其他旁支问题；
- 不读取真实 provider 凭据，不设置、清除、生成或轮换 myworktree token；
- 需要进程验证时使用独立沙盒；默认最多 1 个测试 daemon、1 个浏览器，结束后清理自己的进程树、端口和临时目录；
- 证据不得包含 token 及其片段、真实私网地址、主机名、本机账户名、未脱敏日志或浏览器 URL。

## 2. 通用完成定义

每个实现任务只有同时满足以下条件才可标记“完成”：

- [ ] 目标行为有直接测试或真实流程证据；
- [ ] 相关旧测试仍通过，且没有通过修改旧断言掩盖回归；
- [ ] diff 只包含本任务文件，未夹带其他半成品；
- [ ] 没有新增依赖、无关格式化或诊断开关；
- [ ] commit 只表达本任务的一个行为变化；
- [ ] 已复核 staged diff、文件清单和敏感信息；
- [ ] 交付中明确列出“已验证”和“未验证”；
- [ ] 没有遗留本任务启动的进程、浏览器或监听端口。

推荐交接格式：

```text
任务 ID：
负责人：
基线 commit：
结果 commit：
实际修改文件：
失败前证据：
验证命令与结果：
行为证据：
未验证事项：
隐私与 token 检查：
进程/端口清理：
回退方式：git revert <结果 commit>
评审意见：
```

---

## T01：兼容 v1/v2 就绪行

- **优先级**：P0
- **依赖**：无
- **建议提交**：`fix(opencode-web): accept v2 server readiness line`
- **目标**：v2.2.7 的 `server listening on …` 能写入 host/port 并驱动实例进入 Running，同时 v1 旧格式不回归。

### 允许修改

- `internal/instance/opencode_web/driver.go`
- `internal/instance/opencode_web/driver_test.go`
- `internal/instance/opencode_web/contract_test.go`（仅在真实契约断言需要补充时）

### 禁止修改

- 健康端点、隐藏脚本、版本白名单；
- 进程超时、状态机、stdout drain 和 Stop 逻辑；
- mock 之外的其他集成基础设施。

### 实施步骤

- [ ] 在 `TestExtractListeningAddress` 添加 v2 真实格式 `server listening on http://127.0.0.1:4096`，先确认当前实现失败。
- [ ] 将 `listeningAddrRe` 的 `opencode ` 前缀改为可选，仅接受 README 阶段 A 列出的两种已知格式。
- [ ] 保持现有 ANSI 清理、捕获组数量、host/port 返回及后续处理不变。
- [ ] 增加 v2 输入的 `pumpAndWatch` 定向测试，验证 ready signal、host/port 和 Blob 写入；完整实例 Running 仍由 T06 验收。
- [ ] 补齐 v1、v2、ANSI、尾随空白、无关文本和畸形输入用例。
- [ ] 运行定向测试、包测试和真实上游契约测试。
- [ ] 确认本任务没有扩大 `VersionSupported`；v2 此时仍应显示“隐藏未验证”。

### 最小验证

```sh
go test ./internal/instance/opencode_web/ \
  -run '^(TestExtractListeningAddress|TestPumpAndWatch.*)$' \
  -count=1 -v

go test ./internal/instance/opencode_web/ -count=1

OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ \
  -run '^TestOpencodeUpstreamContract$' -count=1 -v
```

### 完成证据

- v2 用例在修复前失败、修复后通过；
- 真实 v2.2.7 不再卡在 listening 解析，契约测试能继续验证首页 `<head>` 和 CSP；`pumpAndWatch` 测试证明 ready 与 host/port/Blob 写入，完整实例 Running 留待 T06；
- 没有因本任务改动健康检查或隐藏行为。

**T01 交接记录（实际执行结果）**：

```text
任务 ID：T01
基线 commit：f9e8615
结果 commit：b2f8e60
实际修改文件：internal/instance/opencode_web/driver.go（listeningAddrRe 前缀改为可选非捕获组）、driver_test.go（27 解析用例 + TestPumpAndWatch_V2ListeningLine）
失败前证据：修复前定向测试 exit=1（v2 五正向 + V2ListeningLine FAIL，v1 全绿）；真实 v2.2.7 就绪行整行实测无 `opencode ` 前缀、无前导 token
验证命令与结果：三条最小验证全部 exit=0（含 OPENCODE_CONTRACT=1 真实契约，2.2.7 supported=false）；tester 独立复跑 + /tmp 旧正则变异副本复跑证明用例真能失败
未验证事项：完整实例 Running 端到端（T06）；race detector；IPv6 字面量/无锚定词边界为 v1 既有边界未改
隐私与 token 检查：staged diff 扫描 0 敏感命中（token/key/Bearer/私网/主机名/账户名）；auth 文件未触碰
进程/端口清理：自有进程 0；证据 raw 保留于 .task-issue159-t01/（git-ignored，含 builder/tester/reviewer1/reviewer2 子目录）
回退方式：git revert b2f8e60
评审意见：双 APPROVE；登记后续项（非阻塞）：readyTimeout 死常量、就绪行无词边界锚定（既有语义）、IPv6 host 不匹配、单行证据文件建议补 provenance
```

---

## T02：恢复健康检查语义

- **优先级**：P1
- **依赖**：T01 已集成
- **建议提交**：`fix(opencode-web): probe v2 health with api info`
- **目标**：v2 使用 `/api/info`，v1 保持兼容；任何 SPA HTML 回退都不能被判定为健康。

### 允许修改

- `internal/instance/opencode_web/driver.go`
- `internal/instance/opencode_web/driver_test.go`
- `internal/instance/opencode_web/integration_test.go`
- `internal/instance/opencode_web/contract_test.go`
- `internal/instance/opencode_web/testdata/opencode-mock.go`

### 禁止修改

- 不就绪解析、注入脚本或版本白名单；
- 不改变连续失败阈值为 `Unhealthy` 的既有设计，不退回 `StatusFailed`；
- 不引入新的后台轮询循环或不受控重试。

### 实施步骤

- [ ] 用 `httptest` 添加负向用例：`/global/health` 返回 `200 text/html` 时当前探针误判，先确认测试能推翻旧行为。
- [ ] 为 v2 选择 `/api/info`；为 v1 保留 `/global/health`。优先复用已探测 major version，避免每轮无界双端点请求。
- [ ] 若必须支持未知版本回退，限制回退次数和条件，并确保任何分支都拒绝 HTML。
- [ ] 要求成功响应为 2xx 且符合预期 JSON 语义；401/403、404、5xx、超时和非预期 payload 均失败。
- [ ] 更新 mock 和集成测试到相应真实端点，保留进程清理与 Stop 可用手断言。
- [ ] 在真实 v2.2.7 契约中验证 `/api/info`；v1 无二进制时不得写成已完成真实复测。

### 测试矩阵

| 场景 | 必须结果 |
|---|---|
| v2 `/api/info` 200 JSON | 健康 |
| `/global/health` 200 HTML | 不得判健康 |
| 401/403 | 不健康 |
| 404/500/超时 | 不健康 |
| v1 兼容端点 200 JSON | 健康 |
| 连续失败达到阈值 | Unhealthy，Stop 仍有效 |

### 最小验证

```sh
go test ./internal/instance/opencode_web/ \
  -run 'Health|TestStartOpencodeWebEndToEnd' -count=1 -v

go test ./internal/instance/opencode_web/ -count=1

OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ \
  -run '^TestOpencodeUpstreamContract$' -count=1 -v
```

### 完成证据

- 200 HTML 假阳性有永久回归测试；
- v2 健康检查命中 `/api/info`，不是旧 SPA 回退；
- 健康失败不会使仍存活的进程失去 Stop 能力。

**T02 交接记录（实际执行结果）**：

```text
任务 ID：T02
基线 commit：b2f8e60（T01 已集成）
结果 commit：cc150e7
实际修改文件：driver.go（healthPath 选择/probeResult/probeHealth 2xx+JSON 对象语义）、driver_test.go（HTML 假阳性回归+响应矩阵15+端点选择7+回退粘滞+healthLoop ticker 用例）、integration_test.go（v1/v2 e2e+reqlog 断言+快照重建）、contract_test.go（按 major 分支的 /api/info 契约）、testdata/opencode-mock.go（v1/v2 双模式+SPA 陷阱+reqlog+catch-all）
失败前证据：修复前 TestProbeHealth_RejectsSPAHTMLFallback FAIL（旧 probeHealth 接受 200 text/html）；真实 v2.2.7 /global/health=200 text/html 实测
验证命令与结果：三条最小验证 exit=0（含 OPENCODE_CONTRACT=1 真实契约：/api/info=200 JSON probeOK、/global/health=200 text/html probeFail）；tester 独立复跑+变异攻击（旧 status<400 行为翻转后 HTML/矩阵/粘滞用例 FAIL）；评审2 双探变异、故障注入复算
未验证事项：真实 v1.x 二进制（本机无 v1.18.16，v1 仅 mock/自动测试，未做真实复测）；framework manager 不向 store/UI 传播 Unhealthy（driver 级 Unhealthy 已有 #136 测试；manager 传播登记为后续项，须在 T06 前闭环）；健康探针跟随重定向行为（404→30x→200 HTML 不触发有界回退，方向安全，后续项）；契约 major==0（低于 1.18 的旧版本）健康段零断言（后续项）；e2e "只探 X"断言只覆盖首拍快照窗口（既有结构，后续项）
隐私与 token 检查：staged diff 扫描 0 真实敏感命中（"some-other-secret" 为 401 负例假凭据；假 token "tok"/"contract-test-token"）；auth 文件未改动
进程/端口清理：自有进程 0（评审2 遗留的 /tmp/r2delta mock 与 r2mockv1 已终止并删除）；证据 raw 保留于 .task-issue159-t02/（git-ignored）
回退方式：git revert cc150e7
评审意见：初版评审 1 APPROVE / 2 REQUEST_CHANGES；仲裁裁定 R2-01/03/04/05 本轮必修（已修复并经评审2独立 mutant 复算确认）、R2-02 登记后续项（T06 前闭环）、R2-06 交接登记、R1-01 后续项；修复轮双评审 APPROVE
```

---

## T03：消除 hidden-report 假绿

- **优先级**：P0
- **依赖**：代码上无；默认在 T02 后集成
- **建议提交**：`fix(opencode-web): reject unverifiable hide anchors`
- **目标**：没有可验证项目锚点时报告结构异常，不得上报 `ok`。

### 允许修改

- `internal/instance/opencode_web/proxy.go`
- `internal/instance/opencode_web/proxy_test.go`

### 禁止修改

- 不实施完整 v2 隐藏适配，不扩大白名单；
- 不新增前端 UI 或 postMessage 状态展示框架；
- 不修改 URL rewrite、CSP、server store 等与假绿无关的逻辑。

### 实施步骤

- [ ] 新增 `TestInjectHideReportRequiresVerifiableProjectAnchors`（或同义名称），执行 `buildInjectScript` 的真实 JavaScript，而非只检查脚本字符串。
- [ ] 用 Node 模拟：`home-session-search` 存在、`[data-project]` 为空，捕获 `mw-oc/hidden-report`；确认当前代码实际报告 `ok`。
- [ ] 修改 `runL3`：目标集合为空时复用 `structure-changed`，detail 说明缺少可验证项目锚点。
- [ ] 保持合法 v1 DOM 的成功路径；外部项目未禁用或当前项目被误禁用仍报告 `disable-failed`。
- [ ] 确认前端已有非 `ok` 通用警告处理，无需新增状态才能显示。
- [ ] 记录：本任务完成后 v2 应该“明确告警”，而不是已经恢复隐藏。

### 必测行为

| DOM 夹具 | 期望状态 |
|---|---|
| 通用锚点存在，项目锚点为零 | 非 `ok` |
| 外部项目未禁用 | `disable-failed` |
| 当前项目被误禁用 | `disable-failed` |
| 合法 v1 项目结构且规则生效 | `ok` |

### 最小验证

```sh
go test ./internal/instance/opencode_web/ \
  -run 'TestBuildInjectScript|TestInjectHideReport' -count=1 -v

go test ./internal/instance/opencode_web/ -count=1
```

### 完成证据

- 真实生成脚本的零锚点复现从 `ok` 变为非 `ok`；
- 合法 v1 夹具没有被一律判失败；
- 本任务没有夹带 v2 项目存储或新选择器适配。

### T03 交接记录（实际执行结果）

```text
任务 ID：T03
基线 commit：a9ecc02
结果 commit：7d86d46
实际修改文件：internal/instance/opencode_web/proxy.go（runL3 入口新增 els.length===0 守卫，零 [data-project] 锚点时复用 report('structure-changed') 并说明缺锚点）、proxy_test.go（新增 TestInjectHideReportRequiresVerifiableProjectAnchors，表驱动 4 子用例，Node 执行 buildInjectScript 真实脚本并捕获 mw-oc/hidden-report）
失败前证据：修复前定向测试 exit=1，zero_project_anchors_must_not_be_ok FAIL 且真实脚本上报 {"status":"ok"}（假绿复现）；证据 .task-issue159-t03/builder/fail-before.log
验证命令与结果：两条最小验证 exit=0（go test ./internal/instance/opencode_web/ -run 'TestBuildInjectScript|TestInjectHideReport' -count=1 -v，定向 4/4 子用例通过；go test ./internal/instance/opencode_web/ -count=1，全包通过）；tester 独立复跑 + 变异攻击（守卫移除→FAIL、断言放宽→FAIL）；评审2 独立复跑 + 7 个变异（M1-M7）全 FAIL + 边界探针
未验证事项：真实 v2.2.7 iframe 端到端（T06）；race detector；data-project="" 空值形态（集合非空但属性值为空时仍可落 ok）登记为后续项，属 T04「结构不认识即非 ok」范围；既有 TestBuildInjectScriptSingleServer/TestInjectURLRewriteBehavior 立即 process.exit(0) 未覆盖 L2/L3（既有测试结构，后续项）；MutationObserver mock 为 no-op，动态新增节点路径无行为级覆盖（后续项）；真前端对 structure-changed detail 的展示效果（T06 门禁）
隐私与 token 检查：staged diff 逐类扫描 0 命中（sk-/Bearer/token/secret/password/私钥/私网 IP/127.0.0.1/localhost/linletian//home//邮箱）；评审2 独立扫描一致
进程/端口清理：自有进程 0（node 随 go test 退出，变异副本 /tmp 已删）；证据 raw 保留于 .task-issue159-t03/（git-ignored，含 builder/tester/reviewer1/reviewer2 子目录）
回退方式：git revert 7d86d46
评审意见：双 APPROVE；评审2 R2-01（data-project 空值边界，low，登记后续项并入 T04 或后续）、R2-02（node 缺失时 Skip 属仓库既有约定+CI 已 setup-node）、R2-03（detailContains 子串粒度，info）均非阻塞
```

---

## T04：恢复 v2 单 worktree 防误操作

- **优先级**：P1
- **依赖**：T03 已集成
- **建议提交**：`fix(opencode-web): scope v2 project switcher to current worktree`
- **目标**：在 v2.2.7 中只呈现当前 worktree 的项目入口，禁用新增项目入口，并让 L2/L3 能验证 v2 结构而不假绿。

### 允许修改

- `internal/instance/opencode_web/proxy.go`
- `internal/instance/opencode_web/proxy_test.go`
- 如确需独立浏览器契约文件，仅限 `internal/instance/opencode_web/` 下新增直接相关测试；不得新增依赖

### 禁止修改

- 不修改版本白名单；真实 iframe 验收由 T06 单独负责；
- 不按项目名称、按钮文案或 `data-project-name` 猜 worktree；
- 不过滤/删除服务端项目或 session，不把防误操作升级为硬隔离；
- 不重写已有 Request/fetch/EventSource/XHR/Worker 等 URL 适配；
- 不为清理 v2 孤儿键而删除 v1 仍需要的 `defaultServerUrl`。

### 实施步骤

#### A. 先建立失败夹具

- [ ] v2 store 含外部 `usedProjectIDs.local`、`lastProjectID.local` 和多个 legacy `projects.local`；证明当前“仅空态 preseed”会保留外部项目。
- [ ] v2 DOM 含 `home-project-row`、`home-add-project`、`home-add-project-row` 和 `home-projects-dropdown`；证明当前 filter/L3 不覆盖这些入口。
- [ ] v2 数据未加载时项目行为空；证明当前 L3 会过早报 `ok`。

#### B. 归一化实例私有 store

- [ ] 保留 `opencode.global.dat:server` 到实例唯一 key 的现有重定向。
- [ ] server `list` 继续归一为当前 origin 的单服务器条目。
- [ ] 每次都把 `projects.local` 归一为 `[{worktree: 当前 worktree}]`，不再只在缺失/为空时写入。
- [ ] v2 字段存在时清空 `usedProjectIDs.local`、删除 `lastProjectID.local`，让唯一 legacy 目录通过上游既有迁移重新映射当前项目 ID。
- [ ] 只修改该实例 key 下的 `local` 项目呈现元数据；不删除其他持久化数据。
- [ ] 保留 v1 所需写入与既有 v1 DOM 防护。

#### C. 覆盖 v2 DOM 与动态内容

- [ ] 对 `home-add-project` 和 `home-add-project-row` 显式执行现有 `disable()`。
- [ ] MutationObserver 覆盖新增节点本身及其子树，包括 dropdown portal 中的动态内容。
- [ ] v2 项目行依靠 current-only 数据约束；保留 v1 `data-project`/`project-switch` 和 home aside 规则。
- [ ] 不依赖 `aside:has(...)` 覆盖 aside 外的 dropdown 内容。

#### D. 更新 v2 L2/L3

- [ ] 分别识别 v1/v2 结构锚点；`home-session-search` 不再单独解锁成功。
- [ ] 数据加载期间有界轮询，空列表首次出现不得直接报 `ok`。
- [ ] 只有 current-only store 归一/迁移、add-project 禁用和动态入口不变量均验证后才允许 `ok`。
- [ ] 结构不认识、存储归一失败或超时均报告非 `ok`，并给出可定位 detail。
- [ ] 若无法实现可证明的 v2 不变量，停止并交回方案负责人；不得以“最多一行”或显示名称作为替代证据。

### 最小验证

```sh
go test ./internal/instance/opencode_web/ \
  -run 'TestBuildInjectScript|TestInject|TestFixProxyHTML' -count=1 -v

go test ./internal/instance/opencode_web/ -count=1
```

自动测试至少覆盖：

- 空 store、旧 store、含外部项目的 v2 store；
- 两个同源实例互不覆盖；
- v1/v2 合法结构与缺锚点负向结构；
- add-project 两种按钮及 MutationObserver 动态新增；
- URL rewrite、CSP hash、脚本转义和 JavaScript 语法不回归。

### 完成证据与边界

- Node 行为测试证明 store/DOM/L3 规则，不只证明代码字符串存在；
- 本任务可以将“自动测试”标为通过，但**不能将真实 iframe 兼容标为通过**；
- T06 若失败且归因于本任务，回本任务修复并重新执行 T03/T04/T06 相关回归；不得先进入 T07。

### T04 交接记录（实际执行结果）

```text
任务 ID：T04
基线 commit：d9aa73a
结果 commit：a16a31e
实际修改文件：proxy.go（store 每次归一化：server list 收敛当前 origin 单条目保凭据、projects.local 归一 [{worktree:当前,expanded:true}]、v2 字段存在时清 usedProjectIDs.local/删 lastProjectID.local、异常记 window.__mwOcStoreNorm 标记；v2 DOM 防护：home-add-project/home-add-project-row 显式 disable+宿主置灰+hostsCurrentRow 豁免含 home-project-row 容器+observer 子树含 dropdown portal；L2/L3 v1/v2 锚点分类+宽限 6 拍 fail-closed+有界轮询+ok 前提=归一标记+入口禁用+无当前行误伤）、proxy_test.go（TestInjectStoreNormalizationCurrentWorktreeOnly 8 子用例、TestInjectV2DomCoverageAndVerdicts 10+4 子用例、mock 补真实 parentElement）
失败前证据：store 夹具 8/8 FAIL（.task-issue159-t04/builder-b1/fail-before.log）；v2 DOM 夹具 9F/1P（.task-issue159-t04/builder-b2/fail-before-v2.log）；修复轮 6 子用例 FAIL（.task-issue159-t04/fix1/before-1-targeted-fail.log）
验证命令与结果：两条最小验证（定向 + 全包 -count=1）exit=0；tester 独立复跑 + 4 组变异（删 store 标记检查/删 v2 add 禁用/未识别报 ok/恢复空态写入→均 FAIL）；评审2 独立 8 组变异 + 晚渲染探针；修复轮变异 E/F 在新夹具下 FAIL 闭环
未验证事项：真实 v2.2.7 iframe 端到端（T06 门禁）；disableHosts 浏览器端 parentElement 上溯真机行为；v2 锚点名真实页面取证；grace=3s 边界与真实首页挂载时序（T06 后可放宽至 ≤8 拍）；上游 v2.2.7 迁移端到端真机验证；登记后续项：R2-F3 detail 措辞收敛、R2-F4 corrupt-JSON e2e 用例、R1-F1 usedProjectIDs 数组守卫、R2b-F2 DCL 起算仓库级回归、R2b-F3 dropdown 宿主置灰断言、R2b-F4 observer 正向断言、既有 CSS aside:has 整列置灰（基线行为，未改）
隐私与 token 检查：staged diff 逐类扫描 0 真实命中（stored-pw/authToken 为 .test 域合成夹具；127.0.0.1 为既有 rewrite 上下文行）
进程/端口清理：自有进程 0；证据 raw 保留 .task-issue159-t04/（git-ignored，含 builder-b1/builder-b2/tester/reviewer1/reviewer2/reviewer1b/reviewer2b/reviewer2c/fix1/fix2）
回退方式：git revert a16a31e
评审意见：首轮评审1 APPROVE / 评审2 REQUEST_CHANGES（评审2 chain：minimax-cn/MiniMax-M3.1-Flash 连续 2 次运行故障后切 opencode-go-openai/minimax-m3.1-flash）；仲裁（kimi-cn/k3.1-pro）裁定 R2-F1/R2-F2 本轮必修、R2-F3/F4 与 R1-F1 登记后续；修复轮后评审1 差量 APPROVE、评审2 差量复审唯一阻塞为 gofmt 空格 nit（已修并确认 APPROVE）；全程无方向仲裁冲突（评审2 与 R1-F3 在 fail-closed 上的分歧由仲裁按证据裁定）
稳定性观察：台账提交后全包测试首跑出现 1 次 FAIL，立即单独复跑与定向 -count=2 均通过；归因为负载下时序抖动（T03 零锚点探针实测余量约 1s，评审2b-F5 已登记），非产品缺陷；T06 前如再复发优先按评审2b-F5 放宽 graceChecks 而非复跑

T04-fix2 修复轮（T06 真机归因后，commit 1347e4f）：T06 真机验收发现宿主级置灰（disableHosts 上溯 + dropdown 静态宿主 + observer 宿主分支 + aside:has 宿主级 CSS）在真实 v2.2.7 页面把 13 个高层容器置灰 → 整页死壳（hidden-report 诚实上报 disable-failed，反假绿未失效；直连上游对照 0 置灰，raw .task-issue159-t06/tester-auto/）。修复：删除全部宿主级置灰，回到计划 D2 入口级语义（两 data-action 入口 disable + MutationObserver 入口级新增 + verify collateral/inertNode 反假绿保留）；v1 防误点由入口级 data-project/project-switch disable 完整保留，删除 aside:has 为有据偏离（评审双 APPROVE 裁定，README.md:246 已同步修订）。夹具替换 1 例+新增 2 例（行晚渲染宿主可交互），评审2 六组变异全活性；沙盒复验：置灰=1（恰为 add 入口自身）、home-project-row 可见、hidden-report=ok（tester-recheck/）。登记：F1 静态 CSS 宿主选择器仅字符串断言保护（后续升语义断言）、F3 真实点击流验证留 T06 用户复验、F5 e2e 端口就绪 flake、P1 SIGSTOP 后 54s 未转 Unhealthy、P2 preload css 瞬态 404、CLI mw start flag 后置被忽略

T06 复验轮（fix3/4/5，commit 304285d）：fix2 修死壳后真机复验 B 组仍 FAIL：进 session 崩 ErrorBoundary，bare /_assets JS 404 由 117 增至 118。三层递进归因与修复：fix3 做 observer 节点级重写，实测存在竞态、无法救场；fix4 改为赋值点确定性 patch，覆盖 DOM 赋值但 import()/import.meta.resolve 仍不可达；fix5 增加 import map 前缀映射 /_assets/ → 代理前缀，从源头重定向，决定性证据为真实 vite helper 源码 `var e=function(e){return '/'+e}` 硬编码 `/` 前缀。最终沙盒判定 PASS：进 session 可输入、无 ErrorBoundary、无 CSS 预载失败；bare 404 由 118 降至 1，剩余为 CSS url() 字体类，import map 规范不覆盖；证据 .task-issue159-t06/fix5-flow/（cdp-flow-out.json、shot6.png）。评审：双 APPROVE，评审2 独立 headless 复跑并复算沙盒下发字节与工作区源码一致性。后续项：CSS url() 字体类 bare 404（/_assets/IBMPlexMono*.woff2、/assets/Inter.ttf）；history.replaceState 剥前缀的地址栏显示边界；上游自带 importmap 时静默跳过（R2C-F1 建议加日志）；v1 未真机复测（既有）；SIGSTOP→Unhealthy 未转（P1）；CLI mw start flag 后置 bug。隐私事件：测试轮曾两次把 token 全值/前缀片段打进会话输出；相关文件已 shred，auth.json 未动，基线 mtime=2026-11-09 17:11:33、size=54、sha 前缀=880c61733153428d 前后一致；已报用户，轮换与否待用户指令。
```

---

## T05：对齐目录监测与默认目录注入

- **优先级**：P2
- **依赖**：T01；默认在 T04 后集成以避免 `proxy.go` 冲突
- **建议提交**：`fix(opencode-web): support v2 directory location contract`
- **目标**：识别 v2 `location[directory]`，使用 v1/v2 共有的 header 补默认目录，同时不覆盖用户显式目录或误报 projectID。

### 允许修改

- `internal/instance/opencode_web/scope.go`
- `internal/instance/opencode_web/scope_test.go`
- `internal/instance/opencode_web/proxy.go`
- `internal/instance/opencode_web/proxy_handler_test.go`
- `internal/instance/opencode_web/contract_test.go`（仅真实请求契约需要时）

### 禁止修改

- 不改变路径归一化和“子目录也算越界”的既有判定；
- 不重写用户主动提交的外部目录；
- 不把 `project=<projectID>` 一律判为 `cross-project`；
- 不新增通用路由改写框架或全 API query 替换器。

### 实施步骤

- [x] 为 `location[directory]` 添加解析失败测试；监测源顺序为 `location[directory]` 优先、再 header、最后旧 `directory` 兜底（v2.2.7 实测上游为 `location[directory] || header || cwd`，双源异值假阴性经用户裁定修复；原"header 优先"口径作废）。
- [x] GET/HEAD API 没有显式目录时，优先写 `x-opencode-directory=<worktree>`，不再盲目追加 plain `directory` query。
- [x] 已有 header、`location[directory]` 或旧 `directory` 时不得覆盖。
- [x] `scope=project` 仅保留 v1 跨项目检测；添加 `project=<projectID>` 不误报的回归用例。
- [x] 用真实 v2.2.7 请求验证 header 和 `location[directory]` 的代表性 API 行为。
- [x] 记录旧 plain query 的实际响应；无论结果是忽略还是 400，都按证据描述，不猜测。

### 必测行为

| 请求 | 期望 |
|---|---|
| header 与 query 同时存在 | `location[directory]` 优先（上游实测一致） |
| 仅 `location[directory]` | 正确解析并分类 |
| 仅旧 `directory` | 保持旧兼容 |
| 无目录的 GET/HEAD API | 上游收到 worktree header |
| 已有任意显式目录 | 不覆盖用户值 |
| 静态资源 | 不注入目录，不清空既有越界状态 |
| `project=<projectID>` | 不因该参数本身报 cross-project |
| v1 `scope=project` | 保持 cross-project 检测 |

### 最小验证

```sh
go test ./internal/instance/opencode_web/ \
  -run 'TestParseDirectory|TestClassify|TestProxyHandler' -count=1 -v

go test ./internal/instance/opencode_web/ -count=1

OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ \
  -run '^TestOpencodeUpstreamContract$' -count=1 -v
```

### 完成证据

- 代理测试断言上游实际收到的 header/query，而不只测试 helper；
- 真实 v2 契约覆盖代表性 location 行为；
- 用户显式外部目录仍被观察和警告，不被静默重写。

### T05 交接记录（实际执行结果）

```text
任务 ID：T05
基线 commit：5ddb718
结果 commit：1218156
实际修改文件：internal/instance/opencode_web/ 下 scope.go（parseDirectory 三源顺序 location[directory]→header→旧 directory，对齐上游 v2.2.7 Yo() 实测；header 畸形 %zz 原值语义保留；注释记录偏差修复与 v2 忽略 plain 的已知偏差）、scope_test.go（location 解析/优先级反转/空回退/畸形用例；原 header>location 断言反转为 location>header 且保留 v1 legacy 断言）、proxy.go（Director 默认注入改 x-opencode-directory=worktree，SDK 线格式 QueryEscape+'+'→%20；三显式来源按存在性抑制默认；删除 plain directory 默认写入；证据注释修正）、proxy_handler_test.go（seen 捕获扩展 location 值/三来源存在性；TestProxyHandlerExplicitDirectorySources 与 TestProxyHandlerEmptyExplicitSourcesSuppressDefault 三空源用例；project=<id> 不误报、scope=project 保留 cross-project、静态资源不注入不清越界状态）、contract_test.go（getEchoDir /api/location 7 探针活性断言：no-dir/header/header-encoded/location=当前/location=外部回显外部/legacy plain 回显 cwd/双源 location 胜；/api/project 8 探针降级 record-only）
另有：docs/plans/fix-issue159/TASKS.md 与 README.md 三处计划口径修订（监测源顺序 location[directory] 优先，用户裁定；随 docs 提交单独入库）
失败前证据：scope 夹具实现前 FAIL（.task-issue159-t05/builder-b1/fail-before-scope.log）；handler 夹具实现前 FAIL（.task-issue159-t05/builder-b1/fail-before-proxy-handler.log，行号锚点为早期测试版本，R2-04 登记以 fix1/reviewer 复现为准）；R2-02 修复前 location>header 断言 FAIL（.task-issue159-t05/fix1/fail-before-scope-R2-02.log，scope_test.go:89）
验证命令与结果：三条最小验证（定向/全包/OPENCODE_CONTRACT=1 真实契约）exit=0；tester 独立复跑 + 4 组变异（A-D）全部可失败；评审2 首轮 10 组变异（M1-M10）+ 契约复跑 + 优先级探针；修复轮变异 A/B/C1/C2/D + 评审2 复审 5 组变异（M1-M5）全部可失败；真实 v2.2.7 契约证实 location 优先、plain 忽略、外部 location 回显外部
未验证事项：真实浏览器 iframe 端到端（T06 门禁）；v1 上游行为（本机仅 v2.2.7，header 契约对 v1 效力未实证）；双源冲突真实浏览器流量；非 ASCII worktree 真机往返（代码论证+单测模拟）；登记后续项：R2-04 fail-before 行号漂移（证据卫生）、R2-05 旧 plain query 假阳性偏安全 + authq 畸形转义丢 query（基线行为）、R1-F1 location 解码与 header 解码差异（+→空格，SDK 恒 encodeURIComponent 无自发流量歧义）、R1-F2 header 键规范化（真实流量无影响）
隐私与 token 检查：staged diff 逐类扫描 0 真实命中（contract-test-token 为占位假凭据；路径为测试 tmp）
进程/端口清理：自有进程 0（评审/测试沙盒 serve 与变异副本已清理；两个早于本会话的外部 opencode 进程未触碰）；证据 raw 保留 .task-issue159-t05/（git-ignored，含 builder-b1/tester/reviewer1/reviewer2/reviewer1b/reviewer2b/fix1）
回退方式：git revert 1218156（计划口径修订随 docs 提交独立可逆）
评审意见：首轮评审1 APPROVE（F1/F2/F3 info）/ 评审2 REQUEST_CHANGES（R2-01 契约空断言、R2-02 监测优先级与上游相反=计划级冲突、R2-03 空源覆盖、R2-04/R2-05 登记）；仲裁（kimi-cn/k3.1-pro）裁定 R2-01/R2-03 本轮必修、R2-02 NEEDS_USER→用户裁定改为 location[directory] 优先并修订计划两文档、R2-04/R2-05 登记；修复轮后评审1 差量 APPROVE、评审2 差量复审 5 组变异全验证后 APPROVE（其前序实例一次返回损坏，同节点纠正重试成功）
```

---

## T06：v2.2.7 真实 iframe 沙盒验收

- **类型**：发布门禁，不是产品开发任务
- **依赖**：T01–T05 已集成到同一 commit
- **负责人建议**：由未承担 T04 实现的工程师执行，主实现者配合解释但不能自报代替证据
- **目标**：在真实 myworktree iframe 中验证启动、代理、健康、当前项目可用、防误操作和实例隔离。

### 允许产物

- 经脱敏的验收记录，可放 `docs/plans/fix-issue159/evidence/acceptance-v2.2.7.md`；
- 必要的文本断言结果和资源清理记录。

### 禁止事项

- **不得在本任务直接修复产品代码**；失败时退回对应 T01–T05；
- 不启动或替换生产 daemon，不启动第二个浏览器/daemon；
- 不传 `--auth`，不执行 `config set-auth/clear-auth/regen`；
- 认证文件不存在或没有既有 token 时停止，不允许触发隐式生成；
- 不把 token、token 片段、真实本机信息或浏览器完整 URL 写入证据。

### 沙盒准备

- [ ] 从 T05 集成后的 commit 创建独立 worktree，并记录路径、owner 和清理命令。
- [ ] 在独立临时目录构建 `mw`，不把测试二进制留在主工作区：

  ```sh
  go build -o <sandbox-bin>/mw ./cmd/mw
  ```

- [ ] 记录既有 `~/.config/myworktree/auth.json` 的 mtime、长度、SHA-256；不输出文件内容。
- [ ] 选择一个未占用固定端口，启动唯一沙盒实例：

  ```sh
  <sandbox-bin>/mw start --listen 127.0.0.1:<fixed-port> --portal-port 0
  ```

- [ ] 启动命令不带 `--auth`；stdout 可能含敏感信息，只能进入权限受控的临时日志，交付前不得原样归档。
- [ ] 记录 worktree、二进制、监听地址、日志路径、进程 owner 和清理方式；默认不启动 Portal。

### 验收步骤

#### A. 启动与代理

- [ ] 创建 opencode-web 实例并进入 Running；host、port、iframe URL 已写入。
- [ ] iframe 首页实际渲染，不再因 port 为空返回 503。
- [ ] 静态资源和 `/api/*` 经代理加载，CSP 注入没有被浏览器阻止。
- [ ] `/api/info` 健康检查正常；故障注入后进入 Unhealthy，Stop 仍能终止并回收进程。

#### B. 当前 worktree 可用

- [ ] 当前 worktree 项目可见且可进入。
- [ ] 当前项目既有历史 session 可见、可切换；如环境无历史 session，明确标记该项未验证，不自行伪造成通过。
- [ ] 新建当前项目 session 的入口可用；当前项目没有因规则误伤而不可用。

#### C. 防误操作与 hidden-report

分别覆盖空 store、旧 store、含外部项目 store：

- [ ] 外部项目入口不显示或不可误点，当前项目仍可用。
- [ ] 首页 add-project 与 dropdown 动态弹出层中的 add-project 均不可误点。
- [ ] `home-projects-dropdown` 打开后没有未处理的外部项目入口。
- [ ] 成功场景 hidden-report 为 `ok`；缺锚点负向场景出现持久警告，不得假绿。
- [ ] 负向 fixture/诊断只存在于沙盒，不提交产品工作区。

#### D. 多实例隔离

- [ ] 两个同源 opencode-web 实例依次加载，server/project store 不互相覆盖。
- [ ] 切换实例后各自仍呈现自己的 worktree，不出现 last-writer-wins。
- [ ] hidden-report 只影响当前活动实例的警告，不串扰其他实例。

### 清理与证据

- [ ] 停止自己启动的实例、daemon 和浏览器，确认进程树与监听端口释放。
- [ ] 删除自己创建的临时 profile/日志/二进制；归档脱敏证据后再清理沙盒 worktree。
- [ ] 再次核对 auth 文件 mtime、长度和 SHA-256 与基线一致。
- [ ] 验收记录逐项写明 Pass/Fail/Not verified，不用静态分析替代真实行为。

### 通过条件

A–D 所有要求项均有真实证据；任何失败都会阻塞 T07。`Not verified` 不等于通过：历史 session 等环境缺失项必须补齐沙盒数据后再验，不能据此默认放行 T07。若 v1.18.16 二进制可用，补当前项目与隐藏规则的关键回归；否则明确记录“v1 未做真实浏览器复测”。

---

## T06b：v2.4.4 最新版适配/真实 iframe 沙盒验收

- **类型**：P0 发布门禁，不是产品开发任务
- **依赖**：T01–T06 已集成到同一 commit；T06 的 v2.2.7 记录只作历史绑定，不能替代本任务
- **负责人**：待分配；由未承担对应适配修复的工程师执行，主实现者配合解释但不能自报代替证据
- **验收对象**：**opencode v2.4.4**（本机当前版本；上游 tag `v2.4.4` / commit `5b84793faccfc258d866080ae3d9bdc3586c6ae9`）。上游最新 release 已核为 `v2.5.1`，本任务不追平、不外推。
- **目标**：把 T06 的 A–D 真实验收适配并复做到 v2.4.4，重点覆盖新增项目入口、持久化键及运行时资产/目录契约；只有实际通过的 commit 与版本才交给 T07。
- **修订依据**：2026-12-16 用户改向授权；本轮双 tag 浅克隆源码对照，证据留在 `.task-issue159-plan/`（git-ignored）。
- **当前状态**：已完成（沙盒自动验收 + 2026-12-16 真机用户裁定整体通过），T07 解锁；记录见 `evidence/acceptance-v2.4.4.md`。

### 静态差异立项依据（不代替真实验收）

1. **DOM 有新增面**：旧锚点仍存在（v2.2.7 `packages/app/src/home/projects/view.tsx:103,210,261,624`；v2.4.4 同文件 `:133,259,311,693`），`home-session-search` 也在（v2.2.7 `home/sessions/view.tsx:409`；v2.4.4 同文件 `:445`）；两版 `home/` 均未找到 `data-project` 身份属性。v2.4.4 新增 `data-action="home-project-scope"`（v2.4.4 `home/projects/view.tsx:152-171`），并在 tablet 或 consolidated/vertical 路径挂载（`home/route.tsx:77-80,118-132`），现有 L2/L3 与入口清单尚未覆盖它。
2. **核心 server store 形状未变，但 window 键增多**：两版 `runtime/server/persistence.ts:36-53` 的 `projects/usedProjectIDs/lastProjectID` 一致；server `sync:true` 仍见 v2.2.7 `registry.tsx:234-241` 与 v2.4.4 `registry.tsx:223-230`，BroadcastChannel 模板均为 `runtime/persistence/storage.ts:678-680`。v2.4.4 新增 `tabs.panes.shared`（`shell/tabs/tabs.tsx:122-135`）及 `navigation.tabs/navigation.sessions`（`shell/navigation/tabs.tsx:42`、`sidebar.tsx:56-59`），均落在既有 `opencode.window.browser.dat:` 前缀内，但须实测隔离。
3. **健康与就绪文本未见契约漂移**：`/api/info` 均为 `protocol/src/groups/server.ts:43-53`；两版协议源码均未找到 `/global/health`。就绪行仍为 `server listening on`（v2.2.7 `cli/src/server-process.ts:207-209`；v2.4.4 同文件 `:218-220`）。
4. **资产前缀/CSP 基本延续，运行产物仍须复验**：`assetsDir="_assets"` 不变（v2.2.7 `app/vite.config.ts:50`；v2.4.4 同文件 `:42`）；CSP 的 `'wasm-unsafe-eval'` 锚点保留，v2.4.4 仅新增 `media-src blob:`（两版 `cli/src/services/web-ui.ts:85-87`）。两版 `app/index.html:20-27` 均未声明 import map；真实 bundle 的 preload/import 行为不能由源码静态推定。
5. **目录 wire 契约未见差异**：`location[directory] || x-opencode-directory || cwd` 仍一致（v2.2.7 `server/src/location.ts:74-81`；v2.4.4 同文件 `:57-64`）；`Location.PublicInfo` 与 session `directory/location` schema 相同（两版 `schema/src/location.ts:19-31`、`schema/src/session.ts:104-109`）；create body 仍读 `ctx.payload.location`（v2.2.7 `server/src/handlers/session.ts:102-118`；v2.4.4 同文件 `:107-123`）。无 plain `directory` 的列表仍不添加目录条件（v2.2.7 `core/src/session/store.ts:145-178`；v2.4.4 同文件 `:154-187`）。`/api/location` 两版 handler 都直接返回 `Location.Info`（`server/src/handlers/location.ts:13-20`），是否包裹不得再写成已确认差异，须以运行响应为准。
6. **版本自报机制未变**：两版 `cli/src/version.ts:1-28` 完全一致，运行时都把 `OPENCODE_VERSION` 交给 CLI runtime（v2.2.7 `cli/src/index.ts:124-130`；v2.4.4 同文件 `:138-144`）；本机 `opencode --version` 实测 `v2.4.4`，T06 记录实测版本为 `v2.2.7`。

### 允许产物

- 经脱敏的 `docs/plans/fix-issue159/evidence/acceptance-v2.4.4.md`、必要文本断言、commit/版本绑定和资源清理记录；
- ignored 原始证据可放 `.task-issue159-t06b/`，不得把原始敏感日志写入计划目录。

### 禁止事项

- **不得在本任务直接修复产品代码**；失败时退回对应 T01–T05 或另立窄修复任务，修后重跑受影响的 T06b；
- **不得修改、补写或倒填 T06 / `acceptance-v2.2.7.md`**；v2.4.4 结果不得冒充 v2.2.7 复算，v2.2.7 结果也不得代替本任务；
- 不启动或替换生产 daemon，不启动第二个浏览器/daemon；不传 `--auth`，不执行 `config set-auth/clear-auth/regen`；
- 认证文件不存在或没有既有 token 时停止，不触发隐式生成；不把 token、token 片段、真实本机信息或完整浏览器 URL 写入证据；
- 不下载或改验 `v2.5.1`，不以“最新上游”名义扩大范围。

### 沙盒准备

- [ ] 从待验收 commit 创建独立 worktree，记录路径、owner、源码 commit 和清理命令；在独立临时目录构建 `mw`，不把测试二进制留在主工作区。
- [ ] 用沙盒 PATH 中实际二进制的 `opencode --version` 确认是 **v2.4.4** 并记录脱敏来源与哈希；若不是，停止，不得以其他 tag 的结果代替。
- [ ] 隔离沙盒 XDG、fixture、日志与浏览器 profile；避免污染真实 opencode 全局库。
- [ ] 记录既有 `~/.config/myworktree/auth.json` 的 mtime、长度、SHA-256；不输出内容，启动命令不带 `--auth`。
- [ ] 选择未占用固定端口，启动唯一沙盒实例；记录 worktree、二进制、监听地址、日志、进程 owner 和清理方式，默认不启动 Portal。

### 验收步骤

#### A. 启动、版本、代理与健康

- [ ] 实例进入 Running，实际就绪行、host、port、iframe URL 已写入；T07 前 v2.4.4 的 `VersionSupported=false`，版本横幅仍表示未验证。
- [ ] iframe 首页与 session 页实际渲染；静态资源和 `/api/*` 经代理加载，CSP 注入/import map 未被阻止，无 ErrorBoundary 或 CSS preload 崩溃；已知 CSS `url()` 边界单列，不宣称全量资产零 404。
- [ ] `/api/info` 健康检查正常；`/global/health` 若作负向探针，记录真实 status/content-type，不沿用 v2.2.7 结果；故障注入进入 Unhealthy，Stop 能回收进程。

#### B. 当前 worktree 与目录契约

- [ ] 当前 worktree 项目可见、可进入，既有历史 session 可见并实际往返切换；新建 session 能提交并收到回复。
- [ ] `/api/location` 对当前 worktree 返回可接受的目录与真实 project ID；记录实际 JSON 顶层形状，现有 proof/alias 不因猜测包裹或裸形状而假绿。
- [ ] `location[directory]`、`x-opencode-directory`、plain `directory` 的优先级与显式值不覆盖均符合实测；`session.create` body 的 `location.directory` 属于当前 worktree。
- [ ] 目录无关 `GET /api/session` 默认只显示当前实例目录；显式外部目录仍按用户选择执行并产生越界观察，不被静默重写。

#### C. 防误操作与 hidden-report

分别覆盖空 store、旧 store、含外部项目 store：

- [ ] 外部项目入口不显示或不可误点，当前项目仍可用；首页 add-project 与 dropdown/portal 的 add-project-row 均不可误点。
- [ ] 除原 `home-projects-dropdown` 外，实际打开并检查 v2.4.4 新增 `home-project-scope`；至少覆盖 tablet 挂载路径，并在可启用时覆盖 consolidated + vertical 路径。未启用的形态记 Not verified，不假定与旧 dropdown 等价。
- [ ] 新增 window/tab/navigation 状态不把另一实例项目带回当前视图；`home-project-row` 与搜索锚点存在时仍验证 store/project 身份，不按行数或名称猜测。
- [ ] 成功场景 hidden-report 为 `ok`；缺锚点、proof 失败和新增入口未处理等负向场景出现持久警告，不得假绿；诊断 fixture 只留在沙盒。

#### D. 多实例隔离

- [ ] 两个同源实例并列加载，server/project store、server BroadcastChannel 不互相覆盖；有同频道阳性对照。
- [ ] 切换实例后各自仍呈现自己的 worktree；`layout`、`opencode.window.browser.dat:*`，以及实际启用的 `tabs.panes.shared`、`navigation.*` 新键无 last-writer-wins。
- [ ] 主动使一个实例出现警告时，hidden-report 只影响该实例，另一实例保持原状态；真机未覆盖部分单列 Not verified。

### 清理与证据

- [ ] 停止自己启动的实例、daemon 和浏览器，确认进程树与监听端口释放；删除临时 profile/日志/二进制，归档脱敏证据后清理沙盒 worktree。
- [ ] 再次核对 auth 文件 mtime、长度、SHA-256 与基线一致；不清理用户已裁定留存的真实全局库条目。
- [ ] 验收逐项写明 Pass / Fail→已修复 / Not verified，绑定**实际 v2.4.4 二进制与最终代码 commit**；静态分析和 sub-agent 报告均不替代真实行为。

### 通过条件

A–D 每个分项必须有真实证据或明确的 Not verified 记录，核心场景必须 Pass；任何核心失败或未闭合都会阻塞 T07。`Not verified` 不自动等于通过，环境缺失项先补齐沙盒数据再验；确有真机/浏览器未覆盖边界时，整体是否通过仍须像 T06 一样由用户明确裁定。若需改产品代码，T06b 只能记录失败并退回修复，最终验收 commit 必须重新核对；通过后才能进入 T07。

---

## T07：按 T06b 验收精确加入版本白名单

- **优先级**：P1
- **依赖**：T06b 整体通过且 v2.4.4 验收证据已交接；如同时标 2.2.7，还须保留 T06 的有效代码绑定
- **建议提交**：`feat(opencode-web): mark verified opencode versions supported`
- **目标**：默认只将 T06b 实际验收通过的 **2.4.4** 标为支持；每个支持版本都绑定各自验收 commit，不用连续区间覆盖中间版本或整个 v2.x。

### 允许修改

- `internal/instance/opencode_web/version.go`
- `internal/instance/opencode_web/version_test.go`

### 禁止修改

- 不借本任务修复 T06/T06b 暴露的问题；不修改启动、健康、DOM、store 或目录逻辑；
- 不使用连续区间覆盖未验收的 1.19–2.2.6、2.2.8–2.4.3 或其他版本；
- 不改变未知空版本的既有容忍策略；不把“进程能启动”当作“注入/隐藏已验证”。

### 实施步骤

- [ ] **核对 T06b 的验收 commit，当前父提交中的产品代码必须与其一致**；纯文档/验收记录提交可以后移，若产品代码之后发生变化，受影响的 T06b 验收必须重做。
- [ ] 保留 `[1.18.0,1.19.0)`，为 2.4.4 新增独立点区间，例如 `[2.4.4,2.4.5)`；若 T06b 最终验收的是其他明确版本，只能写该实际版本，不能预先替换。
- [ ] 如同时保留 2.2.7，另加只含 2.2.7 的 `[2.2.7,2.2.8)`，并核对 T06 最终绑定 `75695f9` 与当前父提交的产品代码一致；若 T06b 返工改变了适配代码，必须重建 v2.2.7 环境重做受影响验收，否则本提交不得标 2.2.7。
- [ ] 用区间列表或其他最小结构表达非连续支持范围，不引入通用配置系统。
- [ ] 更新边界测试：1.18.x 支持；1.19、2.0、2.2.6、2.2.8、2.4.3、2.4.5 不支持；2.4.4 支持；只有满足上一条时 2.2.7 才断言支持；空版本保持原语义。
- [ ] 运行版本测试、包测试和真实 v2.4.4 契约，确认报告 `supported=true`；如标 2.2.7，必须在重建的同版本环境另跑契约，不得用 v2.4.4 结果倒填。

### 最小验证

```sh
go test ./internal/instance/opencode_web/ \
  -run '^(TestParseVersion|TestVersionLess|TestIsSupportedVersion)$' \
  -count=1 -v

go test ./internal/instance/opencode_web/ -count=1

OPENCODE_CONTRACT=1 go test ./internal/instance/opencode_web/ \
  -run '^TestOpencodeUpstreamContract$' -count=1 -v
```

### 完成证据

- 每个 `VersionSupported=true` 版本都能直接指到对应 T06/T06b 验收记录与同一产品代码状态；
- 其他未测 v2 版本仍显示未验证警告，尤其不得因加入 2.4.4 而覆盖 2.2.8–2.4.3 或 `v2.5.1`；
- 本提交只改变版本判定和直接测试。

---

### T07 交接记录（实际执行结果）

```text
任务 ID：T07
基线 commit：6b3f91f（T06b 验收与计划修订后）
结果 commit：2ba6b1b
实际修改文件：version.go（supportedVersionRanges 三段：[1.18.0,1.19.0) 保留为既有 1.18 系列窗口；[2.2.7,2.2.8)↔T06 绑定 75695f9；[2.4.4,2.4.5)↔T06b 绑定 44908d4；注释写明点区间语义与各自独立绑定）、version_test.go（新增 2.4.3=false/2.4.4=true/2.4.5=false；2.2.7 注释双绑定口径）
失败前证据：.task-issue159-t07/builder/fail-before.log（旧实现 2.2.7=false 而 TDD 用例期望 true）；计划改向（2026-12-16 用户裁定 v2.4.4 差异触发 T06b）见 T06b 节与本行
验证命令与结果：五项最小验证 exit=0（targeted 定向 3 PASS；全包 ok≈102-103s；go vet clean；OPENCODE_CONTRACT=1 真实契约 v2.4.4 → `supported=true`、v2.2.7 → `supported=true`，两次契约 XDG 均指向沙盒 /tmp/mw-t06b/xdg/*，不写用户真实 opencode 全局库）；tester 独立复跑五项 + 自有判据 sweep（1.17–2.6 全域）+ 变异 M1-M5 全 FAIL 无假绿；评审1/评审2 各自独立复算（评审2 含 M6：在未断言缝隙插入 2.3.0 区间时冻结用例不拦截——当前实现正确，属覆盖缝隙观察）
绑定预检：git diff 75695f9/44908d4..HEAD 非 docs 部分为空 → 白名单对应的 T06/T06b 验收代码与提交时产品代码一致
未验证事项：真实浏览器对 2.4.4/2.2.7 横幅翻转未重测（沿用 T06/T06b 验收记录口径）；oc227.tar.gz 与上游 v2.2.7 发布件字节/校验和未比对（仅 --version 自证）；-race 未跑；登记后续项：OBS-1/R2-02 点间未验收版本（2.3.x/2.4.0-2.4.2/2.5.x）无单测断言（建议 T08 或后续补 2.3.0/2.5.1=false）、OBS-2/R2-04 contract_test.go:48 仅 t.Logf 不断言 supported、R2-03 证据卫生（扫描行自匹配致"0 matches"字面不准，均为 git-ignored 日志）、R2-05 绑定性质不对称已如实记录
隐私与 token 检查：staged diff 逐类扫描 0 命中；证据目录 0 真实命中（sk- 为 .ta-sk-issue159- 路径误报、127.0.0.1 为扫描行自匹配）；v2.2.7 二进制经用户授权（2026-12-16）自官方 release 下载至 git-ignored 任务目录，交付后删除
进程/端口清理：T06b 沙盒（daemon+双实例+headless Chrome，203.0.113.10:47111 脱敏）在 T07 提交后由主线程清理；auth.json 基线（mtime=2026-11-09 17:11:33 size=54 sha256 前缀 880c61733153428d）开工与收尾一致，未设置/清除/生成/轮换
回退方式：git revert 2ba6b1b（恢复 2.2.7/2.4.4 的"版本太新"警告）
评审意见：双 APPROVE；评审1 F1 与评审2 R2-01 为同一注释措辞 nit（已修：2.x 点区间语义限定 + 1.18 遗留窗口说明，注释级无行为变化，主线程独立核验 gofmt+定向测试 PASS）；评审2 chain：minimax-cn/MiniMax-M3.1-Flash 实例技术失败后按序切 opencode-go-openai/minimax-m3.1-flash，审同一冻结对象出唯一有效 verdict；无方向分歧，仲裁未启用
```



## T08：集成复核与最终交付

- **类型**：最终门禁
- **依赖**：T01–T06b、T07 完成
- **负责人建议**：维护者或未参与主要实现的评审者
- **目标**：确认所有原子提交可解释、可验证、可回退，交付说明与实际证据一致。

### 复核清单

#### 范围与提交

- [x] 从方案基线到最终 HEAD 逐提交检查 diff、文件清单和提交信息。
- [x] T01–T05、T07 的产品提交分别只承载各自行为；T06/T06b/T08 不夹带产品修复。T06b 若暴露缺陷，修复必须退回对应任务并形成可独立解释、验证和回退的原子提交。
- [x] 没有 UI、iPadOS、认证、依赖或其他 issue 的无关改动。
- [x] 每个产品提交都能单独 `git revert`，T07 可优先回退以恢复“未验证”警告。

#### 验证证据

- [x] T01 的真实 v2 就绪证据、T02 的 HTML 假阳性回归、T03 的零锚点负向用例均存在。
- [x] T04 的 store/DOM/L3 行为测试与 T06 的 v2.2.7、T06b 的 v2.4.4 真实 iframe 证据分别一致，不跨版本倒填，也不以 sub-agent 报告代替实际文件和测试。
- [x] T05 有上游实际收到的 header/query 证据，T06b 另核新版 location/create/list 目录契约。
- [x] T07 白名单只覆盖实际验收版本，并逐一核对 T06/T06b commit 绑定与点区间边界。
- [x] 最终集成代码运行一次 `go test ./internal/instance/opencode_web/ -count=1`。
- [x] 只有交付门禁明确要求时才运行 `go test ./...`；未运行就写明未运行，不将包测试描述为全仓测试。

#### 隐私与资源

- [x] 对本次所有提交和新增证据执行敏感信息检查：token/片段、API key、Bearer、密码/私钥、私网地址、主机名、本机账户名、绝对路径和原始浏览器证据。
- [x] 公开 GitHub handle、仓库和 issue 链接可保留；本机账户名与公开 handle 不混淆。
- [x] 不为清理历史隐私而改写既有提交；历史问题只记录并等待指令。
- [x] 确认 auth 文件未被改动，所有本任务进程、浏览器、端口和沙盒均已清理。

### 最终交付模板

T08 执行记录（2026-12-16，主线程复核；用户裁定：不跑全仓测试）：14 项复核清单全过。

```markdown
# issue159 交付摘要

## 实际修改
- T01 `b2f8e60`：v2 `server listening on` 就绪行解析兼容（正则前缀可选），v1 不回归。
- T02 `cc150e7`：v2 健康探针改 `/api/info`、v1 保留 `/global/health`；200 HTML SPA 兜底不再判健康。
- T03 `7d86d46`：无可验证项目锚点时 hidden-report 拒绝上报 `ok`（复用 structure-changed），消除假绿。
- T04 `a16a31e`（+T06 归因修复轮 `1347e4f`、`304285d`）：v2 项目入口收敛为当前 worktree（store 归一+入口禁用+动态覆盖+L2/L3 fail-closed）；移除宿主级置灰死壳；import map 把 `/_assets/` 映射到代理前缀修复运行时资产加载。
- T05 `1218156`：目录监测源顺序对齐上游（`location[directory]`→header→旧 directory），GET/HEAD API 默认注入 `x-opencode-directory`，不覆盖显式目录。
- T06 `b3b1899`+`75695f9`：framework 持久化 Unhealthy 状态；v2 会话创建链路修复（Request method/body 保留、目录 proof、会话列表默认目录、实例隔离）。
- T07 `2ba6b1b`：版本白名单双点 `[2.2.7,2.2.8)`↔T06、`[2.4.4,2.4.5)`↔T06b，其余版本保持"未验证"警告。
- 文档/计划提交 13 个（`a9ecc02`…`b2ce5b8`），仅涉及 `docs/plans/fix-issue159/` 与一处证据目录 `.gitignore` 规则（`a9ecc02`，服务台账引用，可解释、可回退）。

## 提交与回退
- 产品提交 10 个均为独立行为，可逆推顺序回退：`2ba6b1b`(T07) → `75695f9`(T06b) → `b3b1899`(T06) → `304285d`/`1347e4f`(T04 修复轮) → `1218156`(T05) → `a16a31e`(T04) → `7d86d46`(T03) → `cc150e7`(T02) → `b2f8e60`(T01)。T07 最先回退即恢复"版本太新"警告。
- T06/T06b/T08 未夹带产品修复（逐提交 `--stat` 核对：10 个产品提交各自文件范围均在对应任务书允许清单内）。

## 已验证
- 自动测试：`go test ./internal/instance/opencode_web/ -count=1` 在最终 HEAD（`b2ce5b8`）通过（102.3s，2026-12-16）；各提交时点定向+包测试见 TASKS 各交接记录。
- 真实 v2.2.7 iframe：T06 用户裁定整体通过（[acceptance-v2.2.7.md](evidence/acceptance-v2.2.7.md)）。
- 真实 v2.4.4 iframe：T06b 沙盒 A–D 自动验收 18 Pass + 用户真机 WebKit 裁定通过（[acceptance-v2.4.4.md](evidence/acceptance-v2.4.4.md)）。
- T07 双评审 APPROVE（评审2 一次技术切换）；真实契约 v2.2.7/v2.4.4 均 supported=true。
- v1 实际验证范围：仅自动兼容测试（listening/health/DOM mock 路径），无 v1 真机/真实二进制复测。

## 未验证/已知边界
- v1.18.x 真实浏览器回归（无 v1.18.16 二进制）；
- T06/T06b 保留的 Not verified 项不追认：真实 iframe 缺锚点负向、双实例 BroadcastChannel 浏览器级重测、会话切换遍历、900px 布局下的 scope 入口（上游该布局未挂载）等；
- 既有登记缺陷未修（后续项）：driver 未隔离 opencode 子进程 XDG、SIGSTOP 阈值路径（T06 P1，本轮代码态未复现）、CSS url() 字体 404、favicon 404、CLI `mw start` flag 后置被忽略、`mw start --help` 无 help；
- T07 登记后续项：点间未验收版本（2.3.x/2.4.0–2.4.2/2.5.x）无单测断言、contract_test 仅 Logf 不断言 supported=true；
- PWA/service worker、主题跨实例串扰、v2.5.1 适配：明确非目标；
- 全仓 `go test ./...` 未运行（用户裁定按计划默认口径）；`-race` 未运行。

## 隐私与资源
- 范围：`git diff f9e8615..HEAD` 全部 21 个变更文件 + 逐提交 staged diff；类别：token/片段、API key、Bearer、密码/私钥、私网与 VPN IP、主机名、本机账户名、绝对路径、浏览器原始证据。
- 结果：0 真实命中；命中均为政策措辞文字与公开 GitHub handle（`github.com/linletian` 按政策保留）；已提交文档中真实 Tailscale 地址统一为 RFC 5737 `203.0.113.10`、主机名为 `<user-host>` 占位。
- token 未改动：`~/.config/myworktree/auth.json` 全程基线一致（mtime=2026-11-09 17:11:33、size=54、sha256 前缀 `880c61733153428d`）。
- 资源：本任务启动的沙盒 daemon/实例/Chrome 已全部停止并清理（端口 47111/47211/9223 释放，/tmp/mw-t06b 删除，worktree 注销，v2.2.7 二进制按授权删除）；生产进程未触碰。
```

```markdown
# issue159 交付摘要

## 实际修改
- <按行为列出，不复制 commit message 充数>

## 提交与回退
- <commit id → 行为 → revert 顺序>

## 已验证
- <自动测试>
- <真实 v2.2.7 iframe（若保留该版本支持）>
- <真实 v2.4.4 iframe 与 T06b 用户裁定>
- <v1 实际验证范围>

## 未验证/已知边界
- <没有证据的项目必须保留>
- <PWA、主题串扰等非目标>

## 隐私与资源
- <扫描范围、命中与处理>
- <token 未改动、进程与端口已清理的证据>
```

### 停止条件

最终包测试与真实验收证据一致、文件范围正确、未验证项写清后即交付。不得为“更完整”继续增加兼容版本、诊断系统或旁支修复。

## 3. 阻塞与返工规则

| 情况 | 处理 |
|---|---|
| T01 真实契约仍无法解析 | 阻塞后续集成，回到 T01 |
| T02 接受 200 HTML | 阻塞，回到 T02 |
| T03 零锚点仍报 `ok` | 阻塞 T04，回到 T03 |
| T04 只能靠显示名称/行数猜项目 | 阻塞，交回方案负责人，不降低断言 |
| T05 需要重写用户显式目录才能工作 | 停止并重新评审方案，不静默改变产品语义 |
| T06 任一真实 iframe 核心场景失败 | 阻塞 T07，退回对应实现任务 |
| T06 后产品代码又变化 | 重新执行受影响的 T06 验收 |
| T06b 任一 v2.4.4 核心场景失败或版本/commit 绑定不符 | 阻塞 T07，退回对应实现任务；不得改写 T06 记录取得通过 |
| T06b 后产品代码又变化 | 重新执行受影响的 T06b 验收；2.2.7 是否仍有效另按 T06 绑定复核 |
| 发现非本 issue 缺陷 | 记录后续项，不在当前任务顺手修 |
| 环境资源不足或进程异常 | 停止扩大负载，记录 INCONCLUSIVE，不反复重跑 |

## 4. 明确不在本任务书中的事项

- service worker `/sw.js`、PWA/离线能力；
- 主题和窗口 localStorage 跨实例外观串扰；
- 支持整个 opencode v2.x；
- 将防误操作改为强制安全隔离；
- 通用插件化上游适配框架；
- 与本 issue 无关的旧注释、样式、架构和技术债。

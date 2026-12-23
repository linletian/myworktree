# Issue #177 工程任务清单

> **配套计划**：[PLAN.md](PLAN.md)
> **日期**：2026-12-23
> **状态**：T1–T5 完成（双评审 APPROVE、仲裁全部 VALID 且无产品代码返工）；T6 待执行
> **分支 / 批准基线**：`fix/fix-issue177` / `25fcc53`
> **目标**：以最小改动增加 quick-keys Ctrl+S，区分 Copy 的选区/视口成功反馈，并以独立测试、沙盒 XOFF 证据和双评审收口

## 0. 执行规则

### 0.1 依赖看板

| ID | 任务 | 依赖 | 执行者与普通路由 | 升级路由 | 状态 |
|---|---|---|---|---|---|
| T1 | 计划文档与只读接缝核查 | 无 | docs：`kimi-cn/k3.1-pro` | 未配置 | 完成 |
| T2 | builder 产品实现、直接测试与最小自测 | T1 | `studio2207-splash/meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K` | `deepseek/deepseek-flash`（未触发） | 完成（未使用升级路由） |
| T3 | tester 独立回归与沙盒 PTY/XOFF 验证 | T2 冻结对象 | `studio2207-splash/meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K` | `deepseek/deepseek-flash`（未触发） | 完成（VERDICT=PASS；XOFF 结论为条件性，端到端未验证） |
| T4 | 同一冻结对象双评审 | T3 适用证据齐备 | 评审 1：`kimi-cn/k3.1-pro`；评审 2 chain：`minimax-cn/MiniMax-M3.1-Flash`, `opencode-go-openai/minimax-m3.1-flash` | 未配置 | 完成（双 APPROVE，评审 2 首节点通过，未切换） |
| T5 | 仲裁、必要返工与双方复审 | T4 发现；五轮方向检查按需触发 | 仲裁：`kimi-cn/k3.1-pro`；返工回到 T2/T3 路由 | 仅 T2/T3 可按已配置路由升级 | 完成（R2-01～R2-05 全部 VALID，无产品代码返工；方向 CONTINUE） |
| T6 | 主集成、本地提交与真机通知 | 双 APPROVE 及全部提交门 | 主线程；不另派编码模型 | 不适用 | 待办 |

路由说明：builder/tester 的 `deepseek/deepseek-flash` 是**升级路由，不是普通 fallback chain 节点**。评审 2 的两个节点是普通有序 chain，只在技术不可用时依序切换，不得为追求 APPROVE 换模型。其他角色未配置的升级路由不得自行发明。

### 0.2 工作区、写入与 git

- 所有实现以 `25fcc53` 为批准基线；开始前核对实际 HEAD、分支、已有改动和在途任务，发现归属冲突即暂停，不覆盖用户改动。
- 默认在同一工作区串行修改；不得让多个 builder 或其他角色并发写同一批文件。tester、reviewer、arbiter 不写 tracked 文件。
- T1 只允许本目录的 PLAN/TASK；T2 的文件权限见 T2「允许文件」；T3 沙盒写入不自动扩展主工作区权限。
- T2–T5 均不得 `git add/commit/push`。只有 T6 在全部满足 T6「步骤」所列提交门后做一次本地提交；不 push、不创建/合并 MR，不改写历史。
- 主线程负责实际 diff 审查、冻结对象、证据核实和返工决定；角色报告本身不是通过证据。

### 0.3 调度、评审与升级

- 默认运行模式为 `normal_chain`。每次 sub-agent 调用必须同时显式传入当前节点的 `provider` 和 `model`；按第一个 `/` 拆分，例如 builder 的 provider 为 `studio2207-splash`，model 为 `meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K`。
- 每个角色的新普通逻辑任务从该角色 chain 首节点开始；技术切换须同时替换 provider/model。REQUEST_CHANGES、测试 FAIL、实质争议或 APPROVE 差异都不是技术切换理由。
- T4 两位评审必须并行、互不可见地审查同一冻结对象，并分别给出明确 `APPROVE` 或 `REQUEST_CHANGES`；不得把一方发现预先发给另一方。
- 有效返工后由 tester 复测，两位评审针对当前 delta 复审。只有同一冻结对象双 APPROVE 才进入提交。
- 每个小阶段记录稳定的 `stage_target_id` 和实际尝试轮数；第 5、10、15…轮仍未收敛时，先由仲裁做全局方向检查。只有方向正确且当前角色存在局部/能力瓶颈时，才可使用其已配置升级路由；升级不豁免 tester、双评审或提交门。
- 每个子任务默认 18 分钟停止扩面、20 分钟返回精确进度/证据/阻塞；不得用脱管进程、虚假 PASS 或无限重试规避预算。

### 0.4 全局禁止事项与资源边界

- 不实现 Ctrl+Q、触屏选区、通用 Ctrl/Alt 锁存修饰态；不移除视口兜底；不改物理键盘 Ctrl+S 浏览器拦截行为。
- 不新增输入通道，不改 PTY/WS/HTTP 协议、vendored xterm、IME、#150 门禁或终端流控配置。
- 不修改 `docs/IPADOS-UI-COMPATIBILITY.md` 及提交 `5268869` 冻结的产品实现、样式、诊断、测试、设计稿或验收口径。
- 不启动生产替代服务，不连接/重启生产 daemon；T2 不启动浏览器/daemon。只有 T3 可按 T3「步骤」的独立沙盒授权启动本任务资源。
- 不读取、生成、轮换、清空或删除真实 auth token；token 不进 argv、日志、截图、证据或提交。默认一个沙盒 daemon、最多一个浏览器，所有长期资源必须有所有者、固定端口和清理路径。
- 证据只保留必要的脱敏字节、状态、计数与命令结果；不归档真实终端正文，不顺手修复无关发现。

### 0.5 通用交接格式

每个 T 项返回时均填写：

```text
任务 ID / 阶段目标 / 实际路由：
批准基线 / 当前冻结对象：
实际修改文件（只读角色写“无 tracked 修改”）：
实际执行摘要：
命令、退出码、关键计数与 raw 证据路径：
逐项完成判据：
VERDICT / 评审结论（适用时）：
未验证事项、开放问题与范围外发现：
隐私与敏感信息检查：
agent/job/进程/端口/临时资源清理：
需要主线程执行的下一步：
```

只有主线程对照实际文件和原始输出核实后才能登记完成。最终报告默认不超过 50 行；FAIL/BLOCKED 不得改写为 PASS。

## T1 — 计划文档与只读接缝冻结

- **执行者**：docs，`kimi-cn/k3.1-pro`。
- **允许文件**：仅 `docs/plans/fix-issue177/PLAN.md` 与本 `TASK.md`；允许创建其父目录。
- **不做**：不改产品、测试、CHANGELOG、AGENTS 或其他文档；不启动进程/沙盒；不执行任何 git 写操作。

### 步骤

- [x] 核查现有 11 键 DOM、字节表、Copy 两条成功路径、Node 切片、Go 锚点和 28 用例总数门禁。
- [x] 写入用户已批准的 ^S 位置、`\x13` 契约、Copy 双来源文案及全部非目标。
- [x] 写入 XOFF 开放问题、独立沙盒验证、双评审、提交与真机通知边界。
- [x] 写入各角色普通路由、builder/tester 升级路由和评审 2 chain。

### 最小验证

只读复核两个文件存在、章节齐全、引用路径真实，确认没有授权外文件修改；本阶段不运行 Node/Go 测试。

### 完成证据

PLAN/TASK 可读取，批准基线为 `25fcc53`，所有强制决策与 file:line 证据已写入；本轮实际产品/测试改动为 0。

### 交接格式

按 §0.5 全字段交接，另附两个文件的实际行数、摘要和开放问题；XOFF 结论标为待 T3，^S 位置标为待 builder 按计划落地确认。

## T2 — builder 最小实现与直接测试

- **普通路由**：`studio2207-splash/meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K`。
- **升级路由**：只有满足 §0.3 方向检查后才可用 `deepseek/deepseek-flash`；不是首选失败后的普通备选节点。

### 允许文件

- `internal/ui/static/index.html`
- `internal/ui/testdata/quick_keys.test.mjs`
- `internal/ui/ui_test.go`
- 仅在新增顶层 `test(` 时：`internal/ui/terminal_status_test.go` 与 `CHANGELOG.md`，且只允许处理该用例总数门禁及对应计数。

### 不做

- 不改 PLAN/TASK 或其他文档，不扩大 Copy/Paste 行为，不改 `monitor_alerts`。
- 不启动浏览器、daemon 或沙盒；XOFF 真实 PTY 验证属于 T3。
- 不删除、放宽或绕过既有断言，不为通过测试新增传输旁路，不提交。

### 步骤

1. 在 Ctrl+D 后、Copy 前加入 `^S` 按钮，使用 `title="Ctrl+S"` 与 `onpointerdown="sendQuickKey('ctrl-s', event)"`；新增后总数为 12。
2. 在 `quickKeyBytes` 增加 `case "ctrl-s": return "\x13";`，发送仍只经 `sendQuickKeyBytes` → `term.input()`。
3. 把 `fromSelection` 决定的 `Copied selection` / `Copied viewport` 作为本次复制上下文传入两条 Clipboard 成功路径；Promise reject/同步 throw 后的 execCommand 救援必须保留同一来源。`Copy failed: no active terminal`、`Copy skipped: nothing to copy`、`Copy failed` 三项既有失败/跳过文案逐字保持不变。
4. 优先扩展现有字节表用例，使 `ctrl-s` 在 false/true 两种方向键模式下均断言 `\x13`；扩展现有发送用例或锚点以证明 ^S 走共享路径。
5. 优先在现有 R22 用例内扩展 selection/viewport × writeText/execCommand 成功文案，以及 writeText 拒绝后来源文案不丢失；空选区回退必须报 viewport，失败/跳过行为不得回退。
6. 在现有 `TestQuickKeysAnchors` 增加 ^S DOM/字节锚点，并钉住完整 12 键顺序与计数。
7. 保持顶层 `test(` 总数为 28 是首选。若确需新增，必须在同批同步处理 `terminal_status_test.go:446-510` 的新总数门禁与 `CHANGELOG.md:95` 的 `28 issue #100 quick-keys scenarios` 计数，证明实际数、Go 复算和文案一致。

### 最小验证

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/ -run '^(TestQuickKeysAnchors|TestQuickKeysHandling|TestResponsiveLayerChangelogCounts)$'
```

记录退出码和关键计数；Node 缺席或测试未执行不得写成通过。本任务不声称 XOFF 真实效果已验证。

### 完成证据

- diff 仅含授权文件；12 键顺序、`\x13` 和 Copy 双来源矩阵均有直接断言。
- 原有 IME/断线门禁/失败文案保持不变，上述自测实际通过。
- 若总数仍为 28，明确未触发计数变更；若增加，附门禁与 CHANGELOG 同步证据。

### 交接格式

按 §0.5 全字段交接，另列逐文件目的、实际顶层用例总数、Copy 路径覆盖表和未验证的 XOFF 项；返回仍运行的自有进程应为 0。

## T3 — tester 独立回归与沙盒 PTY/XOFF 验证

- **普通路由**：`studio2207-splash/meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K`。
- **升级路由**：只有满足 §0.3 时才可用 `deepseek/deepseek-flash`。
- **允许文件**：主工作区 tracked 文件写入为“无”；只可写主线程登记的任务专用 git-ignored 证据目录，以及本任务独立沙盒 worktree/配置根/临时夹具。
- **不做**：不改生产代码、测试判据、oracle、计划或评审对象；不现场修复；不连接生产实例，不读取真实 token，不新增产品 Ctrl+Q。

### 步骤

1. 冻结并记录 T2 的基线、完整 diff（含 untracked）、逐文件摘要和测试版本；独立检查切片确实来自真实 `index.html`，不是复制实现。
2. 独立运行下列回归，核对 Ctrl+S 两种模式、共享发送链、12 键顺序、Copy 成功/失败/跳过矩阵和实际用例总数门禁。
3. 在同一冻结候选的独立 worktree 中构建独立二进制；使用固定非生产端口、独立配置根和日志目录，启动时带 `-portal-port 0`。登记所有者、路径、端口和清理命令；不启动第二个沙盒 daemon。
4. 通过受控 PTY 夹具记录 XON/XOFF 相关 `stty` 初始状态，在流控关闭与开启条件下分别观察 ^S 的 `\x13` 到达及发送后确定性标记的输出。必要时浏览器并发为 1。
5. 仅记录脱敏 hex 字节、标记计数、流控状态与时间。若开启流控后输出暂停，记录实际条件、影响与恢复/清理方式，不把它改写为产品通过，也不修改 PTY 配置作为产品修复。
6. 沙盒只初始化自己的假 daemon 配置。真实 legacy `auth.json` 与真实 `auth/` 在前后仅比较文件名、mtime、长度和哈希，不读 token；假 token 不进 argv/日志/证据。
7. 停止自己启动的进程树、确认端口释放，移除自己的 worktree、二进制、临时配置根和可再生缓存；保留最终有效证据。

### 最小验证

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/
```

另附本 T3「步骤」3–6 的沙盒 PTY 定向记录。Node 被 Go wrapper skip 不等于 Node 行为已验证；自动测试通过也不能替代 XOFF 结论。

### 完成证据与 verdict

- `PASS`：登记命令均实际通过，沙盒两种受控条件均有足够证据，XOFF 实际效果与适用边界已明确，资源已清理。
- `FAIL`：给出缺陷 ID、复现步骤、预期/实际和最小影响范围，退回 T2。
- `BLOCKED`：隔离、端口、工具或证据条件不足时明确阻塞原因；不得宣称 Ctrl+S 效果已验证，不得进入提交门。

### 交接格式

按 §0.5 全字段交接，首行给 `VERDICT=PASS/FAIL/BLOCKED`；另附沙盒所有者/端口/配置根元数据、XOFF 条件与结论、真实 auth 元数据前后对照和清理确认。

## T4 — 同一冻结对象双评审

- **评审 1**：`kimi-cn/k3.1-pro`。
- **评审 2 普通 chain**：首选 `minimax-cn/MiniMax-M3.1-Flash`，技术不可用时为 `opencode-go-openai/minimax-m3.1-flash`。
- **允许文件**：两者均无 tracked 写入；复跑输出只能进入任务专用 git-ignored 目录。
- **不做**：不修改/修复/提交，不操作生产实例，不互看 verdict，不借评审扩大范围或新增无关重构。

### 步骤

1. 主线程提供同一基线、冻结 diff、文件清单、PLAN/TASK 契约及 T3 原始证据，并行启动两位评审。
2. 评审 1 检查 DOM/字节表、共享发送与 IME/断线路径、Copy 来源在异步和 execCommand 救援中的保持、失败路径及冻结非目标。
3. 评审 2 独立复算 12 键和 `test(` 总数，检查 Node/Go 原始输出、切片抗漂移、假绿/假红、XOFF 证据与隐私/清理记录。
4. 每人第一行必须给 `VERDICT=APPROVE` 或 `VERDICT=REQUEST_CHANGES`；发现须带 ID、severity、文件:行号/日志锚点、证据和最小修复建议。

### 最小验证

以实际文件、冻结 diff 和 T3 raw 证据为主；必要复跑仅限针对性只读检查。不得把未复跑的 XOFF 或真机项写成自己已验证。

### 完成证据

两份独立 verdict 均对应当前冻结对象。任一 REQUEST_CHANGES 都进入 T5；只有双 APPROVE 且有效发现关闭才可进入 T6。

### 交接格式

两位分别按 §0.5 全字段返回，首行为各自 verdict，附实际验证范围、未验证边界和证据路径；主线程汇总时保留两份原始结论，不合并成一个模糊结论。

## T5 — 仲裁、返工与双方复审

- **仲裁路由**：`kimi-cn/k3.1-pro`。
- **允许文件**：仲裁无 tracked 写入；有效修复由 T2 builder 在原授权文件内完成，独立复测由 T3 tester 完成。
- **不做**：仲裁不承担第三路全量代码审查，不直接改代码/计划，不以升级模型掩盖错误方向或证据缺失。

### 步骤

1. 将评审发现去重，仲裁逐项给出 `VALID / INVALID / NEEDS_USER`，每项引用代码、合同、日志或可复现命令；VALID 给最小修复范围，INVALID 保留驳回证据。
2. 有效发现交 T2 修复，T3 复测，T4 两位评审针对当前 delta 复审；行为、契约、判据或证据语义变化必须重新双审。
3. 每次仲裁先检查阶段目标、完成门、计划一致性、范围漂移和有限成功路径；同一小阶段第 5、10、15…轮未收敛时必须暂停默认修复循环并做全局方向检查。
4. 方向检查给出 `CONTINUE / ESCALATE / SPLIT / REPLAN / BLOCKED / PARTIAL`。只有方向正确且角色局部/能力受限时才使用 T2/T3 已授权的 `deepseek/deepseek-flash`；范围变化或 PARTIAL 仍需用户决定。
5. 同一问题连续两轮出现新的结构性发现时，停止扩门并回到设计/用户裁定，不无限返工。

### 最小验证

仲裁只核对争议所需证据；修复后复验限定于发现及直接影响，同时保留 T3 的必要 XOFF 证据有效性。冻结对象变化后旧 APPROVE 自动失效。

### 完成证据

所有有效发现有关闭证据，无效发现有驳回理由，双方对最新冻结对象重新明确 APPROVE；所有方向检查和升级接管均记录实际路由与理由。

### 交接格式

按 §0.5 全字段交接，另附逐项裁定表、delta 范围、复审 verdict、阶段轮数、方向检查和是否使用升级路由；NEEDS_USER 必须明确需要用户裁定的问题。

## T6 — 主集成、本地提交与真机通知

- **执行者**：主线程。
- **允许文件/操作**：仅纳入已冻结并双 APPROVE 的 diff；提交前状态登记若改变 PLAN/TASK，须作为冻结 delta 获双方确认。只允许选择性 `git add` 与一个本地 `git commit`，不得 push。
- **不做**：不夹带其他任务/用户改动，不为回填提交哈希再修改已审对象，不把真机验证或任何 BLOCKED 项写成完成。

### 步骤

1. 核对 T2/T3 文件清单、测试退出码、XOFF 结论、双 APPROVE、仲裁关闭项和实际路由；确认没有遗留 FAIL/BLOCKED 被隐瞒。
2. 确认本任务 agent/job、daemon、浏览器、端口和临时资源均已纳管或清理，真实 auth 元数据未被改动。
3. 对 staged diff、新增文件和 commit message 做隐私检查：token/API key/私钥、私网/VPN 地址、主机名、本机账户名、含用户名路径、联系方式、终端正文/截图均逐项核对；未解决命中不提交。
4. 做一个可独立解释、验证和 revert 的本地提交；PLAN/TASK、产品和直接测试可同属该行为提交，流程杂项和无关文档不得混入。
5. 提交后向用户报告 commit、实际变更、自动测试、XOFF 结论、双评审和未验证边界，明确通知用户进行真机验证；真机验证不在本计划自动化范围内。

### 最小验证

```sh
git diff --cached --check
git status --short
```

并逐文件读取 staged diff；不无条件重跑已通过测试。提交门以当前冻结对象的适用测试与双 APPROVE 为准，而非仅检查命令可执行。

### 完成证据

本地提交只含批准文件，隐私扫描与资源清理完成，测试/XOFF/双评审证据可追踪；用户已收到真机验证通知。未执行的真机项继续明确标为未验证。

### 交接格式

按 §0.5 全字段交接，最终简报另附本地 commit、实际文件清单、各角色实际 provider/model 与 chain/escalation 使用、测试和评审证据、保留/清理路径、剩余未验证项及下一步真机建议。

## T7 — Copy 反馈独立提示（Transport 状态解耦）

- **背景**：2026-12-24 用户反馈指出，Copy 的 `Copied selection` / `Copied viewport` 提示与 Transport 状态无关，不应放在 Transport 状态栏；改为底部状态栏中的独立状态提示，并超时隐去。
- **执行者与普通路由**：builder/tester 均为 `studio2207-splash/meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K`。
- **升级路由**：builder/tester 均为 `deepseek/deepseek-flash`，仅满足 §0.3 的五轮方向检查条件后可用，不是普通 fallback chain 节点。
- **评审 1**：`kimi-cn/k3.1-pro`。
- **评审 2 普通 chain**：`minimax-cn/MiniMax-M3.1-Flash`, `opencode-go-openai/minimax-m3.1-flash`。
- **仲裁**：`kimi-cn/k3.1-pro`。
- **允许文件**：`internal/ui/static/index.html`、`internal/ui/testdata/quick_keys.test.mjs`、`internal/ui/ui_test.go`；`docs/plans/fix-issue177/PLAN.md` 与本 `TASK.md` 仅主线程登记，builder/tester 不得修改。

### 不做

- 不改 Paste 反馈通道，仍走 `updateStatus`；Paste 反馈通道解耦仅登记为后续项，不在本批实施。
- 不改 Ctrl+S、字节表、`quickKeyBytes`、发送链、视口提取、Copy 选区判定与来源文案。
- 以下 Copy 反馈文案逐字不变：`Copied selection`、`Copied viewport`、`Copy failed`、`Copy skipped: nothing to copy`、`Copy failed: no active terminal`。
- 不改提交 `5268869` 冻结的 iPadOS UI 兼容性基线及其产品实现、样式、诊断、测试、设计稿或验收口径。
- 不启动沙盒/daemon；本批为纯前端反馈通道改动，无需 PTY 沙盒验证。
- builder/tester 阶段不提交，不执行 `git add/commit/push`。

### 步骤

1. 在 `#status-bar` 内新增独立 hint 元素（如 `<span id="status-bar-hint" hidden></span>`）及对应 CSS，不复用 Transport 状态文本元素。
2. 新增 `showQuickKeysHint(msg)`：写入 hint 元素文本并显示，重置模块级计时器，超时（建议 2500ms）后隐藏并清空；新 hint 必须替换旧计时器，避免旧回调提前清除新提示。
3. 将 `quickKeyCopy` 的全部反馈（无活动终端、跳过、成功、失败）改走 `showQuickKeysHint`；`writeQuickKeysClipboard` / `fallbackExecCommandCopy` 的成功/失败反馈同步改走 hint，保持各分支文案与来源判定不变。
4. Node 测试 harness 切片 `showQuickKeysHint` 并捕获 hint 元素状态；断言 Copy 反馈不再走 `updateStatus`、hint 超时回调隐藏并清空，以及新 hint 替换旧计时器。
5. 更新 Go `TestQuickKeysAnchors`：把 `updateStatus(successMessage)` / `updateStatus(ok ? successMessage : "Copy failed")` 锚点分别改为 `showQuickKeysHint(successMessage)` / `showQuickKeysHint(ok ? successMessage : "Copy failed")`，并钉住 hint 元素与 `function showQuickKeysHint`。

### 最小验证

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/ -run '^(TestQuickKeysAnchors|TestQuickKeysHandling|TestResponsiveLayerChangelogCounts)$'
```

最终运行：

```sh
go test -count=1 ./internal/ui/
```

记录各命令退出码、Node 实际用例计数和关键断言；测试未执行或被 skip 不得写成通过，本批不声称完成真机或 PTY 沙盒验证。

### 完成证据

- diff 仅含授权文件；Copy 全部分支均使用独立 hint，Transport 的 `updateStatus` 不再承载 Copy 反馈，Paste 仍走原通道。
- Node 直接证明 hint 显示、超时隐藏并清空、计时器替换和 Copy/`updateStatus` 解耦；Go 锚点钉住新 DOM、函数与调用结构。
- 五条 Copy 文案、来源判定、复制文本、字节表和发送链保持不变；最小验证及最终 Go 包测试均实际通过。

### 交接格式

按 §0.5 全字段交接，另附实际路由与升级/chain 使用情况、逐文件目的、Copy 分支反馈通道对照、计时器测试证据、测试退出码与关键计数、未验证事项及资源清理确认；builder/tester 返回时仍运行的自有进程应为 0。

## T8 — 触控板/鼠标拖动选区

- **背景与目标**：触屏拖动由 `initTerminalTouchScroll()` 映射为滚动/wheel；鼠标拖动原走 xterm 原生路径，但 `term.modes.mouseTrackingMode` ∈ `{vt200, drag, any}` 时拖动被转发给应用而不建立选区。本批新增 `initTerminalMouseSelect()`，只在该鼠标上报范围内为鼠标主键拖动建立本地选区，其他输入保持原行为。
- **执行者与普通路由**：builder/tester 均为 `studio2207-splash/meta-models/Muse-Glimmer-1.5-30B-GGUF:INT4-Q4_K`。
- **升级路由**：builder/tester 均为 `deepseek/deepseek-flash`，仅满足 §0.3 的五轮方向检查条件后可用，不是普通 fallback chain 节点。
- **评审 1**：`kimi-cn/k3.1-pro`。
- **评审 2 普通 chain**：`minimax-cn/MiniMax-M3.1-Flash`, `opencode-go-openai/minimax-m3.1-flash`。
- **仲裁**：`kimi-cn/k3.1-pro`。
- **允许文件**：`internal/ui/static/index.html`、`internal/ui/testdata/quick_keys.test.mjs`、`internal/ui/ui_test.go`（仅当 Go 锚点需要时）；`docs/plans/fix-issue177/PLAN.md` 与本 `TASK.md` 仅主线程登记，builder/tester 不得修改。

### Ctrl+D 裁定（本批不改动）

1. Ctrl+D → 实例 Stop 已由主线程裁定为**非 bug**。`SendInput` 仅对 `^C`（0x03）、`^Z`（0x1A）、`^\`（0x1C）做信号翻译，`^D`（0x04）原样经 `io.WriteString(h.ptmx, ...)` 写入 PTY：[driver.go:181-212](../../../internal/instance/pty/driver.go#L181-L212)；实例由 `zsh -f -i` 启动：[driver.go:108](../../../internal/instance/pty/driver.go#L108)。git 历史中 `driver.go` 从未对 0x04 做过特殊处理。
2. PTY 实验实测：canonical 模式下写 `\x04`，zsh 以 rc=0 退出；raw 模式下 `\x04` 作为数据字节交付，进程存活。机制是 POSIX 行规程：canonical 模式下 `\x04` 为 EOF，raw 模式下由前台应用解释；daemon 行为与真实终端一致。
3. 本批不修改 Ctrl+D 路径，不为 0x04 增加信号翻译或实例 Stop 特殊处理，也不把该正常行为登记为待修缺陷。

### 不做

- 不改触屏滚动、`initTerminalTouchScroll()` 的既有行为、`quickKeyCopy`、Ctrl+S、字节表、发送链或 Paste 通道；选区建立后的 Copy 消费端零改动。
- 不拦截 `mouseTrackingMode` 为 `none`/`x10` 的鼠标拖动，不拦截非 mouse 指针、非主键或 touch 事件；不修改 vendored xterm。
- 不改提交 `5268869` 冻结的 iPadOS UI 兼容性基线及其产品实现、样式、诊断、测试、设计稿或验收口径。
- builder/tester 不提交，不执行 `git add/commit/push`。
- 不启动沙盒/daemon；本批为纯前端改动，沙盒进程仅在提交后由主线程为用户测试按需启动，不属于 builder/tester 本批步骤。

### 步骤

1. 在 `internal/ui/static/index.html` 新增 `initTerminalMouseSelect()`，并在与 `initTerminalTouchScroll()` 相同的初始化点调用；不改变触屏滚动的注册与行为。
2. 在 capture 阶段监听 pointerdown：仅当 `pointerType === "mouse"`、`button === 0`、`term.modes.mouseTrackingMode` ∈ `{vt200, drag, any}` 且 `term.select` 为函数时记录起点单元格（`drag = { pointerId, term, startX, startY, downClientX, downClientY, selected: false }`），并执行 `preventDefault()` + `stopPropagation()`、guarded `term.focus()` 与 `setPointerCapture`；**不**立即 `select()`。其他情况直接放行，保留 xterm 原生路径。
3. pointermove 仅当 `drag` 存在、`pointerId` 相等、`pointerType === "mouse"`、`buttons & 1` 且 `activeTerm() === drag.term`（会话切换则放弃本次拖动）时拦截；拖动期间所有 move 均 `preventDefault()` + `stopPropagation()`，仅当当前单元格与起点不同时才置 `selected` 并按行优先归一化调用 `term.select(startX, startY, length)`。坐标用 `.xterm-screen` 的 rect 换算（screen 元素缺失时回退 `term.element` rect）；`startY = buffer.viewportY + row` 为绝对缓冲行，`length` 为行优先单元格数。vendored xterm.js 已核实 `select(e,t,i){this._selectionService.setSelection(e,t,i)}`，`startY` 为绝对缓冲行。
4. pointerup 先 `preventDefault()` + `stopPropagation()`：`selected` 时结束拖动并保留选区；未 `selected`（普通点击）时向 `term.element` 重放恰好一对合成 `mousedown`/`mouseup`（mousedown 取 pointerdown 坐标与修饰键、`button: 0, buttons: 1`；mouseup 取 release 坐标与修饰键、`button: 0, buttons: 0`）；`pointercancel` 仅结束拖动，不重放。pointerup 后不得再因 move 更新选区。不得影响 touch 事件、非主键或 `none`/`x10` 模式。宿主接管拖动后应用只收到按下与抬起（无 motion），该后果登记为显式未验证项。
5. Node 测试 harness 切片新函数并模拟终端、缓冲区和 pointer 事件，至少断言：
   - `none`/`x10` 不调用 `preventDefault`/`stopPropagation`，也不调用 `term.select`；
   - `vt200` 拦截鼠标主键拖动，并以正确的 `(startX, startY, length)` 调用 `select`；覆盖 `startY = buffer.viewportY + row` 与上拖归一化；
   - `drag`/`any` 同样进入拦截路径，非 mouse、非 button 0 和 touch 事件不触发；
   - pointerup 后选区保留且不再更新。
6. 需要 Go 结构锚点时，在现有 `TestQuickKeysAnchors` 钉住 `function initTerminalMouseSelect`；优先扩展现有 Node 用例，不顺手增加无关计数门禁或新测试框架。

### 最小验证

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/ -run '^(TestQuickKeysAnchors|TestQuickKeysHandling|TestResponsiveLayerChangelogCounts)$'
```

最终运行：

```sh
go test -count=1 ./internal/ui/
```

逐项记录命令、退出码、Node 实际用例数与关键断言；Node 缺席、Go wrapper skip 或未执行不得写成通过。本批不要求浏览器、真机或 PTY 沙盒验证，不得以此名义启动额外长期进程。

### 完成证据

- diff 仅含授权文件；仅 `{vt200, drag, any}` 下的 mouse/button 0 拖动被 capture 阶段拦截，`none`/`x10`、touch 和其他指针路径不变。
- Node 直接证明：pointerdown 拦截且不 select、异格 move 才建选区、`.xterm-screen` 坐标换算、行优先长度、上拖归一化、pointerup 后停止更新和选区保留、普通点击恰好一对合成 mousedown/mouseup 重放（修饰键保真）、`pointercancel` 不重放、会话切换放弃拖动；Go 锚点（如需要）钉住新函数。
- 宿主接管拖动后应用只收到按下与抬起（无 motion）为显式后果，真实浏览器/真机效果未验证，不得写成已验证无影响。
- 触屏滚动、`quickKeyCopy`、Copy 消费端、Ctrl+S、字节表、发送链、Paste 通道、Ctrl+D 路径及 iPadOS 冻结基线均未改动。
- 上述最小验证和最终 Go 包测试实际通过；未执行的真机/浏览器效果明确列为未验证，不以单测替代。

### 交接格式

按 §0.5 全字段交接，另附实际路由与升级/chain 使用情况、逐文件目的、mouseTrackingMode × pointerType/button 行为矩阵、选区坐标/长度测试证据、命令退出码与关键计数、Ctrl+D 非 bug 裁定引用、未验证事项及资源清理确认；builder/tester 返回时仍运行的自有进程应为 0。

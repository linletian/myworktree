# Issue #177 开发计划：quick-keys 增加 Ctrl+S 并区分 Copy 来源

> **日期**：2026-12-23
> **状态**：T1–T5 已完成（双评审 APPROVE、仲裁裁定 R2-01～R2-05 全部 VALID 且均为交付口径/证据登记/状态文档类，无产品代码返工）；T6 本地提交与真机通知待执行
> **Issue**：[linletian/myworktree#177](https://github.com/linletian/myworktree/issues/177)
> **分支 / 批准基线**：`fix/fix-issue177` / `25fcc53`
> **配套任务**：[TASK.md](TASK.md)
> **本文效力**：约束本 issue 的实现、验证、评审和本地提交；本轮文档起草不授权任何代码或测试修改

## 0. 目标与完成门

### 0.1 用户结果

1. quick-keys 面板新增显示为 `^S` 的字节键，`title="Ctrl+S"`，通过既有 `sendQuickKey('ctrl-s', event)` 路径向活动 PTY 发送 `\x13`（0x13 / DC3）。
2. 新键固定放在 Ctrl+D 之后、Copy 之前，保持字节键与 Copy/Paste 分组；面板由 11 键变为 12 键。
3. Copy 保留“非空选区优先、否则复制当前视口”的既有行为，但成功反馈按实际文本来源区分：选区为 `Copied selection`，视口为 `Copied viewport`。
4. 两种 Clipboard 写入路径及 `writeText` 拒绝后的救援路径都保留同一来源文案；失败和跳过文案不变。
5. Ctrl+S 不新增传输通道，继续复用既有 IME 组合排队、共享 `onData` 门禁和 #150 断线输入阻断。

### 0.2 完成定义

- DOM、完整键序、12 键总数和 `ctrl-s → \x13` 均有直接测试；两种 `applicationCursorKeysMode` 状态都断言返回 `\x13`。
- Copy 的 selection/viewport × `writeText`/`execCommand` 成功矩阵及拒绝后救援均断言正确来源文案。
- 既有失败、跳过、视口提取、IME、输入可用性和其他 quick-keys 用例不回退。
- `node --test internal/ui/testdata/quick_keys.test.mjs` 与受影响 Go 锚点测试通过；最终再运行 `go test -count=1 ./internal/ui/`。
- tester 在独立沙盒完成 §5.3 的 PTY/XOFF 定向验证并记录实际结论。结论未出或不明确时，不得宣称“Ctrl+S 效果已验证”，也不得把本计划全部完成门标为满足。
- 同一冻结对象经双评审明确 `APPROVE` 后才允许本地提交；不自动 push。提交后通知用户进行真机验证，真机验证不属于本计划自动化范围。

## 1. 范围、非目标与停止条件

### 1.1 后续实现允许修改的文件

- `internal/ui/static/index.html`：新增 ^S DOM/字节表项，并传递 Copy 来源对应的成功文案。
- `internal/ui/testdata/quick_keys.test.mjs`：扩展现有字节表、发送和 R22 Copy 用例。
- `internal/ui/ui_test.go`：扩展 `TestQuickKeysAnchors` 的 DOM、键序/计数和字节锚点。
- 仅在新增顶层 `test(` 时，同步处理 `internal/ui/terminal_status_test.go` 的用例总数门禁与 `CHANGELOG.md` 中 `28 issue #100 quick-keys scenarios` 的计数；优先采用不新增顶层用例的方案。
- `docs/plans/fix-issue177/PLAN.md`、`TASK.md`：仅主线程或获授权的 docs 角色登记状态，builder/tester 不得修改。

### 1.2 明确不做

- 不实现 Ctrl+Q（`\x11` / XON），不新增与其配对的 UI 或产品行为。
- 不实现自研触屏选区，不去掉视口兜底，不实现通用 Ctrl/Alt 锁存修饰态。
- 不改变物理键盘 Ctrl+S 的浏览器拦截行为；本任务只增加 quick-keys 面板入口。
- 不修改 vendored xterm、PTY/WS/HTTP 协议、终端流控配置、输入门禁或 IME 算法，不新增传输通道。
- 不修改冻结的 iPadOS UI 兼容性基线：[docs/IPADOS-UI-COMPATIBILITY.md](../../IPADOS-UI-COMPATIBILITY.md)（提交 `5268869`）及其产品实现、样式、诊断、测试、设计稿和验收口径。
- 不顺手修改 `monitor_alerts`、无关 Copy 文案、历史计划或其他 UI；发现其他问题只登记。

### 1.3 停止条件

- 需要删除视口兜底、放宽既有断言、改变失败文案或扩大文件范围才能通过时，停止并交主线程/用户裁定。
- 沙盒无法提供独立 worktree、独立二进制、固定非生产端口和独立配置根，或与生产资源冲突时，停止沙盒验证；不得改用生产 daemon 或真实认证配置。
- XOFF 验证未执行、证据不足或结果不明确时，保留开放状态，不以字节表单测代替真实 PTY 效果结论。
- 达到 §5 全部门禁、双 APPROVE 和本地提交后停止；真机反馈另按用户指令处理。

## 2. 已核实事实与证据边界

以下均为批准基线工作树的只读核查结果，本计划未重新运行测试：

1. 现有面板 DOM 为 11 键，顺序为 Esc、Tab、Shift+Tab、Up、Down、Left、Right、Ctrl+C、Ctrl+D、Copy、Paste：[index.html:2607-2620](../../../internal/ui/static/index.html#L2607-L2620)。
2. `quickKeyBytes()` 当前只有 Esc/Tab/Shift+Tab、四方向键、Ctrl+C/D，未知键返回 `null`，没有 `ctrl-s`：[index.html:5280-5293](../../../internal/ui/static/index.html#L5280-L5293)。
3. `sendQuickKey()` 实时读取方向键模式并调用共享发送函数：[index.html:5424-5431](../../../internal/ui/static/index.html#L5424-L5431)；`sendQuickKeyBytes()` 最终只经 `term.input()`：[index.html:5405-5422](../../../internal/ui/static/index.html#L5405-L5422)。
4. `extractViewportText()` 读取 `buffer.active` 的当前视口，逐行去尾空白、删除尾部空行并以换行连接：[index.html:5493-5504](../../../internal/ui/static/index.html#L5493-L5504)。
5. `quickKeyCopy()` 已计算 `fromSelection`，但它只决定是否回退，调用写剪贴板函数时未透传：[index.html:5693-5715](../../../internal/ui/static/index.html#L5693-L5715)。`hasSelection()` 为真但 `getSelection()` 为空字符串时仍应归为非空选区不可用，使用视口来源。
6. `writeQuickKeysClipboard()` 和 `fallbackExecCommandCopy()` 两条成功路径均只报 `Copied`：[index.html:5727-5744](../../../internal/ui/static/index.html#L5727-L5744)、[index.html:5751-5768](../../../internal/ui/static/index.html#L5751-L5768)；产品代码中 `Copied` 的仅两处为 [index.html:5737](../../../internal/ui/static/index.html#L5737) 与 [index.html:5768](../../../internal/ui/static/index.html#L5768)。
7. 现有 Node 覆盖：字节表 [quick_keys.test.mjs:223-240](../../../internal/ui/testdata/quick_keys.test.mjs#L223-L240)，发送路径 [quick_keys.test.mjs:242-261](../../../internal/ui/testdata/quick_keys.test.mjs#L242-L261)，视口提取 [quick_keys.test.mjs:531-551](../../../internal/ui/testdata/quick_keys.test.mjs#L531-L551)，Copy 主矩阵 [quick_keys.test.mjs:553-594](../../../internal/ui/testdata/quick_keys.test.mjs#L553-L594)。其中 [第 565 行](../../../internal/ui/testdata/quick_keys.test.mjs#L565) 与 [第 587 行](../../../internal/ui/testdata/quick_keys.test.mjs#L587) 仍期望 `["Copied"]`；现有视口分支只断言文本，未断言成功来源文案。
8. Go `TestQuickKeysAnchors` 只钉部分键与字节，不钉完整键序/总数：[ui_test.go:2150-2189](../../../internal/ui/ui_test.go#L2150-L2189)、[ui_test.go:2266-2279](../../../internal/ui/ui_test.go#L2266-L2279)；Copy 结构锚点见 [ui_test.go:2431-2447](../../../internal/ui/ui_test.go#L2431-L2447)。
9. JS 测试直接切片真实页面，Go 通过 `TestQuickKeysHandling` 调用 Node：[terminal_status_test.go:386-410](../../../internal/ui/terminal_status_test.go#L386-L410)。页面由 `go:embed static/*` 嵌入：[ui.go:11-20](../../../internal/ui/ui.go#L11-L20)。
10. 当前 quick-keys 文件有 28 个顶层 `test(`；[terminal_status_test.go:446-510](../../../internal/ui/terminal_status_test.go#L446-L510) 会把该总数与 [CHANGELOG.md:95](../../../CHANGELOG.md#L95) 的 `28 issue #100 quick-keys scenarios` 对齐。新增顶层用例不是孤立的 `.mjs` 修改。

`\x13` 同时是终端软件流控字符 XOFF。若后端 PTY/终端启用了相应流控，发送后输出可能暂停；这是必须由沙盒实测回答的开放问题，当前没有可宣称的真实效果结论。

## 3. 产品契约与实现不变量

### 3.1 Ctrl+S

1. 新按钮的可见文本为 `^S`，`title="Ctrl+S"`，事件绑定必须是 `onpointerdown="sendQuickKey('ctrl-s', event)"`，不得改为 `onclick`。
2. 完整顺序固定为：Esc → Tab → Shift+Tab → Up → Down → Left → Right → Ctrl+C → Ctrl+D → **Ctrl+S** → Copy → Paste，共 12 键。builder 按此位置落地，不自行改位。
3. `quickKeyBytes("ctrl-s", false)` 与 `quickKeyBytes("ctrl-s", true)` 都必须返回 `"\x13"`；该值不受方向键模式影响。
4. 发送链保持 `sendQuickKey` → `sendQuickKeyBytes` → `term.input()`。组合输入期间沿用每 session 队列，断线时沿用 #150 阻断，不新增直写 WS、HTTP POST 或其他旁路。
5. 本计划不改变浏览器物理键盘事件，也不添加 Ctrl+Q 作为恢复手段。

### 3.2 Copy 来源反馈

1. 只有实际取得非空 `getSelection()` 文本时来源才是 selection；空选区回退视口后，即使 `hasSelection()` 曾返回真，成功文案也必须是 `Copied viewport`。
2. 无活动终端仍报 `Copy failed: no active terminal`；最终文本为空仍报 `Copy skipped: nothing to copy`；`execCommand` 失败仍报 `Copy failed`。
3. 成功文案必须在调用剪贴板写入前由本次同步取词结果确定，并作为该次调用的不可变上下文传入 `writeQuickKeysClipboard` 和必要的 `fallbackExecCommandCopy`；异步 resolve/reject 后不得重新读取选区或视口来猜测来源。
4. `navigator.clipboard.writeText` 成功、同步 throw 后的 `execCommand` 成功、Promise reject 后的 `execCommand` 成功，以及无 Clipboard API 的直接 `execCommand` 成功，都必须使用该次取词来源的同一文案。
5. 除消息文本及其必要参数传递外，不改变复制文本、视口窗口、焦点、临时 textarea、重试或失败行为。`updateStatus` 的既有 `Transport: ` 前缀保持不变。

## 4. 分阶段实施

### Phase A — T1 计划与接缝冻结（已完成）

- docs 角色仅创建本 PLAN 与 TASK，记录批准基线、用户决策、事实行号、路由和门禁。
- 不修改产品、测试、CHANGELOG 或其他文档，不运行进程，不执行 git 写操作。

### Phase B — T2 builder 最小实现与自测

1. **Ctrl+S**：在指定 DOM 位置插入 ^S；在 `quickKeyBytes` 增加 `ctrl-s` 的 `\x13` 分支。优先把 `"ctrl-s": "\x13"` 加入现有 fixed 字节表用例，使两种模式循环自动覆盖。
2. **Copy 反馈**：保留 `fromSelection` 的现有判定，把对应成功消息贯穿两条写入路径；不得让 Promise 回调丢失或重判来源。
3. **行为测试**：优先扩展现有 R22 用例，覆盖 selection/viewport 在两条写入路径的成功文案，以及 `writeText` 拒绝后救援仍保留原文案；保留所有失败/跳过断言。
4. **Go 锚点**：在现有 `TestQuickKeysAnchors` 中钉住 ^S 的 title/pointerdown、`ctrl-s` 字节、完整 12 键顺序与计数；不另建通用 DOM 测试框架。
5. **总数门禁**：优先不新增顶层 `test(`。确需新增时，builder 必须在同一批同步处理 [terminal_status_test.go:446-510](../../../internal/ui/terminal_status_test.go#L446-L510) 的新总数口径与 [CHANGELOG.md:95](../../../CHANGELOG.md#L95) 的计数，证明 Go 复算与实际 `test(` 数一致；不得只改其中一处或删除门禁。
6. builder 只执行登记的最小 Node/Go 自测，不启动浏览器、daemon 或沙盒，不提交。

### Phase C — T3 独立测试与沙盒 PTY 验证

- tester 对冻结 diff 独立复跑 §5.1/§5.2，检查测试确实读取真实源码切片，并核对关键反例而非复述 builder 结论。
- 按 §5.3 在一个独立沙盒中验证 `\x13` 到达及 XOFF 对输出的实际影响；分别记录流控开启/关闭条件、观察口径和结论。
- 自动测试 PASS 不等于 XOFF 效果 PASS。发现产品缺陷只登记并退回 builder，tester 不修改 tracked 文件。

### Phase D — T4/T5 冻结、双评审与仲裁

- 主线程冻结基线、完整 diff（含 untracked）、逐文件摘要、测试和沙盒证据。
- 两位独立评审并行审查同一对象；评审 1 聚焦代码/契约/异步与失败路径，评审 2 聚焦证据真实性、门禁复算和假绿/假红。
- 有效发现交 builder 做最小修复，tester 复测，两位评审对 delta 复审，直到同一冻结对象双 APPROVE。
- 仲裁处理发现有效性与方向冲突；同一小阶段第 5、10、15…轮未收敛时先做全局方向检查，再决定继续、拆分、重规划或按 TASK 中已授权的升级路由接管。

### Phase E — T6 本地提交与真机通知

- 主线程核对范围、测试、XOFF 结论、双 APPROVE、隐私扫描和进程/资源清理后做一个可独立 revert 的本地提交；不 push。
- 提交后向用户报告实际变更、验证范围、XOFF 结论和未验证边界，并明确通知其进行真机验证。不得把真机验证写成已经执行。

## 5. 最小验证与交付门禁

### 5.1 builder 最小自测

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/ -run '^(TestQuickKeysAnchors|TestQuickKeysHandling|TestResponsiveLayerChangelogCounts)$'
```

若新增顶层用例，上述第三条必须证明新总数与 CHANGELOG 一致；若不新增，应证明仍为 28 且无需改动该历史计数。

### 5.2 tester 独立回归

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/
```

逐项报告命令、退出码、关键断言和证据路径。Node 缺席导致 skip 不得写成该行为已执行通过。除非交付门禁另有明确要求，不默认扩大为全仓测试或浏览器矩阵。

### 5.3 沙盒 PTY / XOFF 定向验证

1. 使用独立 worktree、由同一冻结候选构建的独立二进制、固定非生产端口、独立配置根和独立日志目录，启动参数含 `-portal-port 0`；不注册门户，不连接、重启或热改生产 daemon。
2. 默认同时只起一个沙盒 daemon；需要页面操作时浏览器并发为 1。登记所有者、worktree、二进制、端口、配置根、日志路径和清理命令。
3. 使用受控 PTY/终端夹具，先记录与 XON/XOFF 相关的 `stty` 状态，再以确定性的短标记和字节观察验证：quick-key 发送的是 `\x13`；在流控关闭与开启条件下分别记录到达/输出表现。不得在结论前预设“必然暂停”或“必然透传”。
4. 只保留必要的十六进制字节、标记计数、流控状态和时间等脱敏证据，不归档真实会话正文。若观察到输出暂停，只记录实际条件与影响，不借本任务实现 Ctrl+Q 或修改 PTY 流控。
5. 沙盒只使用自己的假 daemon/配置；不得读取、生成、轮换、清空或删除真实 auth token，不得对真实实例执行认证配置命令。需要假 token 时只能由沙盒测试驱动或隐藏输入写入临时配置根，token 不进 argv、日志、截图或证据。
6. 沙盒前后分别记录真实 legacy `auth.json` 与真实 `auth/` 的文件名、mtime、长度和哈希元数据基线，不读取或输出 token 值；无法取得隔离条件时停止。
7. 结束后停止自己启动的进程树、确认端口释放，移除自己的 worktree/二进制/临时配置根和可再生缓存；只清理本任务资源。验证未完成或结果不明确时返回 BLOCKED/未验证，不得宣称 Ctrl+S 效果已通过。

## 6. 文档同步

- T2 不得修改 PLAN/TASK；主线程在评审冻结前登记实际文件、验证证据和未闭合项，纳入评审的状态变更按同一冻结对象处理。
- 只有新增顶层 `test(` 时，builder 才可按 §4 Phase B 修改现有 CHANGELOG 计数及相关 Go 门禁；不得借机改写其他历史条目。
- 本计划不预先授权修改 `docs/PRD.md`、`docs/API.md`、`docs/ARCHITECTURE.md` 或其他产品文档；如实际实现使现行说明失真，先登记并由用户/主线程决定是否另扩文档范围。
- 不更新或回写 iPadOS 冻结文档，不把真机验证记为已完成。提交哈希只放入交付简报，避免提交后为回填哈希再改变已审对象。

## 7. 原子回退、资源与隐私

- 产品实现、直接相关测试、必要的总数门禁及本计划作为同一可解释行为交付；不得混入无关修复、历史清理或重构。
- 回退通过 revert 该本地提交恢复 11 键、无 `ctrl-s` 分支及原有单一 `Copied` 反馈；不触碰其他提交或用户已有改动。
- 提交前逐文件检查 staged diff、新增文件和 commit message，扫描 token/API key/私钥、私网地址、主机名、本机账户名、含用户名路径、联系方式和终端证据；未解决命中不得提交，不以 `.gitignore` 掩盖。
- 证据和日志必须脱敏；运行时日志脱敏沿用既有 `internal/redact`，不新增第三套运行时规则。公开 issue 链接可保留，本机路径和真实终端内容不得进入证据或提交。
- 收尾确认本任务 agent/job、daemon、浏览器和端口均已纳管或释放；不删除其他任务、生产实例或真实用户资源。

## 8. 当前状态与开放问题

- **已完成**：T1 文档起草；T2 builder 实现（3 文件 `+126/−15`，冻结 diff sha256 `21b0f277…12e35ce`）；T3 tester 独立回归（`node --test` 28/28、`go test -count=1 ./internal/ui/` PASS）与沙盒 PTY/XOFF 定向验证（VERDICT=PASS）；T4 双评审（评审 1、评审 2 均 `APPROVE`）；T5 仲裁（R2-01～R2-05 全部 VALID，均为交付口径/证据登记/状态文档类，无产品代码返工）。
- **未开始**：T6 本地提交与真机通知（真机验证不属于自动化范围）。
- **XOFF 结论（条件性，不可提升为产品效果已验证）**：受控 Python pty 夹具证明——IXON 开启时写 `\x13` 后输出暂停（窗口新增标记 0）、写 `\x11` 后恢复；IXON 关闭时写 `\x13` 不暂停输出。产品 PTY（`creack/pty.Start` 启动交互式 zsh）运行时的有效 IXON 状态未测定，面板无 Ctrl+Q（XON）恢复键；浏览器→daemon→PTY 的 Ctrl+S 端到端字节到达未验证。`pty_xoff.json` 中 `stty_a_raw`/`stty_ixon_line` 为改前快照，改后状态以 `stty_after_ixon_change.log` 及 JSON 的 `ixon_effective` 为准。
- **沙盒登记（T3 实际，证据保留于 `/tmp/issue177-t3-sandbox/evidence/`）**：所有者 agent-3/T3；固定非生产端口 `127.0.0.1:39017`；独立配置根 `/tmp/issue177-t3-sandbox/{config,home}`（`XDG_CONFIG_HOME`/`HOME` 隔离）；独立二进制由冻结源码 `go build` 至沙盒 `bin/mw`；启动参数 `-listen 127.0.0.1:39017 -portal-port 0`，无 `--auth`/`--opencode-auth`；日志 `/tmp/issue177-t3-sandbox/logs/daemon.log`。沙盒 daemon 已停、端口已释放；真实 legacy `auth.json` 与 `auth/` 的 stat 元数据前后对照一致（仅文件名/mtime/长度/哈希，未读取 token 值）。注：沙盒启动日志本身未留存（仲裁 R2-03），登记以 tester 原始交接为准，不宣称该证据门已完整留存。
- **本轮实际验证**：T2 自测、T3 独立回归与沙盒验证、双评审各自复跑；真机验证未执行。

## 9. T7 跟进：Copy 反馈独立提示

2026-12-24 用户反馈指出，Copy 的 `Copied selection` / `Copied viewport` 与 Transport 状态无关，放在 Transport 状态栏不合适。T7 仅跟进 Copy 的反馈通道：与上文 `updateStatus` 表述不一致处，Copy 提示以本节为准。

- **Transport 边界**：Transport 状态栏仅承载传输状态，不再显示 Copy 成功、失败或跳过反馈。
- **独立提示**：在底部 `#status-bar` 内新增独立 hint 元素 `#status-bar-hint`，由 `showQuickKeysHint(msg)` 显示 Copy 反馈；建议 2500ms 超时后隐藏并清空，新提示替换旧计时器。
- **行为不变量**：Copy 文案、选区/视口来源判定、视口提取、复制文本、字节表与发送链均不变；`Copied selection` / `Copied viewport` / `Copy failed` / `Copy skipped: nothing to copy` / `Copy failed: no active terminal` 逐字保留。
- **范围边界**：Paste 反馈通道不在本批范围，仍走 `updateStatus`，仅登记为后续项；本批为纯前端反馈通道改动，无需 PTY 沙盒验证。
- **实施与门禁**：允许文件、路由、步骤、Node/Go 最小验证及 §0.5 全字段交接要求见 [TASK.md](TASK.md) 的 T7；达到该节完成证据后停止扩面。

## 10. T8 跟进：触控板/鼠标拖动选区 + Ctrl+D 裁定

### 10.1 Ctrl+D → 实例 Stop 裁定为非 bug

主线程已核实，Ctrl+D 停止实例符合 POSIX 终端行规程与真实终端行为，本批不改动 Ctrl+D 路径：

1. PTY driver 的 `SendInput` 只对 `^C`（0x03）、`^Z`（0x1A）、`^\`（0x1C）做信号翻译；`^D`（0x04）不经过特殊处理，原样经 `io.WriteString(h.ptmx, ...)` 写入 PTY：[driver.go:181-212](../../../internal/instance/pty/driver.go#L181-L212)。
2. 实例由 `zsh -f -i` 启动：[driver.go:108](../../../internal/instance/pty/driver.go#L108)。git 历史核查表明，`driver.go` 从未对 0x04 做过特殊处理，不存在本 issue 引入的 Ctrl+D 行为回退。
3. PTY 实验实测：canonical 模式下向 PTY 写入 `\x04`，zsh 以 rc=0 退出；raw 模式下 `\x04` 作为普通数据字节交付前台应用，进程保持存活。因此 canonical 模式下 Ctrl+D 是 EOF、使 shell 正常退出；raw 模式下由前台应用决定该字节的语义。
4. daemon 未把 Ctrl+D 错误翻译为实例停止信号，其行为与真实终端一致；本批不修 driver、不新增 `^D` 信号翻译，也不改变 quick-keys Ctrl+D 字节或发送链。

### 10.2 触控板/鼠标选区事实与产品契约

1. 触屏拖动由 `initTerminalTouchScroll()` 映射为滚动/wheel：[index.html:5146](../../../internal/ui/static/index.html#L5146)；该路径及触摸事件在本批保持不变。鼠标拖动走 xterm 原生路径；鼠标上报开启（`term.modes.mouseTrackingMode` ∈ `{vt200, drag, any}`）时，拖动被转发给终端应用，原生路径不建立选区。
2. 新增 `initTerminalMouseSelect()`，仅对鼠标上报开启时的鼠标主键拖动建立本地选区：`pointerType === "mouse"`、`button === 0`，且 `mouseTrackingMode` 为 `vt200`、`drag` 或 `any`。在 capture 阶段拦截符合条件的 pointerdown（`preventDefault()` + `stopPropagation()`），记录拖动起点并调用 `term.focus()`、`setPointerCapture`，但**不**立即 `select()`；pointermove 仅当 `pointerId`、`pointerType`、`buttons` 匹配且 `activeTerm() === drag.term`（会话切换则放弃本次拖动）时拦截，拖动期间所有 move 均拦截；仅当移动到与起点不同的单元格时才置 `selected` 并建立选区。
3. 选区通过 `term.select(startX, startY, length)` 建立；坐标用 `.xterm-screen` 的 rect 换算（screen 元素缺失时回退 `term.element` rect），`startY` 使用绝对缓冲行 `buffer.viewportY + row`，`length` 为按行优先计算的单元格数。上拖时必须把起点归一化为更靠前的单元格，再计算长度；pointerup 先 `preventDefault()` + `stopPropagation()`：`selected` 时结束拖动并保留选区；未 `selected`（普通点击）时向 `term.element` 重放恰好一对合成 `mousedown`/`mouseup`（mousedown 取 pointerdown 坐标与修饰键、`button: 0, buttons: 1`；mouseup 取 release 坐标与修饰键、`button: 0, buttons: 0`），使应用仍收到一次点击；`pointercancel` 仅结束拖动，不重放。
4. **显式后果（未验证）**：宿主接管拖动后，应用只收到按下与抬起、不再收到移动报告（press+release 无 motion）；真实浏览器/真机下应用对该序列的判定尚未验证，不得声称对应用无影响。
5. `mouseTrackingMode` 为 `none` 或 `x10` 时不拦截，保留 xterm 原生选区；非 mouse 指针、非主键及 touch 事件均不进入该拦截路径，触屏滚动行为不受影响。
6. vendored xterm.js 已核实 `select(e,t,i){this._selectionService.setSelection(e,t,i)}`，其 `startY` 参数为绝对缓冲行；不修改 vendored xterm。
7. 选区建立后由既有 Copy 消费端直接读取，Copy 的选区/视口来源判定、复制文本、提示通道与文案均零改动；不改触屏滚动、`quickKeyCopy`、Ctrl+S、字节表、发送链、Paste 通道或 iPadOS 冻结基线。

### 10.3 实施与门禁

允许文件、执行者与路由、非目标、pointer 事件步骤、Node/Go 测试和完成证据见 [TASK.md](TASK.md) 的 T8。最小验证为 quick-keys Node 测试、指定 Go 锚点/包装/计数测试及最终 `go test -count=1 ./internal/ui/`；本批为纯前端改动，不启动沙盒/daemon，交接按 TASK §0.5 全字段执行。

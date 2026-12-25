# Issue #167 Phase D 真实验收记录（VALIDATION）

> 状态：T26 沙盒已启动，验收场景尚未执行。本文件由主集成者维护；证据使用中性标签，不写本机绝对路径、不含 token / 会话正文。

## T26 沙盒登记（启动前）

| 项目 | 值 |
|---|---|
| 所有者 | 主集成者（lead） |
| 任务 | T26：dsh 慢启动、取消、重复操作和 Restart |
| Worktree | `issue167-web-ui-lifecycle`（分支 `plan/issue167-web-ui-lifecycle`，基线 `6970148`） |
| 二进制 | `<sandbox>/bin/mw`，由本 worktree `./cmd/mw` 构建；当前 SHA-256 `29c98315c00b54a609f620ce9822312adecd7577d4fc822cc2c193e00750f5dc`（D-T26-04 图标位置锁定后；历次前序构建 `56816dc6…` / `dbc79a7d…` / `8feded61…` / `3bc61b7f…`） |
| 配置根（隔离） | `<sandbox>/config`（`XDG_CONFIG_HOME`），另隔离 `XDG_DATA_HOME` / `XDG_STATE_HOME` / `XDG_CACHE_HOME` / `TMPDIR` / `GOCACHE` 于 `<sandbox>` 内 |
| Worktrees 根（隔离） | `<sandbox>/worktrees`（`--worktrees-dir` 绝对路径） |
| 监听 | `<tailnet-ip>:18787`（Tailnet IP，固定非生产端口；2026-12-24 21:37 按要求由回环改为仅绑 Tailnet IP） |
| Portal | `--portal-port 0`（禁用） |
| 浏览器 | `--open=false`；测试时人工打开 `http://127.0.0.1:18787/`，独立 profile，不与生产页面混用 |
| 日志 / 证据 | `<sandbox>/logs/daemon.log`；`<sandbox>/evidence/` |
| 启动命令 | `<sandbox>/bin/mw --listen <tailnet-ip>:18787 --portal-port 0 --open=false --worktrees-dir <sandbox>/worktrees`（无 `--auth` / `--opencode-auth`，沙盒自行生成临时进程 token，不进 argv） |
| Daemon PID | `4087077`（见下方运行记录） |
| 清理命令 | `kill <PID>` 后确认 `18787` 端口释放，再 `rm -rf <sandbox>`；只清理本任务创建的目录 |

## 真实认证文件元数据基线（启动前）

仅记录文件名、mtime、长度、哈希；未读取或输出 token 内容。

| 文件 | mtime | 长度 | SHA-256 |
|---|---|---|---|
| `legacy-auth.json`（真实配置根） | 2026-11-09 18:11:33 +09:00 | 54 | `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` |
| `auth/` 目录（真实配置根） | — | 目录不存在 | — |

验收结束（T29/T32）须重新记录并与本基线比较。

## 运行记录

- 2026-12-24 21:36 +09:00：沙盒 daemon 启动，PID `3870047`，监听 `127.0.0.1:18787`，`GET /` 返回 200。沙盒 `auth/`（0700）仅含本沙盒一个临时进程 token 文件（0600）；启动后复核真实 `legacy-auth.json` mtime/长度/哈希与基线一致，真实 `auth/` 仍不存在——生产认证文件未被触碰。
- 验收场景（慢启动、取消窗口、重复操作、Restart 等）尚未执行，逐项待做。
- 2026-12-24 21:37 +09:00：应要求改为仅绑 Tailnet IP。先优雅停掉回环实例（PID `3870047`），确认端口释放后以相同隔离配置重启，PID `3874839`，`ss` 确认仅监听 `<tailnet-ip>:18787`。`curl --noproxy '*'` 探活：Tailnet IP 返回 302（非回环访问的登录重定向，属正常门禁）；回环 127.0.0.1 连接被拒。注意本机 `http_proxy` 环境下 curl 直连 Tailnet IP 需 `--noproxy '*'` 或把该 IP 加入 `no_proxy`，否则请求会走代理超时——与 daemon 无关。浏览器从 Tailnet 访问时请同样确保代理不拦截该 IP。
- 2026-12-24 22:03 +09:00（T26 缺陷返工后重启沙盒）：先通过 API 对沙盒内 1 个实例 `ab8045650e47`（dsh-web，`running`）执行正常 Stop → HTTP 200、状态落 `stopped`、沙盒子进程清零（`pgrep -P` 为空，原真实 dsh 子进程 PID `3897407` 已回收）；随后 SIGTERM 旧 daemon `3874839`，确认退出且 18787 端口释放后替换二进制并以相同 Tailnet 监听与隔离配置重启。新 PID `3946896`，`ss` 确认仅监听 `<tailnet-ip>:18787`。因进程重启 `daemonID`/Cookie audience 按设计重新生成，浏览器需重新登录一次；新沙盒进程的 token 值在沙盒配置根内原样保留（0600，token 未进 argv/日志/对话），实测旧 token `POST /login` 返回 302。带登录 Cookie 验证服务端返回的 `/`、`/static/kinds/dsh_web.js`、`/static/kinds/opencode_web.js` 均为修复后版本且 `Cache-Control: no-store, must-revalidate`。重启后再次核对真实认证元数据：`legacy-auth.json` mtime/长度/哈希与基线完全一致，真实 `auth/` 仍不存在。

## T26 发现缺陷与返工记录（T21/T24 责任域）

### D-T26-01：Starting / frame loading 出现“上下两栏 + 两个 Starting 页一起显示”

- **现象（owner 在沙盒真实浏览器报告，2026-12-24 ~21:48）**：启动页面上下分成两栏，像旧的启动页没删、下面是新的，一起停在 Starting。
- **后端核查**：沙盒 `state.json` 当时只有 **1 个实例** `ab8045650e47`（`dsh-web`，状态已为 `running`），沙盒 daemon 只有 **1 个**真实 dsh 子进程（PID `3897407`，沙盒隔离配置目录下的 `restrict.yml`）——不是重复实例/重复进程。
- **前端根因（两处叠加）**：
  1. **两套 Starting 面板同时显示**：T21 新增的 `#instance-status-panel`（放在 `#workspace` 普通 flex 流）在 `starting` 等非 `running+src` 状态显示 `Starting dsh-web…`；同时 renderer `activate` / `syncStatus` 又打开 `#dsh-panel`（`position: absolute; inset: 0`）内的 `#dsh-loading`，标题同为 `pres.panelTitle`。`#dsh-panel` 和 `#dsh-loading` 均无背景色（透明），两层字叠画在一起。
  2. **loading 块不是遮罩而是 `flex: 1` 兄弟项**：`#dsh-loading`（`flex: 1`，插在 `#dsh-frames` 前）与同样 `flex: 1` 的 `#dsh-frames` 在同一竖向 flex 容器中。frame 导航一开始就把 `frame.hidden = false` 放出，而 `#dsh-loading` 要等 `load` 事件才隐藏 → 上半屏 loading 条、下半屏 iframe 各占 50%（`stopping`/`unhealthy` 的 banner 同类）。`opencode_web.js` / `#opencode-loading` 完全同构。
  3. **自动测试为何没拦住**：Node harness 是假 DOM 不做 CSS 布局（`getComputedStyle` stub 返回空），且测试辅助函数假定 `#dsh-loading` 是覆盖在 iframe 上的不透明遮罩。
- **修复范围（经用户明确指示在当前 worktree 修复，未 commit）**：
  - `internal/ui/static/index.html`：
    - 新增 CSS：`#dsh-frames[hidden]` / `#opencode-frames[hidden]` `display: none !important`；`#dsh-loading[data-compact="true"]` / `#opencode-loading[data-compact="true"]` `flex: 0 0 auto`（隐藏 spinner、紧凑 padding 与分隔线）。未改 `ui_test.go` M1 钉住的 `#*-panel {` / `#*-frames {` / `.*-frame {` 规则。
    - `renderInstanceStatusPanel()`：除“替换目标暂不可用”占位（该分支同时 `hideWebPanels()` 保证占位唯一可见）外，始终隐藏 `#instance-status-panel` 并清空，把共享 presentation 统一交给当前 renderer 的 `_showPresentationLoading` 绘制；保留 `starting` 的 1s elapsed ticker 并确保激活 kind 面板可见。
  - `internal/ui/static/kinds/dsh_web.js`、`opencode_web.js`（两文件对称）：
    - `_showPresentationLoading` 成为单一状态面状态机：统一使用 `pres.description + pres.lines`；`starting` / 终态不显示 iframe（对齐 `starting-slow.png` 的 `no iframe while starting`）；`running` 文档未 `ready` 时 iframe 保持 `hidden`（后台正常加载文档）并整屏显示加载卡，`navState === 'error'` 显示错误与 Reload，`ready` 时只显示 iframe；`unhealthy` 与 `stopping` 有存活 iframe 时用 `compact` 顶部细条（`flex: 0 0 auto`）+ 下方保留 iframe（`stopping` 额外 `pointer-events: none`，离开 `stopping` 恢复），无存活 iframe 时退为整屏卡。全程按 `inst.id` 取 frame（不借 `_currentFrame` 误碰上一实例）。
    - `_beginNavigation` 在 `navigate()` 后对尚未 `ready` 的激活共享态 frame 同步保持 `frame.hidden = true`；`onError`、`activate` 末尾、`teardownStopped`（`pres` 分支）同步收敛到同一状态面；`_showLoading` 每次显式写入 `data-compact` 防串态。无 `window.lifecyclePresentation` 的旧 harness（`web_status_sync` / `auth_latch`）走原 fallback 分支，行为未变。
  - `internal/ui/testdata/web_lifecycle.test.mjs`：新增 1 条顶层扁平合同 `contract: web main panel renders one status surface and never a 50/50 loading/iframe split`（覆盖 `dsh-web` 与 `opencode-web` 的 CSS 紧凑规则、starting 单层无 iframe、running 文档 loading 不露出 iframe、load 后只露 iframe、unhealthy 紧凑横幅保留 iframe、stopping 紧凑横幅 + 非交互旧 iframe 及离开恢复）。
  - `internal/ui/web_lifecycle_test.go`：按文件内注释约定同步更新精确用例数钉值 `wantContractRuns` 26→27、`wantTotal` 32→33。

- **验证命令、退出码与证据**（隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`）：
  - 修复前基线：`node --test internal/ui/testdata/web_lifecycle.test.mjs`（32 pass / 0 fail / 0 skip，exit 0）；4 个既有 Node 套件（60 pass / 0 fail / 0 skip，exit 0）；`go test -count=1 ./internal/ui`（exit 0）。
  - 非空泛 RED 证明：仅将 3 个产品静态文件临时换回 `HEAD`（保留新测试），执行 `node --test --test-name-pattern="one status surface" internal/ui/testdata/web_lifecycle.test.mjs` → **exit 1**，`AssertionError`（18 条行为断言失败，直接命中 `instance-status-panel must not stack with renderer panel`、`iframe is NOT visible beside the loading card (no 50/50 split)` 等），无 TypeError/编译错误/超时；随即还原修复文件并核对 SHA-256 一致。
  - 修复后 T25 门禁集合：
    - `node --test internal/ui/testdata/web_lifecycle.test.mjs` → exit **0**（`tests 33 / pass 33 / fail 0 / skipped 0 / todo 0`）。
    - `node --test internal/ui/testdata/web_status_sync.test.mjs internal/ui/testdata/web_delete_autoselect.test.mjs internal/ui/testdata/web_ghost_select.test.mjs internal/ui/testdata/web_renderer_auth_latch.test.mjs` → exit **0**（60 pass / 0 fail / 0 skipped）。
    - `go test -count=1 ./internal/ui` → exit **0**（首次运行因 wrapper 精确计数钉值仍为 26 而失败，按文件内注释更新钉值后重跑通过，非放宽行为断言）。
    - `git diff --check` → exit **0**。
- **隐私与临时资源**：未改后端 Go 产品代码；未触碰冻结 iPadOS 规则；未使用真实 token/生产端口；token 全程仅在沙盒内存与沙盒 0600 文件间传递；临时 GOCACHE、测试 HOME/配置根、证明备份均已删除，仅保留沙盒运行二进制、证据日志与 `VALIDATION.md`。未 commit。
- **历史中间时点说明（D-T26-01 时点记录，非最终状态）**：本条写于 T26 系统化执行之前，当时用户真实浏览器复测与 T26–T29 系统矩阵尚未执行。后续均已在下述 T26–T29 正式章节实测完成并经 owner 确认，最终未完成项以文末“最终 Not verified 与未覆盖风险汇总”为准。

- 2026-12-24 22:21 +09:00（D-T26-02 修复后重启沙盒）：重启前两实例（`60c30c6a332f` dsh-web、`89a87156dea4` opencode-web）均已为 `stopped` 且沙盒子进程为零；期间用户还自然触发过两次 Restart（alias `ab8045650e47` 与 `7d4034e97442` → `60c30c6a332f`，`replacements` 单跳指向当前 ID，已作为沙盒自然观察记录，尚未逐项核对 UI 接续证据）。SIGTERM `3946896` 确认退出与端口释放后替换二进制重启，新 PID `3996064`，仅监听 `<tailnet-ip>:18787`。沙盒 token 值仍在沙盒配置根内原样保留（0600，仅 1 个有效 token 文件），实测 `POST /login` 返回 302。带登录 Cookie 核验 `/` 含 `.web-state-emblem` 与新标签模板，`dsh_web.js` 含 `mw_lease` 与 `DSH_STATE_EMBLEM_SVG`，`opencode_web.js` 含 `OPENCODE_STATE_EMBLEM_SVG`。再次核对真实认证文件元数据与基线一致（`legacy-auth.json` mtime/长度/SHA-256 未变，真实 `auth/` 仍不存在）。

### D-T26-02：owner 复测提出的 4 个展示问题（2026-12-24 22:11–22:16）

1. **Stopped 卡片中间仍在转圈 → 重新设计静态状态徽章（非“仅不转”）**：
   - 根因：`_ensureLoading` 静态写入 `.dsh-loading-spinner` / `.opencode-loading-spinner`，`_showLoading` 从不按状态关圈；终态走非紧凑整屏卡时圈一直转。
   - 修复：新增共享 `.web-state-emblem` 徽章槽位（72px 圆形徽章底座 + 44px 内嵌 SVG，插入在标题上方、`aria-hidden="true"` 因标题已携带文本标签，零 `animation`/零 `transition`）。形状严格按 T01 `instance-lifecycle.png` 第 3 节非颜色图例：Stopped = **空心环**（`stroke` 用 `var(--text-secondary)`，浅底对比度优于原给 8px 圆点用的 `#999`；经 Pillow 按同几何与主题 token 绘制预览目检通过）、Failed = **实心圆+白叉**（`var(--status-failed)`，浅红底/红边框徽章）、Exited = **实心圆角方块+白色右向退出箭头**（`var(--status-exited)`）、非紧凑 Unhealthy 兜底 = **警示三角+感叹号**（`var(--status-unhealthy)` 及 warning 底/边）。仅 `starting`、无存活 iframe 的 `stopping`、`running` 页面/地址加载中显示转圈；离开终态回 `starting` 时徽章清空隐藏、圈恢复。紧凑横幅不塞徽章，保持细条。
2. **dsh web 加载完成后底部 transport 一直 `Transport: starting...`**：
   - 根因：`#status-bar-transport` 由 `updateStatus` 写入，Web 实例只在 `activateInstanceRenderer` 选中瞬间写一次（dsh 当时写 `starting...`，opencode 硬编码 `opencode web ui`），后续状态迁移无任何刷新点。
   - 修复：`renderWorkspace()` 在激活 Web 实例分支每次渲染按 `instanceStatusLabel(inst, ...)` 同步 `updateStatus`（无激活实例回 `idle`），并把 `activateInstanceRenderer` 的 opencode 分支也统一为 `instanceStatusLabel(inst, 'opencode web ui')`（保留 `ui_test.go` 钉住的 dsh 调用原字符串）。只改文案刷新，未改任何 Transport CSS / 结构。
3. **远程（Tailnet IP）加载正常却常驻 `⚠ Remote access requires authentication...`**：
   - 根因：后端自 T45 起给 `iframe_src` 追加一次性 `?mw_lease=`（`internal/authq/authq.go` `LeaseQueryParam = "mw_lease"`，`app.go` 拼接，`proxy.go` 验证后种 HttpOnly cookie 并 302 去 query）；而 `dsh_web.js` `_tokenizeIframeSrc` 仍只检查 `src.indexOf('token=')` → 误判 `_remoteAuthMissing = true`，且导航后 info 轮询提前 return 停轮、再没人清该标志，scope 轮询每 1.5s 重绘警告 → 横幅永久挂着。属既有 T45 前后端字段漂移，非本轮改动引入。
   - 修复：`_tokenizeIframeSrc` 改为正则 `/[?&](?:mw_lease|token)=/` 匹配查询参数键（认 `mw_lease`，兼容 `token` 旧 fixture；不匹配 `not_mw_lease` 等相似键），不改写 server src，同步重写过期注释（避开 `URLSearchParams(` / 地址栏 search / `?token= URL` 三个测试禁词锚点）。
4. **实例标签前多了 starting/running/stopped 字样（是不是 debug）**：
   - 结论：**状态文字是 T01/T02 批准设计**（`instance-lifecycle.png` 顶部标明 `TAB - glyph + English state label`，非颜色要求与 T05 合同均要求 tab 有状态文字），不是 debug；但 T21 实现把顺序画反且多塞了旧 `.tab-status` 8px 圆点，呈现为 `圆点+图形 文字 DS 名称`。
   - 修复：Web 标签按设计稿顺序输出 `tab-status-glyph → kind-badge → 实例名 → tab-status-label`（单图形、flex gap 布局，`textContent` 保留空格防单词粘连），去掉 Web 标签上的重复 `.tab-status` span；重命名输入分支与 PTY 标签保持原 DOM 不变。

- **测试与证据**：
  - 新增 3 条顶层合同（`web_lifecycle.test.mjs`）：终态静态徽章无转圈与 transport 同步、远程 `mw_lease` 不误报且无凭证负向对照仍报警（含查询键相似串反例）、Web 标签顺序单图形且 PTY 标签不变；`web_lifecycle_test.go` 按注释约定同步钉值 `wantContractRuns` 27→30、`wantTotal` 33→36。
  - 非空泛 RED 证明：仅换回 `HEAD` 的 3 个产品文件执行 `--test-name-pattern="static emblems|mw_lease|web tab order is glyph"` → exit **1**，3/3 新合同全败（分别 29 / 3 / 6 条 `AssertionError` 断言失败，0 skip），修复文件随后经 `cmp` 确认字节级还原。
  - 修复后门禁全绿：`node --test internal/ui/testdata/web_lifecycle.test.mjs`（36 pass / 0 fail / 0 skip，exit 0）；4 个既有 Node 套件（60 pass / 0 fail / 0 skip，exit 0）；`go test -count=1 ./internal/ui`（exit 0，含 M1 CSS 与英文文案检查）；`git diff --check`（exit 0）。
  - 徽章几何预览：`<sandbox>/evidence/emblem-preview.png`（说明：这是用 Python Pillow 按相同 SVG 坐标与主题色绘制的**布局目检示意图，不是浏览器截图**，不能替代 T29 真实页面截图；真实页面效果待用户在沙盒确认）。
  - 清理：本批临时 GOCACHE、测试 HOME/配置根、证明备份均已删除；未 commit；真实认证文件未触碰。

### D-T26-03：owner 第二轮复测设计指令——标签改回“圆点＋名字”并重做统一圆环主图标家族（2026-12-24 22:32–22:47）

owner 对上轮结果确认 **2（transport 状态栏）ok、3（`mw_lease` 警告误报）ok**，并下达新指令：

1. 主面板新 Stopped 图标与旧 loading 图标风格不一致，要求都重新按 UI 设计统一更新；
2. **改设计稿**：实例标签只留以前那样的“图形 名字”，不要文字状态标签；owner 认为新字符图形底色有问题（不如老圆点图标好，“老图标只是 starting 缺显示”）。

#### 历史事实核对（对照基线 `25fcc53`）

- `git show 25fcc53` 证实：旧标签 DOM 确为 `<span class="tab-status status-*"></span>`（8px 圆点）＋ `DS`/`OC` 徽章＋实例名；CSS 仅定义了 `.status-running/.status-stopped/.status-exited/.status-failed` 四个背景色，**确实缺 `.status-starting`（及 `.status-stopping`、`.status-unhealthy`）**，所以 `starting` 的旧圆点是透明不可见的——owner 记忆准确。
- T21 给七态补齐了 `.status-*` 的 `background` 类，却把类同时套在了 `<span class="tab-status-glyph ...">◔</span>` Unicode 字符上，造成字符背后垫着实色方块（owner 看到的“底色问题”）并叠在旧圆点旁。

#### 设计稿修改（owner 明确授权改设计合同）

- 用 `figcraft-cli run`（显式 `--automation-read-root` / `--automation-write-root` 限定设计目录与临时工作目录）在临时副本迭代、逐张 `render`/`export` 目检通过后写回仓库 `docs/plans/fix-issue167/design/instance-lifecycle.figcraft`：
  - 5 个原有页面全部 **35 个 tab**：删除 35 个 `tab-state` 文字节点与旧自绘 `glyph-*` 组合，替换为 **8×8 椭圆 `tab-dot`**（颜色取产品 `--status-*` 七态变量精确值，含 starting 蓝色），保留 `DS` 徽章与 `tab-name` 原位置。
  - 面板标题旁 14px 内联图标与第 1 页第 3 节图例统一改为新圆环线条家族；同步改写 `TAB` 列标题、`Non-colour cue:`、深色卡 `dark-cue`、`aria-note` 与关于 tab 文字的注释（程序化复查 7 个 `aria-note` 高度全为 `12.0px` 单行无折行无重叠）。
  - **新增第 6 页 `6 Status card icons` / 画板 `StatusCardIcons`**（合同画板）：明示主面板 36px 圆环图标家族（浅色 6 卡＋深色 6 图标）与 8px 七态圆点标签行。
- 按 AGENTS.md 用 `figcraft-cli info` 重开核对（6 页 / 1295 节点），并从仓库源文件实际导出：`render` 重出 `instance-lifecycle.png`（4400×6524）、`export --node --scale 2` 重出 4 张局部 PNG（尺寸与 T01 一致）并新导出 **`status-icon-family.png`（4400×2120）**；6 张 PNG 均经 PIL 解码校验非空且逐张目视检查。临时设计工作目录已清理。
- PLAN §4.2、§5.1、§5.2 与 PRD §7.1 已同步记录本次 owner 修订（保留 T02 历史评审事实原文，追加“设计修订记录”明确取代项）。

#### 产品实现同步（与修订后设计稿一致）

- **标签**：`renderTabs` 恢复经典 `<span class="tab-status status-*" aria-hidden="true"></span>` 8px 圆点＋kind 徽章＋实例名（重命名态同步去掉字符 glyph），彻底移除 `.tab-status-glyph`/`.tab-status-label` 及对应 CSS；`.tab-status` 增加 `flex: 0 0 auto`。七态 `.status-*` `background: var(--status-*)` 均已存在 → `starting` 圆点恢复可见。`tab` 的 `title`/`aria-label`/`data-status` 继续携带英文状态。PTY 标签也回到基线原貌（与 `25fcc53` 一致）。
- **主面板圆环图标槽 `.web-status-icon`**：单个 36×36 槽位（替代并删除上轮 `.web-state-emblem` 底座徽章及其全部 CSS），所有图标为 `viewBox="0 0 40 40"`、`width/height=36`、`stroke="currentColor"`、`stroke-width="3.6"`、`fill="none"`、圆角端点/拐角，**无 `background`/`border`**：
  - `spinner`（`starting` 与 `running` 文档/地址加载）：同环参数 270° 弧路径 `M20 3.75 A16.25 16.25 0 1 1 3.75 20`，外层 `<svg class="web-ring-spin">` 做 CSS 旋转（0.9s），已加入 `@media (prefers-reduced-motion: reduce)` 静帧规则；
  - 静态图标（共享完全相同的 `<circle cx="20" cy="20" r="16.25">`）：`stopping` = 环＋中心方块，`stopped` = 纯空心环（`--status-stopped`），`failed` = 环＋叉，`exited` = 环＋右箭头，`unhealthy`（仅无存活 iframe 的整屏兜底）= 环＋感叹号；紧凑横幅与 `icon: 'none'` 不显示图标。
  - 图标 `innerHTML` 仅在 `iconKey` 变化时重建，避免 500ms 轮询重启转圈动画。共享模式下旧 `.dsh-loading-spinner` 始终隐藏；非共享旧宿主（无 `icon` 参数）继续走原 spinner DOM 与 legacy 分支。

#### 测试与证据

- `web_lifecycle.test.mjs`：T21 标签矩阵、frame loading/Reload 的标签断言按 owner 新合同更新（验证圆点 `status-*` 类与 `.status-*` CSS 背景 token、无 `.tab-status-label` 文字、`title`/`aria-label` 含状态文本，附修订来源注释）；重写两条过渡合同为“统一圆环图标槽无背景盒＋状态同步”和“经典圆点＋名字标签”；`mw_lease` 合同不动。合同总数保持 **30**、测试总数 **36**（`web_lifecycle_test.go` 钉值无需再改）。
- 门禁验证（隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`）：
  - `node --test internal/ui/testdata/web_lifecycle.test.mjs` → exit **0**（36 pass / 0 fail / 0 skipped）；
  - 4 个既有 Node 套件直接运行 → exit **0**（60 pass / 0 fail / 0 skipped）；
  - `go test -count=1 ./internal/ui` → exit **0**（含全部 Node wrapper，如 `terminal_status.test.mjs`、M1 CSS 与英文文案检查）；
  - `git diff --check` → exit **0**。
- 非空泛 RED 证明：临时换回 `HEAD` 的 3 个产品静态文件执行 3 条核心新合同 → exit **1**，**3/3 失败**（标签矩阵 28 条行为断言失败、图标槽合同因缺 `.web-status-icon` 规则 AssertionError 失败、标签合同 4 条行为断言失败，0 skip）；恢复后经 `cmp` 确认字节一致，重跑 Node 36/36 与定向 Go 测试通过。
- 沙盒重启（22:46 左右）：重启前用户又启动的 dsh-web 实例 `10ff95ac2645`（`running`）已通过 API 正常 Stop（200）并确认无子进程残留，再 SIGTERM 旧 daemon `3996064`、替换二进制重启；新 PID `4058978` 仅监听 `<tailnet-ip>:18787`。沙盒 token 值仍原样保留（0600、仅 1 个 token 文件），旧 token 登录实测 **302**。带 Cookie 核验服务端 `/` 含 `.web-status-icon`、不含 `.web-state-emblem`、标签模板为纯圆点模板且无 `.tab-status-label` CSS，`dsh_web.js`/`opencode_web.js` 均含新图标常量。真实认证文件元数据第三次核对仍与基线完全一致（`auth/` 不存在）。本批临时构建/测试缓存与备份均已删除；未 commit。

- **当前 Not verified（留给用户与后续任务）**：修订后页面的真实浏览器目视确认（标签圆点颜色/无文字、Starting 转弧、Stopped 静态空心环、Restart/Stopping/Failed/Exited 图标一致性）；T26 受控 dsh double 的慢启动/取消窗口/并发/连续 Restart 系统矩阵与 T27–T29 尚未完成。

### D-T26-04：图标纵向位置相对页面高度锁定（owner 2026-12-24 补充细节）

owner 确认上一轮整体效果（“很好”），补充一条细节要求：`Starting`、`Stopped` 等图标高度位置保持相对页面高度锁定，不因下面文字内容行数变化而高度变化（复测观察到 `Stopped → Starting` 图标上下跳变）。

- **根因**：`#dsh-loading` / `#opencode-loading` 原为 `display: flex; flex-direction: column; justify-content: center`，把“图标＋标题＋多行 info 文本”作为一个总高度可变的整体垂直居中。`stopped`（2 行，带 `recovery_unconfirmed` 时 3 行）与 `starting`（3 行）及 `failed`/`last_error` 折行行数不同 → 总高度变 → 上下留白同时增减，把图标推上或推下。
- **修复（纯 CSS 网格行轨，零 JS 结构改动）**：
  - `#dsh-loading` / `#opencode-loading` 改为 `display: grid; grid-template-rows: minmax(0, 22%) 36px auto auto auto minmax(0, 1fr); align-content: start; overflow-y: auto`：
    - 第 1 轨为固定百分比顶部带 `minmax(0, 22%)`（不用 `fr`，不随文字高度变化）；
    - 第 2 轨固定 `36px` 高度放图标（显式 `grid-row: 2`，且显式轨道尺寸不因某项隐藏而塌缩）；标题/详情/Reload 分别显式钉在第 3/4/5 轨（连标题位置也一并锁定，无跳动）；
    - 仅最底部第 6 轨为 `minmax(0, 1fr)` 弹性吸收行，文字行数增减先增减底部留白；极端超长时卡片内部滚动（`overflow-y: auto` + `align-content: start`），绝不反推图标上移。
  - `[data-compact="true"]` 紧凑横幅显式恢复 `display: flex`（`grid-row` 在 flex 下忽略），横幅行为不变。
- **设计与文档同步**：`.figcraft` 第 6 页 `StatusCardIcons` 副标题补写位置锁定规则，`figcraft-cli run` 原地保存、`info` 重开（仍 6 页 / 1295 节点 / page 6 111 节点）并重新导出 `status-icon-family.png`（已目视确认副标题单行不溢出）。PLAN §4.2 与 PRD §7.1 同步补写位置锁定说明。
- **测试与证据**：
  - 新增第 31 条合同 `contract: status card icon row position is locked against variable text line counts and DOM nodes stay stable`：校验 CSS 固定行轨结构（6 轨、第 2 轨 `36px`、非弹性顶带、仅末行 `1fr`、无 `justify-content: center`、`align-content: start`、显式 `grid-row` 2–5、紧凑横幅回 flex）以及假 DOM 中 `starting(3行) → stopped(2行) → stopped+recovery(3行) → failed(长错误) → starting` 全程复用**同一个 icon 槽 DOM 节点**原位换图标；`web_lifecycle_test.go` 计数钉值同步为 31 / 37。
  - 门禁全绿（0 skip）：lifecycle Node **37/37**（exit 0）、既有 4 组 Node **60/60**（exit 0）、`go test -count=1 ./internal/ui`（exit 0）、`git diff --check`（exit 0）。
  - 定向非空泛 RED 证明：仅把这两条规则的 grid 锁临时换回 `display: flex ... justify-content: center`（其余代码不动）运行 `--test-name-pattern="icon row position is locked"` → exit **1**（`AssertionError`）；恢复后重跑 lifecycle Node **37/37** 通过。
  - 沙盒重启：重启前两实例（dsh `8861428201dc`、opencode `b170c711e335`）均已为 `stopped`；替换二进制（SHA-256 `29c98315c00b54a609f620ce9822312adecd7577d4fc822cc2c193e00750f5dc`）重启后 PID `4087077` 仅监听 `<tailnet-ip>:18787`，无子进程。token 值保留、旧 token 登录 302 通过；带登录 Cookie 验证服务端 `/` 已包含新固定网格轨模板与 `grid-row: 2`。真实 `legacy-auth.json` mtime/大小/SHA-256 与基线一致，`auth/` 仍不存在。临时 GOCACHE/测试 HOME/临时脚本目录均已清理；未 commit。
- **浏览器确认结果（后续已完成）**：当时留待确认的 `Stopped ↔ Starting` 位置锁定与图标样式，已在后续真实浏览器 `getBoundingClientRect()` 实测（位置差 `0.00px`）及 owner 后续复测中确认通过（owner 已表示“我确认好了，就这样吧”）。

---

## Phase D 执行方式与 owner 决策记录（2026-12-24，T26 自动验收启动前）

### 前端修复原子提交（owner 指定先固化）

- 提交：`5620a0c`（`fix(ui): unify Web lifecycle status surface, ring icons and remote lease check`），分支 `plan/issue167-web-ui-lifecycle`。
- 仅包含 5 个前端文件：`internal/ui/static/index.html`、`internal/ui/static/kinds/dsh_web.js`、`internal/ui/static/kinds/opencode_web.js`、`internal/ui/testdata/web_lifecycle.test.mjs`、`internal/ui/web_lifecycle_test.go`（合同钉值 31 / 37）。设计稿、PLAN/PRD、`VALIDATION.md` 未纳入该提交（按 owner 指示留到最后）。
- 提交前验证：直接 `node --test internal/ui/testdata/web_lifecycle.test.mjs` → exit 0（37 pass / 0 fail / 0 skipped）；`go test -count=1 ./internal/ui` → exit 0；`git diff --cached --check` → exit 0。
- 提交前隐私检查范围：仅 staged diff 与 commit message，扫描 token 及前后缀、`sk-`/`Bearer `、API key、密码/私钥、私网/VPN/Tailscale IP、本机账户名、`/home/` 绝对路径、邮箱、长 hex 串 → **0 命中**。提交后工作区剩余未提交项仅为上述设计稿/文档与 `VALIDATION.md`（及新增设计图 `status-icon-family.png`）。真实认证元数据不变。

### owner 对 Phase D 的 5 项确认（2026-12-24 交互选择）

1. **执行分工**：T26–T28 由我（主集成者/agent）在独立沙盒自动跑完，不需要 owner 逐场景手点。
2. **T29 视觉门禁与基线**：我按修订后的设计稿截真实页面七态、明暗主题、reduced-motion、窄屏对照图并先自核，交 owner 做最终视觉 APPROVE；owner 的 APPROVE 同时确认本轮标签/图标设计修订及修订后测试合同为 T30 最终验收基线。
3. **Not verified 与收口原则**：严格按任务卡，禁止为验收新增生产探针或缩短 ready 超时；无法无侵入注入的项如实标 `Not verified` 并写明由哪些已绿直接测试承接；若必需场景未验证，按 T31 只交付中间结果、保持 issue #167 未收口，不假报完成。
4. **提交策略**：先固化上述一个前端修复原子提交；设计与文档等其余内容不随该提交走，最终提交方案到收尾时再报 owner。
5. **沙盒清理时机**：Phase D 测试完成后保留沙盒 daemon 供 owner 查看/手点，直到 owner 明确确认看完后再执行 T32 停进程与清理。

### 沙盒资产与测试 double 补充登记（均在 `<sandbox>` 沙盒临时目录内，位于仓库外）

- 沙盒二进制：由提交 `5620a0c` 的同内容源码构建（前端内容与 `5620a0c` 完全一致），历次因换前端重启的沙盒 daemon PID 顺序：`3870047`（回环初始）→ `3874839`（改绑 `<tailnet-ip>`）→ `3946896`（D-T26-01）→ `3996064`（D-T26-02）→ `4058978`（D-T26-03）→ `4087077`（D-T26-04）→ `4136193`（接入 double `PATH`）→ `4152978`（B1 fresh version memo）→ `4157357`（B1 正式跑）。当前 PID 以 `<sandbox>/daemon.pid` 为准（见 T27 记录）。监听始终仅 `<tailnet-ip>:18787`，`--portal-port 0`，独立 `XDG_CONFIG_HOME` 等目录与 `<sandbox>/worktrees`。
- 测试浏览器：沙盒内唯一一个 Chrome（`/usr/bin/google-chrome --headless=new`），CDP 仅绑回环 `127.0.0.1:9222`（非生产、非 Tailnet 暴露），独立 profile `<sandbox>/chrome-profile`，启动 PID `4137885`，独立 Chrome 进程树；多标签场景在同一浏览器内开第 2 个标签页、测完即关回 1 个标签页，全程不并行第二浏览器。
- 可控 dsh wrapper 与合成服务器（`--version` 与 `--dump-config` 默认透传给真实 dsh 二进制，保证版本门和 overlay 校验全真；`web` 主进程按沙盒 `control/mode.json` 选择 exec 真实 dsh 或运行沙盒编译的 stdlib 合成服务器）。合成服务器只返回中性合成 HTML（无真实路径、无 token、无会话正文），支持：ready 前延迟 `ready_delay_ms`、抑制 ready 行（触发真实 60s ready timeout）、忽略 SIGTERM（先修正如前所述的 `signal.Notify` 覆盖问题后生效，5s 后真实 SIGKILL 升级）、健康失败文件（cookieless 健康 `GET /` 返回 503，带 cookie iframe 加载不受干扰）、触发文件自退出指定退出码、iframe 文档（`Sec-Fetch-Dest: iframe`）按文件内毫秒延迟（不拖慢健康探测）、`--dump-config` hold 与孙进程持管注入。注入全部留在 `<sandbox>` 内，产品源码零改动、零默认调试开关、60s ready 超时未缩短。
- 测试浏览器会话 token 通过沙盒 0600 临时文件传给本地 CDP 脚本读取后即刻删除，token 从不进入 argv、日志或证据文件；API 测试由沙盒脚本从沙盒自己的 `auth/` 读取临时进程 token 登录。证据正文中使用 `<tailnet-ip>`、`<sandbox>` 中性占位，只记录 PID、端口号与状态序列，不记录带 `mw_lease` 的完整 URL 或租约值。

## T26 验收执行结果（dsh 慢启动、取消、重复操作和 Restart）

> 说明：下列后端/HTTP/PID/进程树证据均为沙盒真实运行时由 API、进程表、`/proc`、TCP 连接探测与 `getBoundingClientRect()` 采集；受控延迟/故障来自上述沙盒 double。原始 JSON 证据保存在 `<sandbox>/evidence/t26/`（随沙盒临时目录清理前归档摘要到本节；不在仓库内保存含环境信息的原始临时文件）。

### T26-1 约 20 秒 Starting：一次点击持续 Starting、`created_at` 计时、刷新不归零、无需二次点击自动进 Running/ready — PASS

- 场景 ID：实例 `4f42d0e1b77b`（合成名 `t26-slow-20s`），UI 弹窗真实点击 Start 创建。
- 进程/时序证据：子进程 `process_start` → `ready_line_printed` 实测 **20,021 ms**；子进程 PID `4148849` 在 t=2s / 8s / 14s 三次进程树采样中始终是**唯一 1 个**沙盒子进程，未发生重复进程；页面加载全程 `starting`（无 iframe 显示，`sharedPanelHidden=true`，无双层叠加），`data-icon="spinner"` 圆环弧图标。
- 刷新计时证据：在 `t0 + 10,946 ms` 处整页 reload 并重新选中该 tab，elapsed 显示 **`10s`**（由 `created_at` 计算；根据 `process_start - created_at = 823ms` 折算刷新瞬间实际 elapsed 落在 `[10.05s, 10.65s]`，floor 恰为 `10`）——刷新未归零。刷新后重新挂计数器观测 `create/restart/stop` 三类 POST 计数均为 **0**（未发生第二次提交或额外生命周期请求）。
- 终态与截图：无需二次点击自动进入 `running`（UI 2s 轮询在 rel≈22.8s 观察到），iframe 元素展示并 `frameState: ready`，`Transport: dsh web ui`，`window.alert` 调用 0 次。代表状态卡画面亦见 T26-5 的 `t26-ev-starting.png`（同步前后状态校验均为 `starting`）。

### T26-2 启动取消窗口（pre-Spawn / dump-config pre-`cmd.Start` 迟到句柄 / 卡住 Spawn 有界 409）

#### T26-2a pre-Spawn（`--version` 门、`cmd.Start` 前）取消 — PASS

- 前置：正常重启沙盒 daemon 清空版本 memo，启用 `--version` hold 旗标（零 `cmd.Start` 服务器子进程产生）。
- 实例 `b45b5e821d51`（合成名 `t26-pre-spawn-cancel`）：确认 `starting` 且 wrapper 进程 PID `4157528` 存活、`dsh-server` 数量为 **0** 后，点击 UI 真实 **Stop** 按钮。
- 实际后端序列（API 高频采样）：`starting (5ms) → stopped (16ms, termination_intent=start_cancel)`；UI 实际渲染序列 `starting (11ms) → stopped (96ms)`。说明：`stopping` 与 `stopped` 在此零子进程取消路径由 `terminalizeSpawnError` 背靠背提交，窗口约 11ms 短于一次 HTTP 往返，实测观测序列如实记为 `starting → stopped`；`stopping` 先落盘由 T09/T08 单测确定性覆盖。
- 取消后原 Start 请求返回 HTTP **400**（版本探测子进程被 ctx 取消杀死：`version probe ... signal: killed`，不含 token）；1.5s 稳定观察窗内**无迟到 `running`**；`GET /api/instances/dsh` 返回 `iframe_src == ""`；wrapper 进程 `4157528` 已回收、`dsh-server` 为 0；UI 显示静态 `stopped` 空心环图标卡（`Stopped` 标题、`Transport: stopped`）、0 alert。

#### T26-2b pre-`cmd.Start`（`--dump-config` 阶段）hold 取消 + Spawn 继续返回后迟到句柄回收 — PASS

- 实例 `31a51c877a56`：启用 `--dump-config` hold（版本已 memo 或透传均不阻塞 UI capability），wrapper dump 子进程阻塞时 UI 点击 Stop。
- 后端实测序列：`stopping (14ms, start_cancel) → stopped (35ms, start_cancel)`；`iframe_src == ""`；取消后无 `running` 复活；所有服务器进程全部回收为 0；UI `Stopped` 静态图标卡、0 alert。
- **精确的“`cmd.Start` 返回句柄后、Manager 完成 `running` map 注册前”微秒级纯内存指令窗口**：外部测试无法不借助产品 test seam 确定在该几条指令之间暂停并取消，按规则标 **Not verified（该精确指令子窗口）**；承接证据为下方 `-race` 全绿单测 `TestIssue167StartCancelAfterSpawnBeforeRegister`，且 T26-2b 已真实验证取消后 Spawn 返回句柄进入迟到回收的完整链路。

#### T26-2c 取消后 Spawn 仍卡住 → Stop 1s 有界 HTTP 409 `stop_in_progress`、记录保持 `stopping`、释放后后台 owner 完成回收 — PASS

- 注入（纯沙盒）：wrapper 在 `--dump-config` hold 分支额外生成一个继承 stdout 管道的孙进程 `sleep 180`（wrapper 被 ctx 取消 SIGKILL 后孙进程仍存活并持有管道写端，使 `CombinedOutput` 持续阻塞，从而确定性卡住 `Spawn` 返回；孙进程 PID 记录在沙盒控制文件，清理时只杀已核验收 cmdline 为这些 PID 的进程）。
- 实例 `17b179cd6d19`：确认 hold 与孙进程持管后点击 UI **Stop**。
  - 浏览器自身发出的 `POST /api/instances/stop` 实测收到 **HTTP 409**，精确 body：`{"error":"stop_in_progress","id":"17b179cd6d19","status":"stopping"}`（生产默认 `stopWaitBound` 1s 到期返回）。
  - 连续观测 **2.6s**（14 次采样，> 1s 有界返回时间）：后端 `status` 每一次均为 `stopping`（intent `start_cancel`），**0 次提前变 `stopped`、0 次 `running`**；UI 在下一次刷新后稳定显示 `Stopping` 面板标题、`Transport: stopping...` 且 `sharedPanelHidden=true`，`window.alert` 为 **0**。持管孙进程在此期间保持存活。
  - 释放动作：仅杀死已核验收 `/proc/<pid>/cmdline` 精确等于 `sleep 180` 的本场景孙进程 PID `4160264`（不碰任何其他进程）。
  - 释放后：**无需再点任何按钮**，后台原 owner 在 **71ms** 内自动收敛到 `stopped`（`convSeq`: `stopping (6ms) → stopped (71ms)`，`termination_intent=start_cancel`）；`iframe_src == ""`，沙盒测试子进程与孙进程全部清零，UI 显示 `Stopped` 静态图标卡，0 alert。

### T26-3 ready 竞争窗口 Stop（3 轮真实时序） — PASS

合成服务器 `ready_delay_ms=2200`（真实 60s ready 超时未动），三轮实测后端序列：

| 轮次 | 实测后端序列（API 高频采样） | 最终 intent | 终态 `dsh_info` 可导航字段 | 无迟到 running / 0 alert / 进程清零 |
|---|---|---|---|---|
| 1（ready 边界前点 Stop） | `starting(5ms) → stopped(2180ms)` | `start_cancel` | `iframe_src`/`proxy_port`/`port` 全 `""` | 是 |
| 2（与 ready 同一竞争窗口） | `starting(10ms) → running(2202ms) → stopped(2732ms)` | `user_stop` | 全 `""` | 是 |
| 3（`running` 后立即 Stop） | `starting(4ms) → running(2213ms) → stopped(4218ms)` | `user_stop` | 全 `""` | 是 |

三轮均无 `stopping → running` 迟到覆盖，终态 UI 均为 `stopped`，所有 `dsh-server` 子进程回收完毕（每轮结束 `sbServerPids()` 为 0）。

### T26-4 同页重复点击与两浏览器标签页并发操作 — PASS

1. **创建弹窗同一帧三连点 `#start-instance-btn`**：首次点击后按钮立即 `disabled=true`；页面 fetch 计数器实测 `POST /api/instances` **仅 1 次**，同名实例记录 **仅 1 个**，弹窗正常关闭。
2. **`starting` 期间 15ms 间隔连点 Stop 6 次**：实测 `POST /api/instances/stop` **仅 1 次**（UI operation helper 合入同一 pending），终态 `stopped`。
3. **两个浏览器标签页并发点击同一实例 UI Stop**：两标签同时 `Stop` 按钮点击均触发，收敛后两页实例均为 `stopped`，0 alert。
4. **两个浏览器标签页并发对同一旧 ID（`4665a9d44ecc`）POST Restart**：
   - 标签 1 收到 **201**（新实例 `c0f4e81b6b56`，`restarted_from="4665a9d44ecc"`）；标签 2 收到 **410** `{"error":"instance_replaced","id":"4665a9d44ecc","new_id":"c0f4e81b6b56"}`。
   - 总实例数前后不变（3 → 3），由 `restarted_from` 指向旧 ID 的新记录恰为 **1 条**；重启窗口内实测新 `process_start` **恰为 1 次**（服务端最多 1 个新进程的进程级证据）。
   - 旧 ID `GET /api/instances/dsh` 返回 **410**（`new_id` 指向同一胜者）；两标签页自动接续后 `state.activeInst` 均为 `c0f4e81b6b56`，两页 `window.alert` 计数均为 **0**。测试后第 2 标签页已关闭。

### T26-5 单次、连续、多标签 Restart 与 `tab_order` 原位 / 旧资源清理 — PASS（附一条基线范围外观察）

- **单次 Restart（两标签同开在 `stopped` 旧页上，标签 1 点 UI Start 触发替换）**：
  - 旧 `71ee84a2eae0` → 新 `52509ee9277f`；旧 ID 从 `instances` 消失，标签 1 进入新 ID。标签 2 不做手动刷新，靠自然 2s refresh 在 **1,781ms** 自动接续到新 ID `52509ee9277f`，面板标题为 `Restarting dsh-web…`（`status: starting`），随后稳定在 `52509ee9277f`；全程未跳到邻居 `nA`/`nB`，切换到新 ID 后未出现旧 `Stopped` 标题残留。
- **3 次连续 Restart**：链 `71ee84a2eae0 → 52509ee9277f → 1aa760c3060f → 067de9d946f9`。
  - `replacements` 中所有历史 alias 均直接指向最终当前 ID `067de9d946f9`（无任何值再指向另一个 alias 键，单跳不变量成立）；3 个历史 ID 调 `GET /api/instances/dsh?id=<old>` 全部返回 **410 `instance_replaced` 且 `new_id` 全等于最终当前 ID**。
  - 旧代理端口清理：捕获历史 2 个旧 proxy 端口做 TCP 连接探测全部**连接失败（已关闭）**，当前新实例 proxy 端口连接**正常（开放）**；`running` 状态实例直接 POST `/restart` 返回 **409**（不提供 running Restart 矩阵一致）。
- **多标签并发 UI Start（对 `stopped` 当前 ID 同时点 `Start`）**：标签 1 得 **201**、标签 2 得 **410**；实例总数前后 **3 → 3** 不变，替代实例只 1 个；两标签收敛同一 `newestId`（`0c27fec882f8`），两页 0 alert。
- **邻居实例零扰动**：另两个 `running` 实例在整个 Restart 矩阵前后的子进程 PID 完全未变（`4171881 → 4171881`、`4171934 → 4171934`）且状态保持 `running`；初始 `target` 的旧子进程在 Stop 阶段即已回收（PID 不存活）。
- **持久化 `tab_order` 原位替换直接证据（最小定向探针）**：直接读取磁盘 `state.json` 的 `tab_order['__main__']` 数组在 UI `Restart` 前后比对：长度不变、新数组严格等于旧数组**仅在原索引把 old ID 替换为 new ID**（目标索引 `25 → 25`），新 ID 在数组中恰好出现 1 次，存活实例相对顺序 `[A, newT, B]` 不变。
- **范围外基线观察（非 #167 引入，按规则只记录不顺手修）**：`GET /api/instances` 的 `instances` 数组按 `st.Instances` 切片顺序返回（Restart 在切片里 remove-old/append-new，UI `renderTabs` 直接按该数组画 tab，所以页面标签条的视觉位置在 Restart 后移到末尾，即使持久化 `tab_order` 字段是原位的）；以及 `Delete` 不从 `st.TabOrder` 清理已删 ID。经核对两者在基线 `25fcc53` 完全相同（基线 `List()` 原样返回 `st.Instances`、`Restart` 同样 splice+append 切片、API 不下发 `tab_order`），故属于既有基线行为，不在本任务内修改，留作后续独立议题候选。

### T26-6 真实 dsh 二进制普通 Start / ready / Stop（环境已安装真实 dsh 0.2.2） — PASS

- 模式切为 `mode="real"`（wrapper `exec` 真实安装 dsh），通过真实 UI 弹窗点击创建 `dsh-web` 实例（合成名 `t26-real-dsh-accept`）：
  - 后端序列 `starting (756ms) → running (13,499ms)`；`dsh_info` 返回 `version: "0.2.2"`、`version_supported: true`、`remote_capable: true`、`overlay_verified: true`、`iframe_src` 非空。
  - 真实 Chrome iframe 元素展示且 **`frameState` 达到 `ready`**（就绪后观察时已为 ready）；`scope-warning` 隐藏且文本为空（**`mw_lease` 修复在真实 dsh 远程 Tailnet 嵌入下实测无“缺少凭证”误报**）；底部 transport 显示 **`Transport: dsh web ui`**（`warn: false`，未卡在 starting）。
  - 运行期沙盒真实 `dsh web` 子进程仅 **1 个**（PID `4176798`），其 proxy 端口 TCP 连接开放。点击 UI **Stop**：后端序列 `stopping (24ms) → stopped (832ms)`，intent `user_stop`；`iframe_src`/`proxy_port`/`port` 全清空，旧 proxy 端口 TCP 连接已关闭；原真实子进程 PID 不存活，沙盒 daemon 的全部后代进程数为 **0**；UI 为静态 `stopped` 空心环图标卡（无转圈）、0 alert。测试实例随后已删除，子进程保持 0。

### T26 同步取证截图（每张均在截图前后各查一次后端 `/api/instances` 确认状态未变）

存放于 `<sandbox>/evidence/t26/screenshots/`（中性文件名；逐张目视确认无 token、无真实路径、无主机名/账户名、无浏览器地址栏 URL、无会话正文）：

| 文件名 | 截图前后后端状态 | 面板标题 / 图标 `data-icon` / transport | 备注 |
|---|---|---|---|
| `t26-ev-starting.png` | `starting`（前后一致） | `Starting dsh-web…` / `spinner` / `Transport: starting...` | 无 iframe、单一状态面 |
| `t26-ev-stopping.png` | `stopping`（前后一致，`start_cancel`） | `Stopping` / `stopping`（环＋方块静态图标） / `Transport: stopping...` | Retry Stop 在 attempt 进行中 disabled（符合 T02 接受设计） |
| `t26-ev-stopped.png` | `stopped`（前后一致，`start_cancel`） | `Stopped` / `stopped` / `Transport: stopped` | 静态空心环、无转圈 |
| `t26-ev-restarting.png` | `starting`（前后一致，带 `restarted_from`） | `Restarting dsh-web…` / `spinner` / `Transport: starting...` | Restart 来源标题正确、无新持久化状态 |

### T26 Not verified 项汇总与承接测试证据（owner 已确认按此原则执行）

以下子项按任务卡规则标 **Not verified**，均因外部无产品探针无法安全/确定注入，未伪造结果、未修改产品加诊断开关：

1. 精确的 **“`Spawn` 返回后、Manager 句柄注册前”纯内存微秒指令窗口**取消（外部不可确定在该几条指令间暂停；相邻路径 B1 pre-`cmd.Start` 取消、B2 取消后 Spawn 返回迟到句柄回收、C ready 竞态均已实测通过）。
2. **第一次 `Kind.Stop` 返回真实错误并触发 Retry**（属 T27-2，亦影响 T29 对应“真实后端 `stop_attempt_failed=true` 截图格”）。源码依据：`killPID` 对 `ESRCH` 返回 nil（自己子进程不产生 `EPERM`）；`unexpectedReapErr` 忽略所有 `*exec.ExitError`；proxy close 一次 memo；`stop_in_progress` 超时 409 走 join 分支不置 `StopAttemptFailed`，故外部不注入产品探针无法触发。
3. **运行中 reverse proxy listener 意外死亡（proxy failure）**（属 T27-3）：代理 listener 位于 daemon 进程内，外部关闭需注入探针/侵入进程内部，按 T26/T27 规则不做侵入。

**新鲜运行的 `-race` 直接承接测试（全部 exit 0、0 SKIP、0 DATA RACE，日志保留在 `<sandbox>/evidence/unit-carry/`）**：

- `go test -race -count=1 -v ./internal/framework -run '^(TestIssue167StartCancelBeforeSpawnVisibleStarting|TestIssue167StartCancelAfterSpawnBeforeRegister|TestIssue167StartCancelStuckSpawnBoundedStopAndLateReclaim|TestIssue167StopRetryAfterFailureCallsKindStopTwice|TestIssue167ConcurrentStopJoinsSingleAttempt|TestIssue167ConcurrentRetryStopMergesNextAttempt|TestIssue167ReapTimeoutStopFailureKeepsStoppingAndRetries|TestIssue167StopAttemptFailedRecordStopFailureSetsFlag|TestIssue167StopAttemptFailedClearedBeforeRetrySignal|TestIssue167PublisherProxyFailureReclaimsBeforeFailed|TestIssue167ReadyTimeoutTeardownBeforeFailedAndHandleReclaim)$'` → **11/11 `--- PASS`、exit 0**（含 `TestIssue167StartCancelAfterSpawnBeforeRegister`、`TestIssue167PublisherProxyFailureReclaimsBeforeFailed`、`TestIssue167StopRetryAfterFailureCallsKindStopTwice` 真实 Kind.Stop 调用恰 2 次）。
- `go test -race -count=1 -v ./internal/framework -run '^TestIssue167StopAttemptFailed'` → **5/5 PASS、exit 0**（`stop_attempt_failed` 置位、提前清、终态清、Retry 前清、不匹配保护全通过）。
- `go test -race -count=1 -v ./internal/instance/dsh_web ./internal/instance/opencode_web -run '^TestIssue167RevStopRetryAfterFailure$'` → 两包各 **1/1 `--- PASS`**（各约 6s 真实重试过程，非 SKIP）、exit 0、0 DATA RACE。
- 前端 `Retry Stop` enabled/disabled 与 `stop_attempt_failed` 标志合同亦包含在已跑绿的 `web_lifecycle.test.mjs`（C3 等 37/37 pass / 0 skip）内。

### T26 认证文件与清理核对（本阶段中间检查）

- 每次沙盒 daemon 重启（含上述多次测试重启）后沙盒 `auth/` 目录权限 0700、仅当前沙盒进程 1 个 0600 token 文件，token 值为用户已知沙盒临时值（从不进入 argv/日志/仓库文档）。
- 复核真实 `legacy-auth.json`：mtime `2026-11-09 18:11:33 +09:00`、长度 54、权限 0600、SHA-256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` **与 T26 启动前基线完全一致**；真实 `auth/` 目录始终不存在（未创建、未触碰）。生产 daemon 与其他沙盒进程从未被信号或替换。

## T27 验收执行结果（停止、失败、健康、退出、恢复）

> 承接 T26 同一沙盒登记与 1 daemon + 1 Chrome 串行预算；所有 ready 超时均未缩短（真实 60s），所有测试 double 只位于 `<sandbox>`，产品代码在 T27 期间除下述 T24 缺陷修复外零新增诊断/探针。

### T27-1 停止路径：`starting → stopping → stopped`、`unhealthy → stopping → stopped`、重复 Stop 与卡住有界 — PASS

- **`starting → Stop → stopping → stopped`（`start_cancel`）**：
  - 除 T26 的 pre-`cmd.Start`（实例 `b45b5e821d51`）、ready 竞态第 1 轮（`starting(5ms) → stopped(2180ms)`，`start_cancel`）、孙进程持管有界 409（实例 `17b179cd6d19`）外，另用 `ignore_sigterm` 服务器（真实 5s SIGTERM 宽限期）实测：后端 `stopping` 自 **11ms** 持续至 **4932ms**（**持续 4921ms**，32 次采样），约 5s 宽限期到点后升级 **SIGKILL** 并收敛 `stopped`（intent `start_cancel`），无子进程残留。
  - 同步几何实证：Starting 状态卡 info 3 行、Stopped 状态卡 info 2 行时，真实浏览器 `getBoundingClientRect()` 测得图标 `top` **两者均为 `219.1875`、相对面板 `relTop` 均为 `178.1875`（纵向位置差 `0.00px`）**，证明 T26 的图标位置锁定在真实浏览器下完全生效。
  - 同步取证截图：`evidence/t27/screenshots/t27-01-starting-card.png`、`t27-02-stopped-after-start-cancel.png`（截图前后 API 状态校验一致）。
- **`unhealthy → stopping → stopped`（含停止非交互旧页与历史原因区分）**：
  - 用健康失败文件使上游健康探测返回 503（带 cookie 的 iframe 不受影响）：实例 `running → unhealthy` 实测耗时 **16.0s**（健康间隔 5s × 3 次失败阈值），序列 `running(8ms) → unhealthy(16014ms)`。
  - `unhealthy` 下实测：上游服务器进程 PID 不变且存活（`isPidAlive=true`），**保留 iframe 显示**（`frameState: ready`、`shown: true`、非紧凑 50% 分割，而是紧凑横幅 `data-compact="true"`：横幅底边 `155.5625` 与 iframe 顶边 `155.5625` 相接、零重叠），显示 `Unhealthy` 与 `last_error: dsh health probe failed`。
  - 清除故障文件后健康恢复：`unhealthy(3ms) → running(3673ms)`，进程 PID 不变。
  - 再次进入 `unhealthy` 后点击 UI **Stop**：旧 iframe 在 `stopping` 期间保留显示但 **`pointer-events: none`**（中间采样 `ms≈3898`：`status: stopping, intent: user_stop, compact: true, panelTitle: Stopping, iframes: [{shown: true, pe: "none"}]`），持续约 5s 后落 **`stopped` 且 `termination_intent: "user_stop"`**（用户意图未被历史健康错误/`last_error` 改成 `failure_teardown`），终态 `last_error` 清除、静态 `Stopped` 图标卡、`Transport: stopped`、无残留进程、0 alert。
  - 截图：`t27-03-stopping-noninteractive.png`（Stopping 紧凑横幅 + 下方保留旧页）、`t27-04-stopped-after-unhealthy.png`。
- **重复 Stop 合入、卡住 Spawn 1s 有界 409 与后台 owner 回收**：已由 T26-4（6 次连点只发 1 个 POST，收敛 `stopped`）与 T26-2c（HTTP 409 `stop_in_progress`、2.6s 保持 `stopping`、释放后 71ms 自动 `stopped`）实测通过。

### T27-2 `stop_attempt_failed=true` 的真实 Retry 流程 — Not verified（外部不可无侵入注入），承接测试全绿

- **Not verified 理由（与 owner 确认原则一致）**：如前源码核查，HTTP 超时 409 `stop_in_progress` 走 join 分支**不置 `stop_attempt_failed`**（只有 `Kind.Stop` 返回错误、`enterStoppingOnce` 持久化错误、终态持久化失败才调用 `recordStopFailure`）。自己子进程信号不会返回 `EPERM`（ESRCH 被 `killPID` 吞掉），因此不加产品探针无法产生第一次 `Kind.Stop` 失败。未伪造页面状态截图。
- **新鲜 `-race` 承接测试（exit 0，0 SKIP，0 DATA RACE）**：
  - `TestIssue167StopRetryAfterFailureCallsKindStopTwice`（真实第一次失败、第二次调用后成功且 Kind.Stop 恰调用 2 次）——PASS。
  - `TestIssue167ReapTimeoutStopFailureKeepsStoppingAndRetries`、`TestIssue167ConcurrentRetryStopMergesNextAttempt`、`TestIssue167ConcurrentStopJoinsSingleAttempt` —— 全部 PASS。
  - `TestIssue167StopAttemptFailed*`（5 个：置位、提前清、终态清、Retry 前清、不匹配保护）—— **5/5 PASS**。
  - driver 层 `go test -race ./internal/instance/dsh_web ./internal/instance/opencode_web -run '^TestIssue167RevStopRetryAfterFailure$'` —— 两包各 **1/1 PASS**（真实执行两次尝试过程）。
  - 前端 C3（Retry Stop 仅由 `stop_attempt_failed` 决定而非 `last_error`、pending 时禁用）——已在 lifecycle Node 套件 PASS。

### T27-3 失败收敛与 real 60s ready timeout（不缩短超时） — PASS

- **不伪造前端超时**：慢启动与文档长加载实测均无前端捏造 `Startup timed out` / `Failed` / 百分比（T26-1、T27-4 均验证）。
- **真实 60s ready timeout（抑制 ready 行，绝不缩短超时）**：
  - 实例合成名 `t27-ready-timeout-60s`（子进程真实 `process_start` → 收到 `SIGTERM` 间隔实测 **`59,947ms`**）；
  - 后端实测序列：`starting(59ms) → failed(60,014ms)`（intent `failure_teardown`，`last_error` 非空含 ready timeout 原因）；
  - **子进程先于失败落盘被回收的直接证据**：子进程首次检测到死亡的时刻偏移为 **`60,014ms`**，与首次观测到 `failed` 的时刻 `60,014ms` 同一时刻（不差于 failed 可见时刻）；60 秒等待期间记录一直保持 `starting`（59s 前从未出现 failed）；
  - 终态 `dsh_info` 的 `iframe_src`/`proxy_port` 全空；UI 显示 `Failed` 标题 + `iconData: "failed"`（静态环＋叉图标）；
  - **截图 `t27-ready-timeout-failed.png`** 前后 API 状态均为 `failed`；
  - **超时后再 Start（Restart 替换）**：UI 点 `Start` 产生新 ID（`restarted_from` 指向超时旧 ID），新实例进入 `running` 时**旧 PID 仍保持死亡**、新子进程独立存活（新旧不并存），旧 alias 单跳指向新 ID。测试后新实例已正常 Stop/Delete，子进程清零。
- **proxy failure（reverse proxy listener 死亡）与缺少依赖的恢复选择**：`proxy failure` 因代理监听在 daemon 进程内、无外部无侵入关闭手段标 **Not verified**（`TestIssue167PublisherProxyFailureReclaimsBeforeFailed` 在 `-race` 下 PASS 承接）；缺失依赖三选一弹窗流程未在本轮单独重造真实“无 dsh 机器”环境，该分支的 frontend 合同（统一 operation pending、不重复请求）已在 T05/Node 合同中覆盖，**完整端到端三选一弹窗标 Not verified**。

### T27-4 自然退出（exit code `0` 与 `7`） — PASS（两值均实测）

通过上游进程自触发 `os.Exit(code)`（非用户 Stop）触发自然退出：

| 退出码 | 到达 running 后实测后端序列 | 退出瞬间 API `exit_code`（字段存在） | 持久化 `termination_intent` | 稳定 2s 后状态 / `exit_code` | UI 卡片标题 / `data-icon` / 文本 | `dsh_info` | 操作按钮（可见） | 截图与前后状态校验 |
|---|---|---|---|---|---|---|---|---|
| `0` | `running(4ms) → exited(64ms)` | **存在且 `0`** | 空（无 stop intent） | `exited` / `0` | `Exited` / `exited`（静态环＋箭头图标）/ `exit code: 0` | `iframe_src == ""` | Start（可用）、Delete（可用），无 Stop | `t27-exited-code-0.png`，前后均 `exited` |
| `7` | `running(4ms) → exited(22ms)` | **存在且 `7`** | 空 | `exited` / `7` | `Exited` / `exited` / `exit code: 7` | `iframe_src == ""` | Start（可用）、Delete（可用），无 Stop | `t27-exited-code-7.png`，前后均 `exited` |

两者 tab `data-status` 均为 `exited`、圆点类均为 `status-exited`；**未先进入 `stopping`/`stopped`，未被晚到 load/status 覆盖，无 Stopped 文案，0 alert**；实例测试后已 Delete 回收。

### T27-5 iframe 文档 loading / 长加载 Reload 与代际竞态 — PASS（并修复 3 个真实产品缺陷）

#### 执行中发现并修复的 T24 产品缺陷（均在沙盒真实 Chrome 首次暴露）

1. **D-RELOAD-1：远程跨源下点击 Reload / Retry 直接抛 `SecurityError` 崩溃**
   - 现象：iframe 代理 origin 与主页面跨源时，`reloadFrame` 直接读取 `frame.contentWindow.location.reload()` 被 Chrome 抛 `SecurityError` 且未捕获，Reload 完全失效（Node 假 DOM 同源 stub 掩盖了它）。
   - 修复（`dsh_web.js`、`opencode_web.js` 对称）：`try { ... location.reload(); didReload = true } catch { didReload = false }`；若未成功（跨源拒绝/方法不存在）且 `dataset.src`/`src` 存在，回退为合法跨源赋值 `frame.src = target`。
   - 合同与 RED：新增 `contract: cross-origin iframe Reload falls back to src reassignment without SecurityError and readies current generation`；在 `5620a0c` 上跑该合同 exit **1**（两 kind 均报 `reloadFrame must NOT throw cross-origin SecurityError`）；修复后 PASS。
2. **D-RELOAD-2：5s 长加载 Reload 提示被周期重绘覆盖，且文档 loading 中 iframe 被显回**
   - 修复：`session.longLoading` 在新代际/`onLoad`/`onError` 复位，5s timer 命中当前代际时置位并经共享展示重绘；`_showPresentationLoading` 与 `_beginNavigation` 在 `longLoading` 时保留 `showReload: true` 与 “The interface is taking a long time to load.” 文案；`_startPolling` 同 src 分支在共享展示下不再强行 `frame.hidden = false`；`reloadFrame` 移除回调末尾强显 `frame.hidden = false`（显隐统一由导航状态决定）。
   - 合同与 RED：`contract: long-loading Reload hint survives periodic status repaints and keeps loading iframe hidden until ready`。初次 RED 用例探针发现 `tick` 在拿到 `iframe_src` 后即退出续轮、单靠 fake timer 不能复现 2s 页面 `syncStatus` 覆盖，但真实 Chrome 中已直接证实覆盖症状与修复效果（下方 5.6s 实测）。
- **门禁**：上述修复后 `node --test internal/ui/testdata/web_lifecycle.test.mjs`（当时 39 项全绿）、既有 60 项 Node、`go test -count=1 ./internal/ui` 均 exit 0；`web_lifecycle_test.go` 精确钉值随合同增至 `wantContractRuns = 33, wantTotal = 39` 同步更新（与 `Reload` 修复合计，最终统一跑全门禁，见文末汇总）。

#### 真实浏览器代际竞态验收结果（修复后沙盒二进制实测） — PASS 10/10

- 代际序列严格递增：`gen0 = 1`（初始 ready）→ 首次手动 `reloadFrame` 得 **gen 2**（上游服务器事件 `slow_iframe_doc_begin` 配置 **8000ms** 在 rel≈9ms 开始）→ 约 5.6s 时页面 `Loading interface…`、长加载提示与 **Reload 按钮可见（`hidden: false`）**、iframe 保持 **`hidden: true`**、后端 `status: running` → 点击真实页面 `Reload` 按钮得 **gen 3**。
- **真实晚到旧代际不覆盖新代际**：gen 3 对应短延迟文档（200ms）在上游 **5822ms**（相对起始）完成、页面在 **6089ms** 进入 ready 并展示 iframe；**gen 2 的 8000ms 慢文档直到上游 `8010ms` 才真正结束（晚到约 1.9s）**。在 gen 3 ready 之后跨越 gen 2 完成时刻的 **29 次采样**中：`frameState === 'ready'` 且 iframe 可见且 overlay 隐藏的比例为 **29/29（异常数 0）**，旧代际回调零覆盖。
- 全程后端保持 `running`、`Transport: dsh web ui`，最终 0 alert；截图 `t27-running-after-reload-ready.png`（拍摄前后 API 均为 `running`）已目检（中性合成界面）。

### T27-6 daemon 重启恢复（三种 `termination_intent`）、Restart alias 持久与 Delete 回收 — PASS（附未覆盖风险边界实证）

#### A. 持久化 `stopping` 三种 intent 的 SIGKILL 崩溃重启恢复 — 三项全 PASS

统一测试法：在磁盘 `state.json` 上确认记录持久为 `stopping` 且 `termination_intent` 为目标值、且相关沙盒子进程存活后，对沙盒 daemon 发 **SIGKILL**（不做任何预停或预收敛），立即以同一沙盒配置根启动新 daemon 并读 API 与真实浏览器页面。

| 持久化 intent | 构造方式与 kill 前证据 | 重启后 API `status` | `recovery_unconfirmed` | 浏览器面板 / 图标 | 界面诊断文本与措辞检查 | 截图及前后 API/UI 状态夹击 | 孤儿进程边界实证与清理 |
|---|---|---|---|---|---|---|---|
| `user_stop` | `running` 后 `Stop` + `ignore_sigterm`（5s 宽限期），`stopping` 持续 >1.5s 后 kill（子进程 PID `85243` 存活） | **`stopped`** | **`true`** | `Stopped` / `stopped`（静态空心环） | 英文界面显示 `Final result before the previous daemon restart is unconfirmed.`，无 `reclaimed`/“已回收”字样 | `t27-recovery-user_stop-verified.png`，前后 API 与页面 state 均 `["stopped","stopped"]` | **旧 OS 子进程在记录恢复后仍存活（`orphanAlive=true`）**，证实恢复只收敛记录；随后测试脚本只杀该特定 PID 清理（已核实死亡） |
| `start_cancel` | `--dump-config` hold + 孙进程持管使 Spawn 卡住（跨越 1s `stopWaitBound` 仍稳定保持 `stopping`），kill 时孙进程存活 | **`stopped`** | **`true`** | `Stopped` / `stopped` | 同上英文未确认诊断、无回收声称 | `t27-recovery-start_cancel-verified.png`，前后均 `stopped` | 持管进程在记录恢复后仍存活；释放 hold 并杀特定孙进程清理完毕 |
| `failure_teardown` | `no_ready_line` 真实 60s ready timeout 后落盘 `stopping` + `failure_teardown`，kill 时子进程 PID `45073` 存活 | **`failed`** | **`true`** | `Failed` / `failed`（静态环＋叉） | 同上未确认诊断、无回收声称 | `t27-recovery-failure_teardown.png`（首轮干净 PASS 已采，前后均 `failed`） | 旧子进程恢复后仍存活；测试脚本杀该特定 PID 清理（已核实死亡） |

> 所有恢复项的 `iframe_src` 均为空、0 alert；同名早期重跑快照（`t27-recovery-user_stop.png`、`t27-recovery-start_cancel.png`）为调试过程中间帧，正式账本只以上方清单中的 `-verified` 文件为准。

#### B. Restart alias 跨 daemon 重启持久 + `tab_order` 不变 + Delete 回收 — PASS（7/7）

- 单次 Restart 把旧 ID `old_id` 替换为 `new_id` 并收敛后重启沙盒 daemon：重启前后 `state.json` 的 `tab_order` 数组**完全相等**（长度与顺序均不变），实例数不变；`replacements[old_id] == new_id` 单跳保持；`GET /api/instances/dsh?id=<old_id>` 在重启后仍返回 **410** 且 `new_id` 正确，而 `new_id` 返回 200。
- 随后 **Delete 当前实例 `new_id`**：API 返回 200，`instances` 中不再包含 `new_id`，`replacements` 变为空（旧 alias 一并回收），再访问 `old_id` 从 **410 变为 404 not-found**（不再指向已被删除的旧目标）。

### T27 截图文件清单（中性截图，均目检无 token/真实路径/地址栏 URL/会话正文）

位于 `<sandbox>/evidence/t27/screenshots/`：
`t27-01-starting-card.png`、`t27-02-stopped-after-start-cancel.png`、`t27-03-stopping-noninteractive.png`、`t27-04-stopped-after-unhealthy.png`、`t27-ready-timeout-failed.png`、`t27-exited-code-0.png`、`t27-exited-code-7.png`、`t27-running-after-reload-ready.png`、`t27-recovery-user_stop-verified.png`、`t27-recovery-start_cancel-verified.png`、`t27-recovery-failure_teardown.png`。

### T27 未验证项汇总（供 T31 收口规则参考）

1. `Kind.Stop` 第一次真实返回错误的 Retry（Not verified，承接测试见 T27-2，-race 全绿）；
2. reverse proxy listener 意外死亡的 proxy failure 真实端到端（Not verified，`TestIssue167PublisherProxyFailureReclaimsBeforeFailed` -race PASS 承接）；
3. 真实缺依赖环境下三选一恢复弹窗的完整端到端（Not verified，前端 operation pending/防重复合同已绿）。

上述 `Not verified` 项按 owner 确认的 T31 规则，**不会在最终交付时被写成已验证 PASS**；若 T31 判断它们属于“必需真实场景”，则按规则交付中间结果并保持 issue #167 未收口。

## T28 验收执行结果（opencode 共享路径、真实启停与 PTY 回归）

> 同一沙盒串行执行，全程 1 沙盒 daemon + 1 Chrome。真实上游二进制：`opencode` v2.4.4（位于系统用户目录，直接原生使用，未安装/升级任何依赖；TCP 健康转发仅在沙盒 PATH wrapper 中启用）。所有测试实例在测后均 Stop/Delete，结束时沙盒实例数为 0、子进程为 0。

### T28-1 真实 opencode 普通 Start / ready / frame load / Stop — PASS（12/12）

- 通过真实 UI 弹窗创建 `opencode-web` 实例（合成名 `t28-real-opencode`）：实测后端序列 **`starting(18ms) → running(502ms)`**；真实 opencode 版本 **`2.4.4`**。
- 运行期 `opencode` info 就绪且字段完整：`iframe_src` 非空、`host="127.0.0.1"`、`port="42877"`（上游监听端口）、`api_base` 非空；TCP 连接上游端口探测为开放。
- 进程证据：运行期沙盒主上游进程恰为 **1 个真实 `opencode serve` 进程，PID `89451`**；服务器地址监听探测确认在 `42877` 监听。
- 真实 Chrome iframe 加载：`frameState` 达到 **`ready`**（iframe 展示）；底部 transport 为 **`Transport: opencode web ui`**（无 warn 黄色态，与 dsh 各自正确）。
- 点击 UI **Stop**：实测后端序列 **`stopping(10ms) → stopped(225ms)`**，`termination_intent: "user_stop"`；终态 `iframe_src`/`host`/`port` 全空（旧 src 清空），iframe 不再展示，UI 为静态 `Stopped` 图标卡；旧上游端口 TCP 连接已关闭、PID `89451` 及所有沙盒 `opencode serve` 后代进程全部回收为 0，全程 0 alert。

### T28-2 opencode 七态共享展示矩阵、Restart 接续与 info 就绪门 — PASS（覆盖全部七态）

所有七态均用 opencode 实例实测，`dsh-web` 与 `opencode-web` 共用同一 `lifecyclePresentation`、同一 `.web-status-icon` 圆环图标槽与按钮矩阵：

| 状态 | 真实构造方式（无伪造 state） | 实测面板 / 图标 `data-icon` / 操作按钮矩阵 | `iframe_src` 就绪门与流清理 | 截图（前后 API 状态夹击） |
|---|---|---|---|---|
| `starting` | 沙盒临时 tag `preStart: sleep 12`（仅写沙盒 `tags.json`，测后恢复原文件） | `Starting opencode-web…` / `spinner` / 仅 Stop 可用 | `iframe_src`/`host`/`port` **全空**（starting 不就绪）；UI 点 Stop 取消 → `stopped`（intent `start_cancel`），终止后 src 仍全空 | `t28-oc-01-starting.png`（前后 `starting`） |
| `running` | 真实 opencode（普通模式或 TCP 透明转发模式） | 文档未 load 时 `Loading interface…`/`spinner`；ready 后直显 iframe（无 loading 卡、无共享面板叠加）/ 仅 Stop 可用 | 地址完整时 `iframe_src` 非空；截图前后均 `running` | `t28-oc-02-running-frame-ready.png`（前后 `running`） |
| `unhealthy` | TCP 透明转发 wrapper 开启“关闭新 TCP 连接”（已有 iframe/WS 长连接与进程完全不受影响，5s 间隔健康探测失败） | 15.5s 后 `running → unhealthy`；`Unhealthy` 标题、紧凑横幅 `data-compact="true"` 保留 iframe 展示 / 仅 Stop 可用 | iframe `frameState: ready` 且保持连接展示；代理地址端口（`44151`）不变、上游进程不重启；清除封锁后 **5.8s 自动恢复 `running`**（8/8 复验全 PASS，另存 `t28_unh_real_verified.json`） | `t28-oc-03-unhealthy-banner-kept-frame.png`（前后 `unhealthy`） |
| `stopping` | `running` 上对 UI 点 Stop，wrapper 延长 3s 宽限窗口 | `Stopping` / 旧 iframe 非交互紧凑横幅（`pointer-events: none` 或不交互覆盖）/ Retry Stop（未失败时 disabled） | `stopping` 过渡中后落 `stopped`（序列 `stopping(9ms, user_stop) → stopped(3070ms)`） | `t28-oc-04-stopping-noninteractive.png`（拍摄时 `stopping`） |
| `stopped` | 上述正常 Stop 完成 | `Stopped` / `stopped`（静态空心环）/ Start、Delete 可用 | `iframe_src`/`host`/`port` **全清空**，旧 iframe 销毁/隐藏，0 alert | `t28-oc-05-stopped.png`（前后 `stopped`） |
| `failed` | 沙盒临时 tag `preStart: exit 7` 真实 preStart 失败（`POST` 返回 400 但已持久化 `failed` 实例，按实例名取回真实 ID `e70dfa4ee92c`） | `Failed` / `failed`（静态环＋叉）/ `last_error` 非空 / Start、Delete 可用 | `iframe_src` 空；截图前后 API 均 `failed` | `t28-oc-failed-verified.png`（前后 `failed`） |
| `exited` | 真实 opencode 进入 `running` 后由测试从外部向其子进程 PID 发 SIGTERM（**不调 Stop API**） | 序列 `running → exited`（无 `stopping`/`stopped` 中转），`Exited` / `exited`（静态环＋箭头）/ `exit_code` 存在（非 0 信号退出码）/ Start、Delete 可用 | `iframe_src` 空；截图前后均 `exited`，0 alert | `t28-oc-07-exited.png`（前后 `exited`） |

- **Restart 旧页面接续（两标签页，用 `preStart: sleep 4` 确保新实例有足够 Starting 观察窗）**：旧实例 `71e09609b36e`（两标签均选中它）→ 标签 1 点 UI Start 触发 Restart 产生新 ID `52c369bfafb7`；标签 2 在 **1,784 ms** 自动接续到 `newId` 且观测到 **`Restarting` 面板标题**；全程未残留旧 `Stopped` 标题、未跳到无关实例；旧 ID `opencode` info 返回 **410 `instance_replaced`**。测后新实例已正常 Stop/Delete。
- 补充说明：TCP wrapper 用于 `unhealthy` 初次调试的两轮失败（一次 Python `accept` 循环遇 `ECONNABORTED` 误 `break`、一次把绑定变量 `0` 而非 `getsockname()[1]` 打进 ready 行）均为**沙盒测试夹具自身 bug**，已在夹具内修复后重跑通过（修复后 `t28_unh_real_verified.json` 8/8 PASS），未对产品源码做任何修改。auth/scope 既有行为未改，`dsh_web` 与 `opencode_web` scope 监测代码路径未触碰。

### T28-3 真实 PTY 全链路回归（输入/输出、log replay、WS、SSE、resize、Stop、Restart、Delete） — PASS

使用真实 `zsh -f -i` PTY 实例（非 stub、非 mock）：

1. **输入 / 输出 / log tail**：创建真实 PTY 达 `running` 后，`POST /api/instances/input` 发送 `printf 'ALPHA_INPUT_OK_11\n'`（HTTP 200），`GET /api/instances/log?id=<id>`（HTTP 200，`text/plain`）含输入回显与输出标记 `ALPHA_INPUT_OK_11`。
2. **增量 replay（`since` 游标）**：读取 tail 的 `X-Log-Offset`（本例偏移 `341`）后输入 `printf 'BETA_INCREMENT_22\n'`；`GET /api/instances/log?id=<id>&since=341` 返回的增量内容**包含 `BETA_INCREMENT_22` 且不包含旧的 `ALPHA_INPUT_OK_11`** —— `X-Log-Offset` 增量 replay 合同真实生效。
3. **真实 WebSocket 握手 + resize + 输入/输出 + 内核 PTY 尺寸**：页面内建立真实 `WebSocket` 连 `/api/instances/tty/ws?id=<id>`（同源 Cookie 鉴权），握手后发 `{"type":"resize","cols":119,"rows":38}`，随后发送 `stty size<CR>`：终端输出真实回传 **`38 119`**（内核 PTY 尺寸已变为 38 行 119 列），且服务端下发 **`resize` 权威回执控制帧**（`sawResizeAck: true`），输入输出与 resize 全部经 WS 通路真实闭环。
4. **SSE 实时流与心跳**：用 `GET /api/instances/log/stream?id=<id>&preamble=1` 长连接读取（Python 原生 HTTP 客户端交叉验证流字节）：首帧立即下发 ring tail（`next` 游标），随后 1 秒 ticker 准时推送实时增量帧（`1.00s` 帧内包含刚通过 API 输入的 `echo SSE_PY_MARKER_777` 的输出标记 `SSE_PY_MARKER_777`），并在 `2s / 3s / 4s / 5s` 每秒准时收到 8 字节 `: ping\n\n` 心跳帧。流协议与周期未被新生命周期改动影响。
   - 说明：早期两轮 JS 内用 `Promise.race([reader.read(), timeout])` 读 SSE 的探针漏读增量，是由于 `race` 超时遗弃 pending `reader.read()` 造成队列错位，改用原生 HTTP socket 按字节顺序读取后立即全部复现通过——产品 SSE 无异常。
5. **Stop / Restart / Delete**：
   - UI Stop → `stopped` 且 `termination_intent: "user_stop"`，停止后 log 回放仍可读取；
   - UI Start（Restart）产生新 ID（`restarted_from` 指向旧 PTY），新 PTY 正常进入 `running` 并能执行 `echo NEW_PTY_ALIVE_55` 回显（新 IO 完全独立可用）；
   - Stop 后 Delete 返回 200：实例从 `instances` 移除、对应 `replacements` alias 一并回收、`/api/instances/stats` 正常响应；结束时沙盒子进程全部清零（`[]`）、无 zsh 残留。

### T28-4 PTY old alias / unknown ID 流入口不变（绝不意外变成 410）与前端分类 — PASS

同一测试内以 Restart 产生的 PTY old alias 与 `unknown-pty-0000deadbeef` 分别并发对照请求真实 HTTP/WS/SSE 端点：

| 入口 | PTY old alias 实测 | unknown ID 实测 | 一致性 / 安全断言 |
|---|---|---|---|
| `POST /api/instances/input` | **HTTP 400**（`error` 为 `instance input unavailable: <请求ID>`） | **HTTP 400**（同格式 `error`） | 状态码相同、非 410、均非 `instance_replaced`；把“新 PTY 上不应出现的字符串”发给 old alias 后，当前新 PTY log 中**未出现**该字符串（写入未达当前句柄） |
| `GET /api/instances/log` | **HTTP 200**，空 body（`""`） | **HTTP 200**，空 body（`""`） | 状态码与 body 完全一致、非 410、不泄露新 PTY 字节 |
| `GET /api/instances/log/stream`（SSE） | **HTTP 200**，首帧 `event: log\ndata: {"chunk":"","next":0}` | **HTTP 200**，同结构 `{"chunk":"","next":0}` | 状态码一致、非 410、均只含空 chunk 帧（与基线 `Tail` 对非运行 ID 返回 `("",0,nil)` 一致） |
| WS `/api/instances/tty/ws`（非 Upgrade GET smoke） | 与 unknown 状态码一致、非 410、不含 `instance_replaced`（PASS） | 同上 | 与 T04 smoke 合同一致 |
| WS `/api/instances/tty/ws`（真实 Upgrade 连接，随后发 resize 与测试输入） | 建立握手（非 410），收到 `{"type":"ready"}` 控制帧后被关闭（本轮 `closeCode: 1006`），收到内容中**不含当前 PTY 标记 `CURRENT_PTY_SECRET_MARKER_ZZ99`、不含 `instance_replaced`** | 建立握手（非 410），收到同样 `{"type":"ready"}` 帧，关闭码 `1006`、同样不含当前 PTY 标记与 `instance_replaced` | 两者行为类别一致；输入 `ALIAS_WRITE_TRY` **未进入**当前新 PTY 的日志（`aliasWsWriteDidNotReachCurrentPty: true`） |

- 前端 PTY 分类：当前选中 PTY 时 `kind === 'pty'`，`#dsh-panel` 与 `#opencode-panel` 均保持 `hidden`（Web 状态面板不会覆盖 PTY）；PTY 的 `terminal_status` 前端既有分类完全未改。

### T28-5 相关既有回归套件与资源清理核对

- 在隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME` 下执行：
  - `go test -count=1 ./internal/app -run 'Issue167|Stream|Input|Log|PTY|TTY|Instance|Restart|Delete|Stop'` → **exit 0**（68.6s）；
  - `go test -count=1 ./internal/framework ./internal/instance/pty` → **exit 0**（`framework` 39.7s、`pty` 6.2s，两包全量）；
  - `node --test internal/ui/testdata/terminal_status.test.mjs internal/ui/testdata/web_status_sync.test.mjs` → **exit 0，138 pass / 0 fail / 0 skipped**。
- T28 结束时沙盒 `instances` 为空、沙盒 daemon 子进程列表为空、无遗留 `opencode serve` 或 `zsh` 测试进程；沙盒临时 `tags.json` 已恢复原始内容；沙盒认证文件与真实认证文件元数据继续保持基线未变。

## T29 视觉对照执行记录（真实页面截图 + 自核，待 owner 最终视觉 APPROVE）

### 设计基准与评审口径

- 设计基准为经 owner 2026-12-24 指令修订后的设计合同：`instance-lifecycle.figcraft`（6 页）与 `design/status-icon-family.png`（图标位置锁定规则已同步进该页图注）。
- 标签形态：经典 8px 状态圆点＋`DS`/`OC` 徽章＋实例名（无文字状态标签）；`title` 与 `aria-label` 保留英文状态文本（已断言 `titleAriaOk: true`，所有 `labelSpanCount == 0`）。
- 主面板图标：统一 36px 圆环线条家族、无背景底座，仅 Starting/Loading 弧旋转，终态为同几何静态图标；位置锁定为固定 `22% + 36px` 网格行轨。

### 截图账本与对照自核结论

- 正式验收截图共 **25 张**，全部存放在任务卡允许的 [`design/validation/`](design/validation/) 目录，逐张索引、状态与要点见 [`design/validation/README.md`](design/validation/README.md)。
- 每张正式截图均来自沙盒真实状态机推进（`apiStatusBeforeAfter` 前后夹击相等，`manifest` 记录于 `<sandbox>/evidence/t29/`），**0 张改 DOM/伪造 state**；上游嵌入页为中性合成页面。25 张 PNG 均经 PIL 解码与字节扫描，无 `mw_lease`、无路径、无主机名、无 IP、无 URL 查询参数；逐张已人工目检代表图（浅色/深色/reduced-motion/窄屏/接续）。

#### 逐项核对结论（我的自核结论，非 owner 最终 APPROVE）

| 核对维度 | 实测证据与结论 |
|---|---|
| 七态标签、主面板、按钮矩阵 | `starting`（Spiner 弧、Stop）、`running`（绿点、文档 ready 直显 iframe、Stop）、`unhealthy`（琥珀点、紧凑横幅含 `last_error`、iframe 保留无重叠）、`stopping`（蓝点、Stopping 横幅、旧 iframe 非交互、Retry Stop 在 attempt 进行中 disabled，与 T02 评审澄清一致）、`stopped`（灰点、静态空心环、Start/Delete）、`failed`（红点、静态环＋叉、真实 preStart 失败 `last_error`、Start/Delete）、`exited`（深灰点、静态环＋箭头、Start/Delete）全部核对一致。 |
| 约 20 秒 Starting 与完整重绘 | `04-starting-t20-light.png` 由服务端 `created_at` 精确计算在 `elapsed == 20s` 帧拍摄（API 前后均 `starting`）；每次重绘覆盖标题/图标/计时/按钮，Stopped/Failed/Exited 不出现旧 Starting/Loading 残留（25 张 manifest 检查 `sharedPanelNeverShownOnWeb: true`、旧面板无叠加）。 |
| `exited=0` 与非 0 退出码 | `17-exited-0-light.png`（`exit_code=0` 且 UI 显示 `exit code: 0`）与 `19-exited-7-light.png`（`exit_code: 7`）均正确显示。 |
| `title` / `aria-label` 可访问文本 | 全部 tab 的 `title` 与 `aria-label` 包含对应英文状态词，图标与圆点为 `aria-hidden`，全局断言通过。 |
| 明暗主题 | `prefers-color-scheme` 标准媒体仿真下浅色与深色成对验证（Starting、Running、Unhealthy、Stopping、Stopped、Failed、Exited 0/7 均有浅色与深色对照图），圆环与文字对比度正常。 |
| `prefers-reduced-motion` | 标准媒体仿真 `reduce` 下，Starting 圆环弧计算样式 `animationName === "none"`（静帧仍保留 270° 弧形状，非颜色形状提示），Stopped 静态图标同样无动画；未触碰冻结诊断开关。 |
| 窄屏 320px 溢出/重叠与冻结机制边界 | 320px 视口下状态区宽度 318px，`workspace.scrollWidth - clientWidth == 0`（零横向溢出），Start/Stop/Delete 按钮无横向越界，标题与说明文字 `textOverlap == false`（长 `last_error` 在内部折行）。标签条按 T01 第 4 节设计保留原有窄屏横向滚动行为，未重新设计；未修改任何 drawer / safe-area / 快捷控件冻结实现（窄屏初拍时侧栏抽屉开启遮挡主区，已按关闭抽屉后重新拍摄状态区，drawer 开合属既有冻结行为未改）。 |
| Replacement 接续与旧 stopped 标题清除 | 标签页 1 触发替换后在新 ID 显示 `Restarting dsh-web…`（无旧 `Stopped` 残留），标签页 2 靠自然刷新在 **1,146ms** 自动接续到同一新 ID 并显示 `Restarting dsh-web…`；邻居标签 `nbr` 圆点/位置未受干扰。 |

### T27 返工发现的新 T24 缺陷与复测门禁汇总（最新产品源码状态）

**提交分界核对**：前端原子提交 `5620a0c` 是在 D-T26-01～D-T26-04 全部完成并经门禁验证后创建的，**已包含**：单层状态面与 50% 分栏修复、统一圆环线条图标家族、经典圆点＋名字标签（无标签文字状态）、图标位置网格锁定、`mw_lease` 远程误报修复、transport 文案同步。

**`5620a0c` 之后、在 Phase D 真实 Chrome 沙盒中新发现并修复的 T24 缺陷**（当前**尚未 commit**，属于后续提交的候选内容）：
  1. `dsh_web.js` / `opencode_web.js` 的 `reloadFrame` 跨源 `location.reload()` 抛 `SecurityError`（新增 `try/catch` 回退重赋 `src`）；
  2. 5s 长加载 Reload 提示与按钮被周期重绘覆盖（新增 `session.longLoading` 保持）及 loading 中 iframe 被轮询强显（`_startPolling` 与 `reloadFrame` 不再强行 `frame.hidden = false`）；
  3. 对应新增/更新的测试文件：`internal/ui/testdata/web_lifecycle.test.mjs`（新增跨源 Reload 与长加载保持两条合同）、`internal/ui/web_lifecycle_test.go`（精确钉值更新为 `wantContractRuns = 33`、`wantTotal = 39`）。

上述改动后的门禁已实测全绿（0 skip）：`web_lifecycle.test.mjs` **39/39**（0 skip）、4 个既有 Node 套件 **60/60**、`go test -count=1 ./internal/ui`（含全部 Node wrapper）exit **0**、`git diff --check` exit **0**。此外 T28 阶段刚跑过的 `internal/framework` 与 `internal/instance/pty` 全量 `go test` 和 `internal/app` 定向测试全部 exit 0。

### 沙盒与浏览器当前状态（遵循 owner 决定“确认看完后再清理”）

- 我测试使用的 headless Chrome（PID `4137885`）**已停止并确认退出**，CDP `127.0.0.1:9222` 已释放，浏览器预算已归还（保留的 `<sandbox>/chrome-profile` 临时目录待最终 T32 一并删除）。
- 按 owner 明确决定（“等你确认看完后再清理”），**沙盒 daemon 当前保持运行供 owner 查看/手点**：PID `143954`（`<sandbox>/daemon.pid`），二进制为当前最新源码构建（含上述 T24 跨源 Reload 与长加载修复），仅监听 `<tailnet-ip>:18787`，`--portal-port 0`，`--open=false`，当前沙盒实例数 **0**、子进程数 **0**。
- T32 的剩余清理（停沙盒 daemon、`git worktree` 不动因是主任务 worktree、删除沙盒配置根/假 token/二进制/临时 profile/缓存并复核真实认证文件元数据）**挂起等待 owner 在视觉 APPROVE 与查看确认后执行**。
- 最新一次真实认证元数据核对（2026-12-25 00:45 左右）：真实 `legacy-auth.json` mtime `2026-11-09 18:11:33 +09:00`、长度 54、SHA-256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` 与 T26 基线一致；真实 `auth/` 仍不存在。

## T29 版式修订落地：Unhealthy / Stopping 顶部“左图标 + 右文字”横幅（owner 2026-12-25 确认后实施）

- **owner 决策过程**：owner 指出之前顶部“居中标题 + 偏左详情块”的紧凑条不是设计目标（原设计稿图标和文字也没对齐），随后明确选择：全屏卡（Starting/Stopped/Failed/Exited）保持居中不动；有 iframe 保留的 Unhealthy / Stopping 在顶部隔出横幅时采用“左图标 + 右提示文字”排版。先在 `.figcraft` 新增第 7 页 `7 Banner layout v3` 设计预览并修正全稿 19 处标题图标垂直对齐（导出 `design/status-banner-layout.png`），经 owner 确认（“好，按这个设计更新一下，再刷新沙盒测试进程给我看”）后才改产品代码。
- **实现改动（本次未 commit）**：
  - `internal/ui/static/index.html`：紧凑态改为 `display: grid; grid-template-columns: auto auto minmax(0, 1fr); grid-template-rows: auto auto`（同时保留 `flex: 0 0 auto` 使其在 `#dsh-panel` 竖向 flex 中不拉伸占半屏）；图标槽 `.web-status-icon` 在紧凑态恢复显示为 **22×22**（不再 `display: none`）置于第 1 列跨两行垂直居中；标题在第 1 行第 2 列左对齐，新增 `.web-banner-desc`（纯英文说明）在第 1 行第 3 列左对齐，`last_error` 在第 2 行跨第 2–3 列左对齐；Unhealthy 横幅用 `var(--warning-bg)`/`--warning-border`，Stopping 用 `var(--active-bg)`/`--border-color`；横幅隐藏时 `.web-banner-desc` 彻底清空文本。全屏 6 行固定网格规则未改。
  - `dsh_web.js` / `opencode_web.js` 对称更新：`_ensureLoading` 增加直接子节点 `.web-banner-desc`；`_showLoading` 在非横幅模式清空并隐藏 `bannerDesc`、确保 `info` 可见，在横幅模式按内容控制 `info` 显隐（无错误时收起第 2 行）并写 `data-banner-tone`；`_hideLoading` 清空 `bannerDesc`；`_showPresentationLoading` 在 `unhealthy` 有存活 iframe 时传 `icon: 'unhealthy'`、`bannerDesc: 'The process is still running and can be stopped.'`、`lines: [last_error]`，在 `stopping` 有存活 iframe 时传 `icon: 'stopping'`、`bannerDesc: 'The old interface is visible but not interactive.'`、可选 `last_error`，旧 iframe `pointer-events: none` 且 `opacity: 0.55`（离开 Stopping 恢复空 opacity）。无存活 iframe 的 `stopping` 回退全屏居中静态环＋方块卡。
  - **不硬编码 `Attempt 1` 数字胶囊**：后端只持久化 `stop_attempt_failed` 布尔值、无 attempt 次数计数器（已核对 `internal/store/state.go` 与 `instanceView`）。设计预览中的 `Attempt N` 为示意稿占位，代码里不伪造次数；失败状态由 `last_error` 行和右上角按 `stop_attempt_failed` 启用的 `Retry Stop` 表达。已在 PLAN/PRD 同步说明。
- **测试与门禁**：
  - 新增合同 `contract: retained-iframe Unhealthy and Stopping use left-icon banner without instance line and fall back to centered card without iframe`（覆盖 dsh/opencode 两 kind 的横幅 CSS 列轨、22px 图标显示、无 `instance:` 行、失败 `last_error` 显隐与 `Retry Stop` 可用、无伪造 `Attempt N`、离开停止恢复 opacity、切到全屏卡 `desc` 清空），并把锁合同中紧凑条断言从 `display: flex` 更新为批准的两列网格。`web_lifecycle_test.go` 钉值更新为 `wantContractRuns = 34`、`wantTotal = 40`。
  - 非空泛 RED：在 `HEAD`（`5620a0c`）三个产品文件上单独跑该新合同 → exit **1**（AssertionError 失败），恢复修复文件 `cmp` 字节一致。
  - 门禁全绿（0 skip）：`node --test internal/ui/testdata/web_lifecycle.test.mjs`（**40 pass / 0 fail / 0 skipped**，exit 0）；4 个既有 Node 套件（**60 pass / 0 fail / 0 skipped**，exit 0）；`go test -count=1 ./internal/ui`（exit 0）；`git diff --check`（exit 0）。
- **真实浏览器几何核验（新部署沙盒二进制 + 临时 Chrome，均已截图目检）**：
  - 沙盒二进制已重建为 SHA-256 `e07031881e4e9305fe8691bc1e2e374e37a2130fe6a95f9a753d689d471ab440` 并重启沙盒 daemon：当前 PID **`273049`**，仅监听 `<tailnet-ip>:18787`。token 值保留（0600，沙盒内仅 1 个 token 文件）。
  - **Unhealthy 横幅实测**（截图前后 API 均为 `unhealthy`）：`display: grid`、横幅高度 `59px`、图标 `22×22` 在标题左侧、标题与 `last_error` 左边缘差 `0px`、无 `instance:` 行、`iframe` 下方展示（`iframeShownBelow: true`）。账本 `design/validation/08-unhealthy-light.png` 已替换为此新版完整实拍。
  - **Stopping 横幅实测**（保留旧 iframe）：`display: grid`、高度 `59px`、图标 `22×22` 在左、`infoLeft - titleLeft = 0`、标题与说明同行（差 ≤2px）、无 `instance:` 行、`iframe` 紧接横幅下方（间距 `0`）且 `opacity: 0.55`、`pointer-events: none`。账本 `design/validation/10-stopping-attempt1-light.png` 已替换为此新版完整实拍。
  - **全屏位置锁未回归**：在同一新二进制下实测 Starting（3 行）与 Stopped（2 行）图标 `top` 均为 `219.1875`（差值 `0px`，`relTop` 均 `178.1875`）。
  - 账本 `09-unhealthy-dark.png`、`11-stopping-attempt1-dark.png` 以及最终基线对齐版的 `08`、`10` 已在 T32 清理前**全部在最终代码上重新实拍替换**（均通过前后 API 状态夹击与 `fontSize=14px`、`alignSelf=baseline`、基线偏移 `0px` 的浏览器实测校验），`design/validation/README.md` 已同步为当前状态，无任何旧版留存图混入。
- **当时交还 owner 浏览状态（后续已清理）**：当时临时测试 Chrome 已全部关闭、沙盒保持 `{"mode":"real"}` 供 owner 查看；owner 随后复测了真实停止速度，又临时开启过慢停止演示模式查看 Stopping 横幅并确认视觉。最终 T32 已停掉全部沙盒进程、删除 `<sandbox>` 目录并复核端口与真实认证文件元数据（见文末最终清理与收口记录）。

## T30 最终自动门禁与范围核对（在最终交付代码上执行，每条命令一轮）

在隔离 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_CONFIG_HOME`/`XDG_CACHE_HOME`（位于主机临时目录下的本任务专属目录）下按 TASK T30 原文依次串行执行，全部一轮通过，无复跑掩盖：

| # | 验证命令 | 退出码 | 关键结果 |
|---|---|---|---|
| 1 | `go test -count=1 ./internal/framework ./internal/store ./internal/app ./internal/ui ./internal/instance/dsh_web ./internal/instance/opencode_web ./internal/instance/pty` | **0** | 七包全部 `ok`（`framework` 39.29s、`store` 0.03s、`app` 132.31s、`ui` 26.59s、`dsh_web` 42.60s、`opencode_web` 114.41s、`pty` 6.20s），`--- FAIL` / `FAIL` 计数为 0 |
| 2 | `go test -race -count=1 ./internal/framework -run '^TestIssue167'` | **0** | `ok myworktree/internal/framework 19.130s`，输出中 `DATA RACE` 出现 **0** 次 |
| 3 | `node --test internal/ui/testdata/web_lifecycle.test.mjs`（直接运行 Node，不依赖 Go wrapper） | **0** | `tests 40 / pass 40 / fail 0 / cancelled 0 / skipped 0 / todo 0`（34 条顶层合同 + 6 条自检）——**0 Skip** |
| 4 | `git diff --check` | **0** | 无空白/冲突标记问题 |

**实际文件清单与 diff 范围审查**：
- `go.mod` / `go.sum` 相对 `origin/develop` **零改动**（无新增依赖）；冻结的 `docs/IPADOS-UI-COMPATIBILITY.md` **零改动**；未引入生产调试开关或诊断探针（Phase D 所有延迟/故障注入均在已删除的沙盒临时目录内）。
- 本轮 owner 授权修复仅触碰前端 5 个文件：`internal/ui/static/index.html`、`internal/ui/static/kinds/{dsh_web,opencode_web}.js`、`internal/ui/testdata/web_lifecycle.test.mjs`、`internal/ui/web_lifecycle_test.go`；加上 T31 允许的主文档（`ARCHITECTURE.md`、`PRD.md`、`CHANGELOG.md`）和 issue #167 设计/计划/证据文件。
- A0 合同未删除/弱化负向用例：T05 Node 生命周期套件从原始 32 项**只增不减到 40 项**，所有负向断言与 `assertClean` 检查保留。因 owner 2026-12-24 直接指令修改设计（标签去文字状态改回圆点+名字、统一圆环图标与横幅），对应的 T21 标签文字断言按新设计合同同步更新，并在 PLAN §5.1 / §11 和本节记录了明确修订来源；owner 已确认新设计与测试为新基线。所有 RED 验证失败类型均为目标行为 `AssertionError` 或新增 CSS/函数选择器断言，无编译错误、假 DOM 崩溃或 `sleep` 伪通过（除专用 RED 演示日志外，正式门禁全绿）。
- `git status` 与测试缓存清理：T30 验证用的临时 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_*` 与日志目录已在记录结果后删除；工作区只保留交付所需文件（源码、测试、文档、设计源文件与 PNG 截图），不含 `.log`、测试二进制或临时 profile。

## PLAN §10 复审检查清单（12 条逐项核对）

| # | 复审问题 | 核对结论与代码/测试/文档证据 |
|---|---|---|
| 1 | 可见 starting 各阶段可取消；卡住 Spawn 时 Stop 有界返回，原 owner 继续回收迟到句柄 | 代码：`framework/operations.go` `startOperation` ctx/取消标记与 `reclaimLateHandle`；`stopWaitBound` 生产默认 1s。测试：`-race` `TestIssue167StartCancelBeforeSpawnVisibleStarting`、`...AfterSpawnBeforeRegister`、`...StuckSpawnBoundedStopAndLateReclaim`。真实沙盒：T26-B1 pre-`cmd.Start` 取消、B2 迟到句柄回收、B3 卡住 Spawn 1s 返回 HTTP 409 `stop_in_progress`、保持 `stopping`、释放后 71ms 自动 `stopped`。精确注册前微秒指令子窗口标 Not verified（由上述 `-race` 测试承接）。 |
| 2 | 按实例锁只保护 claim/提交，进程等待与 Publisher 回调不自等待 | 代码：`methods.go` `lockInstance` 仅包裹 Load/校验/SaveWithVersion 提交，`release()` 在 `Spawn` 与 `cleanupKind` 前执行；`manager.go` `stateMu` 短锁。测试：T17/T20 `-race` 测试与删除/Restart/Stop 交叉锁测试（`TestIssue167Delete*`/`Restart*` 等）在本轮七包测试与 `-race` 中全绿。 |
| 3 | 可能存活进程的 failed 都先有界回收，无旧事件复活 | 代码：`manager.go` `beginFailureTeardown` / 唯一 teardown owner，仅确认回收后落 `failed`（`failure_teardown` intent）。测试：`TestIssue167Failure*` / `...ReadyTimeoutTeardownBeforeFailedAndHandleReclaim`。真实沙盒：60s ready timeout 子进程首次死亡观测点不晚于首次 `failed` 观测点，再 Start 新旧 PID 不并存。 |
| 4 | stopping 持久化 intent，stopAttempt 真实重试，覆盖 Publisher/健康/落盘/唯一 retry/daemon 重启 | 代码：`operations.go` `stopAttempt` 顺序、`retryCh`、`recordStopFailure`/`clearStopAttemptFailed`；`stop_attempt_failed` 持久化。测试：`-race` `TestIssue167StopRetryAfterFailureCallsKindStopTwice`、并发 Retry 合并、reap timeout、`TestIssue167StopAttemptFailed*`（5/5）与 driver 层 `TestIssue167RevStopRetryAfterFailure`（dsh/opencode 各真实跑两次）。真实沙盒：三种 intent 的 `stopping` 持久化经 SIGKILL 后恢复均按规则落 `stopped`/`failed`。第一次 `Kind.Stop` 真实报错端到端注入标 Not verified（原因见 T27-2）。 |
| 5 | Restart Spawn 前原子提交，闭合并发/Delete/Stop/失败/崩溃恢复，pre-commit 释放 startOperation | 代码：`methods.go` 一次 `SaveWithVersion` 提交 remove-old + new starting + `ApplyReplacement` + `ReplaceTabOrderID`，pre-commit 失败 `op.abortBeforeCommit` 先于返回。测试：T04/T17 Restart/PreCommit/Spawn/Delete/Stop 矩阵（七包与 `-race` 门禁全绿）。真实沙盒：T26-D/E 单次/3 连续/多标签 Restart 仅 1 次提交/新进程、旧 alias 410 直达当前 ID。 |
| 6 | replacements 独立、单跳直达、单快照，处理 tab_order/删除/降级和存储代价 | 代码：`state.go` `Replacements` 独立映射、`ApplyReplacement` 单跳改写、`ReplaceTabOrderID`；`manager.go` `Snapshot()` 单次 `Store.Load()`。测试：T04/T16 `issue167_state_test.go`、混合代际 Store 包装测试。真实沙盒：3 跳后旧 alias 单跳指向最终 ID、Delete 后 alias 清空且旧 ID 返回 404、跨 daemon 重启 `tab_order` 字段不变、旧二进制降级读取由 T04 测试覆盖。基线切片顺序与 `Delete` 不清 `TabOrder` 属既有基线行为已记录未改。 |
| 7 | refresh 自动选择前先接续，目标缺失复核无自等待，lastKnown 回收 | 代码：`index.html` `handleReplacementContinuation` 在 `render()` 前执行；`pendingReplacementCheck` 在 `finally`（`refreshInFlight = null` 后）调度一次性复核。测试：`web_lifecycle.test.mjs` T22 三个接续合同（缺失目标只调度一次复核、`window.__maxActiveRefresh <= 1`、无 retry storm、手动选择取消迟到跳转）40/40 PASS。真实浏览器：多标签 Restart 时第 2 标签自然刷新自动接续（1.15s–1.78s）且不跳邻居。 |
| 8 | pending 含 createPending、iframe 导航有代际，释放/超时/迟到/错误闭合 | 代码：`acquirePending` 在首个 `await` 前同步执行；`navigationGeneration` 四重核对；`_beginNavigation` 支持跨源 `Reload` fallback 和 `longLoading` 保持。测试：T23/T24 合同与新增跨源 Reload、长加载保持合同；本轮 Phase D 发现并修复的 3 个真实 T24 缺陷全部有 RED→GREEN 测试。真实沙盒：同一帧三连点只发 1 个 Create POST、旧 8s 慢文档不覆盖新代际。 |
| 9 | 自动测试覆盖卡住 driver/同步 Publisher/所有改动包/未 Skip Node suite，进程证据限受管路径 | 本轮 T30 七包 `go test` 与 `-race` `TestIssue167` 全绿，Node 直接运行 40/40 **0 Skip**；既有 4 组前端 Node 回归（`web_status_sync` 等）60/60 0 Skip。真实进程结论均来自本沙盒 daemon 的后代进程 PID/`/proc`/进程树/TCP 端口探测（如 PID `4148849`、`89451`、`4176798` 等），未把生产进程算入。 |
| 10 | crash-after-`cmd.Start` 始终标未覆盖风险，恢复文案不冒充回收 | PLAN §2.5、ARCHITECTURE、PRD、CHANGELOG 均明确保留该未覆盖窗口。真实沙盒三种 `stopping` intent SIGKILL 恢复实测：记录收敛 `stopped`/`failed` 后，**旧孤儿进程仍存活**（`orphanAlive=true` 边界实证），界面显示英文未确认诊断 `Final result before the previous daemon restart is unconfirmed.`，无“已回收/reclaimed”措辞（孤儿进程随后由测试脚本按指定 PID 单独清理）。 |
| 11 | UI 设计与 PRD/ARCHITECTURE/API/CHANGELOG 是明确交付门禁 | 已完成：设计源文件 `.figcraft` 与全部导出 PNG（含第 6/7 页新画板、25 张真实截图与索引）同步；`ARCHITECTURE.md`（§3/§4 Phase A/B/C 及本次标签/横幅/Reload 修订说明）、`API.md`（409/410/单快照/就绪门/退出码已在前批同步且本次复核一致）、`PRD.md`（§7.1 同步修订后矩阵）、`CHANGELOG.md`（新增 1 条用户修复条目，含明确边界、不含禁用句式）均已更新并核对一致。 |
| 12 | 只宣称已执行通过的验证，沙盒资源与隐私检查全部收尾 | 所有未执行/不可注入子项均单列 Not verified（下方汇总），未勾任务卡对应子项；T32 沙盒进程、浏览器、临时目录全部清理（见下）；本轮所有待提交内容按 §9 做固定串与模式扫描（结果见 T32 执行记录与 PR/交付说明）。 |

## 最终 Not verified 子项与未覆盖风险汇总（供 owner 决定是否关 issue）

以下子项如实保留 **Not verified**（TASK 卡对应勾选框保持 `- [ ]` 未勾，不用单测替代宣称真实端到端）：

1. **第一次 `Kind.Stop` 返回真实错误的端到端 Retry**（含 T29 对应的 `Stopping 失败 Retry` 专用真实截图格；属 T27-2 / T29-1 部分项）：外部无产品探针无法使 `killPID` 对自己子进程返回非 ESRCH 错误，`stop_in_progress` 超时 409 不置 `stop_attempt_failed`。
   - 承接证据（本轮已执行且全绿，exit 0、0 SKIP、0 DATA RACE）：`go test -race` `TestIssue167StopRetryAfterFailureCallsKindStopTwice`、`TestIssue167ReapTimeoutStopFailureKeepsStoppingAndRetries`、`TestIssue167ConcurrentRetryStopMergesNextAttempt`；`go test -race` `TestIssue167StopAttemptFailed*`（5/5）；`go test -race ./internal/instance/dsh_web ./internal/instance/opencode_web -run '^TestIssue167RevStopRetryAfterFailure$'`（各 1/1 PASS）；Node `web_lifecycle.test.mjs` 内 C3 `stop_attempt_failed` 合同。
2. **运行中 reverse proxy listener 意外死亡的 proxy failure 端到端**（属 T27-3 部分项）：代理监听在 daemon 进程内，外部无无侵入关闭手段。
   - 承接证据：`go test -race` `TestIssue167PublisherProxyFailureReclaimsBeforeFailed` PASS（本轮已跑）。
3. **真实缺依赖环境下缺失 dsh 三选一恢复弹窗的完整端到端**（属 T27-3 子项；沙盒始终有可执行的真实 dsh，未卸载/隐藏真实 dsh 去伪造缺依赖环境，以免触碰环境）：
   - 承接证据：Node 生命周期合同中 dsh missing-dependency recovery 合同（统一 operation pending、选择新服务端 ID）PASS。
4. **精确“`Spawn` 返回后、Manager 句柄注册前”纯内存微秒指令窗口取消**（属 T26-2 部分项；相邻 pre-`cmd.Start`、取消后迟到句柄回收、ready 竞态均已真实 PASS）：
   - 承接证据：`go test -race` `TestIssue167StartCancelAfterSpawnBeforeRegister` PASS（本轮已跑）。

**未覆盖风险（不是本轮 Not verified 的疏漏，而是 PLAN 明示边界）**：`cmd.Start` 成功后、句柄注册进 Manager 前若 daemon 进程崩溃，OS 残留子进程窗口不受回收承诺覆盖；daemon 重启恢复只收敛管理记录并标 `recovery_unconfirmed`，不证明 OS 进程已回收（本轮已用三种 intent 真实 SIGKILL 实验证明该边界如实呈现）。

## T31 主文档与状态同步清单

- `docs/ARCHITECTURE.md`：Phase C 展示段更新为修订后标签（8px 圆点+徽章+名字，无标签文字状态，`title`/`aria-label` 携带状态）、单状态面、圆环家族与固定行轨位置锁、保留 iframe 的左图标横幅、跨源 Reload fallback 与 `longLoading` 保持（§3/§4 的 Phase A/B 七态、仲裁、intent、恢复、Restart/alias、单快照、就绪门已在前批同步并复核一致）。
- `docs/API.md`：已在前批完整覆盖 Stop 前置条件、1s 有界 `stop_in_progress` 409、410 `instance_replaced`、单快照 List、`restarted_from`/`restarted_to` 边界、Web info 空字段与 `exited=0`，本次对照源码复核一致，无过期描述需改。
- `docs/PRD.md`：§7.1 同步 owner 修订后的七态表与位置锁定说明。
- `CHANGELOG.md`：`Unreleased` 顶部新增 1 条用户可理解的修复说明（Web 实例状态反馈、启停竞争与 Restart 接续），明确“不缩短上游启动耗时、不承诺 `cmd.Start`→注册窗口崩溃残留回收”，未使用仓库 `TestTerminalStatusChangelogCount` 监控的计数固定句式。
- `docs/plans/fix-issue167/PLAN.md`：§4.2/§5.1/§5.2 与新增修订记录、§11 Phase D 偏差与最终交付记录均已更新（不回溯改写 T01/T02 历史评审事实原文）。
- `docs/plans/fix-issue167/TASK.md`：看板、状态行与 T26–T32 勾选按实际结果更新，Not verified 子项保留未勾。

## T32 沙盒清理、认证元数据终检与交付登记

- **沙盒进程与浏览器停止**：测试 Chrome 在清理沙盒前已通过 CDP `Browser.close` 及按 `/proc/<pid>/comm` 校验进程名归属的方式确认全部退出（0 个属于本沙盒 profile 的 Chrome 进程），沙盒 daemon 最后通过 SIGTERM 优雅退出（等待确认非存活状态，未使用粗暴跨进程清理）。
- **端口释放与目录删除**：`ss -tlnp` 复核沙盒监听端口 `18787` 与测试 CDP 端口 `9222` **均未再监听**；确认目录真实路径与沙盒标记（`config/myworktree` 与 `daemon.pid`）后，仅删除了本任务创建的沙盒临时根（含配置根、临时 token 文件、二进制、double、Chrome profile、测试日志与运行事件）。T30 门禁临时 `GOCACHE`/`TMPDIR`/`HOME`/`XDG_*` 与日志目录亦已删除。
- **生产资源未触碰**：真实运行中的生产 `mw` daemon（如系统启动的早期 PID）与其他任务进程全程未被停止、重启或替换；本任务始终使用独立配置根、固定非生产端口、独立二进制与 `--portal-port 0`。
- **真实认证元数据 T26 基线 vs T32 终检（只记录文件名/mtime/长度/权限/哈希，从不读取或输出 token 内容）**：

| 项 | T26 启动前基线 | T32 清理后终检 | 是否一致 |
|---|---|---|---|
| 真实 `legacy-auth.json` 大小 | 54 字节 | 54 字节 | 是 |
| 权限 | 0600 | 0600 | 是 |
| mtime（纳秒精度数值） | `1794215493033463762`（2026-11-09 18:11:33 +09:00） | `1794215493033463762` | 是 |
| SHA-256 | `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` | `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` | 是 |
| 真实 `auth/` 目录 | 不存在 | 不存在（未被创建） | 是 |

- **提交组织（owner 已明确指示提交并推送到 `develop` PR）**：
  - 本分支此前已有 T01–T25 原子提交与前端修复原子提交 `5620a0c`（保留稳定回退点，不 amend/rebase/改写任何历史）。
  - 本次新增未提交内容按两个原子提交组织：
    1. 产品前端与直接测试：`index.html`、`dsh_web.js`、`opencode_web.js`（左图标右文字基线对齐横幅、跨源 Reload 回退、`longLoading` 保持与加载 iframe 显隐修正）及 `web_lifecycle.test.mjs`、`web_lifecycle_test.go` 对应用例与钉值——该提交自身已通过全部 Node/UI 门禁。
    2. 设计稿、导出图、真实截图与计划/主文档/证据账本/CHANGELOG（纯文档与设计资产，不夹带其他 issue 改动）。
  - 两个提交都经过逐文件 staged diff 审查与 §9 隐私扫描；推送分支 `plan/issue167-web-ui-lifecycle` 并创建目标为 `develop` 的 PR；PR 正文用 `Refs #167` 关联，不使用 `Closes/Fixes` 自动关单词。

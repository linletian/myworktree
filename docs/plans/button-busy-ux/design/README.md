# Phase 0 迭代设计稿 · 评审索引（button-busy-ux，当前版本 v2）

> **日期**：2026-12-26（含 T03 第 1 轮评审反馈修订 v2）
> **状态**：**T03 owner APPROVE（2026-12-26）+ T04 正式归档 DONE（Phase 0 已关闭）**。v2 迭代稿与正式稿源文件 sha256 一致；正式 PNG 已全部从 `ui/` 正式源直接 `export` 并逐张目视复核通过。
> **定位**：本目录保留计划评审用的**迭代设计稿与评审记录**。唯一正式可编辑真源在根目录 **`ui/button-busy-ux/button-busy-ux.figcraft`**（正式 PNG 在同目录，由该正式源直接导出），另有 `ui/sidebar-states.figcraft` 的 `desktop-action-states`（`id=140`）画板同步顶栏动作状态对照；索引与分工见 `ui/README.md`。后续设计演进只改 `ui/` 正式源，不回写本目录工作副本，也不回写其他历史 plans 目录。

## 1. v2 相对初稿（v1.1）改了什么（owner 指令与三项裁定）

1. **顶栏去掉全部进行时状态文字**：删除顶栏 `#instance-state-text` 与 `Starting…`/`Stopping…` 顶栏文本，只用 4 个固定按钮（`Start`/`Stop`/`Retry Stop`/`Delete`）的 `hidden`/`disabled`/`aria-busy`（旋转）覆盖状态机。范围仅顶栏按钮区——**不动**底部 Transport 文案（冻结）、Web 主面板状态卡/横幅文案与 tab `title`/`aria-label`。唯一保留的顶栏文字是 30s `Result unconfirmed…` 结果未确认提示（不是进行时状态标签，保留单行省略 + `title`）。
2. **Start（O7/O8）**：
   - 先只显示 `[Start 转圈 disabled]`（无文字、无 Stop、无 Delete；即使在 2s 轮询切到新 `starting` tab 后未达触发条件仍只转 Start）；
   - 进度信号优先（目标 `status==='starting'` 且 `pid>0`，或 Start POST 成功返回 `localSpawnDone`——`spawnCommitted` 在句柄注册与 `SetPublishers` 后返回）或 **2s 倒计时兜底**（`START_STOP_REVEAL_MS=2000`）到且目标 `starting` 在快照可见 → 显示 `[Start 继续转圈 disabled] + [Stop 可点不转]`；旧终态卡（P4）即使到点也不出 Stop（绝不指向旧 stopped ID）；
   - 后端 `status` 离开 `starting` 立即停转切稳态（`running`/`unhealthy` 只留 `Stop`；终态给 `[Start][Delete]`）。Stage 2 点 `Stop` 取消 → 立即只转 `Stop`，不双转。
3. **Stop（O9 选方案 C，明确取代 v1 的 O1 与 #167 T02 前端“attempt 中恒禁点”规则）**：
   - S1（P2c）：点 `Stop` 后只有 `Stop` 转圈禁用，默认持续 `STOP_RETRY_UNLOCK_MS=2000`ms；1s 返回 409 `stop_in_progress` 释放 HTTP pending 也不提前解锁；
   - S2a（P2b）：满 2s 仍未停完且 `stop_attempt_failed=false` → `Stop`（`stop-btn`）恢复可点、不转圈；再点回 S1（后端 `lookupStop` join 活跃 attempt 不重复发信号；HTTP 挂起由 `acquirePending` 合并不并发双 POST；旧请求 settle 不改 `phase` 不提前解锁）；
   - S2b（P2a）：`stop_attempt_failed=true` **优先级高于 timer**，提前失败立即显示可点的 `Retry Stop`（`retry-stop-btn` 固定标签、不转），再点回 S1；
   - 终态优先：未满 2s 离开 `starting`/`stopping` 即清 `stopIntent` 回稳态，不等 timer。
4. **实现形态不变量**：纯函数 `getInstanceActionModel(inst, ctx)` 返回 `{show, busy}`，无副作用不读 Map 不起 timer；可见按钮要么 enabled 不转、要么 `disabled` + `aria-busy=true` 转，无“可见灰按钮”；任一时刻最多 1 个按钮 `busy=true`；4 个按钮 `textContent` 永不变（`Start` 与 `Retry Stop` 区分靠 `restart-btn`/`retry-stop-btn`/`stop-btn` 不同 DOM id 切换显隐）。非顶栏 L1/L0 计划与 `PLAN.md`/`PRD-CHANGE.md` 一致保留。

## 2. 工具与生成/验证方式（全部真实执行）

- CLI：`/Applications/FigCraft.app/Contents/MacOS/figcraft-cli`（`0.21.0`，App bundle 内置，不在 `PATH`）。
- v2 修订方式：在原 `.figcraft` 上用 `mcp --headless`（`--automation-read-root` 与 `--automation-write-root` 均限定本 `design/` 目录）`open_file` 打开，仅对前 4 帧（id `2`、`138`、`336`、`601`）用 `edit.delete` 清空其子节点后用 `create_node`/`set_properties`/`arrange.front` 重画（1,282 次工具调用），第 5–8 帧子树完全不改；只按新内容重设各 frame 高度并调整 2×4 顶层 frame 的页面坐标，`save_file` 原地保存（工具写原生 `.figcraft`）。MCP 关闭 stdin 后 exit=0。
- 验证：独立 CLI `info --json` 与 `export --format png --scale 1`（两次向不同目录导出比对），导出前后源 `.figcraft` sha256 不变。所有 PNG 均为工具从源实际导出，无截图冒充、无修图。

## 3. 当前 v2 源文件与 `info` 摘要

- 源文件：`button-busy-ux.figcraft`（本目录内）
- 大小：`193,251` bytes
- sha256：`8a1f4f7df708e0a7b8c757f74cbf2397f1bf483aa3b3512c2df795ff917474fe`
- `info --json`：1 页 `Button busy UX`（`id=1`），`topLevel=8`，`nodes=1530`（8 个子树节点数合计 1,529 + 页节点 1 = 1,530），**`missingFonts=[]`**，`images=0`、`variables=0`。

## 4. 当前 v2 PNG manifest 与自动审计结果

8 张 PNG 均从上方源文件经 CLI `export` 生成（scale=1），与向独立临时目录第二次导出的结果 **8/8 字节完全一致**。

| Frame id | Frame 名 / PNG 文件名（`.png`） | 像素尺寸 | 子树节点数 | PNG 字节数 | PNG sha256 | 相对 v1 |
|---|---|---|---|---|---|---|
| 2 | `notes-decisions` | 1600×1639 | 141 | 335,963 | `c920a6eb9891978f3dbf956047dee614dd129ca8cdbe058f099cca902f77e480` | v2 重画 |
| 138 | `component-button-states` | 1600×1844 | 213 | 268,681 | `f026f552302a54d2b484885ef7fb605a59db8161625ed6c82f2e3cb1e1836960` | v2 重画（去 stateText 选择器） |
| 336 | `header-instance-actions-matrix` | 1600×1980 | 324 | 399,450 | `24163389676146db0ee570ff87d4a455e639c5c20917ad5fe64425daa2969557` | v2 全量重画新状态机 |
| 601 | `header-narrow-coarse` | 1600×1197 | 179 | 200,927 | `fe0acebf397f81b3aa03759276ce870f4fa9ae4c3afe64b37188282150a89c76` | v2 重算无文字预算 |
| 765 | `modal-start-and-dsh` | 1600×1849 | 212 | 272,698 | `89111662ee3100ccef438b5254ad2a889f5bfae4e7279920a0c7d0e6a2f834d0` | **与 v1 逐字节一致（未动）** |
| 977 | `worktree-actions-busy` | 1600×1623 | 166 | 273,311 | `f4d2be645a68fdd7ec22f491e4d9341ceb85c28bff03eab86585cd95dd1de4ff` | **与 v1 逐字节一致（未动）** |
| 1143 | `llm-and-misc-buttons` | 1600×1407 | 145 | 236,718 | `1a39f10689167ed84a8c48a0a5d7baa71aeb0b7c5ffca12e3ca3043573cfbb90` | **与 v1 逐字节一致（未动）** |
| 1288 | `local-instant-and-excluded` | 1600×1763 | 149 | 303,814 | `34220550f0071573fb4f2e4fda9185a795368b9af086251f11d57ff6eedccdb8` | **与 v1 逐字节一致（未动）** |

自动几何与不变量审计（在解包 `document.json` 上实跑，全部通过）：

- 第 5–8 帧：非元数据节点内容（剔除 `id`/`parent`/`guid`/`vectorRef` 索引与顶层位移 `transform`）与 v1 **完全一致**，且 4 张 PNG sha256 与 v1 **逐字节一致**——证明后 4 帧像素级未动；
- 全稿文本节点 **0** 条包含带省略号的 `Starting…`/`Stopping…` 字样，**0** 个 `stateText*` 命名节点；模拟界面文案全英文；
- 同级 `text` 与 `btn:` 按钮包围盒相交检查：**0 处重叠**（v2 首轮审计曾抓到 S4 绿框换行文本与下一行 6px 重叠，已回源按实测高度重排并复检为 0）；
- 文本超出所属背景矩形的检查（文本中心落在某背景框内时不得越出框边界）：**0 处溢出**（v2 首轮 S9 黄框第三行略超底色下缘，已改自适应框高复检为 0）；
- 8 个顶层画板在页面上两两不重叠，所有可见直接子节点均在画板边界内；左右边距对称；
- 51/51 处按钮 spinner 与标签水平间距精确为 **6.0px**（min=6.0，max=6.0）；
- 文本隐私扫描：账户名、含用户名路径、token/API key、私网 IP 全部 **0 命中**；设计内唯一 IP 是假输入框占位 `http://127.0.0.1:9/v1`（loopback 不可达端口），路径均为 `/repos/demo/...` 假路径。

## 5. 逐张目视核对记录（v2 最终版）

- 第 1、2、4 帧的 PNG sha256 与 v2 修订后已完成 `ReadMediaFile` 整图目视检查的版本**完全相同**（哈希核验未变）；
- 第 3 帧在修复 S4/S9 注释框后的最终 PNG（sha `24163389…`）已**重新用 `ReadMediaFile` 整图打开检查通过**（绿框/黄框行距正常、所有窄/宽 header 内按钮组合清晰无重叠）；
- 第 5–8 帧与已目检通过的 v1 PNG 逐字节相同（未改动）。
- 历史轮次记录（保留诚实溯源）：T02 初稿首轮目检曾发现并回源修复 z 序遮盖、局部变量覆盖画板 id、vector path 原点偏移与若干注释重叠/铅笔图标形似方框等问题（见 git 工作树历史说明，不修改产品代码）。

## 6. v2 各帧复审重点（请 owner 重点看第 1、3、4 帧）

1. `notes-decisions.png`（v2 重画）：顶部三张卡（已确认 O7/O8、O9 取代 O1、冻结边界）；4 个固定按钮不变量表（含实时按钮 mock）；Start 五行速查与 Stop 四行速查（每行右侧就是该状态实际会显示的按钮组合）。
2. `component-button-states.png`（去 stateText）：CSS 选择器块已不含 `stateText`；补充了 reduced-motion 下 S1（disabled+静态环）与 S2a（enabled 无环）仍可区分说明。
3. `header-instance-actions-matrix.png`（v2 全量重画，核心）：
   - 稳态基线 `[Start][Delete]` / `[Stop]`；Start P4 点击瞬间只转 Start（Delete 隐藏）→ 切到 `starting` 新 tab 未达条件仍只转 Start → Stage 2 `Start` 续转 + `Stop` 可点 → ready 后只留 `Stop` / 失败回 `[Start][Delete]`；
   - 边界细化帧：`1.99s 且 pid=0` 不出 Stop、旧卡 `elapsed=3s` 也不出 Stop（P4 不指旧 ID）、`starting` 一出现且已过 2s 立即 Stage 2；
   - Stage 2 点 Stop 取消 → 立刻只转 Stop（不双转）；
   - Stop S1（含 1s 409 后仍转）→ S2a（可点不转的 `Stop`，Option C）→ 再点回 S1；提前失败 S2b（只显示可点的 `Retry Stop`）→ 点击回 S1；终态优先（300ms 停完立即 `[Start][Delete]`）与 Delete busy（只转 Delete）；
   - 跨标签页外部 starting/stopping 的同规则推导、安全失败无按钮与单行省略 `Result unconfirmed` notice。
4. `header-narrow-coarse.png`（v2 重算）：实测字宽与表格——最宽组合 `Start Stage 2`（`[Start↻]+[Stop]`）在 **320px 下 tabs 余量仍有 `103px`**，其他组合余量 149–185px（比 v1 的 61px 大幅改善）；1:1 的 320/390 四组 header 与 820px header；冻结几何不变量。
5. 第 5–8 帧（与 v1 完全相同，非顶栏规则未变）：`modal-start-and-dsh`、`worktree-actions-busy`、`llm-and-misc-buttons`、`local-instant-and-excluded`。

## 7. owner T03 复审裁定记录（2026-12-26 APPROVE）

- **主裁定（APPROVE）**：owner 审阅 v2 方案与待确认清单后回复：“按此方案推进吧，先原子提交。代码实现后你自调 sub-agent 独立评审并修订到 APPROVE 后提交推送并创建 PR 到 develop”。据此关闭 T03（O5 确认为 owner 亲自终批），解锁 T04 与后续 PR1–PR4。
- **时间常量**：采用默认 `START_STOP_REVEAL_MS = 2000`、`STOP_RETRY_UNLOCK_MS = 2000`（另 `START_INTENT_MAX_MS = PENDING_CONFIRM_TIMEOUT_MS = 30000`）。
- **O2/O3 v2 口径**：已确认。顶栏无“非 busy 灰占位按钮”，可见按钮 `disabled` 与 `aria-busy` 同源于 `busy` 且最多 1 个 busy；4 个按钮 `textContent` 永不变，用固定 DOM id（`stop-btn` vs `retry-stop-btn`）区分 `Stop`/`Retry Stop`。
- **保留项**：已确认保留 30s `Result unconfirmed…` notice（非进行时文字，原显示条件 + 单行省略 + `title` 全文）。
- **非顶栏默认口径（PR2–PR4）**：按 §7 原列默认全部采纳（L1 表单写 busy 锁 Cancel/✕/Esc、只读扫描不锁、L2 Start modal 保留可关窗、Create 与 AI Generate/LLM Settings 锁独立、`Force delete` busy 保留原确认长文案只加 spinner 以保测试锚点）。
- **补充对齐（T04 核对产品 CSS 时发现并写清，非改状态机）**：产品 `restart-btn` 的 class 为 `instance-action-start`（`index.html` 中无 `.instance-action-start` CSS 规则，非 `.primary`），故真实产品是默认浅底深字、`currentColor` 深色弧；`button-busy-ux` 部分画板把 `Start` 画成绿底仅作强调/`.primary` 变体示意。已在 `PRD-CHANGE.md` §3.2 第 6 条与 `ui/README.md` 明确“实施不给 `restart-btn` 加 `.primary`”，且 `ui/desktop-action-states.png` 已按真实浅底 `Start` 绘制。

## 8. 资源、隐私与提交状态（T03 结束时点）

- MCP 进程 exit=0；`/tmp/mw-button-busy-t03`（含修订脚本、v1 备份与二次导出比对目录）及早期探针 `/tmp` 目录均已删除；`ps` 确认无残留 `figcraft-cli`/`mcp` 进程；用户打开的 FigCraft GUI 全程未被连接或干扰。
- T03 阶段未修改 `ui/` 现有文件、产品代码、测试代码或主文档正文（T04 对 `ui/` 的获批修改见 §9）。
- 提交状态：计划三件套初始提交为 `c9237d9`；v2 定稿、本目录迭代档案与 T04 `ui/` 正式归档由 owner 指令“先原子提交”合并为纯计划/设计原子提交（不夹带任何产品代码、测试代码或主文档正文）。

## 9. T04 正式设计归档与正式路径终验记录（2026-12-26）

### 9.1 归档产物与源一致性

- **新正式真源**：`ui/button-busy-ux/button-busy-ux.figcraft`（`193,251` B，sha256 `8a1f4f7df708e0a7b8c757f74cbf2397f1bf483aa3b3512c2df795ff917474fe`）——由批准的 `design/button-busy-ux.figcraft` 逐字节复制，sha256 完全相同；正式归档后 `info` 与 `export` 前后源 sha256 不变。
- **正式 8 张 PNG**：`ui/button-busy-ux/*.png` 全部由 `figcraft-cli export --format png --scale 1 -o ui/button-busy-ux ... ui/button-busy-ux/button-busy-ux.figcraft` **从 `ui/` 正式源直接导出**；逐张 sha256 与 §4 表完全一致（同时与迭代批准 PNG 逐字节一致），已验证非空与像素尺寸并逐张 `ReadMediaFile` 目视复核通过。
- **正式源 `info --json`（在 `ui/button-busy-ux/button-busy-ux.figcraft` 实跑）**：exit=0；1 页 `Button busy UX`（`id=1`）、`topLevel=8`、`nodes=1530`、`missingFonts=[]`；8 个画板尺寸与 §4 表逐一相同。

### 9.2 `ui/sidebar-states.figcraft` 与 `ui/desktop-action-states.png` 同步（只改 `id=140` 一帧）

- **修改方式**：复制源到 `/tmp/mw-button-busy-t04/work/sidebar-states.figcraft`，用 `figcraft-cli mcp --headless`（read/write root 均限 `/tmp/mw-button-busy-t04`）`open_file` 后仅对 frame `140` 的 54 个直接子节点执行 `edit.delete`，在 frame `140` 内用 `create_node`/`set_properties` 重画 13 行 v2 顶栏状态对照（稳态 P5/P6、Start P4 / P3 Stage 1 / P3 Stage 2 / ready P5、Stop S1 P2c / S2a P2b / S2b P2a / 终态优先、Delete busy P1、fail-closed P0、保留 30s notice 单行省略）与契约注记；frame `140` 的 `id`、`name`、`parent`、`transform`（`x=1240, y=2000`）、`width=1440`、fills/strokes/corners/`plugin_data` 全部保持原值，仅 `height` 由 `980` 调整为 `1353`；`save_file` 由 FigCraft 工具写出后校验通过才复制回 `ui/sidebar-states.figcraft`。
- **其余 15 帧零改动的两层证明**：
  1. **像素级硬证据**：修改前后分别对同一源 `--scale 2` 全量导出全部 16 个画板到 `/tmp` 两个目录，**15 张非目标 PNG 全部逐字节（bytes/sha256）一致，唯一变化的 PNG 是 `desktop-action-states.png`**；正式 `ui/` 下 `git diff --name-only -- ui/*.png` 也只列出 `ui/desktop-action-states.png`。
  2. **结构比对**：其余 15 帧节点集合与所有业务/样式属性一致；`document.json` 中仅 `vectorRef`/`network` 矢量路径表索引在工具 `save_file` 重排时改变（属于序列化内部索引重映射，对应矢量几何不变，且上述 PNG 逐字节一致已直接证明渲染输出零变化）。
  3. **页面画板互不重叠**：重排前核对 frame `140` 右边界 `2680` 小于右侧所有相邻画板左边界 `2740`，向下扩展至 `y=3353` 不与任何画板相交；脚本全页两两包围盒相交检查 **0 处重叠**。
- **正式路径终验（全部在 `ui/` 实跑）**：
  - `ui/sidebar-states.figcraft`：`149,355` B，sha256 `74792bc0e82632ebf88a108c9631975a222ff52596adde46a413bc3f9e89701d`；`figcraft-cli info --json --automation-read-root ui ... ui/sidebar-states.figcraft` exit=0：1 页 `Page 1`（`id=1`）、`16` 个顶层 frame、`nodes=1510`、`missingFonts=[]`；frame `140` `1440×1353`。
  - `ui/desktop-action-states.png`：从正式 `ui/sidebar-states.figcraft` 执行 `figcraft-cli export --format png --scale 2 --node desktop-action-states -o ui/desktop-action-states.png` 直接生成（**只重出这一张，其余 15 张未重出**）；`2880×2706` 像素（与画板 `1440×1353` × 2 一致），`626,777` B，sha256 `9c2eee30db415b35ddadf8c116db6b1d99f2f391edca77e3044bbcc9e882594f`；与 `/tmp` 全量导出中的该帧 PNG 逐字节一致；已 `ReadMediaFile` 目视通过；`info`/`export` 前后 `ui/sidebar-states.figcraft` sha256 不变。
- **帧 140 自动审计（解包 `document.json` 累计父级 transform 算绝对坐标）**：所有可见子节点均在画板边界内（0 越界/裁切）；0 处文本-文本重叠、0 处按钮-按钮重叠、0 处非按钮文本压按钮；15 个 `btn:*` 内文本全部在背景框内；spinner 本地位置全部精确 `(12,9)`（12×12），spinner 右缘到文本左缘间距全部精确 `6.0px`；每行 `busy` 按钮数最大值 `1`（出现在第 3、4、5、7、11 行各 1 个）；13 行右侧注释标签全部单行未折行；全帧文本 0 处含 `Starting…`/`Stopping…`、0 个 `instance-state-text` 节点；模拟 UI 文案英文（说明注释中文）。
- **`ui/README.md` 核对**：已新增 `button-busy-ux` 行、更新 Issue #116/#100 行与两源分工/配色说明；表内与正文全部相对链接（含 8 张 PNG 文件名、`portal-process-scope`、`quick-keys`、`archived`、`preview-safe-area.html` 等）逐一核对磁盘存在，0 悬空链接，未伪称其余 15 张 PNG 已重出。

### 9.3 正式归档资源清理与隐私

- `/tmp/mw-button-busy-t04`（MCP 工作副本、生成脚本、基线/二次导出 PNG、info JSON）已整目录 `rm -rf` 删除；`/tmp` 下无本任务 `mw-*` 目录残留。
- `ps` 确认无残留 `figcraft-cli` 或 MCP 子进程（全部会话关闭 stdin 后 exit=0，异常探针由 atexit 回收）；用户自行打开的 FigCraft GUI 进程（pid `74236`）全程未连接、未 `--attach`、未受影响。
- 文本与 `document.json` 隐私扫描：账户名、含用户名绝对路径、token/API key/Bearer、私网 IP 均 0 命中；`llm-and-misc-buttons` 中仅有假占位 `http://127.0.0.1:9/v1`（loopback 不可达端口），路径均为 `/repos/demo/...` 虚构路径。

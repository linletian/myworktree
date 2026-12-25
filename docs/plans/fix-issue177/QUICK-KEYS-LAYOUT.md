# Issue #177：quick-keys 软键盘面板按键排布 UI 设计定稿

> **起草日期**：2026-12-25；**用户反馈日期**：2026-12-24
> **状态**：**设计已裁定（用户确认，2026-12-25）；本轮仅修订文档，不实施代码**
> **实施状态**：已落地于本批（2026-12-25）
> **核查基线**：`fix/fix-issue177`，任务指定 HEAD `aeeb743`（T8 已 revert，代码回到 T7 状态）
> **本轮唯一交付物**：本文件。未改产品、测试、PLAN/TASK 或冻结文档，未提交 git，未启动应用进程。
> **反馈**：用户认为当前软键盘按键“排布逻辑不合理”，要求先由文档角色起草新排布，确认后再改代码。

## 0. 一句话方案与确认边界

**定稿方案：12 键采用 3 列 × 4 行——第一行 Esc/Tab/⇧Tab，第二行 ^C/^D/^S，第三行 Copy/↑/Paste，第四行 ←/↓/→；方向键形成倒 T，Copy/Paste 补上倒 T 上排两侧空格。保留左展锚定、44px 触控下限、面板内部滚动及所有既有行为。**

```text
┌─────────┬─────────┬─────────┐
│   Esc   │   Tab   │   ⇧Tab  │
├─────────┼─────────┼─────────┤
│   ^C    │   ^D    │   ^S    │
├─────────┼─────────┼─────────┤
│  Copy   │    ↑    │  Paste  │
├─────────┼─────────┼─────────┤
│    ←    │    ↓    │    →    │
└─────────┴─────────┴─────────┘
```

本稿记录用户已裁定的设计；实施仍须由主线程登记任务与范围。本轮：

- 不改 DOM 键序、列数、按钮 padding、面板定位或任何测试；
- 不回写原 v0.6.0 PRD/PLAN、历史 `.pen`/PNG 或 iPadOS 冻结文档；
- 不把“3 列在 320px 视口可完整显示”写成真机已验证结论；
- 不借排布调整新增/删除按键、修改键值、改变 Copy/Paste 行为或引入通用 Ctrl/Alt 锁存。

---

## 1. 现状盘点（已核实）

### 1.1 当前 12 键、DOM 顺序与实际视觉分行

当前 DOM 顺序为：

`Esc, Tab, ⇧Tab, ↑, ↓, ←, →, ^C, ^D, ^S, Copy, Paste`

证据：`internal/ui/static/index.html:2609-2622`。其中 `^S` 的显示文本为 `^S`、`title="Ctrl+S"`，发送键名为 `ctrl-s`（`index.html:2619`）。

**默认档：3 列，4 行**（`.quick-keys-grid` 为 `repeat(3, 1fr)`，`index.html:2411-2415`）：

| 行 | 第 1 列 | 第 2 列 | 第 3 列 |
|---|---|---|---|
| 1 | Esc | Tab | ⇧Tab |
| 2 | ↑ | ↓ | ← |
| 3 | → | ^C | ^D |
| 4 | ^S | Copy | Paste |

**窄档：视口 ≤480px 时 2 列，6 行**（`index.html:2416-2420`）：

| 行 | 第 1 列 | 第 2 列 |
|---|---|---|
| 1 | Esc | Tab |
| 2 | ⇧Tab | ↑ |
| 3 | ↓ | ← |
| 4 | → | ^C |
| 5 | ^D | ^S |
| 6 | Copy | Paste |

上述分行是由“平面 DOM 顺序 + 固定列数”直接推得的**源码事实**，不是截图测量。

### 1.2 面板 DOM、显隐与锚定

| 项目 | 当前实现 | 证据 |
|---|---|---|
| 入口 | `#quick-keys-toggle` 是 `#terminal-controls` 首子元素；面板在其后、Refresh 前 | `index.html:2587-2608`、`2637-2643` |
| 单一面板 | 一个 `#quick-keys-panel` 同时承载键网格与 Paste fallback；没有第二面板 DOM | `index.html:2604-2636` |
| 显隐 | `deriveQuickKeysVisibility(session) = !!(session && session.quickKeysOpen)` | `index.html:5298-5304` |
| 同步 | `syncQuickKeysPanel()` 只切 `.open`，隐藏时复位 paste-mode，切实例时也按会话旗标派生 | `index.html:5317-5346` |
| 手动开关 | 入口 `pointerdown` 调 `toggleQuickKeysPanel`；再点入口是唯一手动收起路径 | `index.html:5436-5450` |
| 控制列定位 | `absolute; top:20px; right:20px; bottom:20px; pointer-events:none` | `index.html:2242-2275` |
| 面板定位 | `absolute; top:0; right:calc(100% + 8px)`，即入口按钮左侧展开且顶缘对齐 | `index.html:2379-2383` |
| 面板层与指针 | `.open` 才 `display:block`；面板自身 `pointer-events:auto` | `index.html:2393-2403` |
| 键盘避让 | JS 只把控制列 `style.bottom` 写为 `20 + occlusion`；`top` 不写，入口不跳动 | `index.html:4883-4895` |

因此，“面板覆盖终端内容”是当前浮层的既定形态；但“入口被面板遮住”与当前左展几何不符，不能在没有截图/真机证据时当成已发生事实。

### 1.3 尺寸、宽度与溢出

| 项目 | 当前规则 | 证据 |
|---|---|---|
| 面板宽度 | shrink-to-fit；只有 `max-width:calc(100vw - 88px)`，无固定 `width` | `index.html:2379-2400` |
| 高度 | `max-height:100%`，以有确定高度的控制列为包含块 | `index.html:2383-2391`、`2246-2269` |
| 垂直溢出 | `overflow-y:auto`，软键盘抬高控制列底边后面板自身滚动 | `index.html:2390-2392`、`4883-4895` |
| 面板内边距/边框 | `padding:8px`；1px 边框；`box-sizing:border-box` | `index.html:2395-2399` |
| 网格间距 | `gap:6px` | `index.html:2411-2415` |
| 普通指针按键 | `min-width/min-height:36px`；`padding:0 8px`；13px 字号 | `index.html:2421-2434` |
| coarse 按键 | `min-width/min-height:44px`，所以触控目标至少 44×44 CSS px | `index.html:2438-2443` |
| 入口按钮 | 普通 32×32；coarse 至少 44×44 | `index.html:30-31`、`2320-2335`、`701-709` |

**由 CSS 推导、尚未用设备量测的最小高度：**

- 当前 3 列 coarse：4×44 + 3×6 + 16 padding + 2 border = **212px**；
- 当前 2 列 coarse：6×44 + 5×6 + 16 + 2 = **312px**；
- 定稿 3 列 coarse：4×44 + 3×6 + 16 + 2 = **212px**（宽档行数不变，窄档由 6 行降为 4 行）。

这些数值只比较网格的最小盒高，不包含字体导致的实际内容增长，也不代表任何真机测量结果。

### 1.4 与原 R18–R22 及 issue #177 后续增量的关系

| 需求 | 原设计口径 | 当前对应 | 本稿影响 |
|---|---|---|---|
| R18 | 入口位于 Refresh 上方，复用控制按钮样式，coarse ≥44px | `index.html:2587-2603`；原 `PRD-CHANGE.md:63` | 不改 |
| R19 | 单面板、按会话显隐、左展、顶缘对齐；显式 3 列/窄屏 2 列；内部滚动与宽度上限 | `PRD-CHANGE.md:64,73-87`；`PLAN.md:74-89` | **保留默认 3 列，删除窄屏 2 列覆盖并调整键序；壳、状态机与按钮 padding 不改** |
| R20 | 原 9 个字节键，`term.input` 唯一发送口，`pointerdown+preventDefault`，IME 排队 | `PRD-CHANGE.md:65,90-95,125-137` | 不改字节与发送链；现有 ^S 也保留 |
| R21 | Paste 真剪贴板双路径，同一面板切换 fallback | `PRD-CHANGE.md:66,97-104`；`index.html:5577-5648` | 不改 |
| R22 | Copy 非空选区优先、否则视口；两条写入路径 | `PRD-CHANGE.md:67,106-123`；`index.html:5715-5745` | 不改 |
| issue #177 主线 | 新增 ^S，固定在 ^D 后、Copy 前，形成 12 键 | `PLAN.md:14-18,74-80`；当前 `index.html:2617-2621` | **本次重排会改变 ^S/Copy 的绝对位置，但保留 12 键与全部功能** |
| issue #177 T7 | Copy 反馈走独立 `#status-bar-hint`，2500ms 自动隐藏 | `PLAN.md:177-185`；`index.html:5695-5713` | 不改 |

原 PLAN 的键集列举为 `←↑↓→`（`PLAN.md:79`），当前 DOM 实际为 `↑↓←→`（`index.html:2613-2616`）。这是可核实的文档列举/实现顺序差异；它是否就是本次用户不满的来源，**未知**。

---

## 2. 问题分析：事实、推导与待验证推测分开记录

### 2.1 已核实的不合理点

1. **方向键被行列硬切散，且与控制键混排。**
   - 3 列下 `↑ ↓ ←` 在第 2 行，`→` 却落到第 3 行第 1 列，与 `^C ^D` 同行；
   - 2 列下四个方向键分散在第 2–4 行，`→` 与 `^C` 同行。
   - 这破坏了方向键作为一个空间导航簇的可扫描性，是源码可以直接证明的结构问题。

2. **不同功能类别被同一行混装。**
   - 默认第 3 行同时出现方向 `→`、中断/EOF `^C/^D`；
   - 窄档第 4 行出现 `→/^C`，第 5 行才是 `^D/^S`。
   - 用户需要在“导航、信号/流控、剪贴板”之间跨行跳转，分组边界不清晰。

3. **窄屏把 12 键拉成 6 行。**
   - coarse 最小盒高由 3 列时的约 212px 增至约 312px；
   - 已有 `max-height + overflow-y:auto` 能防静默裁切，但不能消除“小可视高度内频繁滚动才能找键”的排布成本。

4. **列数变化只改变折行，没有建立稳定的视觉分区。**
   - 同一平面键序从 3 列变 2 列后，按键的相邻关系整体变化；
   - Copy/Paste 虽然始终相邻，却直到最后一行才出现；方向键与 Ctrl 键的相对位置则随档变化。

### 2.2 关于原因与收益的推导（不属于代码事实）

- 用户所说“不合理”**很可能主要指向方向键拆散与功能混排**；但用户尚未给出逐键意见，不能替代用户裁定。
- 定稿 3 列方案把窄档最小高度从约 312px 降到约 212px，**理论上会减少窄屏软键盘弹起时的内部滚动需求**；宽档仍为 4 行、约 212px，主要收益是方向区分组而不是降低高度。实际改善幅度取决于设备、字体和可视高度。
- 当前顺序呈现“先列键集、后续 ^S 插入空位”的增量痕迹；将其归因为历史追加造成是**设计推断**，不是已证实的产品决策过程。

### 2.3 未核实、不得写成事实的项

- 没有本轮真机截图、触屏录屏或用户逐键说明，不能断言存在入口遮挡、横向裁切、误触率升高或 44px 目标失效。
- 没有实测 320px 宽设备上的 3 列新键序与字体排版；只能先做盒尺寸预算，实施后必须检查 `⇧Tab` 与 `Paste` 是否完整显示。
- 没有证据要求改变左展锚定、关闭逻辑、键文案或键集；用户已在 §5 对这些项目作出明确裁定，实施不得另行发挥。
- 本轮未运行 Node/Go/浏览器/真机测试，未对当前页面作视觉 PASS 结论。

---

## 3. 已定稿排布方案

### 3.1 分组与精确键序

| 行 | 第 1 列 | 第 2 列 | 第 3 列 | 设计理由 |
|---|---|---|---|---|
| 1 | Esc | Tab | ⇧Tab | 软键盘缺失的退出/补全导航键独占一行 |
| 2 | ^C | ^D | ^S | 三个 Ctrl 组合独占一行，不与方向键混排 |
| 3 | Copy | ↑ | Paste | `↑` 居中；Copy/Paste 利用倒 T 上排两侧格位 |
| 4 | ← | ↓ | → | 与第三行中央 `↑` 构成标准倒 T 方向区 |

采用用户建议的行序，**不再把 Copy/Paste 移入第一或第二行**：上两行已经分别形成完整的 Esc/Tab/⇧Tab 与 ^C/^D/^S 功能组；第三行两侧若留空会产生空格，放入 Copy/Paste 可在不破坏倒 T 的情况下恰好填满 12 格。Copy/Paste 虽被中央 `↑` 分隔，但仍在同一行、同一视觉层级，且不需要新增空按钮或分组标题。

**新 DOM 顺序（同时就是 3 列视觉的行优先顺序）：**

```text
Esc, Tab, Shift+Tab,
Ctrl+C, Ctrl+D, Ctrl+S,
Copy, Up, Paste,
Left, Down, Right
```

显示文案继续保持：`Esc / Tab / ⇧Tab / ^C / ^D / ^S / Copy / ↑ / Paste / ← / ↓ / →`。

键总数仍为 **12**，网格格位总数也恰为 **12**，不留空格、不加装饰性可聚焦元素；移动按钮不改变任何 handler、键名、键值或方向键模式判断。

### 3.2 行列布局

- 默认与窄档统一使用**显式 3 列、4 行**：保留现有 `.quick-keys-grid { grid-template-columns: repeat(3, 1fr); }`，删除 `max-width:480px` 下 quick-keys 专用的 2 列覆盖，不再另写重复的窄档 3 列规则。
- 网格仍禁用 `auto-fit/auto-fill`，避免原 PRD 已记录的 shrink-to-fit 循环依赖；也无需 `grid-area` 或空占位元素，平面 DOM 按行优先顺序即可形成倒 T。
- `gap:6px`、面板 `padding:8px`、圆角、背景、边框均不变。
- **`.quick-key-btn` 水平 padding 保持 8px**：下述 3 列预算留下约 67.3px 轨道宽，无需采用已否决 4 列方案中的 4px 建议；字号、最小高度、边框及 coarse 44px 下限均不变。
- 不增加组标题或组间大间距；分区由两个完整功能行与 `Copy/↑/Paste + ←/↓/→` 的倒 T 组合表达。

**320px 视口的静态盒尺寸预算（推导值，不是实测）：**

```text
面板 max-width = 320 - 88 = 232px
扣除面板左右 border 共 2、padding 共 16 后，网格可用宽 = 214px
扣除 2 个 6px 列间距后，轨道总宽 = 202px
每条轨道 = 202 / 3 = 67.33px
67.33px ≥ coarse 最小触控宽 44px
每侧相对 44px 最小盒还余约 (67.33 - 44) / 2 = 11.67px
```

此前 4 列草案的约 49px/列预算已被本次 3 列裁定取代；**3 列正确预算约为 67.3px/列，不是 49px**。该预算证明 320px 下三列的最小触控盒可以容纳，但不证明所有字体下文本都不会溢出。实施后必须检查实际 `scrollWidth/clientWidth`、按钮文本和截图。

**窄屏回退口径**：320px 目标档保持 3 列，不恢复 2 列；高度不足时继续使用面板内部垂直滚动。若真机出现横向溢出或文案裁切，先停止实施并复核实际盒尺寸，不自动降列或改冻结几何；确需调整时优先评估仅把按钮水平 padding 8px→4px，仍不得降低 44px 触控下限，并重新取得用户确认。

### 3.3 定位、尺寸与溢出（保持现有契约）

以下规则全部保留，不在本次重排中调整：

- `#terminal-controls` 的 `top:20px / right:20px / bottom:20px` 及 `pointer-events:none`；
- 面板 `position:absolute; top:0; right:calc(100% + 8px)`，继续从入口左侧展开；
- 面板 `max-height:100%; overflow-y:auto`；
- 面板 `max-width:calc(100vw - 88px)`；
- 控制列在软键盘避让时仍只更新 `style.bottom = 20 + occlusion`；
- 入口按钮始终是再点收起的可见锚点，不加面板内 ×、不加点击外部关闭；
- Paste fallback 与键网格继续复用同一面板 DOM，fallback 的 textarea、提示和 Cancel 不改。

### 3.4 与现有行为的兼容性

| 行为 | 新方案下的契约 |
|---|---|
| 字节发送 | `quickKeyBytes` 的键名与值完全不变；Esc/Tab/⇧Tab/^C/^D/^S 及四方向仍走 `sendQuickKey → sendQuickKeyBytes → term.input` |
| 方向模式 | 仍实时读取 `applicationCursorKeysMode`，CSI/SS3 分支不变 |
| ^S | 仍为 `ctrl-s → \x13`；不借重排新增 Ctrl+Q、修改流控或改变 #150 输入可用性门禁 |
| pointerdown | 所有入口/字节键/Copy/Paste/Cancel 仍只用既有 `pointerdown` 绑定并 `preventDefault`；不改 `onclick` |
| 焦点与 IME | 保焦点、组合期按会话排队、compositionend/blur flush 全部不变 |
| 面板显隐 | `quickKeysOpen`、`deriveQuickKeysVisibility`、`syncQuickKeysPanel` 和实例切换恢复语义不变 |
| Copy | 非空选区优先、空选区回退视口；`Copied selection/Copied viewport` 与独立 hint 2500ms 行为不变 |
| Paste | 安全上下文 `readText`、不安全/拒绝后的同面板 fallback、投递会话归属及 cap-before-wrap 不变 |
| 键发送后的面板状态 | 发送不收起；Paste fallback 完成/取消只回网格，不额外关闭面板 |
| 键集范围 | 不新增通用 Ctrl/Alt 锁存、长按连发、自定义键序或触屏拖选 |

---

## 4. 影响面与测试同步清单

### 4.1 后续实施需要修改的文件

| 文件 | 必须/可选 | 计划改动 | 不需要的改动 |
|---|---|---|---|
| `internal/ui/static/index.html` | **必须** | 按定稿调整 12 个按钮 DOM 顺序；保留 `.quick-keys-grid` 的显式 3 列；移除 quick-keys 专用 480px 两列覆盖；按钮水平 padding 保持 8px；更新紧邻的排布注释 | 不改 JS 函数、键值、面板几何、控制列避让、Paste fallback、Copy hint |
| `internal/ui/ui_test.go` | **必须** | 更新 `TestQuickKeysAnchors` 的完整键序；保留默认 3 列断言并删除“窄档必须 2 列”的旧断言；保留 12 键计数、pointerdown、44px 与禁 auto-fit/auto-fill 断言；按钮 padding 锚点无需新增 | 不放宽其他面板壳/状态机锚点 |
| `internal/ui/testdata/quick_keys.test.mjs` | **原则上不改** | 复核既有字节表、方向双模式、^S、显隐、IME、Copy/Paste 用例仍通过；这些用例按 handler/键名驱动，不依赖 DOM 顺序或列数 | 不为视觉换行复制一套 JS 测试，不新增无行为价值的用例 |
| `docs/plans/fix-issue177/PLAN.md`、`TASK.md` | **主线程登记** | 记录用户选定方案、冻结 diff、实施任务和验证证据 | 本轮不改；builder/tester 不写 |
| `terminal_status_test.go`、`CHANGELOG.md` | **条件项，预期不改** | 只有新增 Node 顶层 `test(` 才同步用例计数门禁；推荐复用现有用例，因此不触发 | 不提前改历史计数 |

**禁止顺手修改**：`docs/IPADOS-UI-COMPATIBILITY.md`、原 v0.6.0 `.pen`/PNG、`docs/plans/feature-v0.6.0-terminal-quick-keys/` 历史 PRD/PLAN、vendored xterm、PTY 驱动、协议、诊断脚本与无关 UI。若实施后发现现行文档确需同步，先单列并由主线程/用户决定，不扩大本批。

### 4.2 `TestQuickKeysAnchors` 的精确锚点变化

当前锚点位于 `internal/ui/ui_test.go:2142-2344`，实施时至少核对：

1. **12 键计数**：保留 `n != 12`（`ui_test.go:2193-2206`）。
2. **完整顺序**：把 `ordered` 从当前
   `esc/tab/shift-tab/up/down/left/right/ctrl-c/ctrl-d/ctrl-s/copy/paste`
   改为
   `esc/tab/shift-tab/ctrl-c/ctrl-d/ctrl-s/copy/up/paste/left/down/right`
   （当前清单 `ui_test.go:2207-2231`）。
3. **^S 完整 DOM 锚点**：保留 title、显示文案和 `sendQuickKey('ctrl-s', event)` 不变（`ui_test.go:2177`）。
4. **pointerdown-only**：保留禁止 quick-keys 动作改 `onclick` 的全部断言（`ui_test.go:2233-2245`）。
5. **面板壳几何**：保留 `top/right/max-height/overflow-y/max-width/pointer-events` 等断言（`ui_test.go:2269-2282`）。
6. **网格列数**：保留默认 `repeat(3, 1fr)` 断言；删除 480px 窄档 2 列断言，并核对对应 quick-keys 覆盖块已移除、所有目标档都继承 3 列；继续禁 `auto-fit/auto-fill`（`ui_test.go:2284-2299`）。
7. **coarse 44px**：保留最小宽、高 44px 断言（`ui_test.go:2300-2305`）。
8. **JS 行为锚点**：`quickKeyBytes`、^S 字节、显隐、IME、`term.input`、renderWorkspace sync 等全部保留（`ui_test.go:2307-2344`）。

### 4.3 Node 测试复核点

`internal/ui/testdata/quick_keys.test.mjs` 从真实 `index.html` 切片函数，而非复制实现（`quick_keys.test.mjs:61-131`）。本方案不改变其切片函数名或模块级状态，因此：

- 字节表与方向模式：`quick_keys.test.mjs:251-270`；
- 共享发送与 ^S：`quick_keys.test.mjs:272-300`；
- 显隐/实例绑定：`quick_keys.test.mjs:302-381`；
- IME 与 #150 门禁：`quick_keys.test.mjs:383-458`；
- Copy/Paste 及其 fallback：`quick_keys.test.mjs:460-900`。

以上均应原样通过。**视觉排布由 Go 资源锚点 + 真机/截图验收承担，不把 Node 行为测试冒充视觉测试。**

### 4.4 是否触及 iPadOS 冻结基线

**结论：触及“终端快捷控件”的产品样式边界，本次具体 delta 已获用户明确确认（2026-12-25）；但不触及冻结的视口、避让、焦点、Transport、诊断或 PTY resize 机制。**

依据：

- 冻结范围明确包含“终端快捷控件与 Transport”（`docs/IPADOS-UI-COMPATIBILITY.md:3-7`），所以不能把 `.quick-keys-grid`/`.quick-key-btn` 的改动说成完全在冻结对象之外。
- §9 要求没有用户新明确需求不得调整，未来新需求须先明确行为、允许范围与验证方式，再以新的原子提交叠加（`IPADOS-UI-COMPATIBILITY.md:261-276`）。本次用户反馈是新需求，用户于 2026-12-25 确认本稿，授权范围仅限下列具体 delta，实施仍须主线程登记。
- 本稿保留 §3.3 的控制列定位与内部滚动（`IPADOS-UI-COMPATIBILITY.md:72-86`）、§4 的唯一写入集合（`88-109`）、§6 滚动所有权、§8 诊断与真机证据边界，故无需修改冻结文档及其诊断/验收口径。

**本次用户确认所覆盖的冻结边界 delta 只有：**键 DOM 顺序、删除窄屏 2 列覆盖（默认与窄档统一继承 3 列）。**不包括**按钮 padding、`top/right/bottom`、避让 JS、面板 `max-height/max-width/overflow-y`、状态机、诊断字段、历史设计稿或验收脚本。若实施必须改这些排除项，立即停止并重新请示。

---

## 5. 已裁定项（用户确认，2026-12-25）

> **裁定来源**：用户确认，2026-12-25，由主线程 `lead` 转发给本文档角色。以下 Q1–Q6 均已关闭，不再是待选方案；实施不得自行换回 4×3、横向方向键或窄屏 2 列。

| # | 决策点 | 用户裁定 | 本稿落实 |
|---|---|---|---|
| Q1 | 总体排布 | **3 列 × 4 行，共 12 格** | 行序固定为 `Esc/Tab/⇧Tab`、`^C/^D/^S`、`Copy/↑/Paste`、`←/↓/→`；12 键齐全且无空格 |
| Q2 | 方向键形式 | **倒 T** | `↑` 位于第三行中央，`←/↓/→` 位于第四行；Copy/Paste 填入 `↑` 两侧，不占用额外行 |
| Q3 | 窄屏策略 | **默认与 ≤480px 窄档均保持 3 列** | 删除窄档 2 列覆盖；320px 静态预算约 67.3px/列，高度不足继续内部垂直滚动，不自动切 2 列 |
| Q4 | 面板定位 | **保持左展锚定、顶缘对齐入口** | 现有 `top:0; right:calc(100% + 8px)` 及控制列避让契约不变 |
| Q5 | 键显示文案 | **保留全部现有文本，不改图标** | `Esc/Tab/⇧Tab/↑/↓/←/→/^C/^D/^S/Copy/Paste` 逐字保留，仅改变 DOM 排列位置 |
| Q6 | 按钮水平 padding | **本方案无需 8px→4px** | 3 列在 320px 下约 67.3px/列，保持 8px 与 44px 触控下限；真机若推翻预算先停止复核，不擅自缩小 |

上述裁定只授权本文明列的 DOM 键序与窄档列数变化；实施前仍由主线程在 PLAN/TASK 登记精确范围与门禁。

---

## 6. 实施门禁与分批验证

### Gate 0：设计确认（已完成；下一步为主线程登记）

1. 用户已于 2026-12-25 裁定 Q1–Q6，并确认 §4.4 所列冻结边界 delta。
2. 主线程下一步把确认结果登记到 PLAN/TASK，冻结实施文件与测试范围。
3. 本轮仅修订本文档；主线程登记前，产品代码和测试继续保持零改动。

### Gate 1：单个最小实施批

在一个可独立解释、验证、回退的前端批次内完成：

1. 仅调整 `index.html` 的键 DOM 顺序并删除窄档 2 列覆盖，默认 3 列与按钮 padding 8px 保持不变；不改 JS。
2. 同批更新 `TestQuickKeysAnchors` 的 12 键顺序与列数锚点，保留所有行为锚点。
3. 不新增 Node 顶层用例；若确需新增，必须先扩大登记范围并同步计数门禁。
4. 对照实际 diff，确认没有触及 §4.4 的排除项。

### Gate 2：最小自动验证

```sh
node --test internal/ui/testdata/quick_keys.test.mjs
go test -count=1 ./internal/ui/ -run '^(TestQuickKeysAnchors|TestQuickKeysHandling|TestResponsiveLayerChangelogCounts)$'
go test -count=1 ./internal/ui/
```

要求：

- 记录实际退出码和 Node 用例数；skip 不等于行为通过；
- Go 直接断言新 12 键顺序、12 键总数、默认与窄档统一 3 列、44px coarse 下限与 pointerdown-only；
- Node 证明键值、^S、方向双模式、Copy/Paste、IME 与显隐无回退；
- 不默认扩大全仓测试或浏览器矩阵；若后续交付门另有要求再单独立项。

### Gate 3：视觉与真机验收（自动测试不能替代）

至少覆盖一台 coarse 触屏设备与一个 320px 级窄屏视口；需要跑起页面时，按仓库规则使用独立沙盒，不连接或热改生产实例。

1. **排版**：实际呈现正是 §0 的 3×4；`↑` 在第三行中央，`←/↓/→` 在第四行构成倒 T，Copy/Paste 分列第三行两侧。
2. **320px 预算**：面板无横向滚动，`⇧Tab`/`Paste` 等文案不裁切；实际按钮 hit box 均 ≥44×44 CSS px。
3. **锚定**：面板仍从入口左侧展开，顶缘对齐；入口、Refresh、Scroll to Bottom 不被面板遮住。
4. **软键盘**：竖屏/横屏软键盘弹起及收起时，入口不跳，面板按控制列收缩；不足高度只出现面板内部垂直滚动，全部键可达。
5. **触控**：连续点 Esc、方向、^C 时焦点与软键盘保持既有行为；不发生双击、页面滚动或误收面板。
6. **功能抽查**：方向键在普通 shell 与 application cursor mode 的 TUI 中正确；^S 只保持既有语义，不把本排布任务写成重新验证 XOFF。
7. **剪贴板**：Copy 的选区/视口来源与独立 hint 不变；Paste 安全路径和裸 HTTP fallback 均可完成，Cancel 只回网格。
8. **会话绑定**：A→B→A、删实例、切 worktree/web kind 的显隐和 paste-mode 复位不回退。
9. **证据**：保留必要截图与几何量测；没有真机证据时明确标“未验证”，不得以 Node/Go PASS 代替视觉结论。

### 停止条件

出现以下任一情况立即停止并回到设计/用户裁定：需要改变面板锚定或避让写入；320px 三列不能完整显示；需要改键值/键集/文案；需要新增第二显隐路径；需要修改 iPadOS 诊断或历史设计稿；测试只能通过放宽既有行为断言来变绿。

---

## 7. 本稿已核实事实索引

1. 当前确有 12 键，顺序为 Esc、Tab、⇧Tab、↑、↓、←、→、^C、^D、^S、Copy、Paste：`internal/ui/static/index.html:2609-2622`。
2. 当前默认 3 列、≤480px 为 2 列：`internal/ui/static/index.html:2411-2420`。
3. coarse 下 quick key 最小宽高均为 44px，普通为 36px：`internal/ui/static/index.html:2421-2443`。
4. 面板左展且顶缘对齐入口，具备 `max-height:100% / overflow-y:auto / max-width:calc(100vw - 88px)`：`internal/ui/static/index.html:2379-2403`。
5. 控制列 `top/right/bottom` 与 pointer-events 契约：`internal/ui/static/index.html:2242-2275`。
6. 软键盘避让只把控制列底部写为 `20 + occlusion`：`internal/ui/static/index.html:4883-4895`。
7. 面板可见性由活动会话 `quickKeysOpen` 派生，隐藏会复位 paste-mode：`internal/ui/static/index.html:5298-5346`。
8. 当前字节表含 ^S 的 `\x13`，方向键实时区分 CSI/SS3：`internal/ui/static/index.html:5282-5296`。
9. 发送统一经 `term.input`，并有 #150 可用性门禁与 IME 队列：`internal/ui/static/index.html:5408-5434`。
10. Copy 保留选区优先/视口兜底，T7 独立 hint 为 2500ms：`internal/ui/static/index.html:5695-5745`。
11. Paste 双路径复用同一面板 DOM：`internal/ui/static/index.html:5577-5648`、`5621-5693`。
12. Go 已钉住 12 键计数/完整顺序、3/2 列、44px 与全部主要行为锚点：`internal/ui/ui_test.go:2142-2344`。
13. Node 测试直接切片真实页面，按函数/键名驱动而非按 DOM 行列：`internal/ui/testdata/quick_keys.test.mjs:61-131,251-300`。
14. 原 R19 明确要求默认 3 列/窄屏 2 列及现有面板尺寸纪律：`docs/plans/feature-v0.6.0-terminal-quick-keys/PRD-CHANGE.md:73-80`；原 PLAN 的键集列举见 `PLAN.md:74-89`。
15. iPadOS 冻结范围含终端快捷控件，且新需求须先明确行为、范围、验证后叠加：`docs/IPADOS-UI-COMPATIBILITY.md:3-7,261-276`。

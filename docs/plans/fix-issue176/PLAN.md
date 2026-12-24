# Issue #176 计划：实例控制按钮按状态转换

> **日期**：2026-12-23  
> **状态**：已实施并通过双评审；自动测试通过，真实浏览器逐状态矩阵未验证（见 §9）  
> **来源**：[issue #176](https://github.com/linletian/myworktree/issues/176)（OPEN，`enhancement`）  
> **分支 / 起草基线**：`fix/fix-issue176` / `25fcc535c526abd3262b4d94c316504989bfa67c`（工作树干净）  
> **设计依据**：`ui/sidebar-states.figcraft`、`ui/preview-responsive.html`、`ui/desktop-action-states.png`；`ui/README.md:9` 将 Issue #116/#100 的状态化动作归入该设计真源  
> **本文边界**：只规划实例动作按钮，不授权修改设计源、后端或冻结的 iPadOS 机制

## 0. 一句话目标

让当前活动实例的 Restart / Stop / Delete 按钮完全由最新实例状态驱动，并以处理函数状态复核、同实例在途锁和焦点回落保证轮询切换与点击竞态下也不会发出非法或重复动作请求。

## 1. 已核对的现状（基线事实，不是推测）

| 事实 | 基线位置与证据 |
|---|---|
| 三个按钮无条件存在于 `#instance-actions`，没有按状态设置的初始 `hidden` | `internal/ui/static/index.html:2568-2572` |
| 动作容器默认 `display:none`，`.visible` 时为 flex | `index.html:1542-1553` |
| `renderWorkspace()` 只要有 truthy `state.activeInst` 就添加 `visible`（7402），无活动实例才移除（7428）；没有逐按钮状态投影 | `index.html:7372-7429` |
| 活动实例记录由 `state.instances.find(i => i.id === state.activeInst)` 取得；`getActiveInstance()` 对无 id / 找不到记录返回 `null` | `index.html:3175-3178`、`7378-7382` |
| 既有分类为 live=`running/unhealthy`、pending=`starting/stopping`；`isInstanceTerminalStatus()` 是二者的补集，因此未知和缺失状态也会落入 terminal | `index.html:3565-3595` |
| 当前 `stopInstance()` 只检查活动 id；`restartInstance()` 直接把请求时的 `state.activeInst` 放入 body；`deleteInstance()` 先 confirm 再捕获 id。三者都没有动作白名单复核或实例动作在途锁 | `index.html:8169-8214` |
| `refresh()` 从 `/api/instances` 替换 `state.instances`；正常路径调用 `render()`，后者调用 `renderTabs()` 与 `renderWorkspace()` | `index.html:3978-3995`、`4041-4052`、`6788-6794` |
| 既有 2 秒轮询是 `setInterval(refresh, 2000)`；重命名期间 `refresh()` 为保留输入 DOM/IME 会跳过 full render，这是既有 #122 边界，不在本 issue 改写 | `index.html:4041-4047`、`6453-6459` |
| 既有 pending 文案规则是小写 `inst.status + "..."`；`instanceStatusLabel()` 对 pending 同样返回 `starting...` / `stopping...`。标签页本身只有状态点，没有 pending 文本 | `index.html:3654-3663`、`7163-7200`、`7670-7674` |
| 活动 tab 是 `.tab.active` 的 `div`，基线没有 `tabindex`；若按预览回落到 tab，实现必须显式使其可程序化聚焦 | `index.html:7184-7200` |
| 后端三个 POST 路由已经注册，无需新增接口 | `internal/app/app.go:1441-1443` |
| 设计预览的动作模型明确白名单：live/starting 仅 Stop，三个已知终态仅 Restart+Delete；stopping/starting 设置状态文本，其余落空 | `ui/preview-responsive.html:478-486`；矩阵说明在 `:324` |
| 预览在渲染时处理隐藏按钮焦点，在点击前复核动作，并用 per-id `inFlight` 去重；Delete 在 confirm 后再次复核 | `preview-responsive.html:487-536` |
| UI 测试惯用 `node:test` + 真实发布源码切片 + 最小 DOM/window stub；测试放在 `testdata`，Go wrapper 用 `node --test` 接入，Node 缺失时 skip | `internal/ui/testdata/terminal_status.test.mjs:1-47`、`internal/ui/terminal_status_test.go:12-31`；`web_status_sync.test.mjs:14-18` 同样说明该模式 |
| 范围、进程预算和沙盒约束分别来自仓库规约 | `AGENTS.md:16-25`（§1）、`:45-52`（§4）、`:76-95`（§8） |

后端 `internal/framework/status.go:27-65` 定义七个已知状态，`String()` 的未知枚举值为 `unknown(<n>)`（`:67-88`）。前端仍须对缺失字段、未来新增字符串和无法解析的活动记录 fail closed，不能把“当前后端通常只给七态”当成开放动作的依据。

## 2. 产品契约与状态矩阵

`status` 是**按钮可见性的唯一真源**；在途状态只控制可见按钮是否 disabled，不增加任何动作。每次 `renderWorkspace()` 都重新读取当前活动记录并重算，不能只在选择实例时计算一次。

| 当前活动实例状态 | Stop | Restart | Delete | 动作组状态文本 | `#instance-actions` |
|---|---:|---:|---:|---|---|
| `running` | 显示 | 隐藏 | 隐藏 | 隐藏 | visible |
| `unhealthy` | 显示 | 隐藏 | 隐藏 | 隐藏 | visible |
| `starting` | 显示 | 隐藏 | 隐藏 | `Starting…` | visible |
| `stopping` | 隐藏 | 隐藏 | 隐藏 | `Stopping…` | visible |
| `stopped` | 隐藏 | 显示 | 显示 | 隐藏 | visible |
| `failed` | 隐藏 | 显示 | 显示 | 隐藏 | visible |
| `exited` | 隐藏 | 显示 | 显示 | 隐藏 | visible |
| 未知字符串、`null` / 缺失 status、活动 id 找不到实例记录 | 隐藏 | 隐藏 | 隐藏 | 隐藏 | visible，但内容为空 |
| 无活动实例 | 隐藏 | 隐藏 | 隐藏 | 隐藏 | 整个容器隐藏 |

### 2.1 动作模型

在 `index.html` 内增加一个窄的、无副作用的 `getInstanceActionModel(inst, flight)`（名称可沿用预览），返回 `Stop / Restart / Delete / disabled / stateText`：

1. 先处理 `!inst`，不得像预览演示那样在空记录上直接读 `inst.id`。
2. `running/unhealthy` 复用 `isInstanceLiveStatus()`；`starting/stopping` 复用 `isInstancePendingStatus()` 并按精确状态分支。
3. 只有显式 `stopped/failed/exited` 白名单开放 Restart+Delete。**不得仅用 `isInstanceTerminalStatus()` 开放动作**，否则未知/缺失状态会错误得到 Restart+Delete。
4. `disabled = !!inst && flight.has(inst.id)` 只影响模型允许的可见按钮；隐藏按钮始终保持隐藏。可沿用预览同步 `aria-busy`，不新增另一种 loading 状态机。
5. 未知状态不猜测动作、不借 terminal 的终端置灰语义推导可执行性，也不显示伪造的 `stopped` 动作文本。

### 2.2 starting / stopping 文本复用

- 保留现有 Transport 与 tab 状态点，不修改其文案、位置或更新逻辑。
- 动作组内只增加一个 `#instance-state-text` 宿主，用于 pending 状态的可见反馈和焦点承接；文本由同一动作模型派生，不另存状态。
- **动作组采用设计文案**：仅在 pending 分支按状态单独给 `Starting…` / `Stopping…`（首字母大写 + 单字符省略号 U+2026），不复用 `instanceStatusLabel(inst, "")` 的小写 `starting...` / `stopping...` 文案（Transport 与 tab 保持该小写文案不变），也不采用该 helper 对 null/未知返回 `stopped` 的默认语义。
- 不为文本新增 timer、轮询、CJK 文案或第二套生命周期分类。

### 2.3 焦点回落

1. 在改动按钮 `hidden` 前记录当前焦点是否位于三个动作按钮之一；完成模型投影后，仅当这个已聚焦按钮本次被隐藏时执行回落。
2. 有可见 `stateText` 时，给它 `tabIndex=-1` 并 `focus({preventScroll:true})`；否则回落到 `#tabs-container .tab.active`，同样先给 `tabIndex=-1`，不新增普通 Tab 顺序中的停靠点。
3. 无活动实例且不存在可回落的活动 tab 时，对原隐藏按钮执行 `blur()` 作为最后防线，不能让焦点留在隐藏 subtree；不主动抢终端焦点。
4. 普通 2 秒重绘、仅 disabled 改变或焦点本就在其他输入控件时，不执行上述聚焦。

### 2.4 点击复核与在途去重

新增实例动作专用 `Set`（与 worktree 行现有 `loadingActions` 分离），以实例 id 为键，Stop/Restart/Delete 共用同一把 per-id 锁：

- 每次点击先捕获 `id = state.activeInst`，解析该 id 的最新实例记录，并用同一动作模型检查动作仍允许；不允许、无记录或已在途则零请求返回。
- 仅做**单次入口复核**：按捕获 id 重新读 `state.instances` 并用同一动作模型检查动作仍允许（含已在途则拒绝），不得用后来的 `state.activeInst` 替换请求 body 中捕获的 id；不在入口复核与请求之间（无 `await` 间隔）做第二次复核。
- Delete 在 confirm 前做单次入口检查；取消不取锁、不请求；confirm 返回后直接取锁发请求，不做 confirm 后复核。Stop/Restart 的直接 stale 调用也必须被处理函数拒绝，隐藏 DOM 不是唯一防线。
- 首次合法请求前同步 `flight.add(id)` 并重绘，使当前实例所有**可见**按钮 disabled；同一实例的重复点击或另一动作均不能得到第二个请求。活动实例切到别的 id 时，不沿用旧 id 的 disabled。
- `finally` 释放该 id 并重绘当前活动实例，成功/失败都不能永久锁死。保留现有 alert、Stop 后 web frame 销毁与终端 banner、Restart 成功后选择返回的新 id、Delete 后 frame 清理及 refresh 行为；不顺手改动这些后置生命周期语义。
- 轮询在请求在途时推进状态，则新状态下可见按钮仍受同 id 锁禁用；释放后以最新状态重算，不能恢复旧按钮集合。

## 3. 允许修改与明确不做

### 3.1 后续实施允许触及的精确文件

| 文件 | 仅限内容 |
|---|---|
| `internal/ui/static/index.html` | 三按钮 id/隐藏投影、一个 pending 文本宿主、无副作用动作模型、焦点回落、实例动作 per-id 在途锁及三个处理函数复核；不重排其他 UI |
| `internal/ui/testdata/instance_actions.test.mjs` | **新建**独立 Node 行为 suite，真实切片加载上述生产函数与最小 DOM/api stub |
| `internal/ui/terminal_status_test.go` | 只新增 `TestInstanceActionStateHandling` Go wrapper 来运行上述 Node suite；不改既有 wrapper 和计数守护 |
| `docs/plans/fix-issue176/PLAN.md` | 仅主线程登记评审结论、实际执行结果与偏差，不由实现者自行扩张范围 |

新 suite 独立于已有计数清单，预计不需要也不允许顺手修改 `CHANGELOG.md`。若实际测试接线证明必须增加文件，停止并回计划评审。

### 3.2 非目标

- 不改 `≤1024px` 图标化动作、既有 gap、tabs 预算、drawer、媒体查询或高度契约；若新增 pending 文本使既有布局契约失守，停止并回设计评审，不以缩字号/改 gap 擅自补偿。
- 不改 worktree 行动作 Open Terminal / Open Finder / Delete，不复用或改写其 `loadingActions` 语义。
- 不改 `internal/app/app.go`、其他 Go 产品代码、三个 API 的 payload/响应、后端实例生命周期或状态枚举。
- 不改 `ui/` 设计源、PNG、preview、`docs/IPADOS-UI-COMPATIBILITY.md`，不调整 safe-area、键盘避让、根滚动、高度或冻结验收口径。
- 不处理 #167 的 stopped 首次 Restart 前端反馈，不新增通用动作框架、依赖、浏览器测试框架、诊断路由或后台轮询。

## 4. 批次切片与依赖

两个批次串行执行，是验证边界而非要求拆成两个提交；只有 B02 完成后才可宣称 issue 行为完整。若后续要求提交，产品实现与直接相关测试应作为一个原子行为变更评审。

### B01 — 唯一实现批次

- **允许**：仅 `internal/ui/static/index.html`。
- **内容**：完成 §2 全部模型、渲染、文本、焦点和处理函数守卫；不改测试。
- **依赖**：主线程确认本计划及 §8 的待裁定项。
- **批次验收（只证明未破坏既有路径，不等于 #176 新行为已验证）**：

```sh
go test ./internal/ui -run '^(TestTerminalStatusHandling|TestWebStatusSyncHandling|TestWebDeleteAutoSelectHandling|TestWebGhostSelectHandling|TestUICopyIsEnglishOnly)$' -count=1
```

### B02 — 独立测试与回归批次

- **允许**：新建 `internal/ui/testdata/instance_actions.test.mjs`；仅在 `internal/ui/terminal_status_test.go` 加对应 wrapper。测试 agent 不改产品代码，发现实现缺陷交回 B01 返工。
- **依赖**：B01 完成。
- **覆盖**：逐状态 DOM 集合、无活动实例、活动 id 未解析、unknown/null/缺失字段；真实 `refresh()` 状态替换 + render 链和既有 2000ms 锚点；focus 回落；直接 stale 调用；同 id 双点击/跨动作去重；Delete 取消及 confirm 前首查拦截；deferred API 下可见按钮 disabled 与 finally 解锁。
- **批次验收**：

```sh
node --test internal/ui/testdata/instance_actions.test.mjs
go test ./internal/ui -count=1
```

同一失败不无条件重跑；先区分产品差异、切片锚点漂移和 stub 缺失。无需为这两个批次启动浏览器或 daemon。

## 5. 总体验收标准

1. §2 表逐行成立：running/unhealthy/starting 仅 Stop；stopping 无按钮；stopped/failed/exited 仅 Restart+Delete；未知/缺失无按钮；无活动实例隐藏整个容器。
2. 在非重命名状态，经既有 `refresh()` 轮询链依次注入 `running → stopping → stopped`，可见集合从 Stop → 无按钮+`Stopping…` → Restart+Delete；另一序列 `starting → running` 从 Stop+`Starting…` → Stop，全程无需手动页面刷新。
3. running 直接调用 Restart/Delete、stopped 直接调用 Stop、未知状态直接调用任一动作均零 API 请求；隐藏和处理函数守卫两层均有测试。
4. 单次入口复核（按捕获 id 重新读 `state.instances`）拦截 stale / 非允许状态点击（Delete 在 confirm 前首查），同实例重复点击零重复请求；首个合法请求在途时可见按钮 disabled，完成和异常路径都解锁。
5. 被隐藏的焦点按钮按状态文本 → 活动 tab → blur 的优先序回落；普通轮询不抢其他输入焦点。
6. 新 Node suite 通过，且 `go test ./internal/ui -count=1` 全包通过；Node 缺失导致 skip 不得写成新 UI 行为通过。
7. 实际 diff 仅限 §3.1；未改布局契约、worktree 动作、后端或 iPadOS 冻结机制。自动测试未覆盖的真实浏览器观察必须明确标为未验证。

## 6. 独立沙盒验证方案（需要真实页面时执行）

Node/Go 是默认最小验证；只有需要真实页面取证时才启动以下**唯一一个**沙盒 daemon 和最多一个受控浏览器。不得借用、重启或热改生产 daemon。

### 6.1 启动前登记表

以下为计划值；执行者在启动前把实际 commit、PID 和端口占用检查登记到本计划执行记录，冲突则停止并重新登记，不能改用生产资源。

| 项 | 计划值 / 要求 |
|---|---|
| 所有者 | 主线程指定的 issue176 验证执行者一人；浏览器并发 1、daemon 并发 1 |
| worktree | `/tmp/mw-issue176-sandbox/worktree`，从待验 commit detached 创建 |
| 独立二进制 | `/tmp/mw-issue176-sandbox/bin/mw`，由该 worktree 的 `./cmd/mw` 构建 |
| 独立配置根 | `/tmp/mw-issue176-sandbox/xdg-config`（Linux `XDG_CONFIG_HOME`）；不得回退真实 legacy `auth.json` |
| 固定非生产监听 | `127.0.0.1:49176`；启动前确认空闲，`-portal-port 0`，不使用随机端口 |
| 独立日志 | `/tmp/mw-issue176-sandbox/daemon.log`，权限受控、不提交、不原样公开；记录 PID 于同目录 |
| 独立构建缓存 | `/tmp/mw-issue176-sandbox/gocache`、`gotmp`，收尾清理 |
| 清理命令 | `kill -TERM <recorded-sandbox-pid>` 并停止自有浏览器，确认 49176 释放；再从主工作区执行 `git worktree remove /tmp/mw-issue176-sandbox/worktree`；核对绝对路径和所有权后才可 `rm -rf -- /tmp/mw-issue176-sandbox` |

构建/启动形态（执行时逐条运行并记录，不是本计划新增脚本）：

```sh
mkdir -p /tmp/mw-issue176-sandbox/{bin,gocache,gotmp,xdg-config}
git worktree add --detach /tmp/mw-issue176-sandbox/worktree <tested-commit>
# 在上述 worktree 中构建，输出与 GOCACHE/GOTMPDIR 均指向沙盒根
GOCACHE=/tmp/mw-issue176-sandbox/gocache \
GOTMPDIR=/tmp/mw-issue176-sandbox/gotmp \
  go build -o /tmp/mw-issue176-sandbox/bin/mw ./cmd/mw
# 以隔离配置根、固定端口、禁用 Portal 启动，stdout/stderr 只进沙盒日志
XDG_CONFIG_HOME=/tmp/mw-issue176-sandbox/xdg-config \
  /tmp/mw-issue176-sandbox/bin/mw start \
  --listen 127.0.0.1:49176 --portal-port 0 \
  >/tmp/mw-issue176-sandbox/daemon.log 2>&1 &
echo $! >/tmp/mw-issue176-sandbox/daemon.pid
```

### 6.2 认证隔离与真实配置基线

- 沙盒只初始化自己的临时 `<daemonID>.json`；不得读取、复制、reveal、生成、轮换、清空或删除真实用户 token，不执行指向真实配置的 `mw config set-auth/clear-auth/regen`。
- 不向 argv 传 `--auth` / `--opencode-auth`，不把 token 或片段写入日志、截图、失败输出、URL 证据或提交。若隔离认证无法建立，停止；不得为“先跑起来”改用生产配置。
- 启动前后分别记录真实 `<os.UserConfigDir()>/myworktree/auth.json` 与 `auth/` 的元数据基线（存在的文件名、mtime、长度、SHA-256，不输出 token 值），交付只报告是否不变。
- 先归档脱敏验证摘要，再清理本任务自有进程树、配置根、假 token、缓存和 worktree；生产进程、其他任务沙盒和真实认证文件一律不碰。

### 6.3 真实页面最小观察

在沙盒测试实例上观察矩阵、轮询切换、焦点和在途 disabled；不得为捕捉过渡态修改后端或加延时。若真实 `starting` / `stopping` 窗口过短而未直接观察，自动测试仍可证明其代码路径，但真实浏览器该项记 **Not verified**，不能宣称完整 E2E 通过。

## 7. 风险与停止条件

| 风险 / 已确认边界 | 处理 |
|---|---|
| `isInstanceTerminalStatus()` 包含未知/缺失状态 | 动作模型使用三个已知终态显式白名单；这是必须测试的 fail-closed 分支 |
| `state.activeInst` truthy 不代表记录可解析 | 模型接受 null；处理函数按 captured id 重新 find，找不到即零请求 |
| 现有 active tab 默认不可聚焦 | 只在回落时设置 `tabIndex=-1`，不增加普通 tab stop；测试实际 focus 目标 |
| pending 文本宿主可能占据 tabs 宽度 | 不改媒体查询、gap 或字号；一旦出现 ≤1024 契约偏差，停止并回设计评审 |
| refresh 在重命名时有既有 skip-render 路径 | 不为本 issue 改 #122；轮询切换验收在正常非重命名路径，重命名后的收敛保持既有机制 |
| `refreshInFlight` 与新动作在途锁职责不同 | 不合并二者；前者防刷新重叠，后者防同实例动作重复 |
| 真实过渡态可能转瞬即逝 | 自动 suite 必须确定覆盖；沙盒未观察到就记未验证，不修改生命周期制造窗口 |

达到 B02 验收、实际 diff 评审和所需沙盒观察后即停止；发现其他 UI/生命周期问题只登记，不顺手修。

## 8. 待裁定 / 待验证项

1. **状态文本落点（实施前确认）**：本计划选择“动作组内一个文本宿主 + 动作组采用设计文案 `Starting…`/`Stopping…`（首字母大写 + 单字符省略号 U+2026）”，以同时满足可见反馈和焦点回落；Transport 与 tab 保持现有小写 `starting...`/`stopping...` 文案不变。若主线程要求取消动作组文本或认为现有 Transport 文本已足够，须先修订本计划，不允许实现者自行选择第三套写法。
2. **真实浏览器门禁层级（验收前确认）**：B01+B02 是自动完成定义；是否必须完成 §6 真实页面观察才能关闭 issue，由主线程/owner 明确。未执行时只能报告“实现与自动验证完成”。
3. **真实 starting/stopping 可观察性（待验证，不预设结果）**：基线代码只能证明状态与轮询路径存在，不能保证人工一定能捕捉过渡帧；按 §6.3 如实记录，不把未观察写成通过。

除上述事项外，状态来源、七态集合、未知状态补集陷阱、轮询 render 链、现有处理函数缺少守卫等均已由源码核对，不作为开放猜测。

## 9. 执行记录（实际结果）

- 实现（index.html）：动作模型 `getInstanceActionModel()`（复用 live/pending 分类 + 显式 `stopped/failed/exited` 白名单，未知/缺失 fail closed）、`projectInstanceActions()` 投影、`#instance-state-text` pending 文本宿主、焦点回落、per-id `instanceActionInFlight` 锁、三个处理函数发请求前按捕获 id 单次入口复核（Delete 在 confirm 前首查，confirm 返回后直接取锁发请求）。
- 测试：新建 `internal/ui/testdata/instance_actions.test.mjs`（20 用例）与 `TestInstanceActionStateHandling` wrapper；`go test ./internal/ui -count=1` 通过（node 20/20）。评审发现的首绘抛错锁泄漏已修复（首次 `add`+`renderWorkspace()` 纳入 `try`）并补回归。
- **计划偏差（已批准登记）**：除 §3.1 清单外，`terminal_status.test.mjs`、`web_delete_autoselect.test.mjs`、`web_ghost_select.test.mjs` 补齐新函数/常量的源码切片（及 `renderWorkspace` stub），既有断言零改动——因 `renderWorkspace`/`stopInstance` 新增依赖，未补齐会直接 ReferenceError。
- 沙盒验证（§6）：独立 worktree + 独立二进制 + 隔离配置根 + `127.0.0.1:49176` + `-portal-port 0`，headless Chrome 观察到无活动实例时 `#instance-actions` 隐藏、三按钮与状态文本均 `hidden`；真实 auth 元数据基线前后一致；沙盒进程/worktree/目录已清理。**逐状态按钮集合、starting/stopping 过渡帧、焦点回落与在途 disabled 的真实页面观察未完成**（隔离配置下无可驱动实例），记 Not verified，不宣称真机 E2E 通过。
- 双评审：reviewer 1 首轮 REQUEST_CHANGES（锁泄漏），修复后 delta 复审 APPROVE；reviewer 2 首轮与 delta 复审均 APPROVE（含变异测试）。PR #179 评审修复轮（提交 `30977ca`）的 delta 复审两位评审均 APPROVE。
- 未验证边界：真实浏览器逐状态矩阵与过渡帧、≤1024px 下 `#instance-state-text` 对 header/tabs 宽度的实际布局影响（无自动断言，需真实浏览器测量）。
- PR #179 评审修复轮（仲裁判定三条发现全部 VALID 后修复）：动作组 pending 文案改用设计文案 `Starting…`/`Stopping…`；删除 Stop/Restart 的无 await 第二次复核与 Delete 的 confirm 后复核（含虚假时序测试），改为单次入口复核；`renderTabs()` 在 innerHTML 替换后重落焦到新 `.tab.active` 并补跨重建回归测试。

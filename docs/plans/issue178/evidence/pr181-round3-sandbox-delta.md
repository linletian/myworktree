# PR #181 第 3 轮沙盒差量复验（独立 tester，issue #178）

> 范围：仅复验第三轮修复差量——删除 SVG 净化器中全局
> `svgSmilAttributeNames()` 属性剥离分支后，`feColorMatrix`
> 等合法静态滤镜属性在真实浏览器中保留并生效，且动画元素仍由
> 元素 allowlist 删除、`on*` / 危险 `href` / CSS `url()` / 序列化兜底
> 与 load/error 状态机未回归。不评审、不改 tracked 文件（仅本 evidence
> 文件）、不操作真机。沙盒路径以 `<sandbox>` 占位，监听地址以
> `<daemon>` 占位（固定 loopback 端口）；不含 token / 账户名 / 私网地址。

## 1. 沙盒登记

| 项 | 值 |
|---|---|
| 所有者 | 独立 tester（agent-18） |
| 沙盒根 | `<sandbox>`（`/tmp/issue178-pr181-r3-sandbox-<时间戳>`） |
| 二进制 | `<sandbox>/bin/mw`（`go build -o … ./cmd/mw`，当前工作区含未提交修复；`GOCACHE`/`GOPATH`/`GOMODCACHE`/`TMPDIR` 均在沙盒内） |
| 监听 | `<daemon>`（`--listen 127.0.0.1:<固定空闲端口>`，`--portal-port 0`，`--open=false`，`--worktrees-dir <sandbox>/worktrees`；cwd = `<sandbox>/worktrees`，`git init` 后 `__main__` 解析到该目录） |
| 配置根 | `<sandbox>/xdg-config` / `<sandbox>/xdg-cache`（`XDG_CONFIG_HOME`/`XDG_CACHE_HOME` 指向沙盒内） |
| 日志 | `<sandbox>/logs/daemon.log`、`<sandbox>/logs/chrome.log`、`<sandbox>/logs/cdp-output.json` / `cdp-output.txt`、`<sandbox>/logs/*.png`（截图）、`<sandbox>/logs/curl-*.out` |
| 浏览器 | `/usr/bin/google-chrome` 159.0.8154.58 headless，`--no-proxy-server` 直连 loopback，远程调试固定端口（沙盒内 profile），窗口 1280×900 并发 1；CDP 驱动（Node 24 内置 WebSocket） |
| 清理命令 | 停 chrome + 停 daemon 进程树 → 确认端口释放 → `rm -rf <sandbox>` |
| 禁令执行 | 未传 `--auth`/`--opencode-auth`，未读取/生成/轮换真实 token，`mw config get-auth` 未使用；沙盒 daemon 仅初始化沙盒内配置 |

## 2. 认证基线（前）

真实 `~/.config/myworktree` 下 auth 相关文件（仅元数据，未读取 token 值）：

- `auth.json`：长度 54，mtime `2026-11-09T18:11:33.033463`，sha256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8`
- `auth.json.bak-20261109-171127`：长度 54，mtime `2026-11-09T16:43:43.185308`，sha256 `b0f1aad148d326855bffc5444e14f0dd8d67505e52116ac83b62904a6a026cc7`
- `auth/`：不存在

（清理后复测结果见 §6。）

## 3. 自动测试（仓库根，独立复跑）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 28, pass 28, fail 0 |
| `go test ./internal/ui -run '^TestPreviewImageHandling$' -count=1` | 0 | ok myworktree/internal/ui 1.042s |
| `go test ./internal/app -run '^TestHandleWorktreeFileContentSVGStillValidatesText$' -count=1` | 0 | ok myworktree/internal/app 0.011s |
| `go test ./internal/app ./internal/ui -count=1` | 0 | ok myworktree/internal/app 131.351s；ok myworktree/internal/ui 23.612s |

## 4. 样本（`<sandbox>/worktrees/`，`id=__main__`）

- `grayscale.svg`（323 B）：200×120 白底 + 红色矩形（x=20 y=20 w=160 h=80，
  `fill="#ff0000"`），红色矩形所在 `<g filter="url(#gray)">` 引用
  `<filter id="gray"><feColorMatrix type="saturate" values="0"/></filter>`。
- `nofilter.svg`（213 B）：与上相同的彩色图形，但不带 `<defs>`/滤镜引用
  （对照组：证明像素断言能检出滤镜丢失）。
- 恶意向量（均为 120×60，标记为 `window.__MARK_<name>__=1`、
  `document.title='PWNED-<name>'`、`document.documentElement` 的
  `data-pwned='<name>'`）：`evil-script.svg`（`<script>`）、
  `evil-onload.svg`（根 `onload`）、`evil-smil.svg`（`<animate onbegin>`）、
  `evil-foreign.svg`（`<foreignObject>` 内 `<script>` + `<div onclick>`）、
  `evil-jslink.svg`（`<a href="javascript:…">`）、
  `evil-animate-href.svg`（`<a href="#safe">` 内
  `<animate attributeName="href" values="javascript:…">`）。
- `good.png`：PIL 生成有效 40×30 红色 PNG（98 B）；
  `bad.png`：纯文本内容伪装的 `.png`（164 B）。

## 5. 差量复验结果（CDP，`tab=formatted`）

预览等待 `#content[data-render-state]` 为 `complete`/`error`；像素取自
`Page.captureScreenshot` 截图，按 `<img>` 的实际
`getBoundingClientRect()`（两者均为 x=540 y=428 w=200 h=120）采样
红色矩形内部 4 个点（中心及 25%/50%/75% 位置）。
直导航取自预览 DOM 实际 `img.src`（均为 `blob:<daemon>/<uuid>`），
导航后读取 `document.title`、根元素 `data-pwned`、6 个 `__MARK_*__`、
根标签与所有 `<a>` 的 `href`。

### (a) 像素对比（核心差量）

| 样本 | 预览状态 | `<img>` | 采样 RGB（4 点一致） | 判定 |
|---|---|---|---|---|
| `grayscale.svg` | complete，`complete=true`，natural 200×120 | 200×120 | (127, 127, 127)，R≈G≈B | ✅ 滤镜生效：红色转为灰度 |
| `nofilter.svg` | complete，`complete=true`，natural 200×120 | 200×120 | (255, 0, 0) | ✅ 对照组仍为纯红 |

结论：若 `type`/`values` 仍被全局剥离，`feColorMatrix` 将退化为默认
（saturate 1）或滤镜失效，`grayscale.svg` 中心应与对照组一样为
(255, 0, 0)；实测为均匀灰度 (127, 127, 127)，且对照组确为纯红，
证明断言能区分滤镜丢失、修复在真实浏览器渲染层成立。

### (b) 安全回归（逐向量直导航）

| 向量 | 预览 | 直导航后 title / data-pwned / 6 标记 | 附加观察 | 结论 |
|---|---|---|---|---|
| `evil-script.svg` | complete，120×60 | `""` / `null` / 全 null | 根标签 svg | ✅ 未执行 |
| `evil-onload.svg` | complete，120×60 | `""` / `null` / 全 null | 根标签 svg | ✅ 未执行 |
| `evil-smil.svg` | complete，120×60 | `""` / `null` / 全 null | 根标签 svg | ✅ 未执行 |
| `evil-foreign.svg` | complete，120×60 | `""` / `null` / 全 null | `<a>` 无（hrefs=[]） | ✅ 未执行 |
| `evil-jslink.svg` | complete，120×60 | `""` / `null` / 全 null | `<a href>` 为 `null`（已移除）；点击后仍全 null | ✅ 未执行/已中和 |
| `evil-animate-href.svg` | complete，120×60 | `""` / `null` / 全 null | `<a href>` 恒 `#safe`；点击后仍全 null | ✅ 未改写/未执行 |

（`evil-jslink` / `evil-animate-href` 点击后页面变为 HTML 文档
`title` 为 blob URL 本身，是点击 `<a>` 的导航副作用；标记与
`data-pwned` 仍全 null。）

**对照（仪器有效性）**：绕过净化器，直接 `fetch` 原始响应 →
`URL.createObjectURL(rawBlob)` → 顶层导航 `evil-script.svg`，结果
`title="PWNED-script"`、`data-pwned="script"`、
`window.__MARK_script__=1`（其余标记 null）。证明标记仪器能检出
未净化 SVG 的执行，表中“全 null”不是假阴性。

### (c) 既有边界保留

- **raw SVG**（curl `--noproxy '*'`）：`grayscale.svg` / `evil-script.svg`
  均 `200`、`Content-Disposition: attachment`、
  `Content-Type: image/svg+xml`、`X-File-Type: image/svg+xml`，
  响应体与磁盘文件逐字节相同（sha256 前 16 位分别为
  `b6154f9385c35a4c`、`a894980f9bf0e119`）。
- **PNG**：`good.png` / `bad.png` 均 `200`、`Content-Type: image/png`、
  `X-File-Type: image/png`、无 `Content-Disposition`，字节原样
  （sha256 前 16 位分别为 `9ff616cae1d48c45`、`a5ab5336d6d5182c`）。
- **load/error 状态机**：`good.png` 预览 complete、natural
  40×30、`complete=true`；`bad.png` 预览 error、无 `<img>`，
  文本为 `Preview unavailable / Failed to decode image`，与修复前
  行为一致。

## 6. 清理与认证基线（后）

- 归档（本文件）已在删除沙盒根之前完成。
- 停 chrome 与 daemon 进程树，确认监听端口（daemon 与 CDP）已释放，
  删除 `<sandbox>`（含沙盒内配置、样本、日志、二进制、Go 缓存）。
- 清理后真实 auth 元数据与 §2 前值逐项对比：**无变化**——
  `auth.json` 长度 54、mtime `1794215493.0334637`、sha256
  `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8`；
  `auth.json.bak-20261109-171127` 长度 54、mtime `1794210223.185308`、
  sha256 `b0f1aad148d326855bffc5444e14f0dd8d67505e52116ac83b62904a6a026cc7`；
  `auth/` 仍不存在。（清理执行后复测确认。）

## 7. 缺陷与未执行项

- 缺陷：无（本轮差量复验范围内未发现滤镜属性丢失、净化绕过、
  原始 Blob 回退或 load/error 回归）。
- 未执行：`animate href` 的 SMIL 时序在净化后无 `<animate>` 残留
  可观察，以“href 恒 `#safe` + 标记全 null”判定；`foreignObject`
  已整体删除故无可点击目标，以 script 分支 + 全 null 判定。
  两者均如实标注，未以未验证项充数。

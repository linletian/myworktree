# PR #181 第 2 轮沙盒差量复验（独立 tester，issue #178）

> 范围：仅复验第二轮修复差量（SVG 在 `createObjectURL` 前经 DOMParser →
> allowlist/default-deny 净化 → XMLSerializer 产生新 `image/svg+xml` Blob；
> 解析失败 fail closed）。不评审、不改 tracked 文件、不操作真机。
> 本文件为沙盒删除前的归档；沙盒路径以 `<sandbox>` 占位，监听地址以
> `<daemon>` 占位（固定 loopback 端口），不含 token / 账户名 / 私网地址。

## 1. 沙盒登记

| 项 | 值 |
|---|---|
| 所有者 | 独立 tester（agent-15） |
| 沙盒根 | `<sandbox>`（`/tmp/issue178-pr181-r2-sandbox-<时间戳>`） |
| 二进制 | `<sandbox>/bin/mw`（`go build -o … ./cmd/mw`，当前工作区含未提交修复；`GOCACHE`/`TMPDIR`/`GOPATH`/`GOMODCACHE` 均在沙盒内） |
| 监听 | `<daemon>`（`--listen 127.0.0.1:<固定空闲端口>`，`--portal-port 0`，`--open=false`，`--worktrees-dir <sandbox>/worktrees`；cwd = `<sandbox>/worktrees`，`git init` 后 `__main__` 解析到该目录） |
| 配置根 | `<sandbox>/xdg-config` / `<sandbox>/xdg-cache`（`XDG_CONFIG_HOME`/`XDG_CACHE_HOME` 指向沙盒内；沙盒 daemon 仅初始化沙盒内 `<daemonID>.json`） |
| 日志 | `<sandbox>/logs/daemon.log`、`<sandbox>/logs/chrome.log`、`<sandbox>/logs/cdp-output2.json.txt` |
| 浏览器 | `/usr/bin/google-chrome` 159.0.8154.58 headless，`--no-proxy-server` 直连 loopback，远程调试固定端口（沙盒内 profile），并发 1；CDP 驱动（Node 24 内置 WebSocket） |
| 清理命令 | 停 chrome + 停 daemon 进程树 → 确认端口释放 → `rm -rf <sandbox>` |
| 禁令执行 | 未传 `--auth`/`--opencode-auth`，未读取/生成/轮换真实 token，`mw config get-auth` 未使用 |

## 2. 认证基线（前）

真实 `~/.config/myworktree` 下 auth 相关文件（仅元数据，未读取 token 值）：

- `auth.json`：mtime `2026-11-09T18:11:33.033464`，长度 54，sha256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8`
- `auth/`：不存在

（结束后复测结果见 §6。）

## 3. 自动测试（仓库根，独立复跑）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 25, pass 25, fail 0 |
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9, pass 9, fail 0 |
| `go test ./internal/ui -run '^(TestPreviewImageHandling\|TestPreviewAdaptiveRenderHandling\|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1` | 0 | ok 1.001s |
| `go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown\|TestHandleWorktreeFileContent.*)$' -count=1` | 0 | ok 0.053s |
| `go test ./internal/app ./internal/ui -count=1` | 0 | ok app 139.390s；ok ui 21.008s |

## 4. 样本（`<sandbox>/worktrees/`，`id=__main__`）

恶意向量均设置可观察标记：`window.__MARK_<name>__=1`、`document.title='PWNED-<name>'`、
根元素 `data-pwned='<name>'`。另有 `clean.svg`（形状+文本+`url(#grad)`）、
`malformed.svg`（`<rect …></svg>` 未闭合/错配）、PIL 生成有效 `good.png`（40×30）、
文本内容伪装的 `bad.png`。

## 5. 差量复验结果（CDP，`tab=formatted`；直导航取自预览 `<img>` 的实际 `src`）

每向量：等待 `#content[data-render-state=complete]`，从 DOM 读 `img.src`
（均为 `blob:<daemon>/<uuid>`），用该值顶层导航，再读 `document.title`、
`document.documentElement.getAttribute('data-pwned')`、7 个 `window.__MARK_*__`。

| 向量 | 预览 | 直导航后 title / data-pwned / 标记 | 结论 |
|---|---|---|---|
| `evil-script.svg`（`<script>`） | complete，`img` 120×60 | `""` / `null` / 全 null | ✅ 未执行 |
| `evil-onload.svg`（根 `onload`） | complete，`img` 120×60 | `""` / `null` / 全 null | ✅ 未执行 |
| `evil-smil.svg`（`<animate onbegin>`） | complete，`img` 120×60 | `""` / `null` / 全 null | ✅ 未执行 |
| `evil-foreign.svg`（`<foreignObject>` 内 `<script>` + `onclick`） | complete，`img` 120×60 | `""` / `null` / 全 null | ✅ 未执行 |
| `evil-jslink.svg`（`<a href="javascript:…">`） | complete，`img` 120×60 | `""` / `null` / 全 null；点击后仍全 null，`<a>` 的 `href` 已被移除（`null`） | ✅ 未执行/已中和 |
| `evil-animate-href.svg`（`<animate attributeName="href">`） | complete，`img` 120×60 | `""` / `null` / 全 null；点击前后 `<a href>` 恒为 `#safe` | ✅ 未改写/未执行 |
| `clean.svg` | complete，`img` 120×60 | `""` / `null` / 全 null（rootTag=svg） | ✅ 正常渲染 |
| `malformed.svg` | **error**，无 `<img>`；`Preview unavailable / Invalid SVG: parse error` | 未创建 object URL，无直导航 | ✅ fail closed，无原始 Blob 回退 |
| `good.png` | complete，`img` 40×30 | 直导航显示图片（40×30） | ✅ 解码回归通过 |
| `bad.png` | **error**，无 `<img>`；`Preview unavailable / Failed to decode image` | — | ✅ 解码失败回归通过 |

### 对照（仪器有效性）

绕过净化器：直接 `fetch` 原始响应 → `URL.createObjectURL(rawBlob)` → 顶层导航
`evil-script.svg`，结果 `title="PWNED-script"`、`data-pwned="script"`、
`window.__MARK_script__=1`。证明标记仪器能检出未净化 SVG 的执行，上述
“全 null”不是假阴性。

### raw 响应边界（curl，`--noproxy '*'`）

- `evil-script.svg` / `evil-onload.svg` / `clean.svg` / `malformed.svg`：
  `200`、`Content-Disposition: attachment`、`Content-Type: image/svg+xml`、
  `X-File-Type: image/svg+xml`；响应 sha256 与磁盘文件逐字节相同。
- `good.png` / `bad.png`：`200`、`Content-Type: image/png`、`X-File-Type: image/png`，
  无 `Content-Disposition`，字节原样。

### URL 回收（间接证据）

`clean.svg` complete 后记录 `img.src`，切 `#tab-diff` 后 `#content img` 数量为 0；
再用旧 `blob:` URL 顶层导航得到 `ERR_FILE_NOT_FOUND`（旧 URL 已 revoke）。
精确的 revoke 次数/晚到响应语义以 Node 集成测试为准，沙盒仅此间接证据。

## 6. 清理与认证基线（后）

- 停 chrome 与 daemon 进程树，确认监听端口已释放，删除 `<sandbox>`（含沙盒内
  配置、样本、日志、二进制、Go 缓存）。
- 结束后真实 `auth.json` / `auth/` 元数据与 §2 前值逐项对比：**无变化**
  （详见最终报告；清理完成后复测确认）。

## 7. 缺陷与未执行项

- 缺陷：无（本轮差量复验范围内未发现净化绕过、回退原始 Blob 或解码回归）。
- 未执行：`animate href` 的 SMIL 时序在净化后无 `<animate>` 残留可观察，
  以“href 恒 `#safe` + 标记全 null”判定；`foreign-click` 标记为 `<p onclick>`
  分支，`foreignObject` 已整体删除故无可点击目标，以 script 分支 + 全 null 判定。
  两者均已在表中如实标注，未以未验证项充数。

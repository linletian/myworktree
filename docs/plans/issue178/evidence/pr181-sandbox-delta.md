# PR #181 修复差量独立沙盒复验（tester）

- 范围：仅独立复验 builder 修复差量（意见 1：SVG 成功响应 `Content-Disposition: attachment`；意见 2：`showImagePreview` load 后才 complete、error 走错误状态并回收 URL、晚到事件守卫）。不修改 tracked 文件、不评审、不操作真机。
- 沙盒：所有者 tester（独立 tester 角色）；沙盒根 `<sandbox>`（`/tmp/issue178-pr181-sandbox-<时间戳>`）；二进制 `<sandbox>/bin/mw`（由当前工作区含未提交修复构建，`go build -o <sandbox>/bin/mw ./cmd/mw`，EXIT=0）；固定端口 `127.0.0.1:18765`；日志 `<sandbox>/logs/daemon.log`；cwd `<sandbox>/worktrees`（git init 后 `__main__` 根解析到该目录）；启动参数 `--listen 127.0.0.1:18765 --portal-port 0 --open=false --worktrees-dir <sandbox>/worktrees`，`XDG_CONFIG_HOME=<sandbox>/xdg-config`、`XDG_CACHE_HOME=<sandbox>/xdg-cache`、`GOCACHE=<sandbox>/gocache`、`TMPDIR=<sandbox>/tmp`。未传 `--auth`/`--opencode-auth`；全程只起 1 个沙盒 daemon、浏览器并发 1。
- 样本（Python PIL 在 `<sandbox>/worktrees` 生成并提交进沙盒仓库）：`valid.png`（32×24 RGB PNG，95 字节）、`invalid.png`（纯文本 `not a png`，9 字节，HTTP 200）、`malicious.svg`（143 字节，含 `<script>` 设置 `document.title="PWNED"` 与 `window.__svgScriptRan=true`）、`normal.svg`（89 字节）。

## 自动测试（仓库根，独立复跑）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `gofmt -l internal/app/app.go internal/app/app_test.go internal/ui/preview_image_test.go` | 0 | 无输出（无未格式化文件） |
| `go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown\|TestHandleWorktreeFileContent.*)$' -count=1` | 0 | `ok myworktree/internal/app 0.065s` |
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 19 / pass 19 / fail 0 |
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9 / pass 9 / fail 0 |
| `go test ./internal/ui -run '^(TestPreviewImageHandling\|TestPreviewAdaptiveRenderHandling\|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1` | 0 | 3 个测试全部 PASS |
| `go test ./internal/app ./internal/ui -count=1` | 0 | `ok myworktree/internal/app 138.353s`、`ok myworktree/internal/ui 21.360s` |

## 差量复验（google-chrome headless，CDP + curl 直连 loopback）

### (a) 直接导航恶意 SVG raw content URL
- curl（`--noproxy '*'`）：HTTP 200，`Content-Disposition: attachment`、`Content-Type: image/svg+xml`、`X-File-Type: image/svg+xml`、`Content-Length: 143`；响应体 143 字节与样本逐字节原样（`<script>document.title="PWNED";window.__svgScriptRan=true;</script>` 仍在字节中）。
- CDP（`Page.navigate` 到该 URL）：`Network.responseReceivedExtraInfo` 首条头摘录为 `content-disposition: attachment`、`content-type: image/svg+xml`、`x-file-type: image/svg+xml`、`content-length: 143`；事件序列含 `Page.downloadWillBegin` 与 `Page.downloadProgress`，页面未导航（`location.href` 仍为 `chrome://new-tab-page/`、`document.title` 未变），`window.__svgScriptRan` 为未定义。
- 结论：通过——直导航触发下载而非渲染，脚本未执行。

### (b) Formatted Preview 中 SVG 经 blob `<img>` 展示
- `malicious.svg`（`tab=formatted`）：`data-render-state=complete`、`<img>` 1 个、`src` scheme `blob`、`naturalWidth=300`、`naturalHeight=150`、`complete=true`、`document.title="malicious.svg - myworktree"`（未被改写）、`window.__svgScriptRan` 未定义。
- `normal.svg`：`data-render-state=complete`、`<img>` 1 个、`blob:`、`naturalWidth=300`、`naturalHeight=150`、`complete=true`。
- 结论：通过——SVG 仍以 blob `<img>` 展示且脚本不执行。

### (c) 无效 `.png`（HTTP 200）与有效 PNG 的 preview 状态
- `invalid.png`（curl 确认 HTTP 200、`image/png`、9 字节）：preview `data-render-state=error`、`<img>` 0 个（无 broken `<img>` 残留），错误卡片文本为 `Preview unavailable` / `Failed to decode image`。
- `valid.png`：preview `data-render-state=complete`、`<img>` 1 个、`naturalWidth=32`、`complete=true`。
- 结论：通过——解码失败走错误状态而非 complete；有效图片 load 后 complete。

### (d) CDP 抽查解码
- 有效 PNG：`naturalWidth=32`（与 PIL 生成的 32×24 一致）、`complete=true`，确认真实解码。
- 恶意/普通 SVG：`naturalWidth=300`、`naturalHeight=150`、`complete=true`，确认经 blob `<img>` 解码。
- 结论：通过。

## 认证基线（真实 `~/.config/myworktree`，仅元数据，不读 token 值）
- 前：仅 `auth.json`（mtime `2026-11-09 18:11:33 +0900`，长度 54，sha256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8`）；无 `auth/` 目录文件。
- 后：同上，见清理确认——前后一致，真实认证文件未被改动。

## 清理
- 停止自己启动的沙盒 daemon 进程树，确认 `127.0.0.1:18765` 已释放后删除整个沙盒根（配置根、样本、日志、二进制、沙盒内 Go 缓存与临时目录）。未触碰系统内其他任务的进程。

## 缺陷
- 未发现缺陷。未执行项：无（四项差量 a–d 与六条自动测试全部执行）。

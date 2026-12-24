# PR #181 评审返工证据（意见 1 与 2）

- 基线：PR #181（issue #178，`feature/issue178`，HEAD `3fea9ed`）
- 范围：仅修复仲裁裁定的意见 1、意见 2；意见 3（文档状态）由主线程处理，未改 `PLAN.md` / `TASKS.md`（工作区中这两文件的改动为会话开始前已存在的主线程改动）。
- 未改：`internal/ui/ui.go`、diff 端点、`isPathWithin` / `isSensitiveFile`、`previewMaxFileBytes`、认证/Portal、主页面、Worker；未用 `http.DetectContentType` 或内容嗅探替代扩展名白名单；无新增依赖；未 `git add/commit/push`；未启动浏览器/沙盒/真机。

## 意见 1：后端 SVG 直导航执行脚本

- `internal/app/app.go`（`handleWorktreeFileContent`）：仅在校验全部通过、即将 `w.Write(data)` 前，当 `fileType == "image/svg+xml"` 时设置 `Content-Disposition: attachment`。`image/svg+xml` Content-Type、`X-File-Type`、原始字节、NUL / UTF-8 校验与既有状态码行为不变；栅格图片与文本成功响应不受影响；错误路径不带该头。
- `internal/app/app_test.go`（`TestHandleWorktreeFileContentSVGStillValidatesText`）：在既有成功 SVG 用例补断言 `Content-Disposition: attachment`（原有 Content-Type / X-File-Type / 字节原样断言保留）；NUL 与非 UTF-8 负例断言不变。

## 意见 2：前端解码失败仍报 complete

- `internal/ui/static/preview.html`（`showImagePreview`）：
  - 先 `URL.createObjectURL(blob)` 并捕获 `imageURL`、置 `activeImageObjectURL`、设置 `data-render-state=loading`，再注册 `load` / `error` 监听，最后才设置 `img.src`；不再立即设置 `complete`。
  - `load` 回调：仅当 `activeImageObjectURL === imageURL`（仍是当前图片）时设置 `complete`。
  - `error` 回调：仅当仍是当前图片时调用 `showContentLoadError(new Error('Failed to decode image'))`，复用其 URL 回收、图片缓存清理与 `innerHTML=''` 清除 broken `<img>`。
  - 替换 / 切 tab / 卸载等既有回收路径不变；晚到事件因捕获 URL 与 `activeImageObjectURL` 不一致而被丢弃，不清除或覆盖新图片状态、不回收新 URL。
- `internal/ui/testdata/preview_image.test.mjs`：
  - 原“立即 complete”断言改为 load 前为 `loading`（且监听已注册）、load 后为 `complete`，替换后同样复位为 `loading`；栅格默认加载与 SVG formatted 集成测试改为触发 `load` 后断言 `complete`。
  - 新增解码失败测试（切片版与 HTTP 200 无效 `.png` 集成版）：错误状态、无 broken `<img>`、object URL 恰好回收一次、图片缓存被清、晚到 `load` 不复活。
  - 新增替换后晚到事件测试：被替换图片的 `load` / `error` 不改变新图片的 `loading` 状态、不回收新 URL；新图片自身 `load` 后才 `complete`。
  - 接线锚点同步更新为捕获 `imageURL` 的新写法；替换 / 切 tab / reload / `pagehide` 回收等既有测试继续通过。

## 自测（仓库根）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `gofmt -w internal/app/app.go internal/app/app_test.go` | 0 | — |
| `go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown\|TestHandleWorktreeFileContent.*)$' -count=1` | 0 | 10 个测试全部 PASS（含 `TestHandleWorktreeFileContentSVGStillValidatesText`、`TestHandleWorktreeFileContentServesRasterImagesVerbatim`） |
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 19 / pass 19 / fail 0 |
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9 / pass 9 / fail 0 |
| `go test ./internal/app ./internal/ui -count=1` | 0 | `ok myworktree/internal/app`（131.571s）、`ok myworktree/internal/ui`（21.052s） |

## 未修复 / 未验证

- 本轮未启动浏览器或沙盒，真实浏览器中 SVG `<img>` 隔离与图片解码行为仍以批次 3 沙盒证据为准；Node stub 仅证明调用接线与状态转移。
- 未发现需要修改允许范围之外代码的问题。

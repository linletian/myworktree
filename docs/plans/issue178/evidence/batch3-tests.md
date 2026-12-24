# Issue #178 批次 3a 证据：针对性自动测试（前端图片行为）

> 范围：仅编写并运行自动测试（Node + Go wrapper）。不含沙盒浏览器验证（后续 tester 负责，本文件先建并标注沙盒待执行）、不含评审、不改生产代码。
> 日期：2026-12-24。分支：`feature/issue178`。Node v24.19.0，Go 1.25.0。
> 本批新增文件：
> - `internal/ui/testdata/preview_image.test.mjs`（16 个测试）
> - `internal/ui/preview_image_test.go`（`TestPreviewImageHandling`，仿 `preview_adaptive_render_test.go` 调 `node --test`，Node 缺席时 skip）

## 方法与证据边界

- 纯/helper 与 `showImagePreview` / `showContentLoadError` 测试从真实
  `internal/ui/static/preview.html` 切片（`sliceBlock`，沿用
  `preview_adaptive_render.test.mjs` harness 模式），不复制实现逻辑。
- 集成测试在 `vm` 中执行真实 inline script，stub `document` / `fetch` /
  `URL` / `AbortController` / `Worker`。stub 只能证明调用与状态接线
  （请求 URL、blob/text 调用次数、URL 创建/回收序列、tab 类与
  `data-render-state`），**不能证明真实浏览器解码图片、SVG 经 `<img>`
  加载时脚本惰性、或真实 blob URL 行为**——这些须由沙盒浏览器证据确认，
  本批不写成浏览器级 PASS。

## 覆盖对照（PLAN §4.3）

1. **栅格扩展名分类**：`.png/.jpg/.jpeg/.gif/.webp/.bmp/.avif/.ico` 命中
   （含路径与大写）；`.svg`、非图片、目录点、双扩展名不命中；`null/undefined` 安全。
2. **初始加载**：栅格默认与 `?tab=diff` 均零 `/api/worktree/file/diff` 请求，
   `#tab-diff` 隐藏且非 active、`#tab-formatted` active；SVG 默认/默认 diff
   保留两个 tab 且先请求 diff；栅格点击 `#tab-diff` 被强制回 formatted。
3. **Formatted 图片渲染**：`X-File-Type: image/*` 时 `resp.blob()` 调用 1 次、
   `resp.text()` 0 次；渲染 `<img>` 且 `alt` 为文件名；SVG 走同一 blob+`<img>`
   分支，且恶意 SVG 字符串不出现在任何 `innerHTML` 赋值中。
4. **blob URL 生命周期**：首次渲染创建 1 个 URL；切 tab、切回（缓存命中）、
   再次 load、`pagehide`（两次）时回收序列恰为 `blob:fake-1,2,3` 各一次，
   无 double revoke；晚到/被取代（`activeLoadSeq` 过期）的响应创建 0 个 URL；
   `revokeActiveImageURL` 重复调用安全；`showContentLoadError` 回收活动 URL 并清缓存。
5. **文本/Markdown 回归**：`text/plain` 与 `text/markdown` 仍走 `resp.text()`
   与原 `showFormatted` 分支（源码渲染 / Worker Markdown），不创建 blob URL；
   413 走 `showContentLoadError` 的 `data-render-state=limit`（“Preview limited”）。

## 自测结果（仓库根，2026-12-24）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 16, pass 16, fail 0 |
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9, pass 9, fail 0 |
| `go test ./internal/ui -run '^(TestPreviewImageHandling\|TestPreviewAdaptiveRenderHandling\|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1` | 0 | 3 个测试全 PASS；嵌套 Node：image 16/16、adaptive 9/9 |
| `go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown\|TestHandleWorktreeFileContent.*)$' -count=1` | 0 | 10 个测试全 PASS（`TestDetectFileTypeSupportsKnownAndBlocksUnknown` + 9 个 `TestHandleWorktreeFileContent*`） |
| `go test ./internal/app ./internal/ui -count=1` | 0 | `ok myworktree/internal/app 140.389s`；`ok myworktree/internal/ui 25.248s` |

## 未发现缺陷

本批未发现生产代码缺陷；未修改 `internal/app/*`、`preview.html`、
`preview_adaptive_render.test.mjs`、`ui_test.go` 或计划文档；未做 git add/commit/push；
未启动浏览器/沙盒/真机。测试期间仅见一个既有 issue176 沙盒 `mw` 进程（非本任务启动），未触碰。

## 沙盒证据：待执行

沙盒浏览器矩阵（七种栅格格式真实样本、SVG 两 tab 与恶意脚本不执行、>2 MiB 错误、
刷新/切换无陈旧图等）由后续 tester 在独立沙盒执行并另行写入 `sandbox.md`；
本文件不包含任何沙盒 PASS 声明。

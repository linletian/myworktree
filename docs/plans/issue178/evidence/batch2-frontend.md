# Issue #178 批次 2 证据：前端图片预览与 tab 隐藏

## 范围

- 仅修改 `internal/ui/static/preview.html`（本批）与本证据文件。
- 未修改 `internal/app/*`、`internal/ui/ui.go`、Worker、主页面或 `/api/worktree/file/diff`；未改 `SOURCE_LIMITS` / `MARKDOWN_LIMITS`、`apiFetch` / `beginContentRequest` / `activeLoadSeq` 既有语义。
- 未新增测试文件、依赖、浏览器、沙盒或真机验证。

## 实现要点

- 新增纯 helper `isRasterImageFile()`：扩展名白名单 `.png/.jpg/.jpeg/.gif/.webp/.bmp/.avif/.ico`（大小写不敏感）；`.svg` 不属于栅格单 tab 模式。
- Init 在首次 `loadTab` 前判定栅格模式：隐藏 `#tab-diff`、激活 `#tab-formatted`、强制 `activeTab='formatted'`，`?tab=diff` 亦不请求 diff；`switchTab('diff')` 对栅格文件同样改派 formatted。
- Formatted 经既有 `apiFetch` 取 content；`X-File-Type` 以 `image/` 开头时走 `resp.blob()` + 独立 `cachedImageBlob`（不经 `showFormatted` 文本测量/限制/Markdown/源码路径），其余仍走 `resp.text()`。
- `showImagePreview()` 用 DOM API 创建 `<img>`，`alt = fileName`，`src = URL.createObjectURL(blob)`；样式仅 `max-width/max-height: 100%` 限制在 content 滚动区内。
- 集中回收 `revokeActiveImageURL()`（重复调用安全）：`loadTab` 开始、图片替换前、`showContentLoadError` 前、`pagehide` 时调用；渲染前保留 `activeLoadSeq` / `activeTab` 守卫，晚到/已取消响应不创建 object URL。
- 错误口径不变：413/415/403 仍走 `showContentLoadError`。

## 自测（仓库根，2026-12-24）

| 命令 | 退出码 | 关键输出 |
|---|---|---|
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9, pass 9, fail 0 |
| `go test ./internal/ui -run '^(TestPreviewAdaptiveRenderHandling\|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1` | 0 | `ok myworktree/internal/ui 0.399s` |
| `go test ./internal/ui -count=1` | 0 | `ok myworktree/internal/ui 23.720s` |

## 覆盖边界

- 以上为既有回归测试，证明无回归；**新图片行为尚未被自动测试覆盖，待批次 3 针对性验证**（`preview_image.test.mjs` + 沙盒浏览器矩阵）。
- 未启动浏览器/沙盒，未验证真实格式解码与恶意 SVG 在真实浏览器的执行隔离。

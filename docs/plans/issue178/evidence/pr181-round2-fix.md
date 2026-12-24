# PR #181 第2轮修复证据（issue #178，feature/issue178，HEAD 7c5f64f）

> 仲裁裁定：第二轮评审意见 VALID（合并阻断）——不可信 SVG 的 blob URL 可被直接
> 导航为同源活动文档执行脚本；raw endpoint 的 `Content-Disposition: attachment`
> 不随 Blob 传递。选定方案：生成 object URL 前净化 SVG。

## 修复内容

- `internal/ui/static/preview.html`（仅此文件 + 测试文件改动）
  - 新增可独立切片测试的纯函数 `sanitizeSvgText(text)`：`DOMParser`
    解析为 `image/svg+xml` → default-deny allowlist 净化 → `XMLSerializer`
    序列化。解析失败、根元素非 `<svg>`、DOMParser/XMLSerializer 缺席或净化
    异常时抛错（fail closed）。
  - 新增 `sanitizeSvgBlob(blob)`：`blob.text()` → `sanitizeSvgText` →
    新的 `image/svg+xml` Blob。无 `text()` 的 Blob 拒绝。
  - 净化覆盖：删除 `<script>` / `<foreignObject>` / `animate` /
    `animateMotion` / `animateTransform` / `set` / `discard` 及一切未在
    静态 SVG allowlist（形状、文本、渐变、滤镜等）内的元素；删除所有
    `on*` 属性（大小写与命名空间变体，经 `name` 与 `localName` 双检）；
    删除 SMIL 时序属性；`href` / `xlink:href`、presentation `url()`、
    `style` 属性与 `<style>` 元素只保留同文档 `#fragment` 与严格 MIME 的
    base64 栅格 `data:image/{png,jpeg,gif,webp,bmp,avif}`，阻断
    `javascript:`、外部/可导航 URL、`data:image/svg+xml`、`@import`、
    `expression()`、`behavior:`；移除注释/处理指令节点。
  - `loadTab` Formatted 图片分支：仅当 `ft === 'image/svg+xml'` 时在
    `resp.blob()` 之后、缓存与任何 `createObjectURL` 之前经
    `sanitizeSvgBlob`；栅格图片 Blob 原样通过。净化 Promise 完成后仍走
    现有 `loadSeq !== activeLoadSeq || activeTab !== 'formatted'` 守卫
    才调用 `showImagePreview`；净化拒绝进入现有 `catch` →
    `showContentLoadError`，原始 Blob 从不入 `cachedImageBlob`。
  - 未改：`app.go`（含 SVG `Content-Disposition: attachment`）、
    `showImagePreview` 的 load/error 状态机与 URL 回收、`revokeActiveImageURL`、
    栅格/文本/Markdown/源码路径、`SOURCE_LIMITS`/`MARKDOWN_LIMITS`、
    `apiFetch`/`beginContentRequest`/`activeLoadSeq` 语义。
- `internal/ui/testdata/preview_image.test.mjs`
  - 新增测试专用最小 XML `DOMParser`/`XMLSerializer` stub（不证明真实
    浏览器行为，见下）。
  - 净化纯函数测试：恶意 SVG（`<script>` 大小写、`onload`/`onbegin`、
    `foreignObject`、SMIL、`javascript:` 与 `https:` href、嵌套
    `data:image/svg+xml`、CSS `url()`）经净化后序列化结果不含这些向量
    且保留形状/文本；正常静态 SVG（含 `url(#grad)`、栅格 data URL、
    `&amp;` 文本）保留且可重解析；畸形/非 `<svg>`/空输入抛错；
    `sanitizeSvgBlob` 返回新 Blob 并对坏输入拒绝。
  - 集成测试：SVG 分支断言 `createObjectURL` 收到的是净化后的新 Blob
    （非原始 Blob，内容已去脚本）；解析失败的 SVG 走错误路径且不创建
    object URL；栅格图片断言原 Blob 原样进入 URL；晚到响应在净化后仍
    不创建 URL；上一轮 load/error 与回收测试继续通过。

## 自测（仓库根，全部退出码 0）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 25, pass 25, fail 0 |
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9, pass 9, fail 0 |
| `go test ./internal/ui -run '^(TestPreviewImageHandling\|TestPreviewAdaptiveRenderHandling\|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1` | 0 | ok myworktree/internal/ui 1.037s |
| `go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown\|TestHandleWorktreeFileContent.*)$' -count=1` | 0 | ok myworktree/internal/app 0.046s |
| `go test ./internal/app ./internal/ui -count=1` | 0 | ok myworktree/internal/app 128.028s；ok myworktree/internal/ui 21.069s |

（`go test ./internal/app ./internal/ui` 耗时较长，初次 60s 后转后台作业，
最终完成且退出码 0。未做 `git add/commit/push`，未启动浏览器/沙盒/真机，
未新增依赖。）

## 证据边界（诚实标注）

Node stub 的 `DOMParser`/`XMLSerializer` 只证明净化接线与序列化结果，
**不证明真实浏览器在直导航 blob URL 时脚本不执行**——那是 tester 沙盒
差量复验的职责。同样，Node stub 不证明浏览器解码；栅格格式真实解码与
净化后 SVG 在真实浏览器的渲染/脚本不执行行为仍待沙盒验证。

## 未修复 / 已发现问题

- 无已知未修复问题。实现中刻意取舍（记录备查，非阻塞）：`href` 统一
  只允许 `#fragment` 与栅格 data URL（`<a>` 的外链也被移除）；非 base64
  形式（百分号编码）的栅格 data URL 被移除；未在 allowlist 的 SVG
  元素（如 `<metadata>`、`<font-face*>`）被删除，静态视觉结构不受影响。

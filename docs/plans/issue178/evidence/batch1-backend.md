# Issue #178 批次 1：后端图片类型分支 — 证据

> 基线：`25fcc535c526abd3262b4d94c316504989bfa67c`（分支 `feature/issue178`）
> 范围：仅后端 `detectFileType` / `handleWorktreeFileContent` 图片分支及直接相关测试。
> 未做：前端、沙盒、真机、评审。未 `git add/commit/push`。

## 变更

- `internal/app/app.go`
  - `detectFileType`：新增 `.png→image/png`、`.jpg/.jpeg→image/jpeg`、`.gif→image/gif`、
    `.webp→image/webp`、`.bmp→image/bmp`、`.avif→image/avif`、
    `.ico→image/vnd.microsoft.icon`；`.svg` 由 `text/x-code` 改为 `image/svg+xml`。
    保留大小写不敏感（`strings.ToLower(filepath.Ext(...))`）与未知扩展名返回 `""`。
    ICO MIME 决定：`image/vnd.microsoft.icon`（主线程于批次 1 派工前确认，2026-12-23；
    issue #178 未指定 ICO 的具体 MIME，IANA 注册类型，不返回别名）。
  - `handleWorktreeFileContent`：`fileType` 为 `image/*` 时 `Content-Type` 设为对应
    `image/*` 类型，其余类型维持原有 `text/plain; charset=utf-8`；仅当
    `image/* && != image/svg+xml`（栅格图片）时跳过 NUL 字节与 UTF-8 校验，
    SVG 与所有文本仍执行两项校验；未知类型 415、越界/敏感 403、超 2 MiB 413
    的顺序与行为不变；成功时原始字节原样返回。未使用 `http.DetectContentType`。
- `internal/app/app_test.go`
  - 旧 `photo.png` 负例转为正例；未知扩展名负例保留/新增 `archive.tar.gz`、无扩展名、
    `unknown.xyz`；`TestHandleWorktreeFileContentBlocksUnsupportedTypes` 改用 `archive.tar.gz`。
  - 新增：全部新扩展名映射与大小写、SVG 改型；栅格图片（含 NUL + 非 UTF-8）返回 200、
    `Content-Type`/`X-File-Type` 正确、字节原样；SVG 非 UTF-8/NUL 仍 415；
    图片 >2 MiB 为 413；`secret.png` 仍 403。

## 自测（仓库根）

```sh
gofmt -w internal/app/app.go internal/app/app_test.go
# 退出码：0
```

```sh
go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown|TestHandleWorktreeFileContent.*)$' -count=1
# 退出码：0
# 关键输出（-v）：
#   TestHandleWorktreeFileContentReportsExactSize            PASS
#   TestDetectFileTypeSupportsKnownAndBlocksUnknown          PASS
#   TestHandleWorktreeFileContentBlocksUnsupportedTypes      PASS
#   TestHandleWorktreeFileContentBlocksBinaryAndNonUTF8      PASS
#   TestHandleWorktreeFileContentAllowsLongLineForFrontendFallback PASS
#   TestHandleWorktreeFileContentReportsOversizeWithSizeHeader PASS
#   TestHandleWorktreeFileContentServesRasterImagesVerbatim  PASS
#   TestHandleWorktreeFileContentSVGStillValidatesText       PASS
#   TestHandleWorktreeFileContentImageOversizeIs413          PASS
#   TestHandleWorktreeFileContentSensitiveImageIsForbidden   PASS
#   ok  myworktree/internal/app  0.055s
```

```sh
go test ./internal/app -count=1
# 退出码：0
# 关键输出：
#   ok  myworktree/internal/app  205.291s
```

## 未验证 / 边界

- 仅证明 Go handler 行为（`httptest`），不证明浏览器解码图片；前端、沙盒为后续批次。
- 本批未改 `preview.html`、`internal/ui`、diff 端点、守卫函数、`previewMaxFileBytes`、
  路由或认证代码。证据中不含任何 token 或敏感信息。

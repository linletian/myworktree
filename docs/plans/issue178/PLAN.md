# Issue #178 开发计划：图片文件预览

> 日期：2026-12-23  
> 需求来源：GitHub issue #178（OPEN，`enhancement`）  
> 批准基线：`25fcc535c526abd3262b4d94c316504989bfa67c`（分支 `feature/issue178`）  
> 配套清单：[TASKS.md](TASKS.md)  
> 当前状态：**已完成开发、独立测试与沙盒浏览器验证，双评审（含仲裁与差量复审）全部通过；真机验证已由用户确认通过（图片预览、动图、alpha 通道与方格背景均正常）。**  
> 行号口径：下文所有 `文件:行号` 均指上述基线；实现后须重新核对，不得沿用失效行号冒充证据。

## 1. 目标与完成定义

为 `/preview` 增加 issue #178 指定的图片预览：

1. `.png`、`.jpg` / `.jpeg`、`.gif`、`.webp`、`.bmp`、`.avif`、`.ico` 打开时只保留并激活 Formatted Preview，直接显示图片；即使 `?tab=diff` 也不请求 diff。
2. `.svg` 保留 Diff Preview 及既有文本 diff；Formatted Preview 改用安全的 `<img src="blob:…">` 显示，不再显示 XML 源码高亮。
3. 后端按扩展名白名单返回图片原始字节和对应 `image/*` 类型；仅栅格图片跳过 NUL / UTF-8 文本校验，SVG 仍受两项校验。
4. 保留现有认证 fetch、超时/取消、2 MiB 传输上限、路径与敏感文件守卫、文本/Markdown/源码自适应渲染。
5. blob URL 在替换、切 tab、重新加载及页面卸载路径可回收；自动测试与独立沙盒证据齐全后，才进入评审。真机只作为“开发与评审全部通过后通知用户”的收尾项。

## 2. 已确认事实（不是候选方案）

| 接缝 | 基线事实 | 依据 |
|---|---|---|
| 路由与静态页 | `/preview` 使用嵌入的 `preview.html`，响应 `no-store`；本需求不需要新增路由 | `internal/ui/ui.go:14-15,57-70` |
| tab DOM | 当前只有 `#tab-diff`（初始 active）和 `#tab-formatted` | `internal/ui/static/preview.html:247-250` |
| 初始 `?tab=` | `activeTab = params.get('tab') || 'diff'`；init 仅在值恰为 `formatted` 时切换 active 类，随后直接 `loadTab(activeTab)`。因此栅格图若要保证 `?tab=diff` 也不发 diff，必须在首次 `loadTab` 前改派 | `internal/ui/static/preview.html:263-274,1271-1277` |
| Diff 请求 | `loadTab('diff')` 请求 `/api/worktree/file/diff`；Formatted 请求 `/api/worktree/file/content` | `internal/ui/static/preview.html:535-579` |
| content 读取 | 当前成功响应统一 `resp.text()`，再缓存字符串并调用 `showFormatted` | `internal/ui/static/preview.html:579-605` |
| fetch / 取消 | `apiFetch` 固定 `credentials:'include'`、15 秒 abort；`beginContentRequest` 取消上一个 content/diff 请求；`activeLoadSeq` 丢弃过期渲染 | `internal/ui/static/preview.html:283-286,341-364,535-542,557-605` |
| Formatted 分支 | Markdown 走 Worker，其余文本走源码渲染；`showFormatted` 开头会做字符串空值/`trim()`，图片 Blob 必须在此之前分流或走独立函数 | `internal/ui/static/preview.html:1224-1265` |
| `.svg` 现状 | 后端 `.svg` 在 `text/x-code` 白名单；前端语言表把 `.svg` 映射为 `xml`，所以 Formatted 当前是源码高亮 | `internal/app/app.go:6604-6611`; `internal/ui/static/preview.html:368-389,1259-1264` |
| 自适应限制 | `SOURCE_LIMITS` 为 128 KiB 等，`MARKDOWN_LIMITS` 为 1 MiB 等；它们不同于传输上限，图片不得先转成文本再套这些限制 | `internal/ui/static/preview.html:289-316,445-490,1250-1264` |
| 错误口径 | content 请求把 HTTP status、`X-File-Type`、`X-File-Size` 放入 error；413 由 `showContentLoadError` 显示 `Preview limited` / `data-render-state=limit` | `internal/ui/static/preview.html:579-587,1105-1150` |
| blob URL 现状 | `preview.html` 乃至 `internal/ui/static` 均无 `URL.createObjectURL` / `URL.revokeObjectURL`；`loadTab`、init 也没有卸载回收监听。**现有回收位置：不存在** | `internal/ui/static/preview.html:535-607,1267-1277`（全文符号检索零命中） |
| `detectFileType` 调用面 | 生产代码唯一定义在 6599，唯一调用点是 content handler 的 2234；其他命中只有 Go 测试和历史计划文档，故“仅被 content handler 使用”在基线生产代码中成立 | `internal/app/app.go:2234,6595-6625`; `internal/app/app_test.go:1256-1275` |
| content 守卫顺序 | GET/参数检查 → resolve worktree → `isPathWithin` → `isSensitiveFile` → stat → 类型/大小 → read → NUL → UTF-8 → write | `internal/app/app.go:2201-2267` |
| 守卫实现 | `isPathWithin` 与 `isSensitiveFile` 是独立既有函数；本需求不修改其语义 | `internal/app/app.go:6549-6593` |
| Content-Type 现状 | handler 在类型判断前固定设置 `text/plain; charset=utf-8`，`X-File-Type` 另设；图片需要按类型覆盖 Content-Type | `internal/app/app.go:2234-2241,2266` |
| 2 MiB 上限 | `previewMaxFileBytes = 2 << 20`（2,097,152 字节），只在 content handler 做 `info.Size() >` 拒绝；测试也引用该常量。前端没有同名变量，只有说明注释 | `internal/app/app.go:2247-2249,2269`; `internal/app/app_test.go:1343-1356`; `internal/ui/static/preview.html:289-292` |
| 旧 PNG 测试会反转 | 当前测试明确要求 `photo.png → ""` 及 PNG 返回 415；后端实现时必须同批更新这些被新需求替换的断言，并保留未知扩展名负例 | `internal/app/app_test.go:1256-1275,1294-1307` |
| 既有 content 测试 | 已有精确大小、未知类型、文本 NUL/非 UTF-8、长行、超限测试及 `httptest` helper，可窄扩展 | `internal/app/app_test.go:1233-1357` |
| Node harness | `preview_adaptive_render.test.mjs` 从真实 `preview.html` 抽 inline script，按函数切片并用 `new Function` / `vm` 执行，不断言复制实现；直接命令见文件头 | `internal/ui/testdata/preview_adaptive_render.test.mjs:11-67` |
| Go wrapper | `TestPreviewAdaptiveRenderHandling` 调 `node --test testdata/preview_adaptive_render.test.mjs`，Node 缺席会 skip；CI 另外直接跑全部 `.mjs`，避免“skip 也算绿” | `internal/ui/preview_adaptive_render_test.go:8-23`; `.github/workflows/go-ci.yml:35-42,57-63` |
| served-page 测试 | `TestPreviewUsesMarkdownWorkerAndLazyHighlight` 对真实 `/preview` 和 Worker 资产做锚点/缓存检查 | `internal/ui/ui_test.go:3798-3870` |

## 3. 范围与非目标

### 3.1 允许的功能范围

- 后端只改 `detectFileType` 与 `handleWorktreeFileContent` 的图片类型/校验分支，以及直接相关 Go 测试。
- 前端只改 `preview.html` 的图片识别、初始 tab 分派、blob 获取/渲染、必要样式与 URL 生命周期，以及直接相关测试。
- 测试、独立沙盒和脱敏证据按批次执行；不增加第三方依赖。

### 3.2 明确不做

- 不改 `/api/worktree/file/diff`、`openFilePreview` 或 staged 语义；不做 before/after 图片 diff。
- 不做编辑、缩放/平移、缩略图、缓存服务、视频/音频/PDF/字体、无扩展名嗅探或 SVG 源码子 tab。
- 不把 SVG 文本注入 `innerHTML`，不新增 SVG 脚本执行路径。
- 不改 `SOURCE_LIMITS` / `MARKDOWN_LIMITS`、Worker、自适应循环、`apiFetch` / `beginContentRequest` / `activeLoadSeq` 的既有语义。
- 不改 `isPathWithin` / `isSensitiveFile`、2 MiB 常量、认证、Portal 或静态资源路由。
- 不新增通用渲染框架、诊断系统、npm/Go 依赖；不修改冻结的 `docs/IPADOS-UI-COMPATIBILITY.md` 机制。
- 不夹带无关 bug、样式清理、重构、历史文档改写或真机操作。

## 4. 候选实现设计（待开发与评审核定）

### 4.1 后端批次

1. **扩展名映射**：沿用 `strings.ToLower(filepath.Ext(path))` 白名单（现状依据 `internal/app/app.go:6599-6601`），增加：

   | 扩展名 | `X-File-Type` / 图片 Content-Type | 状态 |
   |---|---|---|
   | `.png` | `image/png` | issue 明确 |
   | `.jpg`, `.jpeg` | `image/jpeg` | issue 明确 |
   | `.gif` | `image/gif` | issue 明确 |
   | `.webp` | `image/webp` | issue 明确 |
   | `.bmp` | `image/bmp` | issue 明确 |
   | `.avif` | `image/avif` | issue 明确 |
   | `.ico` | **候选 `image/vnd.microsoft.icon`** | **待核实/主线程决策**：issue 未指定 ICO 的具体 MIME；不得同时返回两个别名 |
   | `.svg` | `image/svg+xml` | issue 明确；从 `text/x-code` 分支移出 |

   同步把 `detectFileType` 的“supported text file”注释改为涵盖图片，但保留“未知类型硬阻断、不做内容猜测”的契约（`internal/app/app.go:6595-6598`）。

2. **响应与校验**：在现有 `fileType` 已确定的位置按 `image/*` 设置 Content-Type（接缝 `internal/app/app.go:2234-2241`）。保持 stat 后、read 前的 2 MiB 拒绝不变（`internal/app/app.go:2247-2255`）。
3. **栅格与 SVG 分流**：仅 `image/* && fileType != 'image/svg+xml'` 跳过 NUL 和 UTF-8 检查；SVG 与所有文本仍执行 `internal/app/app.go:2256-2265` 两项检查。所有成功分支最终由原 `w.Write(data)` 返回未改写字节（`internal/app/app.go:2266`）。
4. **不提前放宽**：`fileType == ''` 的 415、超界/敏感路径 403、超限 413 的顺序不变；未知图片扩展名仍不支持。不得用 `http.DetectContentType` 替代白名单。
5. **原子测试调整**：`photo.png` 旧负例必须与生产改动同批转为正例，并另留 `archive.tar.gz` / 无扩展名等未知类型负例；否则 `internal/app` 会出现可预期红灯，不能分批宣称通过。

### 4.2 前端批次

1. **两种“图片”判定不可混用**：
   - 启动时同步使用扩展名 helper 识别“栅格图片单 tab 模式”。这是首次请求前隐藏 Diff、强制 `activeTab='formatted'`、覆盖 `?tab=diff` 的唯一可靠时机；依据是 init 目前直接装载原始参数（`internal/ui/static/preview.html:263-274,1271-1277`）。
   - 成功响应的 `X-File-Type` 以 `image/` 开头时进入图片 renderer，栅格与 SVG 共用。后端该头来自 `detectFileType`（`internal/app/app.go:2234-2240`）。
   - SVG 不属于“栅格单 tab 模式”：默认 diff、`?tab=diff`、普通 tab 集合保持不变；只有 Formatted 的 renderer 改变。
2. **初始化顺序**：解析参数 → 判定栅格模式 → 若是则隐藏 `#tab-diff`、激活 `#tab-formatted` 并强制 formatted → `renderHeader()` → 唯一一次 `loadTab(activeTab)`。不得先装载 diff 再等响应头纠正。
3. **Blob 获取**：沿用现有 content URL 与 `apiFetch`（`internal/ui/static/preview.html:577-590`），成功且 `X-File-Type` 为 `image/*` 时调用 `resp.blob()`，否则保留 `resp.text()`。不得新增裸 `fetch`、data URL 或 SVG 字符串内联。
4. **缓存候选**：新增独立 `cachedImageBlob`，避免把 Blob 塞进现有文本缓存后触发 `showFormatted` 的 `trim()`（`internal/ui/static/preview.html:568-605,1224-1231`）。缓存命中时，图片走 `showImagePreview`，文本仍走 `showFormatted`；`activeLoadSeq` 和 `activeTab` 检查必须先于任何新 object URL 创建。
5. **图片 renderer**：先释放旧 URL，再以 DOM API 创建 `<img>`，设置 `alt = fileName`，`src = URL.createObjectURL(blob)`，替换 `#content` 并设置完成状态。图片分支在文本测量/限制/Markdown/源码渲染之前返回，不改变 `showFormatted` 文本路径（`internal/ui/static/preview.html:1224-1265`）。样式只做限制在 content 滚动区内的 `max-width/max-height` 等最小适配，不引入缩放交互。
6. **集中回收**：候选增加单一 `revokeActiveImageURL()`，记录当前 URL，重复调用安全。调用点至少包括：每次 `loadTab` 开始（覆盖切 tab/再次加载，`internal/ui/static/preview.html:535-542`）、新图片替换前、content error 前，以及 `pagehide`（刷新/卸载）。若实现另设 reload 入口，也必须走同一清理。当前无既有回收函数或 unload listener，不能声称“复用现有回收”。
7. **取消语义**：`beginContentRequest` 仍负责 abort，`activeLoadSeq` 仍负责 late response 防旧渲染；晚到的 Blob 不得创建 URL。Blob URL 回收与 AbortController 是两套责任，不能互相替代（现有分工见 `internal/ui/static/preview.html:341-364,535-542`）。
8. **错误**：413/415/403 继续走 `showContentLoadError` 并保留 status、fileSize（`internal/ui/static/preview.html:579-587,1105-1150`）；超限图片不得部分显示或降采样。栅格单 tab 下若调整“Use Diff Preview”提示，只能条件化图片文案，文本错误口径不变；此项为候选润色，不是独立验收目标。

### 4.3 测试设计

| 层 | 必测行为 | 证据边界 |
|---|---|---|
| Go 类型表 | 所有新扩展名、大小写、jpg/jpeg、SVG 改型、未知扩展名仍空 | 直接执行真实 `detectFileType` |
| Go handler | 各图片 Content-Type/X-File-Type/原字节；含 NUL + 非 UTF-8 的 PNG 为 200；SVG 非 UTF-8 与 NUL 仍 415；文本两项旧测试不回归；图片 >2 MiB 为 413；越界/`secret.png` 仍 403 | `httptest` 证明 handler，不证明浏览器解码 |
| Node 纯/helper + 集成 harness | 栅格扩展名分类、SVG 例外；默认与 `?tab=diff` 均零 diff fetch；formatted active；`resp.blob()` 被用且 `resp.text()` 不用于图片；img/alt；文本/Markdown仍走旧分支 | 必须从真实 `preview.html` 切片或执行真实 inline script，不能复制预期逻辑 |
| Node 生命周期 | 新 URL 创建一次；替换、SVG 切走/切回、再次 load、`pagehide` 时 revoke；重复清理不 double revoke；late/aborted response 不创建 URL；413 走 limit | stub URL/Blob 只证明调用与状态接线，不证明浏览器安全隔离 |
| Node SVG 结构安全 | 恶意 SVG 字符串不进入 `innerHTML`，只作为 Blob 交给 `<img>` | **不能据此声称真实浏览器脚本一定不执行** |
| 独立沙盒浏览器 | 七种栅格格式、八个扩展名的真实有效样本直接显示、单 tab、无 diff 请求；SVG 两 tab、文本 diff、图片 formatted、恶意脚本标记不执行；文本回归；>2 MiB 错误；刷新/切换无陈旧图 | 一个沙盒 daemon、浏览器并发 1；失败项如实 Not verified |
| 真机 | 仅用户后续明确的设备/浏览器收尾复核 | 当前禁止；开发与评审全部通过后通知用户，不自动执行 |

## 5. 批次、写入边界与门禁

所有批次串行；builder 与 tester 不并发改同一工作区。tester 的局部 PASS 只代表该命令，不代表 issue 整体通过。证据统一写入 `docs/plans/issue178/evidence/`（执行时另建），只保留脱敏 Markdown/必要图像；临时 fixture、profile、二进制、token、构建缓存不进 Git。

### 批次 1：后端 `image/*` 分支

- **负责**：builder 实现；tester 独立复跑。
- **允许写入**：`internal/app/app.go`、`internal/app/app_test.go`、`docs/plans/issue178/evidence/batch1-backend.md`。
- **交付**：§4.1 全部后端行为及必要旧断言更新；ICO MIME 若仍未决，停止该映射并回报，不自行返回多个类型。
- **验收命令**（仓库根）：

  ```sh
  gofmt -w internal/app/app.go internal/app/app_test.go
  go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown|TestHandleWorktreeFileContent.*)$' -count=1
  go test ./internal/app -count=1
  ```

- **完成门**：直接相关测试和 app 包均绿；路径/敏感文件/2 MiB 行为有证据；diff 未越界。仅后端完成，不宣称前端或 issue 完成。
- **停止条件**：需要改 diff handler、守卫函数、上限常量、路由或认证；旧测试出现非预期回归；ICO 决策未闭合且影响实现。

### 批次 2：前端图片预览与 tab 隐藏

- **负责**：builder 实现；tester 跑既有回归。
- **依赖**：批次 1 完成门。
- **允许写入**：`internal/ui/static/preview.html`、`docs/plans/issue178/evidence/batch2-frontend.md`。
- **交付**：§4.2；本批不借“测试在批次 3”跳过自测，但也不把既有测试当作新图片行为已覆盖。
- **验收命令**：

  ```sh
  node --test internal/ui/testdata/preview_adaptive_render.test.mjs
  go test ./internal/ui -run '^(TestPreviewAdaptiveRenderHandling|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1
  go test ./internal/ui -count=1
  ```

- **完成门**：既有 UI 测试无回归；实际 diff 中 `apiFetch`、取消、限制常量、Worker 与 diff API 路径未被改写。新图片行为仍标“待批次 3 针对性验证”。
- **停止条件**：必须新增依赖、修改 `ui.go`/Worker/主页面/diff 端点或冻结 iPadOS 机制；无法在创建 URL 前维持 seq 守卫；无法覆盖卸载回收。

### 批次 3：针对性测试与独立沙盒

- **负责**：tester 主写/运行；builder 仅对明确返工项改对应批文件；reviewer 在测试与沙盒完成后才介入。
- **依赖**：批次 2 完成门。
- **允许写入**：
  - `internal/ui/testdata/preview_image.test.mjs`（新）；
  - `internal/ui/preview_image_test.go`（新 Go wrapper，仿 `preview_adaptive_render_test.go:13-22`）；
  - `internal/app/app_test.go`（只补批次 1 尚缺的直接后端覆盖）；
  - `internal/ui/testdata/preview_adaptive_render.test.mjs` / `internal/ui/ui_test.go`（仅在真实锚点漂移或必须保住旧契约时窄改）；
  - `docs/plans/issue178/evidence/batch3-tests.md`、`sandbox.md` 及脱敏证据。
- **自动验收命令**：

  ```sh
  node --test internal/ui/testdata/preview_image.test.mjs
  node --test internal/ui/testdata/preview_adaptive_render.test.mjs
  go test ./internal/ui -run '^(TestPreviewImageHandling|TestPreviewAdaptiveRenderHandling|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1
  go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown|TestHandleWorktreeFileContent.*)$' -count=1
  go test ./internal/app ./internal/ui -count=1
  ```

  新 wrapper 必须输出 Node 结果，Node 缺失 skip 不能作为直接 JS 已通过的证据；CI 的真实口径另见 `.github/workflows/go-ci.yml:57-63`。全仓 `go test ./...` / 全部 Node suite 仅在主线程交付门禁明确要求时追加，不默认扩大负载。

- **沙盒启动模板**（路径/端口先登记，不能在主工作区执行）：

  ```sh
  go build -o <sandbox>/bin/mw ./cmd/mw
  XDG_CONFIG_HOME=<sandbox>/xdg-config XDG_CACHE_HOME=<sandbox>/xdg-cache \
    <sandbox>/bin/mw start --listen 127.0.0.1:<fixed-free-port> \
    --portal-port 0 --open=false --worktrees-dir <sandbox>/worktrees
  ```

  CLI flags 的定义依据 `internal/cli/cli.go:174-207`；main worktree URL id 为 `__main__`，依据 `internal/framework/manager.go:23-27`。启动前必须确认独立 worktree/配置根/端口有效；不传 `--auth`，不读取真实 token。

- **沙盒完成门**：§4.3 浏览器矩阵逐项有请求与页面证据；真实格式样本不能只是把 PNG 改扩展名。AVIF/ICO 等有效样本的可重复来源与编码工具**待核实**，无法取得的项目标 Not verified，不能由 Node stub 补写成 PASS。
- **认证与资源**：同时仅 1 个沙盒 daemon；前后只记录真实 legacy `auth.json` 与 `auth/` 的文件名、mtime、长度、哈希，不读取值。结束停自有进程树、释放端口、注销自有 worktree，清理自有配置根/假 token/profile/二进制/Go 缓存；生产和其他任务资源不动。
- **停止条件**：隔离配置根或固定端口无法保证；需要第二个 daemon/并发浏览器；样本无效；安全行为无法取证；出现越界修改需求。沙盒不可用则只交“自动测试完成、浏览器未验证”。

## 6. 总停止条件与收口顺序

1. 任一要求超出上述允许文件，或需要内容嗅探、新依赖、认证/Portal/diff/iPadOS 改动，立即停下并登记，不顺手做。
2. 同一失败先归因，不无条件重跑；环境拥塞时停止加负载。局部测试绿不能外推为浏览器、全 issue 或真机绿。
3. 批次 3 完成后，主线程核对实际 diff、证据与隐私，再启动双评审；评审返工只回对应批次。
4. 开发与评审全部通过后，**通知用户可真机收尾**；未收到用户后续安排，不操作真机。真机不可用/未要求时只能标 Not verified。
5. 未经用户明确要求，不 `git add/commit/push`；若后续批准提交，产品实现与直接测试保持原子，证据/临时文件不夹带，并按仓库隐私规则扫描 staged diff。

## 7. 当前开放项（不得当作已决定事实）

- **ICO MIME**：已关闭。主线程于批次 1 派工前确认 `image/vnd.microsoft.icon`（IANA 注册类型，issue 未指定别名，不返回别名）；见 `evidence/batch1-backend.md`。
- **有效图片样本来源**：尤其 AVIF、WebP、ICO 的可重复生成/校验工具待 tester 核实；无真实样本则不宣称浏览器格式验收通过。
- **真实 SVG 安全证据**：Node 只能验证不内联和 URL 生命周期；恶意 SVG 脚本不执行须由沙盒真实浏览器观察，不能用静态断言替代。
- **沙盒资源登记**：实际 worktree、二进制、端口、日志、配置根与清理命令在执行时填写；本计划阶段均未创建。

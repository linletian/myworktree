# Issue #178 工程任务清单

> 配套计划：[PLAN.md](PLAN.md)  
> 基线：`25fcc535c526abd3262b4d94c316504989bfa67c`  
> 状态：**全部完成（T01–T10）。开发、独立测试、沙盒浏览器验证、双评审（含仲裁与差量复审）均已通过；真机验证已由用户确认通过（图片预览、动图、alpha 通道与方格背景均正常）。**  
> 角色：`builder` 只实现授权产品/直接测试改动；`tester` 写针对性测试、运行验证并留证据；`reviewer` 核对实际 diff 与证据。主线程负责派发、验收、返工和状态登记。

## 0. 执行规则

- 任务按依赖串行，不允许多个 agent 并发修改同一工作区或文件；派发时附 PLAN、本清单、最新 commit、允许文件和禁止事项。
- 每次交接必须列：实际文件、命令与退出码、局部结果、未验证项、证据路径、隐私检查、进程/端口/缓存清理。子任务报告本身不是通过证据。
- 局部通过不能写成整体通过；Node stub 不能替代真实浏览器，单格式不能外推全格式，桌面沙盒不能外推真机。
- 不启动生产替代服务，不碰真实认证 token，不传 `--auth`，不新增依赖，不改 diff API、认证/Portal、主页面入口或冻结 iPadOS 机制。
- 同一失败先归因，不无条件重跑；测试需要产品返工时退回对应 builder 任务，不由 tester 顺手修产品。
- 未经用户明确要求，不 `git add/commit/push`；本轮不启动评审，以下 reviewer 任务仅供后续执行。

## 1. 看板

| ID | 批次 | 任务 | 角色 | 依赖 | 状态 |
|---|---|---|---|---|---|
| T01 | 1 | 后端图片映射与 handler 分支 | builder | ICO MIME 决策 | 已完成 |
| T02 | 1 | 后端针对性测试与 app 回归 | tester | T01 | 已完成 |
| T03 | 2 | 前端启动分派与 Blob content 分支 | builder | T02 | 已完成 |
| T04 | 2 | 图片 renderer 与 blob URL 生命周期 | builder | T03 | 已完成 |
| T05 | 2 | 前端既有回归与实现接缝核对 | tester | T04 | 已完成 |
| T06 | 3 | 新增图片 Node harness / Go wrapper，补齐 Go 覆盖 | tester | T05 | 已完成 |
| T07 | 3 | 自动验收集合与证据复核 | tester | T06 | 已完成 |
| T08 | 3 | 独立沙盒浏览器矩阵与资源清理 | tester | T07 | 已完成 |
| T09 | 评审 | 冻结 diff 双评审与返工收口 | reviewer | T07、T08 | 已完成 |
| T10 | 收尾 | 隐私/证据/状态登记并通知用户真机项 | reviewer（主线程） | T09 | 已完成 |

---

- [x] **T01｜批次 1｜builder｜实现后端图片类型与原始字节分支**
  - **依赖**：主线程先确认 `.ico` 的具体 MIME；PLAN §7 的候选值不是既定事实。
  - **允许写入**：`internal/app/app.go`、`internal/app/app_test.go`。
  - **工作项**：在 `detectFileType` 增加八种栅格扩展名映射（jpg/jpeg 两个扩展名）并把 `.svg` 改为 `image/svg+xml`；图片 Content-Type 与 X-File-Type 对齐；仅栅格跳过 NUL/UTF-8，SVG 保留两项校验；保持守卫、413、未知类型 415、2 MiB 与原始写入不变。
  - **同批测试义务**：更新 `photo.png` 的旧类型/415 断言，保留未知扩展名负例；增加直接后端用例，不能只改断言让红灯消失。
  - **完成门**：实现严格位于 `internal/app/app.go:2234-2266` 与 `internal/app/app.go:6595-6625` 对应接缝；builder 自测命令及退出码写入 `evidence/batch1-backend.md`；未改 diff handler、守卫函数、常量或路由。
  - **不做**：不改前端、不启动 daemon/浏览器/真机、不宣称 issue 完成。

- [x] **T02｜批次 1｜tester｜独立复跑后端矩阵**
  - **依赖**：T01 交接完成。
  - **允许写入**：`docs/plans/issue178/evidence/batch1-backend.md`；发现测试覆盖缺口时只登记，留 T06 或返工 T01。
  - **工作项**：核对每种映射、大小写、PNG 含 NUL/非 UTF-8 返回 200 且字节一致、SVG NUL/非 UTF-8 为 415、文本旧负例、图片 413、越界和敏感图片 403。
  - **验收命令**：
    ```sh
    go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown|TestHandleWorktreeFileContent.*)$' -count=1
    go test ./internal/app -count=1
    ```
  - **完成门**：两命令均实际执行且退出码为 0；测试确实覆盖上述矩阵；证据明确写“仅后端/app 包通过”，不得写“图片预览整体通过”。
  - **失败处理**：旧断言漏改、测试接错 helper 或真实产品回归分别归因；同一失败不无条件重跑。

- [x] **T03｜批次 2｜builder｜实现首次请求前的 tab 分派与 Blob 获取**
  - **依赖**：T02 完成门。
  - **允许写入**：`internal/ui/static/preview.html`、`docs/plans/issue178/evidence/batch2-frontend.md`。
  - **工作项**：新增窄扩展名 helper；栅格图在唯一 `loadTab` 前隐藏 Diff、激活/强制 Formatted，覆盖 `?tab=diff`；SVG 保留普通两 tab。成功 content 响应按 `X-File-Type: image/*` 走 `resp.blob()`，文本继续 `resp.text()`；候选独立 `cachedImageBlob` 不污染文本缓存。
  - **完成门**：任何栅格初始路径都不会先调用 diff fetch；SVG 默认 diff 行为不变；`apiFetch`、15 秒 timeout、`beginContentRequest`、`activeLoadSeq` 与文本缓存语义未改；过期响应在创建 URL 前被丢弃。
  - **不做**：不新增 renderer 框架/依赖，不改 Worker、主页面、后端或测试 harness。

- [x] **T04｜批次 2｜builder｜实现安全图片 renderer 与集中回收**
  - **依赖**：T03。
  - **允许写入**：`internal/ui/static/preview.html`、`docs/plans/issue178/evidence/batch2-frontend.md`。
  - **工作项**：以 DOM `<img>` + `URL.createObjectURL(blob)` 渲染，设置文件名 `alt`；图片分支绕开 `trim()`、文本测量和 SOURCE/MARKDOWN 限制。实现幂等 `revokeActiveImageURL`，接到替换、每次 load、content error、`pagehide`；late response 不建 URL。
  - **完成门**：SVG 文本没有 `innerHTML` 注入路径；栅格/SVG 共用图片 renderer；旧 URL 在 SVG 切走、再次加载、刷新/卸载路径均有明确调用；413/415/403 继续 `showContentLoadError`；文本 Formatted 分支保持原样。
  - **不做**：不实现缩放/编辑/缓存服务，不用 data URL，不宣称 stub 尚未执行的浏览器安全已验证。

- [x] **T05｜批次 2｜tester｜运行既有前端回归并审查关键接缝**
  - **依赖**：T04。
  - **允许写入**：`docs/plans/issue178/evidence/batch2-frontend.md`。
  - **验收命令**：
    ```sh
    node --test internal/ui/testdata/preview_adaptive_render.test.mjs
    go test ./internal/ui -run '^(TestPreviewAdaptiveRenderHandling|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1
    go test ./internal/ui -count=1
    ```
  - **核对项**：实际 diff 中 `SOURCE_LIMITS` / `MARKDOWN_LIMITS`、Worker、`apiFetch`、取消/seq、diff URL 和文本 renderer 未被改写；served `/preview` 仍是同一嵌入页。
  - **完成门**：命令实际通过、diff 未越界，并明确登记“新图片针对性测试和真实浏览器验证仍待 T06–T08”。
  - **失败处理**：若是新行为覆盖缺失，进入 T06；若是产品回归，退回 T03/T04，不放宽旧断言。

- [x] **T06｜批次 3｜tester｜建立真实源码图片 harness 与 Go wrapper**
  - **依赖**：T05。
  - **允许写入**：`internal/ui/testdata/preview_image.test.mjs`、`internal/ui/preview_image_test.go`；必要时窄改 `internal/app/app_test.go`、`internal/ui/testdata/preview_adaptive_render.test.mjs`、`internal/ui/ui_test.go`；写 `evidence/batch3-tests.md`。
  - **工作项**：沿用真实 inline script 切片/打桩模式，覆盖全部栅格扩展名、SVG 例外、默认与 `?tab=diff` 零 diff 请求、Blob/text 分派、img/alt、文本对照、413 limit、替换/切换/重载/pagehide revoke、重复清理、late/abort 不建 URL、恶意 SVG 不内联。新 Go wrapper 必须真正执行新 `.mjs` 并输出 Node 结果。
  - **完成门**：至少一个集成用例执行真实初始化/`loadTab`，不是只测复制 helper；每个关键断言可因移除对应产品接线而失败；Node 直接运行非 skip；未用静态字符串断言冒充全部行为。
  - **不做**：不引入 jsdom/浏览器/npm 依赖，不修改产品来迎合 tester，不声称恶意 SVG 的真实脚本隔离已由 Node 证明。

- [x] **T07｜批次 3｜tester｜运行自动验收集合**
  - **依赖**：T06。
  - **允许写入**：`docs/plans/issue178/evidence/batch3-tests.md`。
  - **验收命令**：
    ```sh
    node --test internal/ui/testdata/preview_image.test.mjs
    node --test internal/ui/testdata/preview_adaptive_render.test.mjs
    go test ./internal/ui -run '^(TestPreviewImageHandling|TestPreviewAdaptiveRenderHandling|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1
    go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown|TestHandleWorktreeFileContent.*)$' -count=1
    go test ./internal/app ./internal/ui -count=1
    ```
  - **完成门**：各命令退出码与测试数落账，直接 Node 输出证明没有仅靠 Go wrapper skip；app/ui 包通过只声明对应范围。全仓或全 Node suite 只有主线程明确要求才追加。
  - **失败处理**：区分产品失败、harness 漂移、环境异常；只返工一个独立假设，不删除负向用例换绿。

- [x] **T08｜批次 3｜tester｜独立沙盒验证真实图片与 SVG 安全**
  - **依赖**：T07；执行前登记独立 worktree、二进制、配置根、固定空闲端口、日志、浏览器 owner 和清理命令。
  - **允许写入**：`docs/plans/issue178/evidence/sandbox.md` 及脱敏必要证据；所有 fixture/profile/二进制只放任务沙盒。
  - **工作项**：按 PLAN §5 启动唯一 loopback 沙盒 daemon，`-portal-port 0`，不传 `--auth`，浏览器并发 1。逐一验证全部栅格扩展名的真实有效样本、默认和 `?tab=diff` 的单 tab/直接显示/零 diff 请求；SVG 两 tab、文本 diff、图片 formatted、恶意脚本标记不执行；文本对照、>2 MiB、切换与刷新。
  - **样本门**：AVIF/WebP/ICO 等来源与格式校验方式先核实；改扩展名不算有效样本。无法取得或无法观察的项目逐项写 Not verified。
  - **认证基线**：沙盒前后仅记录真实 `auth.json` / `auth/` 的名称、mtime、长度、哈希，不读取/输出 token；不对真实实例 set/clear/regen/reveal。
  - **完成门**：请求日志与页面证据支持每一项结论；真实认证元数据未变；自有进程树停止、端口释放、worktree 注销，自有配置根/假 token/profile/二进制/缓存清理。沙盒不可用则本任务不得勾“完整通过”，只登记未完成项。
  - **禁止**：不操作生产 daemon、其他任务资源或任何真机；不为了取证启动第二个 daemon/并发浏览器。

- [x] **T09｜评审｜reviewer｜冻结对象双评审与返工复核**
  - **依赖**：T07、T08；仅在前述开发与验证交接后由主线程启动，本轮不得提前启动。
  - **允许写入**：评审记录位置由主线程另行指定；不得自行改产品/测试。
  - **评审面**：需求逐条映射、SVG 例外、栅格零 diff、NUL/UTF-8 边界、2 MiB、守卫不变、seq/abort、blob URL 全生命周期、Node 证据边界、真实格式与 SVG 安全证据、文件白名单及隐私。
  - **完成门**：两位 reviewer 对同一冻结 diff 给出结论；VALID 发现由主线程退回对应 builder/tester，返工后差量复审。未闭合 P0/P1 或证据外推不得 APPROVE。
  - **边界**：评审通过不等于真机通过，不自动进入设备操作。

- [x] **T10｜收尾｜reviewer（主线程）｜登记交付并通知用户真机收尾项**
  - **依赖**：T09 全部评审通过。
  - **允许写入**：`docs/plans/issue178/PLAN.md`、`TASKS.md` 的状态/证据索引；提交与推送仍需用户另行明确要求。
  - **工作项**：对照实际文件勾选任务，汇总实际改动/验证/未验证，检查证据脱敏和文件清单，确认无进程/端口/缓存残留。
  - **完成门**：向用户明确通知“开发与评审已全部通过，真机验证可作为下一收尾项”，等待用户安排；本任务只通知，不执行真机。
  - **诚实边界**：若沙盒或评审未闭合，只能交中间结果，不能勾选 T10 或宣称 issue 完整收口。

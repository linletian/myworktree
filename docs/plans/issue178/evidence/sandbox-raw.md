# Issue #178 R-01/R-02 闭合复跑：脱敏原始证据归档

> 角色：独立 tester（agent-9；未修改产品代码、测试代码或计划文档；未 git add/commit/push；未评审；未操作真机）。
> 目的：仲裁裁定 R-01（沙盒浏览器矩阵的 DOM/net-log 原始工件随沙盒删除、未归档）与
> R-02（8 种栅格格式的浏览器解码级证据只覆盖 4 种）VALID 后的一次沙盒复跑。
> 本文件为复跑原始证据的归档；在删除沙盒根之前写入。沙盒内原始
> DOM（`dom/*.html`）、net-log（`netlogs/*.json`）、日志与 profile 均在删除后随沙盒根清除，
> 本文件仅保留脱敏摘录与计数（blob UUID、回环地址 `127.0.0.1` 除外，不含 token、
> 认证文件内容、账户名或含账户名的绝对路径）。

## 1. 沙盒登记（AGENTS.md §8）

- 所有者：本轮 tester（agent-9）。时间戳：`20261224-003654`。
- 沙盒根：`<sandbox>`（`/tmp/issue178-sandbox-20261224-003654`，归档后删除）。
- 二进制：`<sandbox>/bin/mw`，由当前冻结工作区 `go build -o <sandbox>/bin/mw ./cmd/mw`
  构建（退出码 0）；`GOCACHE`/`TMPDIR`/`GOPATH` 均指向沙盒内目录。
- 监听：`127.0.0.1:38217`（启动前 `ss -ltn` 确认空闲，非生产端口）。
  daemon 实际进程 PID 1478716（启动子进程 1478715）；`ss -ltnp` 确认监听归属该 PID。
- 配置根：`XDG_CONFIG_HOME=<sandbox>/xdg-config`、`XDG_CACHE_HOME=<sandbox>/xdg-cache`、
  `XDG_DATA_HOME=<sandbox>/xdg-data`；`--portal-port 0`、`--open=false`、
  `--worktrees-dir <sandbox>/worktrees`；**未传 `--auth` / `--opencode-auth`**，
  未读取/生成/轮换真实 token，未对生产配置执行任何 `mw config` 命令。
- 启动命令（`start` 在 flags 之前；cwd 为沙盒内新建 git 仓库 `<sandbox>/worktrees/repo`，
  `__main__` 解析为该仓库根）：
  `mw start --listen 127.0.0.1:38217 --portal-port 0 --open=false --worktrees-dir <sandbox>/worktrees`
- 日志：`<sandbox>/logs/daemon.log`；DOM：`<sandbox>/dom/*.html`；net-log：`<sandbox>/netlogs/*.json`；
  Chrome profile：`<sandbox>/chrome-*`；CDP 探针：`<sandbox>/cdp_probe.mjs`（沙盒内自写 Node 脚本）。
- 并发：同一时间仅 1 个沙盒 daemon；Chrome 串行（并发 1）。CDP 探针用一个
  `--remote-debugging-port=39231` 的 headless Chrome 实例顺序访问。
- 环境：Node v24.19.0，Go 1.25.0，Google Chrome 159.0.8154.58（headless=new），
  Python 3.14.4 + Pillow 12.1.1（AVIF 在沙盒内 venv 安装 pillow-avif-plugin + Pillow）。
- 浏览器验证形态：`/preview?id=__main__&path=preview-samples/<文件>&file=<文件名>`
  （必要时 `&tab=diff` / `&tab=formatted`）；DOM/net-log 用 `google-chrome --headless=new
  --dump-dom --log-net-log=<文件>`；解码与状态轮询用 CDP `Runtime.evaluate`（300 ms 轮询）。

## 2. 认证基线（复跑前；仅元数据，未读取 token 值）

| 对象 | 复跑前 |
|---|---|
| 真实 `~/.config/myworktree/auth.json` | mtime `2026-11-09T18:11:33.033464`，size 54，sha256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` |
| 真实 `~/.config/myworktree/auth/` | 不存在 |

复跑后基线见 `sandbox.md` §5 复跑归档小节（清理后复测）。

## 3. 样本生成与校验

Python PIL 生成，逐一 `Image.verify()` + 重新打开校验签名与尺寸；AVIF 由沙盒 venv
`pillow-avif-plugin` 保存真实 AVIF（非改扩展名伪造）。各格式尺寸故意互不相同以便核对。

| 样本 | 宽×高（期望） | 字节 | 签名（前若干字节 hex） | 校验 |
|---|---|---|---|---|
| `sample.png` | 64×48 | 291 | `89504e47 0d0a1a0a` | OK |
| `sample.jpg` | 80×60 | 1773 | `ffd8ffe0`（JFIF） | OK |
| `sample.jpeg` | 96×72 | 1956 | `ffd8ffe0`（JFIF） | OK |
| `sample.gif` | 72×54 | 325 | `47494638 3761`（GIF87a） | OK |
| `sample.webp` | 88×66 | 544 | `52494646`（RIFF）…`WEBP` | OK |
| `sample.bmp` | 100×75 | 22554 | `424d`（BM） | OK |
| `sample.ico` | 32×32 | 1489 | `00000100` | OK |
| `sample.avif` | 128×96 | 633 | `00000020 66747970 61766966`（ftypavif） | OK（venv 解码，`Image.load()` OK） |
| `normal.svg` | 120×80 | 259 | — | 普通 SVG |
| `malicious.svg` | 120×80 | 268 | — | 含 `<script>`：设 `document.title="PWNED_ISSUE178"`、`window.__ISSUE178_PWNED__`、`document.body.setAttribute("data-pwned", "yes")` |
| `notes.txt` | — | 53 | — | 两行纯文本 |
| `doc.md` | — | 68 | — | 含 `# Issue 178 Doc` 标题 |
| `huge.png` | 1024×1024 | 3,151,222 | PNG | > 2 MiB（2,097,152 B）上限 |

## 4. 栅格格式：net-log 请求表（type 610 请求 / type 247 响应头首行）

每项均为 5 个 HTTP 请求，`/api/worktree/file/diff` 计数 **0**，`/api/worktree/file/content`
计数 1（200）。`favicon.ico` 404 为页面既有行为，与本验证无关。`sample.png` 与
`png-tabdiff` 两张表除 `preview` URL 的 `&tab=diff` 外完全相同。

### 4.1 `sample.png`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.png&file=sample.png` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.png` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.2 `sample.jpg`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.jpg&file=sample.jpg` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.jpg` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.3 `sample.jpeg`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.jpeg&file=sample.jpeg` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.jpeg` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.4 `sample.gif`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.gif&file=sample.gif` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.gif` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.5 `sample.webp`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.webp&file=sample.webp` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.webp` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.6 `sample.bmp`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.bmp&file=sample.bmp` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.bmp` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.7 `sample.avif`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.avif&file=sample.avif` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.avif` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

### 4.8 `sample.ico`（默认）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.ico&file=sample.ico` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.ico` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。注：`--dump-dom` 抓取时 `sample.ico` 恰为
`data-render-state="loading"`（转储时序）；CDP 轮询已确认其最终 `complete` 且解码
32×32（见 §5）。

### 4.9 `sample.png&tab=diff`（回落）

| 状态码 | URL |
|---|---|
| 200 | `http://127.0.0.1:38217/preview?id=__main__&path=preview-samples/sample.png&file=sample.png&tab=diff` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/github.min.css` |
| 200 | `http://127.0.0.1:38217/static/vendor/highlight/highlight.min.js` |
| 200 | `http://127.0.0.1:38217/api/worktree/file/content?id=__main__&path=preview-samples%2Fsample.png` |
| 404 | `http://127.0.0.1:38217/favicon.ico` |

`file/diff` = 0，`file/content` = 1。

## 5. 栅格格式：DOM 关键摘录与 CDP 解码返回值（8/8）

DOM 摘录取自 `--dump-dom` 输出；CDP 返回值取自轮询命中后的 `Runtime.evaluate` 结果。
所有格式一致：`#tab-diff` 隐藏且非 active、`#tab-formatted` 为 `active`、
`#content` 为 `data-render-state="complete"`、渲染
`<img class="preview-image" alt="<文件名>" src="blob:http://127.0.0.1:38217/…">`。

| 格式 | DOM：`#tab-diff` | DOM：`#tab-formatted` | DOM：`#content` / `img` | CDP `complete` | CDP `naturalWidth`×`naturalHeight` | 期望尺寸 | 结论 |
|---|---|---|---|---|---|---|---|
| png | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.png" src="blob:http://127.0.0.1:38217/94afcb25-949c-4683-a409-43660484cd8c">` | true | 64×48 | 64×48 | PASS |
| jpg | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.jpg" src="blob:http://127.0.0.1:38217/696ffae0-7fa1-483c-86b8-47a6da9a7547">` | true | 80×60 | 80×60 | PASS |
| jpeg | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.jpeg" src="blob:http://127.0.0.1:38217/beabe39a-896f-4870-9a98-44e29654fefb">` | true | 96×72 | 96×72 | PASS |
| gif | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.gif" src="blob:http://127.0.0.1:38217/0a87ab85-2a1b-4329-b874-65bff47d55e7">` | true | 72×54 | 72×54 | PASS |
| webp | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.webp" src="blob:http://127.0.0.1:38217/869a0433-5d7b-43e7-bdc7-6f2deda80262">` | true | 88×66 | 88×66 | PASS |
| bmp | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.bmp" src="blob:http://127.0.0.1:38217/75ab961b-8b1e-478a-9833-174b038f7879">` | true | 100×75 | 100×75 | PASS |
| avif | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | `data-render-state="complete"`；`<img class="preview-image" alt="sample.avif" src="blob:http://127.0.0.1:38217/8722b754-1964-4c16-b643-e3bcef6c88e9">` | true | 128×96 | 128×96 | PASS |
| ico | `<button id="tab-diff" class="" style="display: none;">` | `<button id="tab-formatted" class="active">` | dump-dom 时序为 `loading`（见 §4.8）；CDP 轮询确认最终 `data-render-state="complete"`、`<img alt="sample.ico" src="blob:…">` | true | 32×32 | 32×32 | PASS |

`sample.png&tab=diff`（回落）：DOM `#tab-diff` 仍为
`<button id="tab-diff" class="" style="display: none;">`、`#tab-formatted` 为
`class="active"`、`data-render-state="complete"`、渲染 `<img … alt="sample.png" src="blob:http://127.0.0.1:38217/6d0fe86f-db5d-401a-8639-0163af033ce2">`；
CDP：`complete=true`，64×48，`tabDiff.display="none"`，`tabFmt.cls="active"`。

CDP 各格式轮询命中耗时均约 310–335 ms（`sample.png&tab=diff` 为 13 ms，页面已缓存）。

## 6. SVG（DOM / net-log / CDP）

### 6.1 `normal.svg` 默认（diff）

- DOM：`<button id="tab-diff" class="active">`、`<button id="tab-formatted">`、
  `<div id="content" data-render-state="complete">`、无 `<img>`。
- net-log：5 请求，`file/diff`=1（200，`…/api/worktree/file/diff?id=__main__&path=preview-samples%2Fnormal.svg&staged=false`）、`file/content`=0。
- CDP：`tabDiff.cls="active"`、`tabFmt.cls=""`、两个 tab 均 `display="block"`、
  `contentState="complete"`、`hasImg=false`、`codeLines=true`，内容摘录
  `1diff --git a/preview-samples/normal.svg b/preview-samples/normal.svg … +<svg xmlns="http://www.w3.org/2000/svg" width="120" height="80" `。

### 6.2 `normal.svg&tab=formatted`

- DOM：`<button id="tab-diff" class="">`、`<button id="tab-formatted" class="active">`、
  `data-render-state="complete"`、`<img class="preview-image" alt="normal.svg" src="blob:http://127.0.0.1:38217/b10d82ad-0c30-4842-b906-b31c4436a273">`。
- net-log：`file/diff`=0，`file/content`=1（200）。
- CDP：`complete=true`，`naturalWidth`×`naturalHeight`=120×80（与 SVG 声明一致）。

### 6.3 `malicious.svg&tab=formatted`（脚本不执行观察）

- DOM：`<button id="tab-diff" class="">`、`<button id="tab-formatted" class="active">`、
  `data-render-state="complete"`、`<img class="preview-image" alt="malicious.svg" src="blob:http://127.0.0.1:38217/65dc03fd-e6cc-4641-998a-2833bd053c22">`；
  dump-dom 全文 `PWNED_ISSUE178`/`data-pwned`/`__ISSUE178_PWNED__` 计数均为 0。
- net-log：`file/diff`=0，`file/content`=1（200）。
- CDP：`title="malicious.svg - myworktree"`（未被改为 `PWNED_ISSUE178`），
  `bodyDataPwned=null`，`globalPwned=null`，`complete=true`，120×80。
  **结论：经 `<img>` blob 加载，`<script>` 未执行。**

### 6.4 `malicious.svg` 默认（diff）

- DOM：`<button id="tab-diff" class="active">`、`data-render-state="complete"`、无 `<img>`；
  diff 文本中 `PWNED_ISSUE178`/`data-pwned`/`__ISSUE178_PWNED__` 各出现 1 次，
  均为转义后的字面量，关键摘录：
  `…<span class="hljs-addition">+&lt;svg xmlns="http://www.w3.org/2000/svg" width="120" height="80" viewBox="0 0 120 80"&gt;&lt;rect width="120" height="80" fill="red"/&gt;&lt;script&gt;document.title = "PWNED_ISSUE178"; window.__ISSUE178_PWNED__ = true; document.body.setAttribute("d`。
- net-log：`file/diff`=1（200）、`file/content`=0。
- CDP：`title="malicious.svg - myworktree"`（未改）、`bodyDataPwned=null`、
  `globalPwned=null`、`codeLines=true`。**结论：脚本未执行。**

## 7. 文本 / Markdown

### 7.1 `notes.txt` 默认（diff）

- DOM：`<button id="tab-diff" class="active">`、`data-render-state="complete"`、无 `<img>`。
- net-log：`file/diff`=1（200）、`file/content`=0。
- CDP：`tabDiff.cls="active"`、`contentState="complete"`、`codeLines=true`，内容摘录
  `1diff --git a/preview-samples/notes.txt b/preview-samples/notes.txt … +Issue 178 preview sample.2+Second line of plain text.`。

### 7.2 `notes.txt&tab=formatted`

- DOM：`<button id="tab-formatted" class="active">`、`data-render-state="complete"`、无 `<img>`。
- net-log：`file/diff`=0，`file/content`=1（200）。
- CDP：`tabFmt.cls="active"`、`contentState="complete"`、`codeLines=true`、`hasImg=false`，
  内容摘录 `1Issue 178 preview sample.2Second line of plain text.`（源码逐行渲染）。

### 7.3 `doc.md&tab=formatted`

- DOM：`<button id="tab-formatted" class="active">`；`--dump-dom` 抓取时
  `data-render-state="loading"`（headless 转储时序，与上一轮 `parsing` 同类）。
- net-log：6 请求，`file/diff`=0，`file/content`=1（200），另有
  `200 http://127.0.0.1:38217/static/preview_markdown_worker.js`。
- CDP：`h1="Issue 178 Doc"`、`contentState="complete"`、`hasImg=false`，
  内容摘录 `Issue 178 Doc\nHello world from markdown sample.\n\none\ntwo\n\n`。
  **结论：Markdown 正常渲染。**

## 8. 超限 `huge.png`（3,151,222 B）

- DOM：`<button id="tab-diff" class="" style="display: none;">`、
  `<button id="tab-formatted" class="active">`、
  `<div id="content" data-render-state="limit">`、无 `<img>`。
- net-log：`file/content` 返回 **413**（`…/api/worktree/file/content?id=__main__&path=preview-samples%2Fhuge.png`）、`file/diff`=0。
- CDP：`contentState="limit"`、`hasImg=false`，内容摘录
  `Preview limitedFile size: 3 MB.file too large for preview (2 MiB transport limit)\nThe file was not parsed. Use Diff Preview or open the file in an editor for the complete content.`。
  **结论：后端 413、页面 `data-render-state="limit"`、`Preview limited` 告警，无 `<img>`、无崩溃、无空白。**

## 9. 结论（仅本轮复跑范围）

- 栅格解码：**8/8 PASS**（png/jpg/jpeg/gif/webp/bmp/avif/ico 的 `complete` 与
  `naturalWidth`/`naturalHeight` 均与生成尺寸一致）；每格式 `file/diff` 计数 0、
  `#tab-diff` 隐藏、`#tab-formatted` active、`data-render-state="complete"`；
  `?tab=diff` 回落 formatted。
- SVG：Diff tab 保留且文本 diff 正常；`&tab=formatted` 渲染 blob `<img>`；
  恶意 SVG 经 `<img>` 加载后脚本未执行（默认态转义 diff 文本亦未执行）。
- 文本/Markdown：双 tab，源码渲染与 Markdown 渲染正常。
- 超限：413 + `limit`/`Preview limited`，无 `<img>`。

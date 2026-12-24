# Issue #178 批次 3b 证据：独立沙盒浏览器验证

> 角色：独立 tester（不修改 tracked 文件、不评审、不操作真机；发现缺陷只登记）。
> 日期：2026-12-24。分支：`feature/issue178`。Node v24.19.0，Go 1.25.0，
> Google Chrome 159.0.8154.58（headless），Python 3 + Pillow 12.1.1
>（AVIF 用沙盒 venv 内 Pillow 13.0.0 + pillow-avif-plugin）。
> 本文件为本轮唯一写入；未做 git add/commit/push。

## 1. 自动测试独立复跑（仓库根，2026-12-24）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 16, pass 16, fail 0 |
| `node --test internal/ui/testdata/preview_adaptive_render.test.mjs` | 0 | tests 9, pass 9, fail 0 |
| `go test ./internal/ui -run '^(TestPreviewImageHandling\|TestPreviewAdaptiveRenderHandling\|TestPreviewUsesMarkdownWorkerAndLazyHighlight)$' -count=1` | 0 | ok `myworktree/internal/ui` 0.932s，3 测试全 PASS |
| `go test ./internal/app -run '^(TestDetectFileTypeSupportsKnownAndBlocksUnknown\|TestHandleWorktreeFileContent.*)$' -count=1` | 0 | 10 测试全 PASS（detectFileType 1 + content handler 9） |
| `go test ./internal/app ./internal/ui -count=1` | 0 | ok `myworktree/internal/app` 134.878s；ok `myworktree/internal/ui` 28.287s |

与 builder 自测记录（`batch3-tests.md`）一致；本表为 tester 独立复跑结果，
非转述。未发现自动测试缺陷。

## 2. 沙盒登记（AGENTS.md §8）

- 所有者：本轮 tester（agent-5）。
- 沙盒根：`<sandbox>`（`/tmp/issue178-sandbox-20261224-0016`，已删除）。
- 二进制：`<sandbox>/bin/mw`，由当前工作区 `go build -o <sandbox>/bin/mw ./cmd/mw`
  构建（退出码 0），`GOCACHE`/`TMPDIR` 均指向沙盒内目录，未触碰共享缓存。
- 监听：`127.0.0.1:38178`（启动前 `ss` 确认空闲，非生产端口）。
- 配置根：`XDG_CONFIG_HOME=<sandbox>/xdg-config`（另设 `XDG_CACHE_HOME`、
  `XDG_DATA_HOME` 同在沙盒内）；`--portal-port 0`、`--open=false`、
  `--worktrees-dir <sandbox>/worktrees`；**未传 `--auth` / `--opencode-auth`**，
  未读取/生成/轮换真实 token，未对生产配置执行任何 `mw config` 命令。
- 启动命令（注意 `start` 须在 flags 之前，Go flag 在首个位置参数处停止解析）：
  `mw start --listen 127.0.0.1:38178 --portal-port 0 --open=false --worktrees-dir <sandbox>/worktrees`
  （cwd 为沙盒内新建 git 仓库 `<sandbox>/repo`，`__main__` 解析为该仓库根）。
- 日志：`<sandbox>/logs/daemon.log`；DOM 转储 `<sandbox>/dom/*.html`；
  net-log `<sandbox>/netlogs/*.json`；Chrome profile 均在 `<sandbox>/chrome-*`。
- 并发：同一时间仅 1 个沙盒 daemon；Chrome 串行（并发 1）。期间发现既有
  issue177 沙盒 `mw` 进程，未触碰。
- 清理命令：`kill <daemon-pid>` → `rm -rf <sandbox>`。

## 3. 认证基线对比（仅元数据，未读取 token 值）

| 对象 | 沙盒前 | 沙盒后 | 结论 |
|---|---|---|---|
| 真实 `~/.config/myworktree/auth.json` | mtime `2026-11-09 18:11:33.033463762 +0900`，size 54，sha256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8` | 完全一致（mtime/size/sha256 相同） | 未改动 |
| 真实 `~/.config/myworktree/auth/` | 不存在 | 不存在 | 未改动 |

## 4. 样本生成与校验（沙盒内，`preview-samples/`，相对路径同名）

Python PIL 生成并逐一验证文件签名 + `Image.verify()` 重新打开：

| 样本 | 字节 | 签名校验 | 重新打开/解码 |
|---|---|---|---|
| `sample.png` | 135 | `89504e47…` | OK |
| `sample.jpg` / `sample.jpeg` | 1174 / 1102 | `ffd8ff…` | OK |
| `sample.gif` | 1327 | `47494638…` | OK |
| `sample.webp` | 392 | `52494646…`（RIFF） | OK |
| `sample.bmp` | 9270 | `424d`（BM） | OK |
| `sample.ico` | 263 | `00000100` | OK |
| `sample.avif` | 599 | `…6674797061766966`（ftypavif） | OK（venv pillow-avif-plugin 解码） |

- AVIF：系统 Python 无 `pillow_avif`，在沙盒内 venv 安装
  `pillow-avif-plugin`（pip 退出码 0）后由 Pillow 保存真实 AVIF，
  非改扩展名伪造。
- `normal.svg`（309 B，普通 SVG）；`malicious.svg`（391 B，含 `<script>`
  设置 `document.title="PWNED_ISSUE178"`、`window.__ISSUE178_PWNED__`、
  `body[data-pwned]`）。
- `notes.txt`（79 B）、`doc.md`（105 B）、`huge.png`（5,889,692 B，
  随机噪声 PNG，> 2,097,152 字节上限）。

## 5. 浏览器验证（Chrome headless `--dump-dom` + `--log-net-log`；
Markdown 与部分解码项另用自写 Node CDP 探针实时轮询）

访问形态：`/preview?id=__main__&path=preview-samples/<文件>&file=<文件名>`
（必要时 `&tab=diff` / `&tab=formatted`）。

### 5.1 栅格格式（png/jpg/jpeg/gif/webp/bmp/avif/ico）— PASS

每项观察一致：

- `#tab-diff` 为 `<button id="tab-diff" class="" style="display: none;">`（隐藏且非 active）；
  `#tab-formatted` 为 `class="active"`；仅一个 tab 可见。
- `#content` 内渲染 `<img class="preview-image" alt="<文件名>" src="blob:http://127.0.0.1:38178/…">`，
  `data-render-state="complete"`。
- net-log 中 `file/diff` 请求计数 0（无 diff 请求）。
- CDP 抽查解码（`naturalWidth`/`naturalHeight` 与生成尺寸一致）：
  png 64×48、avif 64×48、ico 32×32、webp 64×48，`complete=true`。

> 复跑修正（R-02 闭合，见 §5.6）：本节原仅抽查 4 种格式；仲裁裁定 R-02 VALID
> 后复跑已对 **8/8** 种格式逐一完成 CDP 解码抽查并归档原始证据（每格式
> net-log 请求表 + DOM 摘录 + CDP `complete`/`naturalWidth`/`naturalHeight`），
> 8/8 均与生成尺寸一致、标题保持 PASS。详见 `evidence/sandbox-raw.md` §5。

### 5.2 栅格 `?tab=diff` 回落 — PASS

`sample.png&tab=diff`：`#tab-diff` 仍 `display: none`，formatted active，
渲染 `<img>` blob，net-log `file/diff` 计数 0。

### 5.3 SVG — PASS

- `normal.svg` 默认（diff）：两个 tab，`#tab-diff` active；net-log
  `file/diff` 请求存在、`file/content` 0；`#content` 为高亮 diff 文本
  （`diff --git …`、`+<svg …>` 等行，`<` 已转义为 `&lt;`）。
- `normal.svg&tab=formatted`：两个 tab，formatted active；`#content` 渲染
  `<img class="preview-image" alt="normal.svg" src="blob:…">`，无 diff 请求。
- `malicious.svg&tab=formatted`：`#content` 渲染 `<img … src="blob:…">`；
  `document.title` 仍为 `malicious.svg - myworktree`（非 PWNED_ISSUE178），
  DOM 中无 `data-pwned`/`__ISSUE178_PWNED__`/`PWNED_ISSUE178` 标记
  （dump-dom 与 CDP 实时轮询双重确认）。
- `malicious.svg` 默认（diff）：diff 文本中仅出现 1 处转义字面量
  `+ document.title = "PWNED_ISSUE178";`；title 未被改、body 无
  `data-pwned` 属性——脚本未执行。
- content 端点对 `malicious.svg` 返回 `Content-Type: image/svg+xml`、
  `X-File-Type: image/svg+xml`（原字节服务，安全性来自 `<img>` 加载）。

### 5.4 非图片回归 — PASS

- `notes.txt` 默认：diff tab active，`file/diff` 请求存在，`complete`；
  `&tab=formatted`：formatted active，`#content` 为 `code-lines` 源码渲染
  （两行文本逐行显示），无 `<img>`、无 blob URL。
- `doc.md&tab=formatted`：CDP 实时轮询约 500 ms 后 `data-render-state=complete`
  且 `#content h1` 存在（Markdown Worker 正常渲染）。注：`--dump-dom` 下
  固定显示 `parsing`，系 headless 转储时序，未复现为缺陷。

### 5.5 >2 MiB 图片 — PASS

- `huge.png`（5,889,692 B）：content 端点返回 HTTP 413；页面
  `data-render-state="limit"`，显示 `Preview limited` / `File size: 5.6 MB.`
  告警，无 `<img>`，无崩溃、无空白；`#tab-diff` 隐藏、formatted active。

### 5.6 复跑归档（R-01 / R-02 闭合，2026-12-24）

仲裁裁定 R-01（原始工件随沙盒删除未归档）与 R-02（栅格解码只覆盖 4 种）VALID
后，独立 tester（agent-9）执行了一次沙盒复跑并在删除沙盒前归档脱敏原始证据。
R-03 已裁定 INVALID（§2 中 `start` 须在 flags 之前的括注正确，未改动）。

- 沙盒：`<sandbox>`（`/tmp/issue178-sandbox-20261224-003654`，归档后删除）；
  `127.0.0.1:38217`（启动前确认空闲）；`go build` 退出码 0；`XDG_*_HOME` 均在
  沙盒内；未传 `--auth` / `--opencode-auth`，未对生产配置执行 `mw config`；
  仅 1 个沙盒 daemon、Chrome 并发 1。样本与上轮同类，尺寸故意互不相同：
  png 64×48、jpg 80×60、jpeg 96×72、gif 72×54、webp 88×66、bmp 100×75、
  ico 32×32、avif 128×96（venv `pillow-avif-plugin` 真实 AVIF，`ftypavif` 校验）；
  另有普通/恶意 SVG、`notes.txt`、`doc.md`、`huge.png`（3,151,222 B）。
- 归档索引：[`sandbox-raw.md`](sandbox-raw.md) —— §4 每格式 net-log 请求表
  （状态码 + URL，`file/diff`=0、`file/content`=1）；§5 每格式 DOM 关键摘录
  （tab 可见性/active 类、`img`、`data-render-state`）与 CDP 解码返回值；
  §6 SVG 观察结论与关键 DOM 摘录；§7 文本/Markdown；§8 超限观察。
- 复跑结论：**栅格解码 8/8 PASS**（`complete=true` 且 `naturalWidth`×
  `naturalHeight` 与生成尺寸一致）；`?tab=diff` 回落 formatted；
  SVG 恶意脚本经 `<img>` 加载未执行（`document.title` 未改、无全局标记）；
  文本/Markdown 正常；`huge.png` 后端 413、页面 `data-render-state="limit"`。
  与上轮 §5 各节一致，未发现缺陷。
- 认证基线对比（仅元数据，未读取 token 值）：复跑前与复跑后真实
  `~/.config/myworktree/auth.json` 完全一致（mtime `2026-11-09T18:11:33.033464`、
  size 54、sha256 `880c61733153428da92544ed16a136f24f1de5d69c851a89f1a9ecddd3c09ae8`）；
  真实 `~/.config/myworktree/auth/` 前后均不存在。真实认证文件未改动。
- 清理确认：沙盒 daemon（PID 1478716）与 CDP Chrome 已停止；`ss -ltn` 确认
  `127.0.0.1:38217` 已释放；`<sandbox>` 沙盒根已 `rm -rf` 删除（配置根、样本、
  日志、DOM/net-log、Chrome profile、二进制、沙盒内 GOCACHE/TMPDIR/GOPATH、
  venv 全部清除）；其他任务的 `mw` 进程未触碰。

## 6. 清理确认

- 沙盒 daemon（PID 1395818）已 `kill` 并确认进程退出；`ss -ltn` 确认
  127.0.0.1:38178 已释放；无残留 Chrome 进程（`pgrep` 仅命中清理脚本自身）。
- `<sandbox>` 沙盒根已 `rm -rf` 删除（配置根、样本、日志、DOM/net-log、
  Chrome profile、二进制、沙盒内 GOCACHE/TMPDIR、venv 全部清除）。
- 其他任务进程（如 issue177 沙盒 `mw`）未触碰；真实认证文件未改动（§3）。
- 工作区 `git status` 与本轮开始时一致，仅 builder 既有改动 +
  本文件 `docs/plans/issue178/evidence/sandbox.md` 新增。

## 7. 缺陷与未执行项

- 缺陷：**无**。自动测试与沙盒浏览器矩阵全部 PASS。
- 未执行：真机验证（按任务要求不操作真机）；`go test ./...` 全仓
  （按 PLAN §5 批次 3 不默认扩大负载）；刷新/切换无陈旧图（tab 切换与
  blob URL 回收由 `preview_image.test.mjs` 16 项覆盖，本轮浏览器未做
  交互点击切换，属 Node stub 证据边界内，登记为未在真实浏览器复核）。
- 沙盒内 `mw config get-auth --reveal` 提示未执行（禁令内，验证不需要 token）。

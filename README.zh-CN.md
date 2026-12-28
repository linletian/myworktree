# myworktree

> **一个类似 ORCA 的轻量级 agents team 编排工具** —— 让多个 AI coding CLI 在同一仓库里并行工作，每个 CLI 拥有独立的 git worktree 工作区与可重连的长连接终端，统一的最小可用 Web UI 让你随时查看、回放输出并继续交互。

- English: [README.md](./README.md)
- 文档： [PRD](./docs/PRD.md) · [架构](./docs/ARCHITECTURE.md) · [API](./docs/API.md) · [开发与协作规范](./CONTRIBUTING.md)

![](docs/codecliteams.png)

![](docs/webui.png)

## 快速开始

```bash
curl -fsSL https://raw.githubusercontent.com/linletian/myworktree/main/scripts/install.sh | bash
```

支持 macOS 与 Linux · 默认装到 `~/.local/bin` · 无需 `sudo` · 完整选项见 [完整安装说明](#完整安装说明)。

## 核心能力

- **隔离的工作区，git 帮你隔开** —— 每个 worktree 都是一个独立的 git checkout（通常一个分支/工作场景对应一个），半成品改动、依赖安装、临时实验互不污染。一个 worktree 可以同时跑多个受管 instance（PTY + opencode-web + dsh-web），粒度由你决定。
- **持久化、可重连的终端** —— 每个 agent 跑在一个受管 instance 里，页面刷新、浏览器关闭都不影响；随时重连、完整回滚输出、继续交互。
- **输出回放，告别磁盘写放大** —— 每个按键都进有界内存环形缓冲（不写盘），随时回放 agent 之前做了什么。
- **自带工具，按模板接入** —— OpenCode 开箱即跑（原生 Web 界面内嵌到侧栏）；其它 Claude Code、Codex、GLM、Qwen 等任意 CLI（包括自行安装的 Reasonix CLI/TUI）用 Tag 模板（`command/env/preStart/cwd`）一键拉起。
- **一站式查看运行态** —— worktree、instance、输出、PTY 状态全在一个最小 Web UI 里完成 —— 不绑 IDE、不绑编辑器。

## myworktree 的特色

- **单个 Go 二进制，运行时零依赖** —— 无桌面端、不绑编辑器，一个 `mw` + 一个浏览器标签页就够了。
- **原生对无头环境友好** —— 放到服务器、虚拟机、CI 机器上都行；Tailscale 隧道打通远程访问。
- **Portal 仪表板** —— 单一共享入口端口，自动发现本机所有仓库里正在跑的实例。
- **开箱即用的每进程认证 + CSRF** —— 每个 daemon 使用独立 0600 token 文件与签名 lease Cookie，Portal 保留 double-submit CSRF；未提供 `--auth` 时自动生成本进程的 32 字符 hex 客户端 token。
- **按进程配置热加载** —— `mw config regen --instance <daemonID>` 只轮换目标 daemon 的 token 并重新载入配置，无需重启该 daemon；其远程活跃页面会断开并要求重新登录，实例进程与其他 daemon 继续运行。
- **Changes 面板里的文件预览 & 差异** —— 点击任意已变更或未跟踪文件即可看带行号的预览和 diff。
- **dsh Web 实例** —— 把 DeepSeek Harness 浏览器 UI 作为受管实例内嵌（工作区注册表按 worktree 隔离、会话池共享、越界只提醒；见 `docs/plans/dsh-native-ui/`）。**需要 dsh 0.2.x**（`[0.2.0, 0.3.0)`；**不再支持 0.1.x**——0.2 起 RPC 方法名改为 `<namespace>/<method>` 斜线端点，参数嵌套在 `payload.args.request`）。支持远程访问（LAN/Tailnet）：每实例反代上的 WS↔SSE 桥（`/api/remote.mux`）+ 注入式连接 shim；loopback 访问在整个受支持的 0.2.x 区间均可用。
- **分支 divergence 徽标** —— 一眼看清分支相对上游 ahead / behind 状态，支持定时刷新。

## 背景与痛点
当你在同一个项目里并行多个需求/修复（尤其需要多个 AI coding CLI 工具并行处理不同任务）时，常见问题是：
- 一个工作目录被“半成品改动 + 依赖安装 + 临时脚本”污染，切换任务成本高
- 终端窗口越开越多：跑测试/构建/搜索/Review，不知道哪个还在跑、输出去哪了
- 关闭/刷新页面后，长时间运行的 CLI 进程容易中断，或无法找回之前输出

一个典型工作流可能是：GPT/GLM 起草文档，Claude/MiniMax 负责 coding 落地，Qwen 负责 review；每个工具跑在各自的 worktree 里、各自的长连接可重连终端上，你在 Web UI 里来回切换。（myworktree 不做 agent 之间的编排——只负责隔离和运行，调度由你掌握。）

## myworktree 的做法
myworktree 只做管理，不碰项目具体内容：
- 用 **git worktree** 给你一个隔离目录（通常一个 worktree 对应一个分支/工作场景，半成品改动、依赖安装、临时实验互不污染）
- 在每个 worktree 下托管多个 **instance**（PTY / opencode-web / dsh-web 可共存），后端持续运行，可随时重连
- 提供最小 Web UI：统一查看、停止、以及**输出回放**
- 通过 **Tag** 模板（`command/env/preStart/cwd`）启动 instance，方便为不同类型工具准备环境

## 功能（MVP）
- 受管 worktree：创建/列表/纳入管理(import)/删除（严格删除：dirty 则拒绝）
- 受管 instance：基于 Tag 启动模板启动/停止/重启/列表
- instance 重启会保留 worktree、tag/命令，并串联旧/新实例记录
- 默认 WebSocket Web TTY 交互（并保留 SSE/HTTP 兜底）
- 前端页面关闭/刷新后：后端 instance 继续运行；重新打开可回放输出并继续交互
- UI 提供传输状态标记（websocket/sse/polling）和 WS 重连按钮
- 服务重启后会自动把历史残留的 `running` 记录回收到 `stopped`
- 可选内置 HTTPS（`--tls-cert/--tls-key`），非 loopback 客户端认证只读取本 daemon 的进程 token 文件，并使用 per-daemon lease Cookie 与 Portal CSRF 防护（Tailscale Serve 自动集成仍停用）
- 回放落盘日志脱敏（覆盖常见 secret 与 `sk-...`）
- MCP 接口（`/api/mcp/tools`、`/api/mcp/call`）
- Portal 仪表板：共享入口端口，跨仓库自动发现运行实例
- 侧栏主工作区项目名旁在仓库 remote 指向 `github.com` 时渲染 GitHub 图标；点击在新窗口打开 `https://github.com/<owner>/<repo>` 规范 URL。GitHub Enterprise 与非 GitHub remote 不展示。
- **PTY 日志改为内存环形缓冲** — 每个实例的 PTY 日志存放在有界的内存环形缓冲（默认每实例 32 MB、硬上限 256 MB、全局预算不超过系统内存的 25%）而不是磁盘日志文件，消除长时间 PTY 重负载会话的磁盘写放大。`LogBufferBytes` 可覆盖单实例上限；启动后若超出全局预算，接口返回 `503` 及结构化 `log_buffer_budget_exceeded` 响应体。
- **Changes 面板文件预览** — 点击任意已变更或未跟踪文件即可预览：带行号、格式化视图与差异视图（未跟踪文件提供合成 diff，已处理 `quotePath`）。
- **分支 divergence 徽标** — 侧栏在分支相对上游 ahead/behind 时显示分歧徽标，支持定时刷新。
- **`mw config regen --instance <daemonID>` 与按进程认证热加载** —— 从命令行重新生成一个 daemon 的 token；变更无需重启该 daemon 即生效。轮换或 Cookie 到期只断开其远程活跃页面并要求重新登录，不停止实例，也不影响其他 daemon。
- **Tags 配置目录** — 可直接从 UI 打开 tags 配置目录，开箱自带合理的默认 tags。
- **daemon 资源监控** — 资源统计 API 现在把 mw daemon 进程本身计入全局合计，UI 中以独立行展示。

## 运行环境
- macOS 12+ 或 Linux（amd64 / arm64；arm64 覆盖树莓派 4/5、AWS Graviton，以及 Rosetta 2 下的 Apple Silicon）
- `git`
- `zsh`
- `script`（用于托管可交互 shell）
- Go 工具链（构建用；Go 模块在编译时静态链接到二进制文件中，运行时无外部依赖）

## 完整安装说明

### 一行安装（macOS / Linux）

```bash
curl -fsSL https://raw.githubusercontent.com/linletian/myworktree/main/scripts/install.sh | bash
```

把 `myworktree`（及 `mw` 别名）装到 `~/.local/bin`，**不需要 sudo**。
脚本会自动把 PATH 追加到 `~/.zshrc` / `~/.bashrc`（新开终端生效）。
可指定版本、改安装路径、跳过 PATH 修改：

```bash
curl -fsSL .../install.sh | bash -s -- -v v0.5.2         # 指定版本
INSTALL_ALIAS=mwt bash install.sh                          # 避开 Debian/Ubuntu 的 `mw` 占用
INSTALL_DIR=~/bin bash install.sh                          # 装到自定义目录
curl -fsSL .../install.sh | bash -s -- --no-modify-path    # 不改 rc 文件
```

脚本会用 GitHub Release 的 `checksums.txt` 校验下载文件的 SHA256。
完整实现见 [`scripts/install.sh`](scripts/install.sh)。

**Beta（预发布版）：** beta 从 `develop` 分支发布，以 GitHub prerelease 形式发布——上面默认的一行安装始终装最新**稳定版**。
安装 beta：

```bash
# 最新 beta：
curl -fsSL https://raw.githubusercontent.com/linletian/myworktree/main/scripts/install.sh | bash -s -- --beta
# 或指定某个 beta tag：
curl -fsSL .../install.sh | bash -s -- -v vX.Y.Z-beta.N
```

（beta tag 会在对应稳定版发布后移除，建议用 `--beta` 而不是钉旧版本。）

### 发布版使用

如果你只是想直接使用 `myworktree`，推荐从 GitHub Releases 下载已打包的发布版：

- **macOS**（Apple Silicon）：`myworktree_vX.Y.Z_macOS_arm64.tar.gz`
- **macOS**（Intel）：`myworktree_vX.Y.Z_macOS_amd64.tar.gz`
- **Linux**（amd64）：`myworktree_vX.Y.Z_Linux_amd64.tar.gz`
- **Linux**（arm64，例如树莓派 4/5、AWS Graviton）：`myworktree_vX.Y.Z_Linux_arm64.tar.gz`
- 校验文件：`checksums.txt`

示例：

```bash
# 根据你的平台选择对应压缩包，然后校验并解压
# macOS Apple Silicon：
curl -LO https://github.com/linletian/myworktree/releases/download/v0.5.2/myworktree_v0.5.2_macOS_arm64.tar.gz
# macOS Intel（替换文件名中的架构字段）：
#   curl -LO .../myworktree_v0.5.2_macOS_amd64.tar.gz
# Linux amd64：
#   curl -LO .../myworktree_v0.5.2_Linux_amd64.tar.gz
# Linux arm64：
#   curl -LO .../myworktree_v0.5.2_Linux_arm64.tar.gz

curl -LO https://github.com/linletian/myworktree/releases/download/v0.5.2/checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing
tar -xzf myworktree_v0.5.2_macOS_arm64.tar.gz

# 可选：安装到 PATH
sudo install -m 755 ./mw /usr/local/bin/mw
sudo install -m 755 ./myworktree /usr/local/bin/myworktree

# 验证下载下来的二进制
mw --version
```

> **macOS Gatekeeper 排障提示（Apple Silicon 与 Intel 均适用）：** macOS 会对从网络下载的
> 二进制文件施加隔离属性，可能导致二进制无响应或提示"无法验证开发者"。可运行：
> ```bash
> xattr -d com.apple.quarantine ./mw ./myworktree
> ```
> 或在 **系统设置 → 隐私与安全性** 中为被阻止的二进制文件点击"仍要打开"。

建议从 `v0.5.2` 或更新版本开始使用公开发布版二进制。更早的 `v0.1.0` GitHub Release 资产在补充实测中发现严重终端交互问题后已撤回，而 `v0.5.2` 是当前推荐的公开发布版本。

每个发布压缩包内都包含 `mw`、`myworktree`、`README.md`、`LICENSE` 和 `CHANGELOG.md`。
如果你的平台暂无对应产物，就直接使用下面的源码编译步骤。

### Build & install

```bash
构建（在 myworktree 源码仓库内）
cd /path/to/myworktree
go build -o myworktree ./cmd/myworktree

# 可选：构建别名命令 `mw`（等效于 `myworktree`）
#（`mw` 默认会自动打开浏览器；可用 `-open=false` 关闭）
go build -o mw ./cmd/mw
```

强烈建议将构建的命令安装到用户目录下(示例为 macOS)

```bash
# 可选：安装到 PATH（以下两种方式任选其一）
# A）用户级目录
# mkdir -p ~/bin
# mv /path/to/myworktree/myworktree ~/bin/myworktree
# mv /path/to/myworktree/mw ~/bin/mw
# B）系统级目录（通常默认就在 PATH 里）
# 注意：install 需要的是“已编译好的二进制文件”，不是 Go 源码目录（所以不要写 cmd/mw）。
# cd /path/to/myworktree && go build -o mw ./cmd/mw && go build -o myworktree ./cmd/myworktree
# sudo install -m 755 ./myworktree /usr/local/bin/myworktree
sudo install -m 755 ./mw /usr/local/bin/mw

# 替代方案：go install（安装到 GOBIN/GOPATH/bin）
# go install ./cmd/mw
# go install ./cmd/myworktree
```

查看当前构建版本信息：

```bash
myworktree --version
mw version
```

### Run

```bash
# 运行（进入你要管理的目标 git 仓库）
cd /path/to/target/git/repo

# 用绝对路径运行（无需配置 PATH）
# /path/to/myworktree/mw -listen 127.0.0.1:0


# -listen 是选填参数，端口号写 `0` 表示“自动选择并持久化一个与当前 repo 绑定的端口”。
# 同一 repo 后续启动会优先复用该端口（若端口可用）。
# myworktree 会输出完整 URL（包含实际端口）。
# /path/to/myworktree/myworktree -listen 127.0.0.1:0
# /path/to/myworktree/mw -listen 127.0.0.1:0
mw

# （可选）使用固定端口
# /path/to/myworktree/myworktree -listen 127.0.0.1:50053
# /path/to/myworktree/myworktree -open=true
```
运行成功后，`mw` 默认会自动打开浏览器访问对应 URL。
`myworktree` 默认只打印 URL；如果也想自动打开浏览器，可传 `-open=true`。

当 Portal 启用时，启动输出包含：
```
[portal] Portal dashboard at: http://0.0.0.0:12345/
[portal] Tailscale URL: https://my-machine.tail-scale.ts.net/
```

myworktree 会用**当前工作目录**定位目标项目（git root），并基于该 git root 计算独立的数据目录，因此要管理其他项目时，只需要在另一个项目仓库目录下运行同一个 myworktree 二进制即可。

默认情况下，新建 worktree 会放在主仓库的同级目录下：
`<repo父目录>/<repo目录名>-myworktree/<worktree名>/`。
如果你想切回旧行为（放在每个项目的数据目录下），用 `-worktrees-dir=data`；也可以把 `-worktrees-dir` 设置为自定义路径。

## 常用命令
```bash
# version
myworktree --version
mw version

# worktree
myworktree worktree new "修复登录 401 并补测试"
myworktree worktree list
myworktree worktree delete <worktreeId>

# tags
myworktree tag list

# instance
myworktree instance start --worktree <worktreeId> --tag <tagId>
myworktree instance start --worktree <worktreeId> --cmd "echo hello && ls"
myworktree instance start --worktree <worktreeId>  # 启动一个可交互 shell instance
myworktree instance list
myworktree instance stop <instanceId>  # 仅限已结束的记录；停止运行中的实例请走 daemon（HTTP/MCP）

# config（每进程客户端 Token；daemonID 见启动输出）
mw config                                             # 交互式引导；选择明确的 daemon 目标
mw config get-auth --instance <daemonID>              # 查看 Token（掩码显示）
mw config get-auth --instance <daemonID> --reveal     # 显式显示完整 Token
mw config set-auth --instance <daemonID>              # 隐藏输入 + 二次确认
mw config clear-auth --instance <daemonID>            # 保留合法空 Token JSON
mw config regen --instance <daemonID>                 # 重新生成并显示新 Token
```

### `mw start` 参数解析

`mw start <flags>` 与裸 `mw <flags>` 等价：CLI 先移除 `start`，再解析相同的 listen、Portal、open、opencode 与 TLS flags。多余位置参数会明确报错，不再导致后续 flags 被静默忽略。例如，`mw --listen 127.0.0.1:0` 与 `mw start --listen 127.0.0.1:0` 选择相同监听地址，而 `mw start --listen 127.0.0.1:0 unexpected` 是用法错误。

```bash
# 启动并启用远程访问 + Portal（明确禁用 IPv6）
mw start --listen 0.0.0.0:0                     # LAN 访问，使用本进程独立 Token
mw start --listen 0.0.0.0:0 --portal-port 12346 # 自定义 Portal 端口
mw start --listen 0.0.0.0:0 --portal-port 0     # 仅禁用 Portal
```

## Tag 配置

Tag 会从以下位置合并加载：
- 全局：`$(os.UserConfigDir())/myworktree/tags.json`
- 项目：`$(os.UserConfigDir())/myworktree/<repoHash>/tags.json`

示例：

```json
{
  "tags": [
    {
      "id": "backend-dev",
      "command": "npm run dev",
      "preStart": "npm install",
      "cwd": "apps/backend",
      "env": {
        "NODE_ENV": "development"
      }
    }
  ]
}
```

加载时会在文件配置之前先合并内置默认模板（`dev`、`docs`、`review`，以及 Web 类型引用模板 `opencode-web`、`dsh-web`）：全局文件按 `id` 覆盖默认值，项目文件再按 `id` 覆盖全局文件。`GET /api/tags` 返回合并结果并按 `id` 升序排列。

在 **Start Instance → Terminal** 页签中，每个 PTY 模板渲染为一个并排的按钮，主标签为模板 `id`（`opencode-web` 和 `dsh-web` 不在此显示，分别从各自页签启动）。支持悬停的桌面端鼠标悬停可在 `title` 中看到完整命令及 `cwd` / `preStart` / 环境变量名摘要；在触摸/无悬停设备（`@media (hover: none)`，例如未接妙控键盘触控板的 iPadOS Safari，点按不会弹出 `title` 提示）上，按钮名称下方还会显示一行可见的命令副文案（超长时单行省略号截断），点选前即可看到模板会执行什么命令。读屏辅助通过 `aria-label` 获取完整未截断的 `<id> — <command>`（无命令模板则为纯 `id`）：

- 点选按钮会用模板的 `command` 回填 **Custom Command**、用模板 `id` 回填 **Name**，并以该模板作为提交的 `tag_id`。再次点击已选中的按钮可取消选中回到未选状态（`tag_id` 为空，输入框文字保留，与原下拉框选回 `-- select --` 一致）。
- 打开弹窗时**默认不选中任何模板**（Custom Command 与 Name 均为空）。若 Custom Command 也保持为空，点击 Start 会提交空 `tag_id` 并打开普通交互式 shell。
- 当 `tag_id` 非空时，后端使用模板自身的 `command`（及 `cwd`/`preStart`/`env`）启动，请求中手动修改的 `command` 会被忽略。若要运行临时输入的 Custom Command，请先再次点击已选按钮取消模板选中（使 `tag_id` 为空）。
- **OpenCode-Web** 与 **DSH-Web** 页签不受 Terminal 模板选择影响，始终提交各自的固定 `kind` 与 `tag_id`。

## 本地测试与 CI

建议在发起 PR 前先执行本地检查：

```bash
test -z "$(gofmt -l .)"
go test ./...
go build -o myworktree ./cmd/myworktree
go build -o mw ./cmd/mw
```

GitHub Actions（`.github/workflows/go-ci.yml`）会在以下场景运行：
- push 到 `develop` 和 `main`
- 目标分支为 `develop` 或 `main` 的 Pull Request（`opened`、`synchronize`、`reopened`、`ready_for_review`）
- 手动触发（`workflow_dispatch`，例如 `gh workflow run go-ci.yml --ref <branch>`）；手动触发要求默认分支（`main`）上的工作流已包含 `workflow_dispatch`

工作流会在 Ubuntu 和 macOS 上校验 `gofmt`，执行 `go test ./...`、浏览器层 Node 测试和限定范围的 `-race` 测试，运行收窄到 tag 专项用例的 `ttymetrics` / `viewportdebug` 测试，并构建两个二进制及其 tag 变体。同一 PR 有新运行时会自动取消该 PR 尚未完成的旧 `go-ci` 运行；push 和手动触发的运行不会被取消。`develop` 上的 push 导致 `go-ci` 失败时会新建或更新同一个跟踪 issue（标题 `develop go-ci CI failure tracking`），下一次 `develop` push 通过后自动关闭该 issue。

带 `v*` 标签的发布会触发 `.github/workflows/release.yml`，产出 darwin `amd64` / `arm64` 压缩包和 SHA256 校验文件。

## 远程访问

### 每进程 Token

每次 daemon 启动都会生成新的 64 位小写 hex `daemonID`，并且初始化自己的 `<os.UserConfigDir()>/myworktree/auth/<daemonID>.json`（`auth/` 为 `0700`，文件为 `0600`）。未提供 `--auth` 时，启动继承 `<os.UserConfigDir()>/myworktree/auth.json` 中的全局 Token；若全局 Token 为空，先生成并持久化全局值。显式 `--auth` 按原值使用，包括显式空值，且不修改全局文件。解析后的 Token 初始化当前 daemon 的进程文件，daemon 与 Portal 的启动横幅都会直接打印：`Remote access token: <token>`。

```bash
mw config get-auth --instance <daemonID>              # 默认掩码
mw config get-auth --instance <daemonID> --reveal     # 显式输出完整 Token
mw config set-auth --instance <daemonID>              # 推荐：隐藏输入 + 二次确认
mw config regen --instance <daemonID>                 # 显式输出完整 Token
mw config clear-auth --instance <daemonID>            # 保留 {"auth_token":""}，不删除文件
```

每个命令都必须且只能提供一个合法 `--instance`；缺失、重复或非法 ID 都是用法错误。操作只影响目标 daemon 的文件与远程会话，不影响其他 daemon 或 legacy 全局 `auth.json`。运行期加载只读：文件缺失、损坏、权限过宽、符号链接或非普通文件都会使认证状态不可用（新会话 `503`），不会自动生成或修复。

`--auth` 只初始化客户端 Token。`--opencode-auth` 只配置 opencode 上游密码；缺省或为空时生成独立内存随机凭据，绝不写入客户端 Token 文件。因此 `OPENCODE_SERVER_PASSWORD` 不再等于客户端 master token，dsh/Portal 客户端 gate 也只读取本 daemon authn 中心的当前快照，而不是上游凭据或启动快照。两个显式 flag 的值都会通过 argv 暴露给同机观察者；推荐自动初始化客户端 Token 后使用隐藏输入的 `set-auth --instance`，并且绝不把 Token 放进沙盒 argv、日志、截图或证据。自定义 Token 必须足够随机，因为泄露的签名 lease 可用于对弱 master token 做离线 HMAC 猜测。

### 热加载与浏览器会话

- daemon 无需重启即可发现自己的进程 Token 文件变化，读取路径绝不改写文件。轮换只撤销该 daemon 的旧远程连接；主站/dsh 固定 24 小时 Cookie 到期同样只断开其远程活跃页面。重新登录并刷新页面/iframe 后可连接**原实例**；实例进程、每实例 listener 和服务端历史保留，不会另起第二个实例，也不影响其他 daemon。
- 确认为空的 Token 对所有非 loopback 新会话 fail-closed：主站 API `401`、浏览器 `302` 到 `/login`、主站 `POST /login` `400`，dsh `401`，Portal 受保护路由 `401`、`/api/auth` `400`。非空 master 下的错误 Token 仍为 `401`；进程文件读失败在各 gate 返回 `503`。非 loopback 启动拒绝空/不可读 Token，loopback 保持既有信任模型。空/未知状态不签发 lease，也不新增 `WWW-Authenticate`。
- 浏览器只保存 per-daemon lease Cookie：`mw_main_<daemonID>_lease`、`mw_dsh_<daemonID>_lease`、`mw_portal_<daemonID>_lease`。主站/dsh 固定 24 小时；当前 Portal holder 的 lease 在每次 Cookie 认证成功后滑动续期 24 小时。旧版 `mw_token` 只清理，不迁移、不接受，因此升级后的浏览器或 daemon 重启（audience 更换）都需要重新登录。
- 主站首次 Token bootstrap 成功后会清除地址栏 Token，后续同源 API/WS/SSE 使用 lease Cookie。显式保存的 `?token=` 书签仍可在 master token 有效时申请新 lease。同一 daemon 的多个标签页共享并替换同用途 Cookie，已建连接仍按原 expiry 断开；不同 daemon 使用不同 Cookie 名，不再相互覆盖。
- Cookie 按 **host 而非端口**发送。同 host 其他端口上的恶意服务可以收到 `mw_*` lease 并重放给原 daemon；per-daemon 名称和 purpose/audience 只防覆盖与跨 daemon 认证，不提供跨端口保密。需要消除该残余风险时，应使用独立 hostname 或等价部署边界。
- Portal 登录只接受当前 holder 所属 daemon 的 Token，成功时同时种下该 holder 的 Portal lease 与同一 daemon 的 main lease，因此 **self** Open 不再需要第二次输入 Token。portal purpose 的 lease 本身仍不能访问主站/dsh，main lease 不随 Portal 请求滑动续期，Portal 登录也不签发 dsh 或其他 daemon 的 lease。external daemon 继续独立认证：Portal 不读取、验证或代签其他 daemon 的 token/lease。Portal 登出只清自己的 Portal lease 和 legacy `mw_token`，不清任何 daemon 的 main/dsh Cookie（含 self main lease，它在自己的到期/撤销边界内继续有效），也不清其他 daemon 的 Portal Cookie。

### 升级、关闭与残留文件

启动新版本前停止旧 daemon 与旧 Portal；不保证新旧版本混跑时认证域兼容。启动默认继承 legacy 全局 `auth.json` 中的 Token，全局值为空时生成并持久化；显式 `--auth` 与实例配置写入不修改全局文件。全局 Token 不会被自动清空或删除，`log_buffer_bytes` 等既有非 auth 配置仍使用该文件。进程级 Token 覆盖不能隔离同一 OS 用户下的恶意进程。

graceful Shutdown 停止新请求、join Token loader 使用方，普通 HTTP 最多等待 5 秒，长连接不等待自然结束。只有成功关闭才删除本 daemon 的 Token 文件；超时/错误或崩溃会留下 0600 文件，graceful 错误路径只记录不含 Token 的警告。操作员确认所属进程已经退出后可清理残留文件，其他 daemon 绝不自动删除。`--portal-port 0` 只关闭 Portal 注册/监听，不改变进程 Token 生命周期。

### Portal 仪表板

`mw start --listen 0.0.0.0:0` 会在端口 `12345` 启动 **Portal 仪表板**（可通过 `--portal-port` 自定义）。仪表板功能：

- 自动发现跨仓库注册的 daemon。当前 holder 的 **self** 行保留既有详情；其他进程均为 **external**，只显示名称、固定“详情未共享”说明、独立登录提示和可达时的 Open。external 的 PID、路径、hash、instance ID、启动时间、alive 与其他详情由服务端省略，不是仅用 CSS 遮罩。
- Portal 与 daemon 登录页各显示一行英文项目提示——`This Portal belongs to <脱敏项目>.` 与 `Currently signing in to project <脱敏项目>.`——只展示当前 holder/daemon 自身项目目录名的脱敏形式（不含完整项目名、路径、daemonID、token、复制按钮或取 token 命令）；原 `Enter your auth token to continue` 副标题已移除。该提示用于长期运行后识别项目，不是认证输入。
- Open 使用当前页面 protocol/hostname 与 `open_port`，在新窗口打开固定 `/` URL，带 `noopener noreferrer` 和 no-referrer，不带 query、fragment、token、lease、handoff、postMessage 或自动 SSO。**self** Open 在该 main lease 有效期间通过 Portal 登录时种下的 main lease 直接进入 holder 主站；若 main lease 缺失、过期或被撤销，主站仍显示自己的登录页。**external** Open 仍要求目标 daemon 自己的登录，除非浏览器已有该目标自己的有效 main lease。`/s/<repo-hash>/` 反向代理仍未实现。
- 仪表板 API 仅使用当前 holder 的 **HttpOnly lease Cookie**（`mw_portal_<daemonID>_lease`）认证；旧版 `mw_token` 会被清除且不再接受，main/dsh lease 也不能认证仪表板。`/api/*?token=` 仍是无状态 master-token API 调用，不建立浏览器会话；请通过显式仪表板登录建立会话。
- 显式仪表板登录只为当前 holder daemon 种下 `mw_portal_<daemonID>_lease` 与 `mw_main_<daemonID>_lease`，绝不为 external 行所属 daemon 签发 lease：Portal 不读取或验证 external token，self main 的 audience 由服务端接线固定而不是取自 registry 行。
- holder 迁移后，旧 holder 的 Portal lease 在新 holder 处失效；必须使用新 holder 所属 daemon 的 Token 重新登录，以计算新的唯一 self 行，且只种下新 holder 自己的 portal/main lease。
- 登录/登出端点采用 **CSRF 防护**（double-submit cookie 模式）。Portal lease 具备 24 小时**滑动过期**机制（每次 Cookie 认证成功后刷新）；这些请求不续 self main lease，Bearer/query master-token API 调用也不续期。
- 登出只清当前 Portal lease 和 legacy `mw_token`，绝不清任何 daemon 的主站/dsh Cookie，也不清其他 daemon 的 Portal Cookie。因此 Portal 登出后 self main（及 external 的 main/dsh）会话在各自到期或 token 撤销前仍然有效。

设置 `--portal-port 0` 仅关闭 Portal 注册/监听：该 daemon 不会出现在其他 Portal 列表中，且自身 Token 生命周期不变。

### Tailscale HTTPS

> **说明**：自动 `tailscale serve` 配置功能**当前已禁用**，原因是 macOS 上 Tailscale 1.98 CLI 存在 bug：`tailscale serve --bg` 返回成功但实际未配置代理。相关代码存在于 `internal/portal/portal.go` 中但未接入正式代码路径。用户仍可通过 Tailscale IP（`http://100.x.x.x:12345`）经 WireGuard 隧道安全访问 Portal。待 Tailscale 修复上游 bug 后将重新启用自动 `tailscale serve` 管理功能。

### 网络安全

| 访问路径 | 协议 | 加密层级 |
|----------|------|----------|
| 实例直连（本地/LAN IP） | `http://203.0.113.10:PORT` → 实例（文档示例） | 无（仅 LAN 可及） |
| 实例直连（Tailscale IP） | `http://100.x.x.x:PORT` → 实例 | WireGuard 隧道加密 |
| 仪表板 + 实例直连（本地/LAN） | `http://host:12345` → 直接链接到 `http://host:PORT` | 无（仅 LAN 可及） |
| 仪表板 + 实例直连（Tailscale IP） | `http://100.x.x.x:12345` → 直接链接到 `http://100.x.x.x:PORT` | WireGuard 隧道加密 |
| `tailscale serve` 域名（已停用） | 计划中的 HTTPS 域名访问 | 启用后为 Let's Encrypt TLS + WireGuard |

> **说明**：Tailscale 的 WireGuard 隧道已对网络层加密。仅通过 `tailscale serve` 域名访问时使用应用层 HTTPS（Let's Encrypt 证书）。

## 已知限制

### 专用 Reasonix Web 实例已移除（issue #160）

专用的 `kind: "reasonix"` Web 实例**已移除**：创建实例对话框不再有 Reasonix 页签，`POST /api/instances` 的 `kind: "reasonix"` 由既有 unknown-kind 路径拒绝（`400`），`GET /rx/<id>/…` 返回 `404`，实例响应也不再带 reasonix 的 `web_url`。移除前遗留的 `kind: "reasonix"` 记录会在下一次 daemon 启动时一次性退休，退休前先把 `state.json` 复制为 `state.json.reasonix-removal.backup`；`~/.reasonix` 与自定义 Reasonix home 一律不触碰（机制见 `docs/ARCHITECTURE.md` §4.2）。

自行安装的 Reasonix CLI/TUI 仍可用普通终端实例（带该命令的 Tag 模板）运行——这条路径没有变化，移除的只是专用 Web 集成。

### dsh-web 远程访问

对具备远程能力的 dsh，dsh-web 实例的远程访问（LAN/Tailnet）已不再被阻断：每实例反代在 `/api/remote.mux` 提供 WS↔SSE 桥（SSE 下行 + POST 上行，帧级透传），并在远程模式 + 具备远程能力时向上游 `index.html` 注入一个 `<script>` 标签的 shim，仅对 mux 路径替换 `window.WebSocket`——优先走原生 WebSocket，1000 ms 探测超时后透明回退到桥。在静默丢弃 WebSocket 升级的网络路径上，这次探测会让首次连接最多多花约 1 秒，之后由桥接管。Start Instance 对话框会探测 `GET /api/dsh/capability`，dsh 低于 `minRemoteVersion`（0.2.0）时禁用远程 Start 并显示英文"版本过低"提示；loopback 访问在整个受支持的 0.2.x 区间继续可用。另外，dsh 的浏览器会话认证（launch token → `dsh-auth-*` cookie，≥ 0.1.2 引入，0.2.0 上不变——`GET /?token=` 仍返回 303 + `Set-Cookie`）由每实例代理中转，浏览器不会接触到 dsh 凭据。

### dsh-web 需要 dsh 0.2.x

内嵌集成**只面向 dsh 0.2.x**（`minVersion = 0.2.0`，advisory 区间 `[0.2.0, 0.3.0)`，npx pin `0.2.0-rc.2`）。dsh 0.2.0 对 RPC wire 做了两处破坏性改动，驱动只说新形态：

- **endpoint 段是 `<namespace>/<method>`**——`POST /api/workspace/create`、`POST /api/session/create`、`POST /api/subagents/prompt`（注意 subagent 命名空间是**复数**）。信封的 `method` 字段仍须与 URL-path endpoint 一致；0.1.x 的点号名（`workspace.create`）现在一律 404。
- **每个 verb 的唯一对象参数嵌套在 `payload.args.request`**——`{type:'client-request', rpcId, method:'workspace/create', payload:{args:{request:{path:…}}}}`。信封本身与 `{ok, value}` 应答形态不变。

launcher 另外会传 **`--no-open`**（issue #84）：dsh 0.2.x 每次启动都会拉起宿主默认浏览器，而 SPA 是 iframe 内嵌的，于是每个实例 Start 都会多开一个游离标签页。它跟在 `--port 0` 之后、与其他 web-app 选项分在一组——launcher 选项（`--patch`）必须保持前置（见 `docs/plans/dsh-native-ui/PLAN.md` §踩坑 11）。

### dsh-web 会话跨进程只有快照（dsh 上游问题）

dsh-web 实例与终端直接运行的 `dsh` 共享真实的 `~/.dsh/sessions` 会话池，所以终端里的会话在嵌入 UI 中**可见、可打开**——但只是**打开那一刻的快照**。实时更新只广播给正在写该会话的进程（跑 agent 的那个终端 dsh），嵌入 UI 永远不会刷新它：dsh 没有跨进程同步机制（无文件监听、无轮询）。这是 dsh 的"单进程写者"会话模型，不是 myworktree 的缺陷。

更严重的是：**第二个 dsh 进程打开一个正在被活跃写入的会话，会损坏它的日志**（dsh 上游 bug，即使没有 myworktree 也会发生）：会话构造器会追加一个无保护的 `session/end-seed` 事件（seq = 日志长度），与写入者的下一个事件撞 seq，永久破坏日志，之后所有其他进程读取都会报 `corrupt session log: seq gap in committed region`。**请避免打开另一个 dsh 进程正在活跃工作的会话**。完整源码证据、磁盘级取证与复现步骤见 `docs/plans/dsh-native-ui/CROSS-PROCESS-SESSION.md`。

## License
MIT 协议，详见 [LICENSE](./LICENSE)。

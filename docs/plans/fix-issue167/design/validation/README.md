# Issue #167 T29 真实页面设计对照截图索引

> 来源：沙盒真实 daemon（后端真实状态机 + 沙盒受控上游 double 合成页面）+ 1 个真实 Chrome（headless，CDP 驱动）实际页面截图。所有截图均由后端真实生命周期状态推进产生（前后 API 状态夹击一致），**未改 DOM 伪造状态**。所有上游嵌入页内容为沙盒中性合成卡片，不含 token、租约值、真实路径、主机名、账户名或会话正文；仅裁切主工作区（不截侧栏，因此不含工作区真实路径）。详细证据与状态序列见 [`../VALIDATION.md`](../VALIDATION.md)。

| 文件名 | 状态与主题 | 后端状态 / 验证要点 |
|---|---|---|
| `01-starting-t0-light.png` | Starting t≈0 浅色 | `starting`，`Restarting`/`Starting` 蓝弧旋转，`animationName=opencode-loading-spin` |
| `02-starting-reduced-motion.png` | Starting reduced-motion 浅色 | `starting`，图标保持圆环弧，`getComputedStyle(...).animationName == "none"` |
| `03-starting-mid-dark.png` | Starting 深色 | `starting`，深色主题 token、蓝弧、`elapsed` 文本正常 |
| `04-starting-t20-light.png` | Starting 精确 t=20s 浅色 | 由服务端 `created_at` 精确计算在 `floor((now-created_at)/1000) == 20` 帧拍摄，面板显示 `elapsed: 20s` |
| `05-running-ready-light.png` | Running / frame ready 浅色 | `running`，iframe 展示且无 loading 卡重叠，无远程缺凭证误报，仅 Stop 可用 |
| `06-running-ready-dark.png` | Running / frame ready 深色 | 同上深色主题 |
| `07-running-frame-loading-light.png` | Running + 文档 loading 浅色 | 后端保持 `running`（标签绿点），iframe `frameHidden=true`、`navState=loading`，仅整块 `Loading interface…` 卡 |
| `08-unhealthy-light.png` | Unhealthy 浅色（v3 最终基线对齐版真机实拍） | `unhealthy` 琥珀圆点，顶部左 22px 图标＋右侧 14px 基线对齐文字（标题+说明同行，`last_error` 第二行），下方保留 iframe 且零重叠 |
| `09-unhealthy-dark.png` | Unhealthy 深色（v3 最终基线对齐版真机实拍） | 同 08 深色主题，截图前后 API 均为 `unhealthy`，基线对齐偏移 0px |
| `10-stopping-attempt1-light.png` | Stopping（健康运行停止、无 `last_error`）浅色（v3 真机实拍） | `stopping`（`user_stop`），浅蓝左图标横幅（无错误时只一行说明，符合自适应 1～2 行规则），下方旧页 `opacity: 0.55` 且 `pointer-events: none`，`Retry Stop` disabled |
| `11-stopping-attempt1-dark.png` | Stopping（无 `last_error`）深色（v3 最终基线对齐版真机实拍） | 同 10 深色主题，截图前后 API 均为 `stopping`，标题与说明 14px 基线对齐 |
| `12-stopped-light.png` | Stopped 浅色 | `stopped`，静态空心环（`animationName` 无、`iconData=stopped`），Start/Delete 可用，无 Stopped 以外残留标题 |
| `13-stopped-dark.png` | Stopped 深色 | 同上深色主题 |
| `14-stopped-reduced-motion.png` | Stopped reduced-motion | 静态图标，`animationName` 无动画 |
| `15-failed-light.png` | Failed 浅色（真实 preStart 失败） | `failed`，静态环＋叉，展示真实 `last_error`（`preStart failed: exit status 7`），Start/Delete 可用 |
| `16-failed-dark.png` | Failed 深色 | 同上深色主题 |
| `17-exited-0-light.png` | Exited（exit_code=0）浅色 | `exited`，静态环＋箭头，`exit code: 0` 文本存在，Start/Delete 可用 |
| `18-exited-0-dark.png` | Exited 0 深色 | 同上深色主题 |
| `19-exited-7-light.png` | Exited（exit_code=7）浅色 | `exited`，`exit code: 7` 文本存在，非 0 退出码区分正确 |
| `20-exited-7-dark.png` | Exited 7 深色 | 同上深色主题 |
| `21-exited-0-narrow-320.png` | 窄屏 320px Exited 0 | 工作区宽 318px，`wsOverflowX=0`、按钮无横向溢出、文字无重叠 |
| `22-failed-narrow-320.png` | 窄屏 320px Failed | 同上窄屏无溢出、无文字重叠，长错误内部换行 |
| `23-starting-narrow-320.png` | 窄屏 320px Starting | 同上；标签条按 T01 设计保留原有横向滚动窄屏行为（不重新设计） |
| `24-replacement-restarting-light.png` | Replacement 新页 `Restarting`（标签页 1） | 标签页 1 点 Start 触发替换后进入新 ID，`Restarting dsh-web…`、无旧 Stopped 残留；邻居 `nbr` 未受扰动 |
| `25-replacement-page2-continued.png` | 同一次替换的自动接续（标签页 2） | 标签页 2 自然 2s 刷新在 **1146ms** 自动接续到同一新 ID（`5aa61b4fce3a`），同样 `Restarting dsh-web…` |

补充同步取证状态图（存于沙盒临时证据目录，不计入上述 25 张正式账本）：
- T27 真实 60s ready timeout `Failed` 图：`t27-ready-timeout-failed.png`
- T27 daemon 崩溃恢复诊断（含 `Final result before the previous daemon restart is unconfirmed.`）：`t27-recovery-user_stop-verified.png`、`t27-recovery-start_cancel-verified.png`、`t27-recovery-failure_teardown.png`

**关于 `Stopping 失败 Retry（stop_attempt_failed=true）` 专用截图格**：如上 `VALIDATION.md` T27-2 所述，外部无产品探针无法触发第一次 `Kind.Stop` 真实错误并置 `stop_attempt_failed=true`，故该格标 **Not verified（未用改 DOM 的假截图顶替）**，由已跑绿的 `-race` 承接单测与前端 C3 合同覆盖。

> 沙盒临时目录说明：文中提到的原始沙盒目录 `<sandbox>`（位于主机临时目录，按仓库规则不在提交中写真实路径）已在 T32 完成验收与截图归档后连同沙盒 daemon/浏览器、临时配置根、假 token、二进制与缓存一并删除；沙盒监听端口与测试 CDP 端口均已释放。本目录内保存的 25 张 PNG 与账本描述为正式留存证据。

# myworktree 主 UI 设计文档

本目录是主 UI、终端辅助 UI 与 Portal 响应式的**持续改进设计真源**。后续设计修改只在这里进行；表中活跃稿均以 `.figcraft` 为当前编辑源，Pen 原稿集中保存在 `archived/`，仅供追溯。`docs/plans/` 下的同名内容保持原路径不动，作为历史计划与历史评审记录，不再修改。

## 设计源与产物

| 范围 | 设计真源 | 导出 / 预览 | 当前状态 |
| --- | --- | --- | --- |
| Issue #116 / #100 主 UI 响应式、状态化动作与高度契约 | [sidebar-states.figcraft](sidebar-states.figcraft)；当前视觉标杆：[preview-safe-area.html](preview-safe-area.html) | 本目录 16 张 PNG；[preview-responsive.html](preview-responsive.html) | FigCraft 已按 safe-area 基线复刻；2026-12-26 仅将 `desktop-action-states`（`id=140`）画板同步为 v2 顶栏纯按钮状态机并从源重出 `desktop-action-states.png`（`2880×2706`，scale 2），其余 15 个画板与 15 张 PNG 未改动、未重出 |
| 全站按钮异步 Busy UX 与顶栏纯按钮状态机 | [button-busy-ux/button-busy-ux.figcraft](button-busy-ux/button-busy-ux.figcraft) | `button-busy-ux/` 内 8 张 PNG：`notes-decisions`、`component-button-states`、`header-instance-actions-matrix`、`header-narrow-coarse`、`modal-start-and-dsh`、`worktree-actions-busy`、`llm-and-misc-buttons`、`local-instant-and-excluded`（均 scale 1 从正式源 `export`） | 2026-12-26 owner T03 APPROVE、T04 正式归档；2026-12-27 收尾同步最终实现（Stop S1 5s / 超时一次非阻塞 `refresh()` / 终端 Stop 点击当帧与 `stopping` 置灰；Delete 刷新≤5s、30s 必解锁、报错先对账、Safari 伪元素自愈、Retry 解锁后恢复焦点），仅重出 `notes-decisions` 与 `header-instance-actions-matrix` 两张 PNG，其余 6 张未动；`info` 重开 1 页 / 8 画板 / 1530 nodes / `missingFonts=[]`；全站按钮 busy 组件参数与 L0/L1/L2 细则唯一正式真源，`docs/plans/button-busy-ux/` 仅保留计划与迭代评审档案 |
| 终端 quick-keys 及其与主壳层的契约 | [quick-keys/quick-keys-panel.figcraft](quick-keys/quick-keys-panel.figcraft) | `quick-keys/` 内 7 张 PNG | FigCraft 已复刻；既有 7 张 PNG 未随迁移重出 |
| Issue #118 Portal 响应式 | [portal-responsive.figcraft](portal-responsive.figcraft) | 本目录 10 张 PNG；历史稿在 [archived/portal-responsive.pen](archived/portal-responsive.pen) 及原 `docs/plans/fix-issue116/design/` 路径 | FigCraft 已复刻；既有 PNG 未随迁移重出 |
| Issue #139 Portal 进程边界与最小元数据 | [portal-process-scope/portal-process-scope.figcraft](portal-process-scope/portal-process-scope.figcraft) | `portal-process-scope/` 内 4 张 PNG：notes-decisions、scene-holder-self-and-external、scene-external-open、scene-narrow-external | 2026-12-17 T04 仲裁 APPROVE；`docs/plans/fix-issue139/design/` 保留计划/评审记录 |

顶栏动作状态的两个真源分工：`button-busy-ux/button-busy-ux.figcraft` 承载全站按钮 busy/disabled/spinner/reduced-motion 完整矩阵与逐面契约；`sidebar-states.figcraft` 的 `desktop-action-states` 画板同步顶栏 4 固定按钮（`Start`/`Stop`/`Retry Stop`/`Delete`）在七态、`starting`/`stopping` 各阶段与 fail-closed 下的组合对照（无顶栏 `Starting…`/`Stopping…` 状态文字，`#instance-state-text` 已移除），并指向 `button-busy-ux/` 查组件细则。模拟稿中 `Start` 的绿底仅用于 `.primary` 变体或强调示意；产品 `restart-btn` 保留既有 `instance-action-start` class 与默认浅底深字配色（busy spinner 取 `currentColor`），`delete-btn` 保留 `.danger` 红字浅底，实施时不因示意图给 `restart-btn` 加 `.primary`。2026-12-26 首次归档的完整哈希、`info` 与导出证据见 [button-busy-ux 评审与归档记录](../docs/plans/button-busy-ux/design/README.md)（历史档案不回写）。2026-12-27 收尾同步后变动文件 SHA-256（其余 6 张 PNG 哈希与首次归档一致）：
- `button-busy-ux/button-busy-ux.figcraft`：`f27a5543a198815cf95e8ebd78b5a7dba07d38bc73158265ebfa9e114f5ad9f7`
- `button-busy-ux/notes-decisions.png`：`55aafb936ccef9291f0732a7616056cfa89576c60f036a30e322b523af1a0bf5`
- `button-busy-ux/header-instance-actions-matrix.png`：`924bcc5930d31d8ac3d027722bb75665473ce9629a57432fd1875c4fae3011bd`

## 维护纪律

1. **只改设计真源，再重出 PNG。** 不直接修图，不用后期缩放冒充重新导出；本次仅转换设计源并按已确认 safe-area 基线复刻，既有 PNG 尚未重出。
2. 表中活跃稿遵循 [AGENTS.md](../AGENTS.md) 的 FigCraft 调用约定：agent 默认使用直接 CLI 的 `mcp --headless` 与受限读写根；保存后用 `figcraft-cli info` 重开检查，视觉改动用 `export` 实际重出 PNG。
3. `archived/` 中的 Pen 原稿与 `docs/plans/` 历史稿不再作为活跃编辑源；历史 Pen 导出使用 **0.3.11**，通过 `pen interactive` 校验、查询 frame id、导出并保存。
4. `preview-safe-area.html` 是当前已确认的视觉标杆：真实四向 `env()`、共同内容壳圆角裁切、贴底 safe-area 色 Transport 与状态胶囊。`preview-responsive.html` 保留为旧交互演示；两者都不是 visualViewport、iPadOS 或真机高度证据。
5. 实施若偏离稿件，先回改本目录设计源并记录原因，再改代码。PR1 / PR2 / PR3 仍需按计划通过设计评审门禁。
6. 旧 plans 中的设计稿只用于追溯；若需继续演进，把变更落到本目录，不回写历史文件。

完整帧清单、实际导出尺寸、验证结果与评审检查项见 [EXPORT-MANIFEST.md](../docs/plans/fix-issue116/design/EXPORT-MANIFEST.md)。总体实施计划见 [PLAN.md](../docs/plans/fix-issue116/PLAN.md)。

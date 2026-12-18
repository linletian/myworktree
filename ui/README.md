# myworktree 主 UI 设计文档

本目录是主 UI、终端辅助 UI 与 Portal 响应式的**持续改进设计真源**。后续设计修改只在这里进行；表中活跃稿均以 `.figcraft` 为当前编辑源，Pen 原稿集中保存在 `archived/`，仅供追溯。`docs/plans/` 下的同名内容保持原路径不动，作为历史计划与历史评审记录，不再修改。

## 设计源与产物

| 范围 | 设计真源 | 导出 / 预览 | 当前状态 |
| --- | --- | --- | --- |
| Issue #116 / #100 主 UI 响应式、状态化动作与高度契约 | [sidebar-states.figcraft](sidebar-states.figcraft)；当前视觉标杆：[preview-safe-area.html](preview-safe-area.html) | 本目录 16 张 PNG；[preview-responsive.html](preview-responsive.html) | FigCraft 已按 safe-area 基线复刻；既有 PNG 未随迁移重出 |
| 终端 quick-keys 及其与主壳层的契约 | [quick-keys/quick-keys-panel.figcraft](quick-keys/quick-keys-panel.figcraft) | `quick-keys/` 内 7 张 PNG | FigCraft 已复刻；既有 7 张 PNG 未随迁移重出 |
| Issue #118 Portal 响应式 | [portal-responsive.figcraft](portal-responsive.figcraft) | 本目录 10 张 PNG；历史稿在 [archived/portal-responsive.pen](archived/portal-responsive.pen) 及原 `docs/plans/fix-issue116/design/` 路径 | FigCraft 已复刻；既有 PNG 未随迁移重出 |
| Issue #139 Portal 进程边界与最小元数据 | [portal-process-scope/portal-process-scope.figcraft](portal-process-scope/portal-process-scope.figcraft) | `portal-process-scope/` 内 4 张 PNG：notes-decisions、scene-holder-self-and-external、scene-external-open、scene-narrow-external | 2026-12-17 T04 仲裁 APPROVE；`docs/plans/fix-issue139/design/` 保留计划/评审记录 |

## 维护纪律

1. **只改设计真源，再重出 PNG。** 不直接修图，不用后期缩放冒充重新导出；本次仅转换设计源并按已确认 safe-area 基线复刻，既有 PNG 尚未重出。
2. 表中活跃稿遵循 [AGENTS.md](../AGENTS.md) 的 FigCraft 调用约定：agent 默认使用直接 CLI 的 `mcp --headless` 与受限读写根；保存后用 `figcraft-cli info` 重开检查，视觉改动用 `export` 实际重出 PNG。
3. `archived/` 中的 Pen 原稿与 `docs/plans/` 历史稿不再作为活跃编辑源；历史 Pen 导出使用 **0.3.11**，通过 `pen interactive` 校验、查询 frame id、导出并保存。
4. `preview-safe-area.html` 是当前已确认的视觉标杆：真实四向 `env()`、共同内容壳圆角裁切、贴底 safe-area 色 Transport 与状态胶囊。`preview-responsive.html` 保留为旧交互演示；两者都不是 visualViewport、iPadOS 或真机高度证据。
5. 实施若偏离稿件，先回改本目录设计源并记录原因，再改代码。PR1 / PR2 / PR3 仍需按计划通过设计评审门禁。
6. 旧 plans 中的设计稿只用于追溯；若需继续演进，把变更落到本目录，不回写历史文件。

完整帧清单、实际导出尺寸、验证结果与评审检查项见 [EXPORT-MANIFEST.md](../docs/plans/fix-issue116/design/EXPORT-MANIFEST.md)。总体实施计划见 [PLAN.md](../docs/plans/fix-issue116/PLAN.md)。

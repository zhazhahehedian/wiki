# 任务看板与 Codex 派活规范

本仓库采用轻量的三阶段文件看板（`todo` / `inprocess` / `completed`）管理新需求与派发给 Codex 等执行 Agent 的工作任务；长期有效的设计规格放在 [docs/specs/](../specs/)，不再使用 `docs/superpowers/`。

## 目录语义

| 目录 | 含义 | 状态迁移规则 |
|---|---|---|
| `docs/tasks/todo/` | 已明确需求、边界与验收标准的待执行任务卡 | 派发给 Codex 认领开工时，用 `git mv` 移入 `inprocess/`，并更新卡片头部状态与负责人 |
| `docs/tasks/inprocess/` | 正在执行中的任务卡 | 执行过程中记录关键决策、迁移编号、阻塞项与分步勾选进度 |
| `docs/tasks/completed/` | 已实现、完成约定验证并合入（或待发版）的归档任务卡与历史交接 | 完成验收后补充「交付与验证摘要」，用 `git mv` 从 `inprocess/` 移入 `completed/` |

## 任务卡命名与结构

- 文件名：`YYYY-MM-DD-<kebab-slug>.md`（必要时可带顺序前缀，如 `01-`、`02-` 表示依赖顺序）。
- 每张任务卡必须自包含，确保 Codex 在全新会话中只读 `AGENTS.md`、`CLAUDE.md` 与该任务卡即可开工：
  1. **元信息头**：状态（`todo` / `inprocess` / `completed`）、优先级、依赖关系、预计迁移编号、建议分支名。
  2. **背景与目标**：解决什么用户问题，明确做什么与**明确不做什么（Out of Scope）**。
  3. **现状代码锚点**：准确列出相关后端/前端文件、最新迁移版本与已有契约。
  4. **架构与契约设计**：数据库迁移（up/down）、API 请求/响应与错误码、权限与安全边界、前端交互与组件落点。
  5. **实施拆分清单**：按后端存储 → 领域服务 → HTTP/API → 前端 → 文档的顺序给出清晰检查项。
  6. **验收与验证门槛**：区分单元/隔离库测试、前端测试/typecheck/build 与真实模型/真实账号验收，严格遵守 `CLAUDE.md` 验证口径。
  7. **给 Codex 的执行提示词（Prompt）**：可直接复制给 Codex 启动执行的精简指令。

## 约束提醒

- 执行任何任务前必须先阅读根目录 [AGENTS.md](../../AGENTS.md) 与 [CLAUDE.md](../../CLAUDE.md)。
- 严禁修改已提交的旧迁移；新 schema 变更一律按当前最大迁移号递增（当前已用至 `0024`，见 `backend/internal/repo/migrations/`）。
- sqlc 输入改动后必须重新执行 `sqlc generate`，禁止手改 `backend/internal/repo/generated/`。
- 多张任务卡若都涉及数据库迁移，**认领时确认实际最新迁移号**，避免并行任务抢占同一编号。

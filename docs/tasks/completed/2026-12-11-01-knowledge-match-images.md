# 任务卡：知识库问题命中返回文档图片（DOCX 原图持久化与鉴权返回）

- **状态**：`completed`
- **优先级**：P1（用户直提需求）
- **建议分支**：`feat/knowledge-match-images`
- **预计迁移**：`0025_knowledge_version_images.sql`（认领开工时请核对 `backend/internal/repo/migrations/` 当前最大编号，严禁覆盖已有编号）
- **依赖关系**：无前置任务依赖；可与 `02-knowledge-eval-attribution` 并行设计，但需协调数据库迁移编号避免冲突

---

## 1. 背景与目标

当前知识库已于 2026-11-10 实现 DOCX 嵌入式图片的视觉模型转写（`qwen3.7-plus`），将图片内容转为可检索文本，但转写完成后原图二进制即被丢弃（`p.images = nil`），检索接口只返回纯文本片段。

实际业务调用知识库（如飞书机器人、客服/FAQ 问答）时，用户希望：**问题命中答案后，把文档中对应的操作截图/流程图一并返回给调用方展示**。

### 本次目标（In Scope）
1. **DOCX 原图持久化**：索引阶段将 DOCX 中有效、非装饰性图片存入 MinIO（版本级不可变对象），并将图片元数据与位置/章节信息原子写入 PostgreSQL。
2. **检索命中关联图片**：`POST /api/v1/knowledge/search`（机器调用）与 `POST /api/v1/knowledge/test-search`（人员测试）的 `matches[]` 新增 `images` 字段，按「直接关联 + 同 FAQ/同小节（Heading）关联 + 无标题临近段兜底」返回命中片段对应的图片元信息与平台鉴权取图路径。
3. **平台鉴权取图接口**：新增受权限实时校验、版本/删除一致性保护的图片读取接口，**绝不暴露 MinIO 原始路径或未鉴权公开 URL**。
4. **前端展示**：在 `/hub/knowledge/search` 检索测试结果与文档版本预览抽屉中展示命中的文档图片缩略图与放大预览。

### 明确不做（Out of Scope）
- 暂不改动 Markdown / PDF 的图片提取与阻断策略（后续按需扩展）。
- 不返回未鉴权的 MinIO 公开链接或外部可转发的长期预签名 URL。
- 不在本平台实现对话回答生成（继续由外部业务系统负责拼装文本与图片渲染）。

---

## 2. 现状代码锚点

执行前请先阅读 `AGENTS.md`、`CLAUDE.md` 与 `docs/knowledge-api.md`，重点检查以下文件：

- **解析与图片识别**：
  - `backend/internal/knowledge/parse.go`（`parseDOCX` 中 `addImage` / `flushPending` 已提取 `docImage{index, paragraph, alt, key, data, problem}` 并给图片块打上 `b.Locator.Heading = heading`）
  - `backend/internal/knowledge/images.go`（`resolveImages`、`prepareImage` 已做格式检测、GIF→PNG 转换、装饰图过滤、`maxRecognizedImages=200`、`maxImageBytes=10 MiB`）
  - `backend/internal/knowledge/service.go`（`Process`、`Upload`、MinIO `ports.ObjectStorage` 调用）
  - `backend/internal/knowledge/retrieval.go`（`retrieve` 末段 `s.Repo.Recheck` 后返回最终 `matches`）
  - `backend/internal/knowledge/model.go`（`Match`、`Preview`、`Version`、`Repository` 接口）
- **数据层与迁移**：
  - `backend/internal/repo/migrations/0016_knowledge_service.sql`
  - `backend/internal/repo/migrations/0024_knowledge_application_owner.sql`（当前最新迁移）
  - `backend/internal/repo/knowledge_repository.go`（`Publish`、`Recheck`、`Preview`、`loadViewer`、`access`）
  - `backend/internal/repo/queries/` 与 `backend/internal/repo/generated/`（只改 SQL 后运行 `sqlc generate`，禁止手改 `generated/`）
- **HTTP 与路由**：
  - `backend/internal/http/knowledge_handler.go`
  - `backend/internal/http/router.go`（注意机器检索 `/api/v1/knowledge/search` 与登录态 `/api/v1/knowledge/test-search` 的路由隔离模式）
- **前端**：
  - `frontend/lib/api/knowledge.ts`
  - `frontend/components/knowledge/knowledge-search.tsx`
  - `frontend/components/knowledge/version-preview.tsx`

---

## 3. 架构与契约设计

### 3.1 数据库迁移（`0025_knowledge_version_images.sql`）

新增 `knowledge_version_images` 表，并同时编写完整的 `-- +goose Up` 与 `-- +goose Down`：

```sql
-- +goose Up
CREATE TABLE knowledge_version_images (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  version_id UUID NOT NULL REFERENCES knowledge_versions(id) ON DELETE CASCADE,
  image_index INT NOT NULL CHECK (image_index > 0),
  object_key TEXT NOT NULL,
  mime_type TEXT NOT NULL CHECK (mime_type IN ('image/png','image/jpeg','image/webp','image/bmp','image/tiff')),
  size_bytes BIGINT NOT NULL CHECK (size_bytes > 0),
  width INT NOT NULL DEFAULT 0 CHECK (width >= 0),
  height INT NOT NULL DEFAULT 0 CHECK (height >= 0),
  sha256 TEXT NOT NULL,
  alt_text TEXT NOT NULL DEFAULT '',
  heading TEXT NOT NULL DEFAULT '',
  paragraph INT NOT NULL DEFAULT 0 CHECK (paragraph >= 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (version_id, image_index)
);
CREATE INDEX knowledge_version_images_lookup_idx
  ON knowledge_version_images (version_id, heading, paragraph, image_index);

-- +goose Down
DROP TABLE knowledge_version_images;
```

### 3.2 DOCX 图片持久化边界

1. **章节归属保留**：在 `parse.go` 的 `flushPending()` 中，给对应 `p.images[b.image-1]` 记录当前生效的 `heading`（与文字块完全一致，包括 FAQ 章节路径，例如 `"WMS与SAP集成 / 【Q1.1】..."`）。
2. **尺寸与格式归一化**：扩展 `prepareImage(data []byte)` 返回 `(mime, out, width, height, problem, decorative)`；GIF 仍转为 PNG，仅允许白名单位图（`image/png`、`image/jpeg`、`image/webp`、`image/bmp`、`image/tiff`），拒绝 SVG/EMF/WMF。
3. **装饰图与无视觉模型场景**：
   - `prepareImage` 判定的小图标/装饰图，或视觉模型输出 `[装饰图片]` 的图片，**不持久化、不入库、不返回**。
   - 即使平台未配置 `KNOWLEDGE_VISION_*`（`s.Vision == nil`），只要图片本身格式合法、非装饰图且未超限，仍应持久化到 MinIO 并入库（继续保留原 `image_not_recognized` 非阻断警告）。这样问题命中该 FAQ 文字段落时仍能返回原图。
4. **MinIO 对象路径与失败清理**：
   - 对象键：`knowledge/{kbID}/{versionID}/images/{imageID}`，严格由服务端生成 UUID，不信任文档内路径名。
   - 若同一 DOCX 内部多处引用同一 `img.key`，可按 `sha256` 复用对象或分别上传；若 `Publish` 失败、上下文取消或版本冲突，须尽力清理本次已上传的图片对象，避免产生孤儿对象。
5. **原子发布**：`Repo.Publish` 在同一个事务内写入 `knowledge_chunks`、`knowledge_version_images` 并切换 `documents.active_version_id`。未发布/失败版本不会对检索暴露图片。

### 3.3 命中片段 ↔ 图片关联规则

因为按 [knowledge-authoring.md](../../knowledge-authoring.md) 规则，图片识别文字单独成块，若用户问题命中该 FAQ 的正文段落块，仅按“当前块自身是图片块”会漏掉紧跟其后的操作截图。因此检索末段在 `s.Repo.Recheck` 通过后，按以下确定性优先级为每条 `Match` 装配 `Images`（批量按 `version_id = ANY($1)` 查询一次，避免 N+1）：

1. **直接命中优先**：若片段内容或定位直接关联某张图片（如 `[图片 N · 视觉模型识别]` / `[图片 N · 替代文字]`），优先附带该 `image_index` 对应图片。
2. **同 FAQ / 同小节关联**：若 `match.Locator.Heading != ""`，关联同一 `version_id` 下 `heading == match.Locator.Heading` 的全部非装饰图片，按 `(paragraph, image_index)` 排序。
3. **无标题文档兜底**：若 `match.Locator.Heading == ""`，关联同一 `version_id` 下 `paragraph` 落在 `[match.Locator.Paragraph, match.Locator.ParagraphEnd + 2]` 范围内的图片。
4. **去重与上限**：单条 `Match` 按 `image.id` 去重，最多返回 `5` 张图片（常量 `MaxMatchImages = 5`），保持稳定顺序。

### 3.4 API 契约与权限隔离

#### 1) 检索响应扩展（向后兼容）
`Match` 新增 `Images []MatchImage`（JSON tag `json:"images,omitempty"`）：

```json
{
  "knowledge_base_id": "...",
  "document_id": "...",
  "document_version_id": "...",
  "chunk_id": "...",
  "title": "WMS-FAQ.docx",
  "content": "...",
  "score": 0.86,
  "locator": {"heading": "WMS与SAP集成 / 【Q1.1】解除物料隔离", "paragraph": 12, "paragraph_end": 15},
  "images": [
    {
      "id": "<image_uuid>",
      "index": 1,
      "mime_type": "image/png",
      "width": 1280,
      "height": 720,
      "alt": "解除隔离按钮位置",
      "url": "/api/v1/knowledge/images/<image_uuid>"
    }
  ]
}
```

- 机器检索 `POST /api/v1/knowledge/search` 返回的 `url` 为 `/api/v1/knowledge/images/<id>`。
- 人员检索 `POST /api/v1/knowledge/test-search` 返回的 `url` 为 `/api/v1/knowledge/versions/<version_id>/images/<id>`。
- 文档版本预览 `GET /api/v1/knowledge/versions/{id}` 响应中的 `preview`（或同级 `images` 字段）同步返回该版本图片元信息列表（同样使用 `/api/v1/knowledge/versions/<version_id>/images/<id>`，不含 `object_key`）。

#### 2) 鉴权取图接口（延续 `search` / `test-search` 严格分离原则）

| 路由 | 鉴权方式 | 权限与版本一致性规则 |
|---|---|---|
| `GET /api/v1/knowledge/images/{id}` | 仅 `Authorization: Bearer <application_token>`（挂在 session 中间件外，与 `/knowledge/search` 同级） | 实时校验凭证有效未撤销/过期、应用获授权访问该库、库与文档均未逻辑删除、且 `image.version_id == document.active_version_id`；不满足返回 401/403/404 |
| `GET /api/v1/knowledge/versions/{versionID}/images/{id}` | 仅登录态 Session（挂在 `h.Auth.Middleware` + `h.Directory.Membership` 下，与 `/knowledge/versions/{id}` 同级） | 校验 `image.version_id == versionID`；活动版本允许有读权限的用户访问，非活动版本仅允许该库 Owner/Admin 访问（与 `Preview` 一致） |

#### 3) 响应安全头（强制）
- `Content-Type` 严格来自数据库白名单 `mime_type`
- `X-Content-Type-Options: nosniff`
- `Cache-Control: private, no-store`
- `Content-Disposition: inline; filename="image-<index>.<ext>"`
- 读取 MinIO 对象流须加 `io.LimitReader(..., maxImageBytes+1)` 保护，防止异常超大对象打爆内存；应用取图同样纳入限流/并发保护。

### 3.5 前端展示

- `frontend/lib/api/knowledge.ts`：扩展 `Match`、`Version` 类型定义 `MatchImage`。
- `frontend/components/knowledge/knowledge-search.tsx`：当 `match.images?.length` 大于 0 时，在片段卡片下方展示缩略图网格（带图号/alt 说明），点击可打开大图预览弹层（沿用现有 Base UI/shadcn 对话框组件，不引入新 UI 库）。
- `frontend/components/knowledge/version-preview.tsx`：展示该版本提取出的非装饰图片列表与点击放大预览，便于 Owner 核对截图是否准确绑定到对应小节。

---

## 4. 实施拆分清单

- [x] 新增迁移 `backend/internal/repo/migrations/0025_knowledge_version_images.sql`（含 up/down），更新 `backend/internal/repo/queries/` 并运行 `sqlc generate`。
- [x] 更新 `backend/internal/knowledge/parse.go`、`images.go`、`model.go`、`service.go`：保留图片 `heading` 与尺寸、持久化非装饰图片到 MinIO、处理失败清理并在 `Publish` 原子写入。
- [x] 更新 `backend/internal/knowledge/retrieval.go` 与 `backend/internal/repo/knowledge_repository.go`：批量装配 `Match.Images`（直接命中 + 同 Heading + 无标题兜底 + 上限去重），实现按 Principal 实时校验的取图查询。
- [x] 更新 `backend/internal/http/knowledge_handler.go` 与 `backend/internal/http/router.go`：注册机器取图与人员取图两条独立路由，设置强制安全响应头。
- [x] 更新前端类型与组件：`frontend/lib/api/knowledge.ts`、`image-gallery.tsx`、`knowledge-search.tsx`、`version-preview.tsx`，补充 Vitest 测试。
- [x] 更新文档：`docs/knowledge-api.md` 及 `docs/specs/2026-09-19-knowledge-service-design.md`。

---

## 交付与验证摘要（2026-12-11）

- **后端（Codex 执行）**：新增 `0025_knowledge_version_images.sql`、`queries/knowledge_images.sql`、`version_images.go`、`knowledge_images.go`、`knowledge_images_integration_test.go`，完成 DOCX 非装饰原图持久化、同 FAQ/小节与无标题兜底关联、机器 Bearer 与人员 Session 双路由鉴权取图与安全头校验。`sqlc generate`、`go test ./...`（含 `-race`、迁移 `25→24→25` 回退及隔离 PostgreSQL/MinIO 端到端测试）与 `go build ./cmd/server` 全部通过。
- **前端（Antigravity 执行）**：新增 `ImageGallery` 缩略图与灯箱预览组件，接入 `/hub/knowledge/search` 与版本预览抽屉；前端 29 个测试文件（135 条 Vitest 测试）、`pnpm typecheck` 与 `pnpm build` 全部通过。
- **待真实环境验收**：在测试/正式环境上传真实含图业务 FAQ DOCX，核对 `qwen3.7-plus` 识别、检索带图渲染与业务调用方取图体验。

---

## 5. 验收与验证门槛

### 自动化测试（必须全部通过）
1. **后端单元测试**（`backend/` 执行 `go test ./internal/knowledge/... ./internal/http/... ./internal/repo/...`）：
   - DOCX 解析正确为图片打上所属 `heading`（含 FAQ 标题与普通标题）；装饰图与小图标不落库。
   - 同 FAQ / 同小节关联、直接命中排序、无标题文档临近段兜底、单条上限 5 张与去重。
   - 无视觉模型配置时图片仍可落库并随文字命中返回。
   - 取图接口安全头校验与非法 MIME 拒绝。
2. **隔离 PostgreSQL + S3/MinIO 集成测试**（遵循 `AGENTS.md`，绝不连共享业务库）：
   - 迁移 `0025` up/down 回退演练通过。
   - 上传含图片的 DOCX → Worker 索引发布 → 机器检索返回 `matches[].images` → 用有效应用凭证请求 `GET /api/v1/knowledge/images/{id}` 返回与原图一致的字节。
   - **安全与一致性负向用例**：撤销应用凭证（401）、移除库授权（403）、逻辑删除文档（404）、上传新版本替换后请求旧版本图片（机器调用 404，Owner 预览 200）、跨库越权请求（403/404）、Session Cookie 请求机器取图路由被拒绝（401）。
3. **前端验证**（`frontend/`，注意使用 WSL Linux 依赖环境，勿混用 Windows/Linux pnpm）：
   - `pnpm test`、`pnpm typecheck`、`pnpm build` 全部通过。

### 真实环境验收（单独汇报，不得与模拟测试混为一谈）
- 在隔离/测试环境上传一份真实业务 FAQ DOCX（含操作截图），验证真实 `qwen3.7-plus` 识别、文字问题命中后返回对应截图，以及前端缩略图/放大预览效果。

---

## 6. 给 Codex 的执行提示词

```text
请先阅读仓库根目录的 AGENTS.md、CLAUDE.md 和任务卡 docs/tasks/todo/2026-12-11-01-knowledge-match-images.md。
1. 按 docs/tasks/README.md 流程，先用 git mv 将该任务卡移动到 docs/tasks/inprocess/，并将卡片头部状态更新为 inprocess。
2. 核对 backend/internal/repo/migrations/ 当前最大迁移号，按任务卡的架构、安全边界与拆分清单完成后端迁移、sqlc 生成、图片持久化与检索关联、双路由鉴权取图接口、前端展示以及文档更新。
3. 严禁连接共享业务库做测试，请使用单元测试与隔离数据库验证；严格区分已通过的自动化测试与待完成的真实环境验收。
4. 全部自检通过后，在任务卡末尾补充「交付与验证摘要」，并将任务卡移至 docs/tasks/completed/（不要自行 push，保留清晰的 diff 待我审查）。
```

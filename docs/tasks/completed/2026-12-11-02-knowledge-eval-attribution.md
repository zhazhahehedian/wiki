# 任务卡：知识库评测归因功能模块（检索全链路归因引擎 + Web 评测诊断台）

- **状态**：`completed`
- **优先级**：P1（核心质量治理能力）
- **建议分支**：`feat/knowledge-eval-attribution`
- **预计迁移**：`0026_knowledge_eval_attribution.sql`（认领开工时请核对 `backend/internal/repo/migrations/` 当前最大编号；若早于 `01-knowledge-match-images` 实施则顺延使用下一个可用编号）
- **依赖关系**：无强制前置依赖；与 `01-knowledge-match-images` 共享 `backend/internal/knowledge/retrieval.go` 与迁移序号，并行实施时注意协调合并

---

## 1. 背景与目标

当前知识库评测仅有静态命令行工具 `backend/cmd/evalknowledge` 与 `backend/internal/knowledge/evaluation.go`，存在三个核心痛点：
1. **只能看到结果，看不到原因**：仅输出 `Passed`、命中数和 `Recall@5 / CitationAccuracy / NoAnswerFalsePositive`，当一道题失败时，无法定位是文档未切好、改写偏航、向量分低于阈值、词项未命中、被 RRF 截断，还是被模型重排淘汰。
2. **无法管理业务自己的评测集**：用例硬编码在 `testdata/*.json`，业务知识库 Owner 无法在站内维护真实 FAQ 评测集并持续回归对比。
3. **缺少可视化诊断与趋势对比**：调完文档结构、阈值或模型后，难以直观看到哪些题从失败变通过、哪些题发生退化。

### 本次目标（In Scope）
1. **检索全链路归因引擎**：在不影响线上正常检索性能与隐私边界的前提下，为检索链路增加可选的 `RetrievalTrace` 采集与确定性失败归因分类器（含目标块未入围时的数据库反查探针，给出真实向量相似度与词项覆盖率）。
2. **评测集与异步评测运行后端**：新增评测集、用例、评测运行与逐题归因结果持久化表；通过 River 异步执行评测任务，支持一键导入兼容 `testdata/*.json` 格式的用例集。
3. **单题实时归因沙盒 API**：支持知识库 Owner/Admin 在站内对任意单个问题做单次检索漏斗追踪，便于即时排障。
4. **Web 评测诊断台**：在知识库详情页新增「评测归因」入口（仅 Owner/Admin 可见），提供评测集管理、评测执行与历史对比、归因分布统计、以及单题全链路漏斗抽屉（Attribution Inspector）。
5. **CLI 兼容增强**：保留 `cmd/evalknowledge` 现有环境变量与输出指标完全兼容，支持展示失败用例的归因摘要。

### 明确不做（Out of Scope）
- **不引入回答生成模型**，不恢复旧 it-wiki 对话/ReAct 功能（遵守 `CLAUDE.md` §1）；归因范围聚焦于平台负责的「文档切块与检索全链路」。
- **不自动落库线上生产检索词**：生产 `/api/v1/knowledge/search` 继续遵守“问题不持久化、不写日志”的约束，评测用例只来自管理员/Owner 显式创建或导入。
- 不面向普通只读用户或外部应用 Bearer Token 开放评测归因接口。

---

## 2. 现状代码锚点

执行前请先阅读 `AGENTS.md`、`CLAUDE.md`、`docs/knowledge-api.md` 与 `docs/knowledge-authoring.md`，重点检查以下文件：

- **检索与现有评测**：
  - `backend/internal/knowledge/retrieval.go`（`retrieve`、`fuse`、`validRewrite`、`SearchTerms`、`coverage`）
  - `backend/internal/knowledge/optimizer.go`（`Rewrite`、`Rerank`、否定词预保护逻辑）
  - `backend/internal/knowledge/evaluation.go`（`EvaluationCase`、`EvaluationResult`、`EvaluationReport`、`EvaluateSuite`）
  - `backend/internal/knowledge/testdata/{evaluation,optimization-evaluation,faq-evaluation}.json`
  - `backend/cmd/evalknowledge/main.go`
  - `backend/internal/knowledge/worker.go`（River queue & worker 注册方式）
  - `backend/cmd/server/knowledge.go`（River worker 装配方式）
- **数据层与向量查询**：
  - `backend/internal/repo/knowledge_repository.go`（`AuthorizeManage`、`loadViewer`、`mutate`）
  - `backend/internal/repo/knowledge_vectors.go`（pgvector 原始查询边界——**向量查询继续留在 repo 层，不散落到 service**）
  - `backend/internal/repo/migrations/`（当前最新 `0024`）
- **HTTP 与路由**：
  - `backend/internal/http/knowledge_handler.go`
  - `backend/internal/http/router.go`
- **前端**：
  - `frontend/app/hub/knowledge/[id]/page.tsx`
  - `frontend/components/knowledge/knowledge-documents.tsx`、`knowledge-search.tsx`、`shared.tsx`
  - `frontend/lib/api/knowledge.ts`

---

## 3. 架构与契约设计

### 3.1 全链路检索追踪（`RetrievalTrace`）与归因分类器

在 `backend/internal/knowledge/` 新增 `attribution.go`（及对应 `attribution_test.go`），将 `retrieve()` 拆出共享内部方法 `retrieveWithTrace(ctx, p, in, collectTrace bool) ([]Match, RetrievalInfo, *RetrievalTrace, error)`：

- **线上零额外开销**：普通 `Search` 调用传 `collectTrace = false`，不采集候选明细，不改变现有 `POST /api/v1/knowledge/search` 响应结构与行为。
- **`RetrievalTrace` 结构**（每阶段候选数受 `candidateK` 有界约束，正文摘录截断至合理长度如 300 字符防止大 JSON 膨胀）：
  1. `original_query`、`rewritten_query`、`rewrite_status`、`rewrite_reject_reason`（区分 `negation_guard` / `qualifier_changed` / `atom_mismatch` / `over_budget` / `upstream_error` / `not_configured`）
  2. `search_terms`（提取出的中文双字词与拉丁词项）
  3. `original_vector_candidates`（chunk_id、title、locator、cosine_score、rank）
  4. `rewritten_vector_candidates`（若启用改写）
  5. `lexical_candidates`（chunk_id、title、locator、term_coverage、matched_terms、rank）
  6. `fused_candidates`（rrf_score、content_coverage、heading_coverage、local_score、rank、sent_to_rerank）
  7. `rerank_candidates`（rerank_score、passed_threshold、rank；未启用或降级时标记来源）
  8. `final_matches`（最终 `top_k` 结果）
- **目标块数据库反查探针（Target Chunk Probe）**：
  - 当正例（`no_answer = false`）未通过时，归因器在目标库当前活动版本中按 `expected_title` + `expected_evidence` 查找匹配的目标块（通过 `Repository` 新增有界只读查询，向量相似度在 `knowledge_vectors.go` 计算该目标块与原问题/改写问题向量的真实余弦分数，无需全库扫描）。
  - 这样能精确区分“文档/切块本身就没有证据”与“块存在但向量分只有 0.42 低于阈值 0.50”。

#### 确定性失败归因编码（`primary_cause`）

| 归因编码 | 适用场景 | 判定依据与诊断建议要点 |
|---|---|---|
| `passed` | 通过 | 满足召回、首条（若要求）与引用定位，或无答案题正确返回空 |
| `target_document_missing` | 正例失败 | 目标库中不存在标题为 `expected_title` 的活动文档版本 |
| `target_evidence_missing_in_chunks` | 正例失败 | 活动版本存在，但没有任何 chunk 同时包含全部 `expected_evidence`（通常是切块拆分、解析遗漏或表格/图片识别缺失） |
| `missed_vector_below_threshold` | 正例失败 | 目标块存在，但原问题与改写问题向量余弦分均低于 `min_score`（展示实际最高余弦分 vs 阈值） |
| `missed_vector_outside_topk` | 正例失败 | 目标块向量分 ≥ `min_score`，但未进入 `candidateK` 召回池 |
| `dropped_by_rerank_cutoff` | 正例失败 | 目标块已进入召回/融合，但在 RRF 排序后位于 `candidateK` 截断线之外，未送入重排 |
| `filtered_by_model_rerank` | 正例失败 | 目标块已送入模型重排，但模型相关性得分 `< 0.5`（展示实际重排分） |
| `filtered_by_no_vector_floor` | 正例失败 | 目标块仅被词项通道召回，但重排未生效（`local`/`fallback`），被向量底线守卫过滤 |
| `ranked_below_top_k` | 正例失败 | 目标块通过所有阈值，但最终排名落于 `top_k` 之外（展示排在前面的竞争片段） |
| `not_ranked_first` | 正例失败 | 要求 `require_first=true`，目标块命中但不在第 1 位 |
| `citation_locator_mismatch` | 正例失败 | 命中包含全部证据的片段，但 `line` / `heading` 与预期定位不一致 |
| `false_positive_vector_too_loose` | 负例失败 | `no_answer=true` 且未使用模型重排，误召回片段通过了 `min_score`（展示误召回片段与余弦分） |
| `false_positive_rerank_overconfident` | 负例失败 | `no_answer=true` 且模型重排给出 `≥ 0.5`（展示误召回片段、重排分及其进入候选池的通道） |
| `execution_error` | 执行异常 | 检索返回错误（如上游 embedding 不可用/超时/未就绪） |

同时可附带 `contributing_factors[]`（例如 `rewrite_rejected`、`rewrite_fallback`、`rerank_fallback`、`lexical_missed`）与简明中文 `summary` 诊断建议。

### 3.2 数据库迁移（`0026_knowledge_eval_attribution.sql`）

包含完整 `-- +goose Up` 与 `-- +goose Down`：

1. **`knowledge_eval_suites`**：
   - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
   - `kb_id UUID NOT NULL REFERENCES knowledge_bases(id)`（归属主知识库，便于权限与导航归属）
   - `name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120)`
   - `description TEXT NOT NULL DEFAULT ''`
   - `created_by UUID NOT NULL REFERENCES users(id)`
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`
   - `updated_at TIMESTAMPTZ NOT NULL DEFAULT now()`
   - `deleted_at TIMESTAMPTZ`
2. **`knowledge_eval_cases`**：
   - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
   - `suite_id UUID NOT NULL REFERENCES knowledge_eval_suites(id) ON DELETE CASCADE`
   - `case_key TEXT NOT NULL DEFAULT ''`（对应导入 JSON 的 `id`，如 `faq-1`）
   - `query TEXT NOT NULL CHECK (length(query) BETWEEN 1 AND 4000)`
   - `expected_title TEXT NOT NULL DEFAULT ''`
   - `expected_evidence TEXT[] NOT NULL DEFAULT '{}'`
   - `expected_line INT NOT NULL DEFAULT 0 CHECK (expected_line >= 0)`
   - `expected_heading TEXT NOT NULL DEFAULT ''`
   - `require_first BOOLEAN NOT NULL DEFAULT false`
   - `no_answer BOOLEAN NOT NULL DEFAULT false`
   - `sort_order INT NOT NULL DEFAULT 0`
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`
   - `updated_at TIMESTAMPTZ NOT NULL DEFAULT now()`
   - 单个评测集上限 200 条用例（服务层校验）。
3. **`knowledge_eval_runs`**：
   - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
   - `suite_id UUID NOT NULL REFERENCES knowledge_eval_suites(id) ON DELETE CASCADE`
   - `kb_id UUID NOT NULL REFERENCES knowledge_bases(id)`
   - `triggered_by UUID NOT NULL REFERENCES users(id)`
   - `status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','completed','failed'))`
   - `top_k INT NOT NULL DEFAULT 5 CHECK (top_k BETWEEN 1 AND 20)`
   - `min_score REAL NOT NULL`
   - `embed_model TEXT NOT NULL DEFAULT ''`
   - `optimizer_model TEXT NOT NULL DEFAULT ''`
   - `total_cases INT NOT NULL DEFAULT 0`
   - `passed_cases INT NOT NULL DEFAULT 0`
   - `recall_at_k DOUBLE PRECISION NOT NULL DEFAULT 0`
   - `citation_accuracy DOUBLE PRECISION NOT NULL DEFAULT 0`
   - `no_answer_fp_rate DOUBLE PRECISION NOT NULL DEFAULT 0`
   - `cause_breakdown JSONB NOT NULL DEFAULT '{}'`
   - `error_code TEXT NOT NULL DEFAULT ''`
   - `started_at TIMESTAMPTZ`
   - `finished_at TIMESTAMPTZ`
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`
4. **`knowledge_eval_run_cases`**：
   - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
   - `run_id UUID NOT NULL REFERENCES knowledge_eval_runs(id) ON DELETE CASCADE`
   - `case_id UUID REFERENCES knowledge_eval_cases(id) ON DELETE SET NULL`
   - `case_snapshot JSONB NOT NULL`（冻结评测当时用例内容，避免后续编辑用例污染历史报告）
   - `passed BOOLEAN NOT NULL`
   - `primary_cause TEXT NOT NULL`
   - `contributing_factors TEXT[] NOT NULL DEFAULT '{}'`
   - `summary TEXT NOT NULL DEFAULT ''`
   - `retrieval_info JSONB NOT NULL`
   - `stage_trace JSONB NOT NULL`
   - `matches JSONB NOT NULL DEFAULT '[]'`
   - `duration_ms BIGINT NOT NULL DEFAULT 0`
   - `seq INT NOT NULL`

### 3.3 River 异步执行与防并发策略

- 新增 River Job：`knowledge_eval_run_v1`（可复用 `knowledge` 队列或独立 `knowledge_eval` 队列，建议独立 `knowledge_eval` 队列 `MaxWorkers: 2` 避免长评测阻塞文档索引！）。
- `MaxAttempts: 1`（在代码注释写明原因：评测涉及多次外部模型调用，失败应显式标记 `failed` 由用户重新发起，避免静默重复扣费），超时 `15 * time.Minute`。
- 同一 `suite_id` 同时只允许存在 1 个 `pending/running` 状态的 run（返回 409 conflict），防止重复触发打满上游模型限流。
- Worker 开始执行前再次校验 `AuthorizeManage(ctx, triggeredBy, kbID)` 与 KB 未删除；逐题执行归因并支持取消感知（`ctx.Err()`）。

### 3.4 HTTP API 契约（全量 Session + Origin/CSRF，仅 KB Owner / Admin 可访问）

挂载在 `router.go` 的 `h.Auth.Middleware` + `h.Directory.Membership` 分组下：

| 方法与路径 | 功能 |
|---|---|
| `GET /api/v1/knowledge/bases/{id}/eval-suites` | 列出该知识库的评测集列表（含最近一次运行摘要） |
| `POST /api/v1/knowledge/bases/{id}/eval-suites` | 创建评测集（支持创建时直接带 `cases[]` 或 JSON 批量导入） |
| `GET /api/v1/knowledge/eval-suites/{suiteID}` | 获取评测集详情与用例列表 |
| `PUT /api/v1/knowledge/eval-suites/{suiteID}` | 更新评测集名称/描述与完整用例列表（支持兼容 `testdata/*.json` 字段映射） |
| `DELETE /api/v1/knowledge/eval-suites/{suiteID}` | 逻辑删除评测集 |
| `POST /api/v1/knowledge/eval-suites/{suiteID}/runs` | 发起一次异步评测（入参可选 `top_k`，默认 5），同事务创建 run + 入队 River，返回 `202` |
| `GET /api/v1/knowledge/eval-suites/{suiteID}/runs` | 历史运行列表（最近 20 次，用于趋势和双次对比） |
| `GET /api/v1/knowledge/eval-runs/{runID}` | 获取某次运行的汇总指标、`cause_breakdown` 与逐题归因明细 |
| `POST /api/v1/knowledge/bases/{id}/eval-trace` | 单题实时归因沙盒（传入 `query` + 可选期望条件 `expected_title`/`expected_evidence`/`no_answer`，即时返回完整 `RetrievalTrace` 与归因结果，不落库） |

### 3.5 前端 Web 评测诊断台

- **入口与路由**：
  - 在 `/hub/knowledge/[id]`（`frontend/components/knowledge/knowledge-documents.tsx`）头部，仅当 `base.manage === true` 时展示「评测归因」入口按钮，跳转至 `/hub/knowledge/[id]/evaluations`。
  - 新增路由 `frontend/app/hub/knowledge/[id]/evaluations/page.tsx` 与组件目录/文件 `frontend/components/knowledge/knowledge-evaluations.tsx`（可按需拆分为子组件，保持职责清晰）。
- **核心界面（遵循 `CLAUDE.md` 视觉规范：白色侧栏 + 白灰内容 + `#486484` 主操作 + Base UI/shadcn 原语）**：
  1. **左侧/顶部评测集切换与用例编辑器**：新建/编辑/删除评测集；支持粘贴或上传 `.json` 文件批量导入（兼容 `id`/`query`/`title`/`evidence`/`line`/`first`/`no_answer` 字段）；一键「运行评测」并自动轮询 `pending/running` 状态直至完成。
  2. **评测总览 + 归因分布 + 历史对比**：
     - 顶部 KPI 卡片：通过率、Recall@K、引用准确率、无答案误召回率、模型/阈值元信息。
     - 失败归因分布条（按 `primary_cause` 统计），点击任意归因标签即可过滤下方用例列表。
     - 支持选择上一次历史 Run 进行对比，标记每道题是「新修复 / 新退化 / 持续失败 / 持续通过」。
  3. **单题全链路归因抽屉（Attribution Inspector）**：
     - 阶段漏斗视图：`原问题 → 改写结果（及拒绝/降级原因） → 向量召回 → 词项召回 → RRF 融合 → 模型重排 → 最终 Top-K`。
     - 展示目标块数据库反查探针结果（是否找到包含证据的块、真实余弦分 vs 阈值、词项覆盖率、在各阶段的排名与被淘汰原因）。
     - 并排展示实际返回的竞争片段及其分值，方便 Owner 判断是改文档标题/切块还是调阈值。
  4. **单题实时追踪 Tab**：输入任意问题（可选填期望标题/证据），立即跑一次 `eval-trace` 查看完整检索漏斗，便于快速排查线上坏例。

---

## 4. 实施拆分清单

- [x] 新增迁移 `backend/internal/repo/migrations/0026_knowledge_eval_attribution.sql`（含 up/down），编写 sqlc 查询并运行 `sqlc generate`。
- [x] 在 `backend/internal/repo/knowledge_vectors.go` 与 `knowledge_repository.go` 中实现：目标块反查与真实余弦分计算、评测集/用例/运行的事务读写与 `AuthorizeManage` 校验。
- [x] 在 `backend/internal/knowledge/` 实现 `retrieveWithTrace`、`attribution.go`（完整归因判定矩阵与中文诊断摘要）及 River 评测 Worker（`knowledge_eval_run_v1`），在 `backend/cmd/server/knowledge.go` 注册独立 `knowledge_eval` 队列。
- [x] 在 `backend/internal/http/knowledge_handler.go` 与 `router.go` 注册评测集、运行、历史对比与单题实时追踪路由。
- [x] 增强 `backend/cmd/evalknowledge/main.go`（保持原有调用方式和输出字段向后兼容）。
- [x] 实现前端 API 封装（`frontend/lib/api/knowledge.ts`）、路由页面（`frontend/app/hub/knowledge/[id]/evaluations/page.tsx`）与诊断台组件（`frontend/components/knowledge/knowledge-evaluations.tsx`、`eval-attribution-inspector.tsx`），补充 Vitest 测试。
- [x] 更新文档：`docs/knowledge-api.md`（补充评测归因接口说明）、`docs/knowledge-authoring.md`（指引如何用站内评测诊断台验收文档切块）。

---

## 5. 验收与验证门槛

### 自动化测试（必须全部通过）
1. **归因引擎单元测试**（`backend/internal/knowledge/attribution_test.go`）：
   - 覆盖全部 13 类 `primary_cause` 判定分支（包括 `target_document_missing`、`target_evidence_missing_in_chunks`、`missed_vector_below_threshold`、`dropped_by_rerank_cutoff`、`filtered_by_model_rerank`、`filtered_by_no_vector_floor`、`ranked_below_top_k`、`not_ranked_first`、`citation_locator_mismatch`、两类负例误召回），以及 `contributing_factors`（改写拒绝、重排降级）。
   - 验证普通 `Service.Search` 仍不泄露 trace、不改变原响应契约。
2. **隔离 PostgreSQL 集成测试**（绝不连接共享业务库）：
   - 迁移 `0026` up/down 回退演练通过。
   - 完整链路：Owner 创建评测集（导入 fixture 用例）→ 发起评测 → River 执行完成 → 查回汇总指标、`cause_breakdown` 与逐题 `stage_trace`；重复触发并发 run 返回 409。
   - **权限负向用例**：普通只读用户（403）、未授权应用 Bearer Token（401）、跨库操作（403/404）、无 CSRF/Origin 写请求拒绝。
3. **前端验证**（`frontend/`，在 WSL Linux 依赖环境下执行）：
   - `pnpm test`、`pnpm typecheck`、`pnpm build` 全部通过（重点测试用例导入、归因筛选、漏斗抽屉渲染与权限隐藏）。

### 真实环境验收（单独汇报，不得与 fixture 混为一谈）
- 在隔离库导入真实 FAQ 文档与 `faq-evaluation.json`（及人工构造的失败用例），使用真实百炼 `text-embedding-v4` + DeepSeek 优化模型执行一轮完整评测，确认 Web 评测诊断台准确展示真实余弦分、改写结果、模型重排分与失败归因。

---

## 6. 给 Codex 的执行提示词

```text
请先阅读仓库根目录的 AGENTS.md、CLAUDE.md 和任务卡 docs/tasks/todo/2026-12-11-02-knowledge-eval-attribution.md。
1. 按 docs/tasks/README.md 流程，先用 git mv 将该任务卡移动到 docs/tasks/inprocess/，并将卡片头部状态更新为 inprocess。
2. 核对 backend/internal/repo/migrations/ 当前最大迁移号，按任务卡的架构、归因矩阵、权限边界与拆分清单完成迁移、sqlc 生成、检索追踪与归因引擎、River 异步评测 Worker、HTTP API、Web 评测诊断台以及文档更新。
3. 严禁连接共享业务库做测试；严格区分已通过的自动化/隔离库测试与待完成的真实模型验收。
4. 全部自检通过后，在任务卡末尾补充「交付与验证摘要」，并将任务卡移至 docs/tasks/completed/（不要自行 push，保留清晰的 diff 待我审查）。
```

## 后端交付与验证摘要

- 已接入九个管理接口、0026 迁移、sqlc 查询、可选检索追踪、活动块余弦探针与 14 类归因。评测运行在入队事务中冻结用例，每题结果与指标一起提交。CLI 用 `KNOWLEDGE_EVAL_DIAGNOSTICS=1` 开启失败摘要。接口与文档验收示例见 [知识服务 API](../../knowledge-api.md) 和 [知识库文档编写要求](../../knowledge-authoring.md)。
- WSL 执行 `sqlc generate`、`go test -count=1 -json ./...` 和 `go build ./cmd/server ./cmd/evalknowledge` 均通过。使用本机一次性 PostgreSQL 17（pgvector）、MinIO 和测试模型，全量 492 个测试及子测试通过，零跳过。知识归因、普通检索兼容性和 HTTP/River 隔离集成测试的定向 `-race` 检查也通过。
- 隔离库实测覆盖 26→25→26（保留 0025 图片表）、队列写入失败回滚、并发 202/409、修改用例后的历史快照、被中断任务解除占用、运行前撤权、模型执行异常、只读/跨库/Bearer/CSRF/Origin 拒绝，以及原检索接口的 JSON 字段。
- 本次后端交付范围为后端和文档；前端 Web 评测诊断台（`frontend/app/hub/knowledge/[id]/evaluations/page.tsx`、`knowledge-evaluations.tsx`、`eval-attribution-inspector.tsx`、`knowledge-evaluations.test.tsx`）已由 Antigravity 按同一契约完成并通过 29 个测试文件（135 条 Vitest 用例）、`pnpm typecheck` 与 `pnpm build`。真实百炼 embedding 与 DeepSeek 优化模型对应的凭据未在本地评测环境配置，真实 FAQ 的模型质量与 Web 联合验收仍待完成。

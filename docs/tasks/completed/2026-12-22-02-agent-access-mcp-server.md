# 任务卡：Agent 底座 A1 · 平台 MCP Server（Agent 接入层）

- **状态**：`completed`
- **负责人**：Codex
- **优先级**：P1
- **建议分支**：`feat/agent-access-mcp-server`
- **实际迁移**：`0028_agent_access_scopes.sql`（与 G-Eval 的 0027 顺序衔接）
- **依赖关系**：设计见 [Agent 底座设计](../../specs/2026-12-22-agent-foundation-design.md)。A1 只扩展平台自有服务，**不依赖** D13 的 Q1–Q8，Q9 采用官方 Go SDK

---

## 1. 背景与目标

公司要求能力中心成为 Agent 底座。第一步让任何支持 MCP 的 Agent（Claude Code、Codex、Cursor、业务系统 Agent）凭凭证接入平台，直接使用公司知识库和已治理的 Skill，并发现可用的 MCP。

### In Scope

1. 平台 MCP Server：`POST /mcp`，Streamable HTTP，**stateless + JSON 响应**模式。`GET /mcp` 返回 405（不提供服务端推送）。
2. 工具集（按凭证类型与 scope 过滤后出现在 `tools/list` 中）：

   | 工具 | 入参 | 返回 | 所需权限 |
   |---|---|---|---|
   | `knowledge_list_bases` | — | 可检索的库（id、名称、描述、文档数） | 个人：`knowledge:search`；应用：`knowledge:search` |
   | `knowledge_search` | `query`、`knowledge_base_ids?`（省略时取全部可检索库，上限 10）、`top_k?` | 片段正文、标题、版本、locator、图片签名链接，同时提供 `structuredContent` 和可读文本 | 同上 |
   | `capability_search` | `query?`、`type?`（skill/mcp）、`department?`、`limit?` | 授权上线快照摘要 | 个人：`capabilities:read` |
   | `skill_get` | `slug`、`file?` | 上线版本的 SKILL.md 正文、附件列表；指定 `file` 时返回该文本附件 | 个人：`capabilities:read` |
   | `mcp_get` | `slug` | 上线版本的 endpoint、transport、auth_scheme、tools schema、是否有程序包（**不返回任何凭证**） | 个人：`capabilities:read` |

3. 身份：
   - **个人凭证**（`chp_`，`publishing_credentials`）代表本人：目录可见性与 Web 端一致（刷新目录成员身份）；知识检索按本人读权限执行，等同于 `test-search`。新增 scope `knowledge:search`。
   - **知识库应用凭证**：只暴露 `knowledge_*` 两个工具，范围是该应用的显式授权库，混入未授权库时整次拒绝。
4. 审计与配额：每次 `tools/call` 写一条审计（凭证类型、主体、工具、request_id、耗时、结果数、状态码，**不记录 query 原文**）。`knowledge_search` 计入现有检索配额，个人凭证按用户计、应用按应用计；`skill_get` 计入下载审计与下载统计。
5. 接入文档：`docs/agent-access.md`，提供 Claude Code、Codex、Cursor 的配置示例，说明凭证签发与 scope 选择。
6. Web：个人「API 凭证」页可勾选 `knowledge:search`；页面上展示 MCP 地址与可复制的配置片段。

### Out of Scope

- 托管运行 Agent、模型池、会话（属于 A2/A3）。
- 调用或代理第三方 MCP，下发 MCP 凭证（属于 A4 / 阶段 D）。
- MCP 的 resources、prompts、sampling 和服务端通知；`Mcp-Session-Id` 有状态会话。
- 写操作工具（创建或提交 Skill 继续走现有发布 API）。

---

## 2. 现状代码锚点

- 个人凭证：`backend/internal/publishing/service.go`（`Scopes`、`Authenticate`）、`backend/internal/http/publishing_handler.go`（`Require(scope)`）、迁移 `0019_publishing_credentials.sql`（`scopes` 的 CHECK 约束）。
- 开放路由与目录成员刷新：`backend/internal/http/router.go`（`registerOpenRoutes`、`withMembership`）。
- 目录与上线快照：`backend/internal/registry/service.go`、`published_files.go`、`object_reader.go`；HTTP `registry_handler.go`（`Catalog`、`Published`、`Files`、`Download`）。
- 知识检索与应用凭证：`backend/internal/knowledge/service.go`、`retrieval.go`、`limits.go`；HTTP `knowledge_handler.go`（机器检索的 Bearer 鉴权、配额、审计、图片签名）。
- 访问日志脱敏：`backend/internal/http/access_logger.go`、`request_id.go`。
- 前端：发布 API 文档与凭证管理页 `frontend/app/hub/api-docs/page.tsx`、`frontend/lib/api/`。

---

## 3. 架构与契约

### 3.1 依赖

按 D13 Q9：建议引入官方 `github.com/modelcontextprotocol/go-sdk`，使用其 stateless Streamable HTTP handler，并挂到 Gin 路由下。实施时在 PR 中说明版本、许可证和协议版本协商结果，并更新 `THIRD_PARTY_NOTICES.md`。如果用户选择手写：只实现 `initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`，按规范协商 `protocolVersion`，校验 `MCP-Protocol-Version` 请求头。

### 3.2 HTTP 层

- 新路由组 `/mcp`，**不走 Session/CSRF**，只接受 `Authorization: Bearer`。按前缀区分凭证：`chp_` 是个人凭证，其余按知识库应用凭证校验。无效凭证返回 401，并带 `WWW-Authenticate: Bearer`。
- 校验 `Origin`：浏览器来源只允许前端 origin，没有 Origin 的 CLI 请求放行（MCP 规范要求防范 DNS rebinding）。
- 请求体上限 64 KiB，单次调用超时 30 秒并向下传递取消。
- 鉴权后在 context 中注入统一的 `AgentPrincipal{Kind: user|app, UserID|AppID, Scopes, CredentialID}`；个人凭证先刷新目录成员身份，与 `withMembership` 同语义。

### 3.3 工具实现

- 新包 `backend/internal/agentaccess`：工具注册表（名称、描述、JSON Schema、所需 scope、Handler）。`tools/list` 按主体过滤；调用了不在列表中的工具，返回 MCP 错误，不暴露工具是否存在。
- 业务逻辑全部委托现有 service，不复制权限判断：
  - `knowledge_*` → `knowledge.Service`。个人主体走人员检索路径，应用主体走机器检索路径（含授权复核、活动版本复核和图片签名）。
  - `capability_search` / `skill_get` / `mcp_get` → `registry.Service` 中的上线快照读取方法，可见性与 `/api/v1/catalog` 完全一致。
- 工具错误映射：参数错误、无权限、限流、未就绪都以 `isError: true` 加安全的中文说明返回（属于工具结果，不是协议错误），带 request_id；鉴权失败在 HTTP 层返回 401/403。
- 输出上限：`knowledge_search` 沿用检索响应上限；`skill_get` 单文件最多 256 KiB，二进制附件只列出不返回内容。

### 3.4 迁移 `0028_agent_access_scopes.sql`

- Up：替换 `publishing_credentials.scopes` 的 CHECK，允许 `knowledge:search`；新建 `agent_access_audit`（id、principal_kind、user_id、application_id、credential_id、tool、request_id、status、result_count、duration_ms、created_at，以及按主体和时间的索引）。
- Down：如果存在带 `knowledge:search` 的凭证，**拒绝回滚**并报错，不能静默删除；否则恢复原 CHECK 并删除审计表。
- `publishing.Scopes` 同步增加该 scope，前端可勾选。

---

## 4. 实施拆分清单

- [x] 迁移 0028，更新 sqlc 查询并生成代码；审计写入 repo。
- [x] `publishing`：新增 scope；Authenticate 支持“满足任一所需 scope”的判断，或者由 MCP 层逐个工具判断。
- [x] `agentaccess`：主体解析、工具注册表、5 个工具、错误映射、审计与配额接入。
- [x] HTTP：`/mcp` 路由、Origin 校验、请求体与超时限制、访问日志不记录 Authorization。
- [x] 前端：凭证页新增 scope、MCP 接入卡片（地址与配置片段复制）、Vitest。
- [x] 文档：`docs/agent-access.md`；`CLAUDE.md` 资料索引；`README.md` HTTP 调用方表格增加一行。

---

## 5. 验收与验证

### 自动化

1. 协议：initialize 版本协商、tools/list 按主体过滤（个人只有 `capabilities:read` 时看不到知识工具；应用凭证只看到知识工具）、tools/call 参数 schema 校验、GET 返回 405、未知方法。
2. 权限负向：过期、撤销的凭证返回 401；缺 scope 时工具不可见，强行调用报错；应用混入未授权库时整次拒绝；个人检索无读权限的库被拒绝；下线或不可见的 Skill 在 `skill_get` 中表现为不存在；`mcp_get` 响应不含任何凭证字段。
3. 一致性：同一用户 `capability_search` 与 `/api/v1/catalog` 结果集一致；`knowledge_search` 与机器检索 `/api/v1/knowledge/search` 的片段一致（同一 fixture）。
4. 配额与审计：超额返回工具错误并带重试提示；审计行不含 query 原文；`skill_get` 计入下载统计。
5. 迁移 0028 的 up/down/up；存在新 scope 凭证时 down 被拒绝（隔离库）。
6. `go test ./...`；前端 `pnpm test`、`pnpm typecheck`、`pnpm build`。

### 真实环境（单独汇报）

- 用真实 Claude Code 或 Codex 按 `docs/agent-access.md` 配置后接入隔离环境：列出工具 → 检索 fixture 知识库并拿到引用 → 搜索并读取一个上线 Skill。附上截图或日志摘要。

---

## 6. 给 Codex 的执行提示词

```text
请先阅读 AGENTS.md、CLAUDE.md、docs/specs/2026-12-22-agent-foundation-design.md 和任务卡 docs/tasks/todo/2026-12-22-02-agent-access-mcp-server.md。
1. 用 git mv 把任务卡移到 docs/tasks/inprocess/，并更新状态。确认任务卡里 SDK 选型（Q9）的用户结论；没有结论就停下来问我。
2. 核对最大迁移号后，按任务卡完成：迁移与 sqlc、publishing 新 scope、internal/agentaccess 工具注册表与 5 个工具（全部委托现有 knowledge/registry service，不复制权限逻辑）、/mcp 路由（Bearer、Origin、限额、超时）、审计与配额、前端凭证页与接入卡片，以及 docs/agent-access.md。
3. 不实现托管运行、不代理第三方 MCP、不返回任何 MCP 凭证。
4. 严禁连接共享业务库；把自动化结果与真实客户端接入验收分开汇报。
5. 完成后补「交付与验证摘要」并移到 docs/tasks/completed/。不要 push。
```

## 7. 交付与验证摘要

2026-12-22 本地实现与隔离验收完成。使用官方 `github.com/modelcontextprotocol/go-sdk v1.9.1` 和 `google/jsonschema-go v0.4.3`，协议协商与配置见 [Agent 接入指南](../../agent-access.md)，许可见[第三方声明](../../../THIRD_PARTY_NOTICES.md)。主部署代理已转发 `/mcp`。公司独立网关配置见[本批发版说明](../../releases/2026-12-22-geval-agent-access.md)。

### 自动化与隔离库

- PostgreSQL 17（pgvector）验证了 28→27→28，存在带新权限的个人凭证时回退被拒，原凭证与审计表可继续使用。独立空库用 `go run ./cmd/migrate up` 升到 28 并核对 1024 维向量。数据库、MinIO、Redis 都使用本机隔离容器。
- 覆盖凭证过期与撤销、隐藏工具、请求上限与取消、schema 校验、目录可见性、混入越权库整次拒绝、普通检索结果一致性、用户及应用配额、签名图片撤权、下载统计、审计失败时拒绝交付。A1 只提供五个只读工具。
- 两卡联合验证在 WSL 通过后端 565 项测试（含子测试，零跳过）、定向竞态检查、`go vet ./...`、构建、sqlc 生成一致性与模块校验。前端 141 项 Vitest、类型检查、改动文件 lint、生产构建通过。Chromium 用模拟数据检查了桌面和手机的凭证及配置复制界面。

### 真实客户端接入日志摘要

本机 Codex CLI 0.179.0 通过临时 `CODEX_HOME` 与环境变量凭证接入本机回环地址。调用 app-server 的 `mcpServerStatus/list` 与 `mcpServer/tool/call`，完成协议初始化和以下五项读取。使用独立 PostgreSQL、测试账号、模拟向量和内存对象存储，不调用生成模型，不代表生产飞书账号或其他客户端验收。

| 调用 | 结果 |
|---|---|
| `tools/list` | 返回下列 5 个工具 |
| `knowledge_list_bases` | 列出「差旅报销制度」 |
| `knowledge_search` | 命中 `travel.md` 中的每晚 500 元上限，返回版本和定位 |
| `capability_search` | 找到授权上线的 `agent-handbook` |
| `skill_get` | 读取 SKILL.md 的日期、住宿标准和发票核对说明，清单含 `docs/rules.md` |
| `mcp_get` | 返回测试服务的 Streamable HTTP 接入信息与鉴权方式 |

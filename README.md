# 能力中心（Capability Hub）

能力中心是公司内部的能力市场、知识服务与 Agent 平台。团队可以在网页上创建业务助手，绑定飞书机器人，复用已授权的知识库和 MCP 工具。外部 Agent 也可以通过 [MCP 接入接口](docs/agent-access.md) 检索知识、读取 Skill 和发现服务。

- **注册与治理**：MCP / Skill 草稿、版本、审核 / 驳回 / 下线、不可变发布快照、可信部门与审计；消费者只看到授权上线内容。
- **内部市场**支持浏览和下载授权上线的 MCP / Skill。Skill 还可以复制为自己的草稿。
- **Agent 中心**支持配置模型、指令、知识库、短期多轮记忆和只读工具。助手可以试运行、提审、上线、启停，并通过飞书企业自建机器人或外部 API 提供服务。
- **MCP 运行托管**默认关闭。配置[独立运行节点](deploy/mcp-runner/README.md)后，管理员可将市场中已审核上线的 MCP 程序包部署到隔离容器，支持 stdio 和 Streamable HTTP。供 Agent 调用的只读工具需逐项授权。上传、发布和下载均不会自动执行程序。
- **对话创建 Skill**：通用流程或女娲方法，生成后编辑预览并保存为草稿。
- **模型游乐场**：用户自配 OpenAI 兼容 / Anthropic 接口，配置加密保存，流式对话不持久化。
- **知识服务（K1）**：知识库与文档管理、解析预览、异步索引、授权检索，以及供业务系统调用的检索 API，见 [knowledge-api.md](docs/knowledge-api.md)。

面向直连用户的共享凭证保险箱、独立 discovery API、远程服务周期性健康检查与飞书云文档同步待实施。进度与资料索引见 [CLAUDE.md](CLAUDE.md)，设计见 [能力中心 spec](docs/specs/2026-09-04-capability-hub-design.md) 与 [知识服务设计](docs/specs/2026-09-19-knowledge-service-design.md)。

## 创建 Agent 并绑定飞书

1. 管理员进入「Agent 中心 → 模型池」，添加 OpenAI 兼容或 Anthropic 模型。需要调用工具时，选择支持工具调用的模型。
2. 在 `/hub/agents` 新建助手，填写指令，选择模型，按需绑定知识库、设置记忆轮数或勾选已授权的工具。保存后试运行，核对回答和实际调用的工具，再提交审核。
3. 首次审核通过后，助手处于**已上线、已停止**状态。管理员在「飞书机器人」中填写企业自建应用的 App ID 和 App Secret，验证并绑定。按[飞书接入说明](docs/managed-agents.md#直接绑定飞书机器人)配置消息权限和长连接事件，发布飞书应用，最后启动助手。

一个 Agent 可绑定多个飞书应用。飞书记忆按应用绑定、聊天和发送人隔离，发送 `/reset` 可清空当前会话。已有机器人服务也可以使用[外部 API](docs/managed-agents.md#外部-api)调用助手。

## 从 MCP 市场接入工具

| 服务来源 | 发布与部署 | Agent 使用条件 |
| --- | --- | --- |
| 已有远程服务 | 登记 Streamable HTTP Endpoint 和工具清单，运维将来源加入 `AGENT_MCP_TRUSTED_ORIGINS` | 审核上线后，管理员按版本授权只读工具 |
| 托管 ZIP 程序包 | 在「能力市场 → 发布能力」上传 ZIP，登记工具清单，留空 Endpoint，鉴权选 `none` | 审核上线后，管理员在市场详情选择环境和入口，部署并通过工具核验，再逐项授权 |

管理员在「Agent 中心 → 工具管理」启用工具后，编辑助手并绑定相应版本。停止托管服务会立即阻止调用，重新启动并通过核验后可恢复。移除部署或重新部署会撤销授权。详见[工具授权与使用](docs/managed-agents.md#授权与使用)。

### 在离线服务器验证

单机部署使用专用 Unix 套接字连接后端和运行节点。只有运行节点访问 Docker。工具容器默认断网，适合本地计算或查询随包数据。Python 和 Node.js 程序需要预置对应的离线镜像。后续可将运行节点迁到独立服务器，通过认证 HTTPS 接入。

在 Linux x86_64 主机上解压[运行节点包](deploy/mcp-runner/README.md)，进入 `mcp-runner-linux-amd64` 目录后执行以下命令。

```bash
# 仅需已有的 Docker，验证 stdio 和 Streamable HTTP 的部署、调用与启停
bash verify.sh

# 追加市场上传、审核、授权和 Agent 调用验证，镜像名按本机实际情况替换
bash verify.sh --agent pgvector/pgvector:pg17
```

自检使用仓储样例和模拟模型，无需飞书或模型密钥。完整自检使用临时 PostgreSQL 实例，可另指定本机 MinIO 镜像验证分片上传。构建、现场接入与回退见[运行节点手册](deploy/mcp-runner/README.md)、[离线应用更新包](deploy/mcp-runner/APP-OFFLINE.md)和[本批发布说明](docs/releases/2026-12-30-managed-agents-mcp-host.md)。

## 对话创建 Skill

在设置页配置自己的模型接口后，进入 **能力市场 → 对话创建 Skill**，选择「通用工作流程」或「专家思维 · 女娲方法」，描述希望完成的任务。可粘贴或导入文本素材，回答助手追问，再编辑名称、正文和文本附件。点击「文件预览」查看 SKILL.md 和附件，确认后保存草稿。在「我的发布」中可继续编辑或下载 Skill 包。

对话和未保存草案仅在当前页面保留。生成失败或停止会保留上一版草案；生成不会自动发布，保存后成为 Owner/Admin 可管理的草稿，经审核上线后才进入授权目录。女娲模板为需求诊断与方法提炼的轻量适配，不包含自动联网研究或 Skill 执行。实现边界见[能力中心设计](docs/specs/2026-09-04-capability-hub-design.md)决策 D10。

## 本地开发

Go 版本以 `backend/go.mod` 为准（当前要求 1.26.11）；Node.js、pnpm 与依赖以 `frontend/package.json` 和 lockfile 为准（pnpm 9.12.0）。

1. 首次配置时复制 `.env.example` 为本地 `.env`，已有配置不要覆盖。填写 `DATABASE_URL`、`S3_ENDPOINT`、`S3_ACCESS_KEY`、`S3_SECRET_KEY`、`S3_BUCKET` 等基础设施变量。
2. 填写 `FEISHU_APP_ID`、`FEISHU_APP_SECRET`、`FEISHU_REDIRECT_URL` 和 `FRONTEND_ORIGIN`。可选 `FEISHU_TENANT_KEY` 用于限制租户。用 `openssl rand -hex 16` 生成私有随机字符串填入 `OAUTH_ENCRYPTION_KEY`，不可使用模板值。
3. 飞书应用需要 `offline_access`、`contact:user.base:readonly`、`contact:user.email:readonly` 三个 scope。回调地址必须与控制台一致，本地默认 `http://localhost:8080/api/v1/auth/feishu/callback`。HTTPS 部署设置 `SESSION_COOKIE_SECURE=true`。

后端从进程环境读取变量，不自动加载根目录 `.env`。将本地配置导入环境后启动；以下示例适用于 Bash/WSL，并要求 `.env` 使用 shell 兼容的赋值格式：

```bash
set -a
source .env
set +a
cd backend
go run ./cmd/server
```

启动会运行 goose 与 River 迁移，并确保 MinIO bucket 存在。请指向专用开发库，准备 pgvector 并设置 `EMBEDDING_DIM`。已有知识库应保留原向量维度。未配置 `KNOWLEDGE_REDIS_URL` 时，单实例使用本地配额。多副本部署知识服务时，所有后端应接入同一个 Redis，共享限流并缓存查询向量，详见 [Redis 配置与验收](docs/knowledge-redis.md)。

数据库可选 `DATABASE_PROXY_URL=socks5://127.0.0.1:7897`；对象存储及飞书使用标准 `HTTP_PROXY`/`HTTPS_PROXY`，本地地址应包含在 `NO_PROXY`。仅在当前网络确实需要时配置代理。公网模型地址只允许 HTTPS；私网、HTTP 或需要代理的模型服务须由运维在 `PLAYGROUND_TRUSTED_ORIGINS` 中逐个登记完整 origin（如 `https://tokenhub.robosense.cn`，不包含 `/v1`）。

自定义本地后端端口时，需同时设置根目录 `.env` 中的 `PORT`、`FEISHU_REDIRECT_URL`，以及 `frontend/.env.local` 中的 `NEXT_PUBLIC_API_BASE_URL`；回调须与飞书控制台一致。当前联调使用 8088，示例默认仍为 8080。

另开终端启动前端，明确指定 3000，避免继承后端 `PORT=8088` 导致端口冲突：

```bash
cd frontend
pnpm install --frozen-lockfile
pnpm dev --port 3000
```

访问 `http://localhost:3000` 查看公开落地页；`/guide` 提供操作指南，`/hub` 是需要登录的工作台，`/hub/api-docs` 提供发布 API 文档和凭证管理。API 默认 `http://localhost:8080`，健康检查 `/healthz`。旧 `/kbs/**` 重定向到 `/hub`，生产后端旧 KB/文档/会话 API 返回 404。真实访问需要可用的认证后端，UI 预览时使用的临时模拟身份服务不属于产品认证实现。

常规服务器部署见 [deploy/README.md](deploy/README.md)。Compose 编排应用与 HTTPS 代理，数据库与对象存储需单独准备。可选的 MCP 托管配置见 [.env.example](.env.example)，未启用时将 `MCP_RUNNER_URL`、`MCP_RUNNER_TOKEN` 和 `MCP_RUNNER_CA_FILE` 全部留空。使用 `make help` 查看构建和检查命令。

## 验证

按改动风险选择检查，规则见 [AGENTS.md](AGENTS.md)。合并前使用以下检查：

```bash
cd backend
go test ./...
cd ../frontend
pnpm test
pnpm typecheck
pnpm build
```

standalone 构建在 Linux/WSL 验证；Windows 可能在最终 symlink-copy 阶段因权限报 EPERM。测试中的模拟 OAuth 不替代真实飞书授权验收。认证部署与排错见 [飞书集成部署与排错](docs/deploy-debug-feishu.md)，其中 KB 导入/同步部分仅供遗留维护。

## HTTP 请求处理

[服务入口](backend/cmd/server/main.go) 用 `http.Server` 管理监听与优雅停机。[Gin 路由](backend/internal/http/router.go) 按调用方分组，统一处理请求 ID、脱敏访问日志、异常恢复和跨域预检。

| 调用方 | 典型路径 | 鉴权方式 |
| --- | --- | --- |
| 浏览器 | `/api/v1/capabilities`、`/api/v1/knowledge/bases` | 飞书登录后的 Session，写请求另验 Origin 和 CSRF Token |
| 发布工具 | `/api/v1/open/capabilities` | Bearer 凭证，按读取、写入、提审分别校验权限 |
| MCP 托管管理员 | `/api/v1/registry/{slug}/runtime` | 管理员登录 Session，操作需 Origin 和 CSRF 校验，发布凭证无权部署 |
| [Agent 客户端](docs/agent-access.md) | `POST /mcp` | 个人或知识库应用 Bearer 凭证，按主体与 scope 开放只读工具，限时 30 秒 |
| [飞书自建应用](docs/managed-agents.md) | 管理员在 `/hub/agents` 绑定 | 平台通过长连接接收单聊、可选群聊 @ 文本，并回复当前已启动的上线版本生成的答案 |
| [已有机器人或外部服务](docs/managed-agents.md) | `POST /api/v1/agents/{slug}/invoke` | 绑定此 Agent 的 Bearer 凭证，支持可选的 `conversationId` |
| 知识应用 | `/api/v1/knowledge/search`、`/api/v1/knowledge/images/:id` | 应用凭证，取图还支持短时签名链接 |

处理器通过 `c.Request.Context()` 传递身份、请求 ID 和取消信号。普通请求默认限时 1 分钟，整包上传与合并校验为 3 分钟，包下载为 15 分钟。模型对话和 Skill 生成沿用服务层的 5 分钟时限。可从[路由测试](backend/internal/http/platform_router_test.go)、[流式请求与取消测试](backend/internal/http/skill_builder_handler_test.go)和[下载中断测试](backend/internal/http/registry_download_test.go)查看关键场景。

## 结构

- `backend/`：Go/Gin、pgx/sqlc、goose、River、PostgreSQL + pgvector、MinIO、Redis（可选）；`internal/knowledge` 为知识服务。遗留 KB/RAG/聊天代码已删除（历史表保留），需参考时见 git 提交 `c18e34e`。
- `frontend/`：Next.js 15、React 19、Tailwind v4、Base UI/shadcn。
- `docs/`：产品设计、实施计划、验证记录与发布说明（`docs/releases/`）。

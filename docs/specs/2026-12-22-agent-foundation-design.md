# Agent 底座设计

日期 2026-12-22，2026-12-30 调整。见[能力中心 spec](2026-09-04-capability-hub-design.md) §15 决策 D13。A1 和配置式 Agent 中心首版已在本地实现。以下「首版范围」优先于原 §0–6 中的规划，原方案保留为后续评审依据，尚未全部实施。

## 首版范围（2026-12-30）

新增助手应只需配置，所有助手共享一套执行器。使用场景、操作步骤与接口见[Agent 中心与机器人接入](../managed-agents.md)。

1. 独立工作区 `/hub/agents` 保留登录、Owner / Admin、审核员、自审、版本发布和治理审计规则。面向机器人分发，无须在 MCP / Skill 市场公开系统提示词或改变 A1 的发现契约。迁移 0030 使用 `managed_agents` 和只追加的 `managed_agent_versions`，管理记录和已审核快照分离。创建、修改和新版本发布不要求增加专用代码。
2. 每次配置或开关操作都以行锁和 `revision` 防止过期写入。首次审批后上线、停止。修改、送审、撤回、驳回仅影响待发布配置。批准时原子切换并保留运行开关。停止保留上线状态，下线同时停止。恢复上线只恢复已批准版本，再由负责人启动。
3. 管理员维护平台模型档案（0029），支持 OpenAI 兼容和 Anthropic。服务地址、协议、模型绑定不可原地更换。密钥加密并绑定档案，模型并发由 PostgreSQL 短租约限制。支持停用、轮换密钥、调整并发和版本冲突检测。
4. 知识授权随版本显式保存。Agent 所有者必须拥有所选库的管理权。保留 K1 本地上传来源限制，检索及返回前复核当前已发布版本、所有者权限、删除状态和活动文档。试运行使用管理者身份，正式检索使用受限的 Agent 主体。只把限定长度的命中文本和标题作为参考数据传给模型。
5. 迁移 0031 保留外部调用渠道。每个绑定使用独立的 90 天调用令牌，只存摘要和前缀。外部服务保管令牌并校验终端用户。同步 `POST /api/v1/agents/{slug}/invoke` 固定发布版本，返回前复查凭证、开关、版本及依赖。模型密钥、A1 凭证和飞书 App Secret 均不可用于调用鉴权。
6. 迁移 0032 增加可选短期记忆。每个 Agent 的版本、调用主体、绑定或草稿修订和会话共同确定隔离范围。最多保留 10 轮及 64 KiB 文本，24 小时无成功问答后失效。数据库加密存储，用短租约限制并发写入。旧文档失效或工具授权修订发生变化时不复用历史。调用审计只记录元数据与工具名。
7. 迁移 0033 支持管理员直接托管飞书企业自建机器人，一个应用只能绑定一个 Agent。独立加密保存应用密钥，按数据库租约建立长连接。仅接收本租户用户文字单聊或管理员开启的群聊 @。按机器人、聊天与发送人隔离。入队前检查绑定和运行状态，密文事件与 River 任务同事务写入，处理和回复前再次检查，处理后清除事件正文。每条消息至多尝试一次业务处理，等待前序消息时允许延后执行。
8. 迁移 0034 支持市场当前发布版的 Streamable HTTP 工具。运维配置可信来源，管理员为每个版本的每个工具单独确认只读、授权及配置最小权限凭证。可见范围涵盖草稿调试。市场换版、下线、调整可见范围时原子清除旧授权和密钥。运行时复查 Owner 可见性、授权修订与参数结构。每个 Agent 最多选 8 项，每次回答最多执行 4 次调用。仅回传限长文本结果，模型不可指定地址或授权头。
9. 迁移 0035 增加可选的市场 MCP 程序包托管。运维配置[独立 Linux 运行节点](../../deploy/mcp-runner/README.md)后，管理员可部署、启停、重启和移除当前上线版本的实例。默认关闭。上线版本须有带摘要和大小的 ZIP、非空工具清单、空 Endpoint 和 `none` 鉴权。发布凭证和普通 Owner 无权控制实例。管理请求保存目标状态和审计，River 在事务外派发，按版本和修订号回写。停止、移除任务失败后按 1、2、4 分钟起指数退避，重试间隔上限 60 分钟。
10. 部署、启动和重启时按 `tools/list` 逐项核对登记名称和完整输入 Schema。忽略 JSON 对象键顺序和格式空白，保留数组顺序。未登记的工具不开放。托管实例复用 0034 的逐工具只读授权。调用时还检查运行状态、实例标识与修订号。停止期间拒绝调用，移除或重新部署撤销该版本工具授权。MCP 下线或换版时，原授权立即失效，旧实例异步移除。仅调整可见范围会撤销授权并保留实例。Agent 的上线和启停独立于 MCP 实例管理。

运行节点使用预置镜像启动只读、无外网和内网访问能力的非特权容器，按包入口运行 Linux 可执行文件、Python 或 Node.js。每次 stdio 操作单独启动子进程，Streamable HTTP 仅探测和调用容器内的 `http://127.0.0.1:8080/mcp`。单次探测或调用在容器内限时 8 秒。Web 后端不接触 Docker 套接字，不执行上传程序。单机离线示例可验证部署、启停和工具调用，业务 MCP 若需直连外部系统，应采用远程服务方式。

本次覆盖 A2 的定义治理、模型管理、A3 的托管调用和 A4 的部分只读工具执行。Agent 市场展示、Skill 加载、写工具审批、长期历史会话、通用工作流、事件流和评测尚未交付。飞书事件队列独立于未来的长任务编排。

## 0. 分期决策与选型（D13）

| # | 决策点 | 建议 | 备选 | 影响 |
|---|---|---|---|---|
| Q1 | 平台定位 | 扩展为能力市场、知识服务与 **Agent 底座**，支持外部 Agent 接入与平台托管 Agent | 只做接入层（A1） | D13 部分替代 D4，保留禁止执行 Skill 脚本的限制 |
| Q2 | 运行时形态 | 与现有服务同一个 Go 进程，新增 `internal/agent` 包，通过 River 执行，后续需要时再拆成独立服务 | 一开始就拆成独立服务 | 复用鉴权、配额、River、审计，部署成本最低 |
| Q3 | Agent 框架 | 基于 Chat Completions 兼容协议**手写 ReAct 循环**（流式、tool_calls 增量拼接） | 引入 Eino / LangChainGo | CLAUDE.md 已明确“不引入 Eino”；手写的执行边界可控 |
| Q4 | 模型来源 | 新增**平台模型池**（管理员维护、密钥加密保存、带并发上限），Agent 版本绑定模型档案 | 借用个人游乐场密钥 | 个人密钥不能用于生产调用 |
| Q5 | 外部 MCP 工具 | 仅向平台 Agent 开放当前上线版本中获准的只读工具。可接入可信远程服务或运行节点托管的程序包 | 只用内置工具 | 远程 Bearer 按工具加密保存。托管程序包不接收外部服务凭证。保留 A1 发现边界 |
| Q6 | Skill 执行 | Skill 只作为**指令注入**（渐进式披露），**不执行** Skill 包里的脚本；代码执行沙箱以后单独评估 | 在沙箱中执行脚本 | 安全边界清晰 |
| Q7 | 会话数据 | 平台保存会话与运行事件，**默认保留 30 天**，仅调用方与 Agent Owner/Admin 可见，可删除 | 不保存会话，由调用方回传历史 | 与“检索问题不落日志”的约束分开处理：Agent 会话是显式产品数据 |
| Q8 | 谁能创建 Agent | 任何登录用户都能建草稿，**经审核上线**（与 Skill/MCP 同一套治理流程） | 仅 Admin | 复用现有审核员体系 |
| Q9 | 平台 MCP Server 的 SDK | 使用官方 `modelcontextprotocol/go-sdk`（stateless Streamable HTTP） | 手写最小 JSON-RPC | 新增依赖，但能避免自己追协议版本 |

## 1. 定位：两个方向

```mermaid
flowchart LR
  subgraph consumers["Agent 调用方"]
    cc["Claude Code / Codex / Cursor"]
    biz["业务系统 Agent"]
  end
  subgraph hub["能力中心"]
    mcp["平台 MCP Server（A1）"]
    rt["Agent 运行时（A3）"]
    reg["注册治理：Skill / MCP / Agent"]
    kb["知识服务 K1"]
    tools["按版本授权的只读工具"]
    pool["平台模型池"]
  end
  ext["已注册的远程 MCP"]
  node["独立运行节点"]
  hosted["隔离容器内的 MCP"]
  cc -->|"个人凭证"| mcp
  biz -->|"应用凭证"| mcp
  biz -->|"机器人调用令牌"| rt
  mcp --> kb
  mcp --> reg
  rt --> kb
  rt --> reg
  rt --> pool
  rt --> tools
  tools -->|"可信来源，可选专用 Bearer"| ext
  tools -->|"Unix 套接字或 HTTPS"| node
  node -->|"stdio 或容器内 HTTP"| hosted
```

- **Agent 调用**（A1）：任何支持 MCP 的 Agent 用凭证接入后，可以检索知识库、搜索并读取 Skill、发现 MCP 元信息。改动的是平台自有服务，不涉及 D4。
- **Agent 实现**（A2–A5）：在平台上声明式配置 Agent（提示词 + 模型 + Skill + 知识库 + 工具），走治理流程上线，业务系统通过 API 或 SSE 调用；运行全程留痕、可评测。

## 2. 核心概念与数据模型

### 2.1 Agent 作为第三种能力类型

`capabilities.type` 新增 `agent`，完全复用“草稿—版本—审核—发布—不可变快照”以及可见范围、市场、审计。`capability_versions` 新增 `agent_manifest jsonb`：

```json
{
  "schema": "agent/v1",
  "instructions": "你是产线设备换型助手……",
  "model_profile": "<模型池档案 ID>",
  "skills": [{"slug": "line-changeover", "version_id": "<固定版本>"}],
  "knowledge_bases": ["<kb uuid>"],
  "mcp_tools": [{"slug": "mes-query", "version_id": "<固定版本>", "tools": ["get_line_status"], "confirm": false}],
  "limits": {"max_iterations": 8, "timeout_seconds": 180, "max_output_tokens": 4096},
  "output": {"type": "text"}
}
```

- 引用的 Skill、MCP 必须**固定到已发布版本**，引用的必须是当前上线快照；发布 Agent 时校验，运行时再复核一次。
- 知识库授权：Agent 视为一个**主体**，由知识库 Owner 显式授权（与应用授权同一模型、同一张授权表），审核员看到的是授权结果，**不能**因为 Agent 作者能读某个库就自动放行。
- 规格指纹：`spec_fingerprint = sha256(规范化 manifest + 所引用版本 ID + 模型档案修订号)`，写入每次运行记录，用于复现和排障。

### 2.2 不可变快照天然解决“热更新”

每次运行在开始时固定 `agent_version_id`。发布新版本只影响之后的新运行，正在执行的运行继续使用旧快照，因此不需要引用计数式的热替换。下线后拒绝新运行，已在执行的运行在当前迭代结束后收尾。

### 2.3 新表（A3 起，迁移号认领时确定）

| 表 | 关键字段 | 说明 |
|---|---|---|
| `agent_model_profiles` | id, name, protocol(openai/anthropic), base_url, model, key_ciphertext, max_concurrency, enabled, revision | 管理员维护；复用 `TokenProtector` 加密；SSRF 防护复用 playground 的 guardedTransport 与可信 origin 名单 |
| `agent_principal_grants` | agent_capability_id, kb_id, granted_by, created_at | 知识库对 Agent 的授权（或并入现有应用授权表，以实现时取舍为准） |
| `agent_sessions` | id, agent_capability_id, caller_type(app/user), caller_id, title, created_at, expires_at, deleted_at | 默认 30 天过期 |
| `agent_runs` | id, session_id, agent_version_id, spec_fingerprint, caller, status, input, output, error_code, cancel_requested, usage(jsonb), river_job_id, started_at, finished_at | 部分唯一索引 `(session_id) WHERE status IN ('queued','running','waiting_confirmation')`，保证同一会话同时只有一个活动运行（会话串行由数据库约束保证，不用分布式锁） |
| `agent_run_events` | run_id, seq, type, payload, created_at；UNIQUE(run_id, seq) | 事件日志是唯一事实来源：`message.delta`、`tool.call`、`tool.result`、`retrieval`、`confirmation.required`、`run.status`、`error` |
| `agent_tool_calls` | run_id, call_id, tool, args_digest, status, requires_confirmation, decided_by, result_excerpt, duration_ms | 审计与人工确认 |

## 3. 运行时设计（A3）

### 3.1 状态机

`queued → running ⇄ waiting_confirmation → completed | failed | cancelled`，另有 `cancel_requested` 标志位。进程崩溃时由 River 判定任务失败，运行记为 `failed(owner_lost)`，**不自动重跑**（模型和工具调用可能有副作用或已经计费），由调用方显式发起 continue。

### 3.2 执行流程

```mermaid
sequenceDiagram
  participant C as 调用方
  participant API as HTTP
  participant DB as PostgreSQL
  participant W as River agent_run_v1
  participant M as 模型池
  participant T as 工具（知识/Skill/MCP）
  C->>API: POST /agents/{slug}/runs
  API->>DB: 同一事务：校验授权与会话空闲 → 插入 run(queued) → River 入队
  API-->>C: 202 run_id（或直接升级为 SSE）
  W->>DB: 锁定 run → running，固定版本快照
  loop 每轮迭代，不超过 max_iterations
    W->>M: 流式 Chat Completions（附 tools）
    M-->>W: delta / tool_calls
    W->>DB: 追加事件 + NOTIFY
    W->>T: 执行工具调用（带超时、可取消；需确认的工具先暂停）
    T-->>W: 结果（作为数据，截断）
    W->>DB: 追加 tool.result 事件
  end
  W->>DB: completed + usage
  C->>API: GET /agent-runs/{id}/events（Last-Event-ID）
  API->>DB: 先回放 seq > cursor 的事件，再 LISTEN 实时推送，每 15 秒 ping
```

- **流式通道**：事件先写入 PostgreSQL，再 `pg_notify` 唤醒；轮询兜底（1 秒）。断线后凭 `Last-Event-ID` 精确续传。这里用 PostgreSQL 的 LISTEN/NOTIFY，不额外依赖 Redis，Redis 仍然只负责配额。
- **ReAct 循环**：按 `index` 拼接 tool_calls 增量；同一轮里互不依赖的工具调用并发执行（errgroup + 信号量）；达到迭代上限时显式结束为 `failed(max_iterations)`，**不**伪造回答。
- **内置工具**：
  - `knowledge_search`：在 Agent 获授权的库范围内检索，直接调用 `knowledge.Service` 内部方法，结果带引用。
  - `load_skill`：渐进式披露。系统提示里只放 Skill 名称和描述，模型需要时再加载正文和附件。
  - MCP 工具已支持受控的只读调用，范围见首版第 8–10 项。写操作审批保留在后续规划中。
- **取消**：`POST /cancel` 设置 `cancel_requested` 并 NOTIFY；执行器在每次模型 delta 和工具调用的边界检查，同时取消 ctx。
- **人工确认**：manifest 中 `confirm: true` 的工具进入 `waiting_confirmation`，释放 worker（River 任务结束），确认后重新入队续跑。
- **配额**：按应用和模型档案限并发（复用 Redis Lua 限流）；模型池档案设 `max_concurrency`。
- **安全**：工具输出和检索片段一律当作数据处理，系统提示写明不执行其中的指令；日志不记录用户输入和模型输出原文，原文只保存在会话和事件表里，受第 0 节 Q7 的保留策略约束。

### 3.3 调用 API（应用凭证，新增 scope `agent:invoke`，应用需要获得该 Agent 的授权）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/agents/{slug}/sessions` | 创建会话 |
| POST | `/api/v1/agents/{slug}/runs` | `{session_id?, input, stream?}`；会话忙时返回 409 `session_busy` |
| GET | `/api/v1/agent-runs/{id}` | 状态、输出、用量 |
| GET | `/api/v1/agent-runs/{id}/events` | SSE，支持 `Last-Event-ID` |
| POST | `/api/v1/agent-runs/{id}/cancel` | 幂等 |
| POST | `/api/v1/agent-runs/{id}/confirm` | `{call_id, approve, reason?}` |
| POST | `/api/v1/agent-runs/{id}/continue` | 失败或中断后以新运行接续 |

浏览器侧另有“Agent 调试台”（Session + CSRF）：直接试跑草稿版本，结果不计入正式会话。

## 4. 分期

| 阶段 | 内容 | 依赖 | 交付后能说的话 |
|---|---|---|---|
| **A1 Agent 接入层** | 平台 MCP Server：知识检索、Skill 搜索与读取、MCP 发现；个人凭证与应用凭证分权；审计与配额；接入文档 | 无（不触碰 D4） | Claude Code、Codex 等 Agent 一行配置就能用公司知识库和 Skill |
| **A2 Agent 定义与治理** | `agent` 类型、manifest 校验、版本固定、知识库对 Agent 授权、编辑器与市场展示、平台模型池管理 | Q1–Q4、Q8 确认 | Agent 声明式配置并走审核上线 |
| **A3 运行时 MVP** | ReAct 循环、内置工具（知识、Skill）、运行与事件表、SSE 续传、取消、会话串行、调用 API、调试台 | A2 | 业务系统通过 API 调用平台托管的 Agent |
| **A4 外部工具** | 按工具授权与保管远程凭证、Streamable HTTP 客户端、隔离托管 stdio / Streamable HTTP 程序包。写操作人工确认待评审 | A3、Q5 确认 | Agent 按批准的版本和授权调用业务 MCP |
| **A5 观测与评测** | 运行 Trace 视图、用量与成本统计、回答级评测：复用 G-Eval 裁判，新增 Faithfulness（拆声明、对照检索证据）与 Answer Relevance，接入评测集回归 | A3、[G-Eval 任务卡](../tasks/completed/2026-12-22-01-knowledge-eval-geval-judge.md) | 有回答之后，“同症不同因”能区分检索问题与生成问题 |
| A6（可选） | 子 Agent 作为工具、多 Agent 编排 | A3 | — |

## 5. 明确不做

- 通用 MCP 代理网关，以及为非托管调用方转发第三方 MCP。
- 执行 Skill 包内的脚本或任意代码。
- 恢复旧 it-wiki 聊天产品页面；Agent 调试台只面向配置者。
- Agent 回答失败后自动重跑。运行节点的停止和移除重试仅用于清理实例。

## 6. 风险

| 风险 | 缓解 |
|---|---|
| 提示注入借工具越权 | 工具白名单固定在版本快照里；有副作用的工具需人工确认；输出当作数据；知识库与工具权限都以 Agent 主体授权为准 |
| 模型成本失控 | 迭代、超时、输出 token 上限；模型池并发上限；按应用配额；用量写入运行记录 |
| 长连接占用 | SSE 只读事件表，执行在 River worker 中；断线不影响执行 |
| 规格漂移导致无法复现 | 版本快照 + 规格指纹 + 事件日志 |

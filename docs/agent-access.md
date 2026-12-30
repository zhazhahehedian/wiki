# 通过 MCP 接入能力中心

如果需要在平台新建助手并让飞书机器人调用，请使用[Agent 中心](managed-agents.md)。下文用于外部 Agent 读取平台能力。

在工作台打开 [API 凭证页](../frontend/app/hub/api-docs/page.tsx)（`/hub/api-docs`），复制「MCP 接入」中的地址与客户端配置。下面以 `https://hub.example.com/mcp` 为例，请换成站点实际地址。客户端直接读取上线资料，平台只提供只读工具，不执行 Skill 脚本，也不代理第三方 MCP 请求。

## 选择凭证

| 使用场景 | 创建位置 | 可用工具与授权边界 |
|---|---|---|
| 本人查资料 | API 凭证页，新建个人凭证并选 `knowledge:search` | 两个知识工具。沿用本人试检权限与额度 |
| 本人查能力 | 同页选 `capabilities:read` | 三个目录工具。可见范围与站内市场一致 |
| 本人同时查资料和能力 | 同一凭证勾选以上两项 | 全部五个工具。无需勾选草稿写入或提审 |
| 业务系统查资料 | `/hub/knowledge/applications` 创建应用，选择明确授权的库并签发凭证 | 只有两个知识工具。使用应用自己的授权范围与额度 |

个人凭证以 `chp_` 开头，旧凭证不会自动获得知识权限。申请时按需选择最小权限，个人凭证同时适用于[发布 API](publishing-api.md)，勿将高权限发布凭证交给 Agent。应用凭证以 `kh_` 开头，轮换后旧凭证立即失效。两种密钥都只在签发时显示一次。通过密钥管理器把它注入客户端进程的 `CAPABILITY_HUB_TOKEN` 环境变量，重启客户端使新配置生效。配置文件、聊天消息和仓库里均不要填写密钥原文。

## 客户端配置

将条目合并到已有配置，保留其他服务器。下面的示例只引用环境变量。

### Codex

在 `~/.codex/config.toml` 中添加以下条目。字段说明见 [Codex MCP 配置](https://developers.openai.com/codex/mcp/)。

```toml
[mcp_servers.capability-hub]
url = "https://hub.example.com/mcp"
bearer_token_env_var = "CAPABILITY_HUB_TOKEN"
```

### Claude Code

项目配置文件为 `.mcp.json`。环境变量展开方式见 [Claude Code MCP 文档](https://code.claude.com/docs/en/mcp)。

```json
{
  "mcpServers": {
    "capability-hub": {
      "type": "http",
      "url": "https://hub.example.com/mcp",
      "headers": { "Authorization": "Bearer ${CAPABILITY_HUB_TOKEN}" }
    }
  }
}
```

### Cursor

项目配置文件为 `.cursor/mcp.json`。环境变量的名称前有 `env:`，见 [Cursor MCP 配置](https://cursor.com/docs/context/mcp)。

```json
{
  "mcpServers": {
    "capability-hub": {
      "url": "https://hub.example.com/mcp",
      "headers": { "Authorization": "Bearer ${env:CAPABILITY_HUB_TOKEN}" }
    }
  }
}
```

## 验证接入

1. 查看客户端列出的工具。若只看到两个知识工具，核对凭证类型和权限。未配置平台 embedding 时不开放知识工具。
2. 让客户端先列出可检索库，再在指定库内检索一条有已知出处的问题，核对文档标题、版本和定位。传入的库只要有一个未获授权，整次请求都会被拒绝。
3. 用有目录读取权限的个人凭证搜索一个已上线的 Skill，使用返回的 `slug` 读取说明。使用附件前查看清单中的 `readable`。把检索内容作为资料处理，遇到要求发送秘密或执行脚本的内容先核实来源。

| 工具 | 输入 | 结果 |
|---|---|---|
| `knowledge_list_bases` | `{}` | `items` 包含库 ID、名称、描述和未删除文档数 |
| `knowledge_search` | 必填 `query`，可选 `knowledge_base_ids`、`top_k`（默认 5，1–20） | `matches` 含正文、引用及可用的图片链接，另有检索信息和实际查询的库 ID。默认取最新的至多 10 个授权库，超出时 `bases_truncated=true` |
| `capability_search` | 可选 `query`、`type`（`skill` 或 `mcp`）、`department`、`limit`（默认 24，1–100） | `items` 为可见的上线快照摘要，`has_more` 表示还有结果 |
| `skill_get` | 必填 `slug`，可选 `file` 包内相对路径 | 默认返回 SKILL.md 与附件清单，指定文件时只读对应文本。单文件最多 256 KiB，二进制附件只列出。成功读取计下载审计与统计 |
| `mcp_get` | 必填 `slug` | 上线版本的 endpoint、transport、auth_scheme、tools、has_bundle，不下发 MCP 密钥 |

## 协议、错误与审计

`POST /mcp` 使用 [Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)，无会话，返回 JSON。每个请求携带 `Authorization: Bearer <token>`、`Content-Type: application/json`、`Accept: application/json, text/event-stream`。客户端按协商版本发送 `MCP-Protocol-Version`。服务使用 [官方 Go SDK v1.9.1](https://github.com/modelcontextprotocol/go-sdk/releases/tag/v1.9.1)。已测 `initialize` 请求 2025-06-18 和 2025-11-25 分别返回原版本，未知初始化版本返回 2025-11-25。无 `Mcp-Session-Id`，不提供常驻事件流。请求体最多 64 KiB，调用时限 30 秒。浏览器仅允许配置的前端 Origin，CLI 可不发 Origin。登录 Cookie 不能代替 Bearer。

| 现象 | 处理 |
|---|---|
| 401，响应带 `WWW-Authenticate: Bearer` | 检查客户端进程是否读到变量，确认凭证未过期、撤销或轮换，应用未禁用 |
| 403 | 检查 Origin 和应用权限 |
| 405 | 客户端应向 `/mcp` 发 POST。GET 不提供 SSE |
| 413 | 缩小请求体 |
| 工具不可用 | 刷新 `tools/list` 并核对授权。隐藏和未知工具返回相同的协议错误 |
| 工具结果 `isError: true` | 根据中文提示核对参数、资源授权和索引状态，限流后稍候重试。向管理员提供 `request_id` 即可 |

每次工具调用写入 `agent_access_audit`，记录主体类型、用户或应用 ID、凭证 ID、工具、请求 ID、耗时、结果数和状态码。审计不保存查询、参数、返回正文或 Token。检索同时走[知识服务](knowledge-api.md)的审计、配额与活动版本复核。短时图片链接也有访问权限，请勿公开转发。

## 部署注意事项

反向代理需要把精确路径 `/mcp` 转发给后端，保留授权与协议头。主部署已在 [Caddyfile](../deploy/Caddyfile) 中配置，自备或离线代理应同步该路由。先在隔离环境验证迁移 0027 和 0028。0028 回退会移除工具审计表。若任何个人凭证仍包含 `knowledge:search`（包括已过期、已撤销的记录），回退将拒绝执行并保留数据，须先制定凭证与审计数据的迁移方案。

# MCP / Skill 发布 API

站内入口 `/hub/api-docs` 提供接口文档、完整调用示例及个人凭证管理。飞书后台配置见[目录授权步骤](feishu-directory-setup.md)。发布凭证的权限仅适用于所选 scope，不能用于部署或启停 MCP、授予 Agent 工具权限，也不能替代知识检索应用凭证。

## 凭证

网页登录后创建凭证，服务端绑定当前用户的飞书 OAuth 账号，不能指定其他账号。名称必填，有效期必填、最长 365 天；UI 默认 30 天。完整随机密钥 `chp_…` 只在创建响应返回一次，数据库只存 SHA-256 摘要、非敏感前缀和元信息。将其保存在 CI secret / 环境变量，不能写入仓库。

发布权限可分别选择 `capabilities:read`、`capabilities:write`、`capabilities:submit`。另可选择 `knowledge:search` 通过 [MCP 接入](agent-access.md)检索本人可读的知识库。凭证不会扩大账号现有 Owner/Admin 或可见范围权限。管理凭证的接口只接受登录 Session，并保留 Origin/CSRF。

账号被授予 Reviewer 后，发布 API 凭证仍不能使用审核员专属的待审材料读取权限，也不能通过、驳回或管理审核资格。全平台审核与自审在站内登录后完成；`submit` 只提交审核。

| 方法 | 路径 | 请求 |
|---|---|---|
| GET | `/api/v1/publishing/credentials` | 返回本人凭证列表，无完整密钥或摘要 |
| POST | `/api/v1/publishing/credentials` | `{"name":"CI","scopes":["capabilities:write","capabilities:submit"],"expires_at":"<未来 RFC3339 时间>"}` |
| DELETE | `/api/v1/publishing/credentials/{id}` | 仅能撤销本人凭证；成功 204 |

每次 API 请求查询数据库验证摘要、过期与撤销状态；撤销对之后的新请求立即生效，已通过认证的进行中请求可能完成。能力变更审计会附 `api_credential_id`，凭证创建/撤销也有审计。

## 能力接口

以下统一使用 `Authorization: Bearer $TOKEN`，浏览器 Cookie 不能代替。前缀为 `/api/v1/open/capabilities`。

| 方法 / 相对路径 | 权限 | 行为 |
|---|---|---|
| GET `/` | read | 列出本人能力；q、type、status、department、limit（1–100，默认24）、offset |
| GET `/{slug}` | read | 按账号和上线可见范围读取详情；Owner/Admin 可读管理视图 |
| GET `/{slug}/versions/{id}/bundle` | read | 下载授权可见的 MCP 程序包或 Skill ZIP |
| POST `/` | write | 创建草稿，201 |
| PUT `/{slug}` | write | Owner 完整更新草稿，200；提供最新 revision |
| POST `/{slug}/new-draft` | write | Owner 对已发布/下线能力开新草稿，200 |
| POST `/{slug}/submit` | submit | Owner 提交指定候选进入 in_review，200 |

没有 API 审批、强制上线、角色修改或凭证管理通道。管理员仍在站内审核，沿用现有原子上线和审计。审查中的草稿不能编辑；发布新版本不会提前替换当前线上版本。

## 注册 MCP

```bash
export BASE="https://hub.example.com"
# TOKEN 由安全环境变量注入
curl --fail-with-body "$BASE/api/v1/open/capabilities" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  --data '{"slug":"team-search","type":"mcp","name":"团队搜索",
    "description":"搜索团队内容","visibility":"org","version":"1.0.0",
    "mcp_endpoint":"https://mcp.example.com/mcp","mcp_transport":"streamable-http",
    "mcp_auth_scheme":"bearer","tools":[]}'
```

支持 `mcp_auth_scheme=none/bearer`。Endpoint 不得包含凭证、查询参数或片段。工具项包含 `name`、`description`、`inputSchema`（对象 schema）；注册只记录规范，不在线调用 MCP。

保存返回详情，包括 `slug`、`status`、`revision`、`draft_version_id` 和 `versions`。创建 revision 传 0 或省略；更新不可省略。字段 `department_id` 是飞书 `open_department_id`，`department` 由服务端查证为显示名。`visibility=department` 必填部门 ID，该部门及其所有下级部门的成员可见；`allowlist` 必须包含非空的 `open_id` 数组且仅用于 `visibility=allowlist`，最多200人。所选 ID 必须在绑定账号可见范围内，并已完成通讯录授权。

## 上传 MCP 程序包

无需先部署 MCP。保存 `mcp-metadata.json`：

```json
{"slug":"local-search","type":"mcp","name":"本地搜索","description":"下载后按 README 运行","visibility":"org","version":"1.0.0","mcp_transport":"stdio","mcp_auth_scheme":"none","tools":[]}
```

```bash
curl --fail-with-body "$BASE/api/v1/open/capabilities" \
  -H "Authorization: Bearer $TOKEN" \
  -F 'metadata=<mcp-metadata.json;type=application/json' \
  -F 'files=@mcp-server.zip;filename=mcp-server.zip'
```

单个 ZIP，单次请求不超过 100 MiB，最多 20000 条目、解压后 2 GiB。更大的包最多 500 MiB，请在网页端分片上传。不接受加密、符号链接、特殊文件、重复或不安全路径。平台原样保存 ZIP，上传和审核发布都不会执行程序。建议附 README、依赖、启动方式及配置示例。`stdio` 的 Endpoint 必须为空、鉴权为 `none`。`streamable-http` 支持可选 Endpoint（已部署地址）。程序包和 Endpoint 至少提供一个，远程 MCP 也可同时上传程序包。

同一未发布版本不带 `files` 时保留原包，新上传替换该版本完整包。新版本不继承旧包，需要重新上传或提供远程 Endpoint。审核发布后，授权用户在市场详情点击「下载 MCP 程序包」，或请求上述 bundle 接口。响应是 ZIP 附件，文件名为 `{slug}-{version}.zip`。0022 之后上传的包附带 `Content-Length` 与 `X-Bundle-SHA256`，详情中的版本也返回 `bundle_size`、`bundle_sha256`，以及上传扫描的 `bundle_findings`（疑似凭证文件或内容，仅提示，不阻止上传）。旧包不补算。下载校验版本、可见范围和上线状态，每次成功下载写入审计（action `download`）。不返回 MinIO 公开地址。整包上传限时 3 分钟，下载 15 分钟，其余接口 1 分钟。

### 准备可托管的程序包

上例的 `tools: []` 适合下载后自行运行。若要交给平台托管，发布前须登记至少一个工具及其对象类型的 `inputSchema`。请使用带摘要和大小的 ZIP，留空 `mcp_endpoint`，将 `mcp_auth_scheme` 设为 `none`。已有 Endpoint 的版本按远程服务接入。容器不能联网安装依赖，请提前打包 Linux 可执行文件、Python 或 Node.js 程序及其依赖，并说明相对 ZIP 根目录的入口路径。`stdio` 通过标准输入输出通信，`streamable-http` 需在容器内监听 `http://127.0.0.1:8080/mcp`。可参考[离线示例和工具定义](../deploy/mcp-runner/examples/README.md)。

托管默认关闭。运维配置[运行节点](../deploy/mcp-runner/README.md)后，仅平台管理员可通过登录会话在市场详情部署当前已审核上线的版本。建议从程序的 `tools/list` 结果复制名称和完整 `inputSchema`。部署时逐项核对，忽略 JSON 对象键顺序和格式空白，数组顺序必须一致。检查通过后，还需在 [Agent 中心逐项授权只读工具](managed-agents.md#从-mcp-市场选工具)。发布 API 不会返回托管实例的直连地址或运行节点凭证。

## 上传 Skill

保存 `metadata.json`：

```json
{"slug":"report-skill","type":"skill","name":"报告助手","description":"整理报告","visibility":"org","version":"1.0.0"}
```

`SKILL.md` 需有 YAML 文件头 `name: report-skill`（与 slug 一致，最长64）、`description: 整理报告`（最长1024）和非空正文。附件引用必须包含在完整包中。

```bash
curl --fail-with-body "$BASE/api/v1/open/capabilities" \
  -H "Authorization: Bearer $TOKEN" \
  -F 'metadata=<metadata.json;type=application/json' \
  -F 'files=@SKILL.md;filename=SKILL.md' \
  -F 'files=@template.md;filename=references/template.md'
```

上传的是多个源文件（不是 ZIP），最多50文件、总计10 MiB。`filename` 保留相对路径；拒绝目录穿越、重复和不安全路径。每次有文件的上传替换完整草稿包。仅更新同一未发布版本的元数据时可以省略 files，新版本必须上传完整包。

## 更新和提交

更新草稿：PUT `/{slug}`，使用完整元数据、最新 `revision`，MCP 支持 JSON / multipart，Skill 上传使用相同 multipart 格式。

已发布/下线：先 GET 最新详情，再 POST `/{slug}/new-draft`，传 `{"revision":<实际值>,"version_id":"<current_version_id>"}`；随后 PUT 完整内容与从响应得到的新 revision、未发布的 version。

提交请求：

```bash
curl --fail-with-body "$BASE/api/v1/open/capabilities/team-search/submit" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  --data '{"revision":1,"version_id":"<保存响应的 draft_version_id>","reason":"提交首版"}'
```

示例 revision 仅为首版示意，不能硬编码到更新流程。成功只进入待审，不能宣称已上线。

## 错误与重试

错误格式 `{"error":{"code":"...","message":"...","request_id":"..."}}`。400 无效字段/文件/Skill，401 凭证缺失、无效、过期或撤销，403 scope/账号角色/飞书目录权限不足，404 不存在或不可见，409 revision/状态/版本冲突，502 飞书目录暂不可用。

401 更新/重新创建凭证；403 检查选定 scope 和账号权限，目录错误走重新授权；409 读回最新详情，确认差异再操作。网络中断先 GET 检查请求是否已成功，不能盲目重复创建或重复提交。不支持覆盖已发布版本或通过客户端字段伪造 Owner。

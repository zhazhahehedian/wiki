import Link from "next/link";
import { AgentAccess } from "./agent-access";
import { PublishingCredentials } from "./publishing-credentials";

const mcp=`# BASE 使用后端地址；同域部署可使用站点地址
export BASE="https://hub.example.com"
# 从安全环境变量或密钥管理服务注入 TOKEN，不写入仓库

curl --fail-with-body "$BASE/api/v1/open/capabilities" \\
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \\
  --data '{"slug":"team-search","type":"mcp","name":"团队搜索",
    "description":"搜索团队内容","visibility":"org","version":"1.0.0",
    "mcp_endpoint":"https://mcp.example.com/mcp",
    "mcp_transport":"streamable-http","mcp_auth_scheme":"bearer","tools":[]}'`;
const mcpPackage=`# mcp-metadata.json 包含以下 JSON（无需预先部署）：
{"slug":"local-search","type":"mcp","name":"本地搜索",
 "description":"下载后按 README 运行","visibility":"org","version":"1.0.0",
 "mcp_transport":"stdio","mcp_auth_scheme":"none",
 "tools":[{"name":"search","description":"搜索内容",
   "inputSchema":{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}}]}

curl --fail-with-body "$BASE/api/v1/open/capabilities" \\
  -H "Authorization: Bearer $TOKEN" \\
  -F 'metadata=<mcp-metadata.json;type=application/json' \\
  -F 'files=@mcp-server.zip;filename=mcp-server.zip'`;
const skill=`# metadata.json 包含以下 JSON：
{"slug":"report-skill","type":"skill","name":"报告助手",
 "description":"整理报告","visibility":"org","version":"1.0.0"}

# SKILL.md 须有 YAML 文件头：
# ---
# name: report-skill
# description: 整理报告
# ---
# 后接非空指令正文；包内引用的文件须一并上传。

curl --fail-with-body "$BASE/api/v1/open/capabilities" \\
  -H "Authorization: Bearer $TOKEN" \\
  -F 'metadata=<metadata.json;type=application/json' \\
  -F 'files=@SKILL.md;filename=SKILL.md' \\
  -F 'files=@template.md;filename=references/template.md'`;
const submit=`# 从保存响应获取 revision 和 draft_version_id，代入下列字段：
curl --fail-with-body "$BASE/api/v1/open/capabilities/team-search/submit" \\
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \\
  --data '{"revision":1,"version_id":"<draft_version_id>","reason":"提交首版"}'
# 成功返回 status: "in_review"；管理员在站内审核通过后上线。`;
const update=`# 1. 读取最新 revision、status、current_version_id
curl --fail-with-body "$BASE/api/v1/open/capabilities/team-search" -H "Authorization: Bearer $TOKEN"

# 2. 已发布/下线能力先创建草稿（仍需 Owner 身份）
curl --fail-with-body "$BASE/api/v1/open/capabilities/team-search/new-draft" \\
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \\
  --data '{"revision":3,"version_id":"<current_version_id>","reason":"准备新版本"}'

# 3. updated-metadata.json 填完整元数据、响应中的新 revision 和未发布的 version
curl --fail-with-body -X PUT "$BASE/api/v1/open/capabilities/team-search" \\
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \\
  --data-binary @updated-metadata.json
# Skill 新版本用 multipart 重新上传完整包；随后用新 revision/draft_version_id 提交。`;

function Code({children}:{children:string}){return <pre className="overflow-x-auto rounded-lg bg-zinc-950 p-4 text-xs leading-6 text-zinc-100"><code>{children}</code></pre>}
export function PublishingAPIDocs(){return <div className="mx-auto max-w-5xl space-y-8 pb-10 [&_code]:wrap-anywhere">
  <header><p className="text-xs font-medium tracking-wider text-blue-600">CAPABILITY HUB API</p><h1 className="mt-2 text-2xl font-semibold">接口文档与 API 凭证</h1><p className="mt-3 text-sm leading-6 text-zinc-500">通过 MCP 接入 Agent，或从脚本和 CI 注册、更新、提交 MCP / Skill。仅 Owner 可维护自己的能力，管理员在站内审核。</p><nav className="mt-4 flex flex-wrap gap-4 text-sm text-blue-700"><a href="#credentials">管理凭证</a><a href="#agent-access">MCP 接入</a><a href="#endpoints">接口一览</a><a href="#examples">调用示例</a><Link href="/hub/reviews">审核队列</Link></nav></header>
  <PublishingCredentials/>
  <AgentAccess/>
  <section className="space-y-3 rounded-xl border border-zinc-200 bg-white p-5 sm:p-6">
    <h2 className="text-lg font-semibold">调用托管 Agent</h2>
    <p className="text-sm leading-6 text-zinc-600">
      平台管理员可在 <Link className="text-blue-700 underline" href="/hub/agents">Agent 中心</Link> 的「飞书机器人」中直接绑定飞书应用。已有业务服务要自行发起请求时，选择已上线的助手，在「外部 API」复制调用地址并签发独立凭证。请只在服务端使用凭证。
    </p>
    <pre className="overflow-x-auto rounded-lg bg-zinc-950 p-4 text-xs leading-6 text-zinc-100">{`POST /api/v1/agents/{slug}/invoke
Authorization: Bearer <机器人凭证>
Content-Type: application/json

{"input":"国内出差住宿需要哪些报销材料？","conversationId":"user-1.trip-5"}`}</pre>
    <p className="text-sm leading-6 text-zinc-600">问题限 2000 字。成功时读取 output、发布版本 version 和实际调用的工具列表 tools。个人发布凭证和知识应用凭证不能用于此接口。</p>
    <p className="text-sm leading-6 text-zinc-600">
      启用记忆时，使用 conversationId 区分同一凭证下的用户和会话，限 1–128 位英文字母、数字、下划线、点、冒号和连字符。请在服务端验证发送人并生成独立标识，避免不同用户共用对话。记忆 24 小时后失效，省略标识时独立回答。清空记忆时发送 <code>{'{"conversationId":"user-1.trip-5","reset":true}'}</code>。
    </p>
  </section>
  <section id="endpoints" className="space-y-4"><h2 className="text-lg font-semibold">发布 API 鉴权与接口</h2><p className="text-sm leading-6 text-zinc-600">请求头使用 <code>Authorization: Bearer &lt;API 凭证&gt;</code>。以下路径均以 <code>/api/v1/open/capabilities</code> 开头。个人凭证不能管理其他凭证或审批上线。缺少接口所需权限时返回 403。撤销或过期后，新请求返回 401，已开始处理的请求可能完成。</p>
    <div className="overflow-x-auto"><table className="w-full text-left text-sm"><thead><tr className="border-b"><th className="p-3">方法 / 相对路径</th><th className="p-3">用途</th><th className="p-3">权限</th></tr></thead><tbody>{[
      ["GET /","分页列出自己的能力；q、type、status、department、limit（1–100）、offset","read"],
      ["GET /{slug}","详情、revision 和版本 ID；仍校验 Owner/Admin/上线可见范围","read"],
      ["GET /{slug}/versions/{id}/bundle","下载授权可见的 MCP 程序包或 Skill ZIP","read"],
      ["POST /","注册 MCP JSON 或上传 MCP/Skill multipart；返回 201 草稿","write"],
      ["PUT /{slug}","完整更新草稿；必填最新 revision，返回 200","write"],
      ["POST /{slug}/new-draft","已发布或下线后创建新草稿，保留上线版本","write"],
      ["POST /{slug}/submit","提交精确候选版本至审核，返回 200","submit"],
    ].map(([path,purpose,scope])=><tr key={path} className="border-b border-zinc-100"><td className="whitespace-nowrap p-3 font-mono text-xs">{path}</td><td className="min-w-56 p-3 text-zinc-600">{purpose}</td><td className="p-3 font-mono text-xs">capabilities:{scope}</td></tr>)}</tbody></table></div>
  </section>
  <section className="space-y-3 rounded-xl border border-zinc-200 bg-white p-5 sm:p-6">
    <h2 className="text-lg font-semibold">托管 MCP 程序包</h2>
    <p className="text-sm leading-6 text-zinc-600">
      托管要求当前上线版本有 ZIP、无 Endpoint，鉴权为 none。在 tools 中至少登记一个与实际名称匹配的工具，调用参数会按 inputSchema 校验。使用 stdio 或 Streamable HTTP，HTTP 程序监听 127.0.0.1:8080/mcp。运行环境不能访问互联网，请随包提供依赖，或由管理员在运行镜像中预装。
    </p>
    <p className="text-sm leading-6 text-zinc-600">
      管理员从<Link href="/hub/registry" className="text-blue-700 underline">能力市场</Link>的服务详情操作。以下接口使用管理员登录会话，写操作还需 CSRF 校验。个人发布凭证不能部署服务。
    </p>
    <Code>{`GET /api/v1/registry/{slug}/runtime
POST /api/v1/registry/{slug}/runtime/deploy
{"versionId":"<当前上线版本 ID>","revision":0,"runtime":"python","entrypoint":"main.py"}

POST /api/v1/registry/{slug}/runtime/{start|stop|restart|remove}
{"versionId":"<当前上线版本 ID>","revision":1}`}</Code>
    <p className="text-sm leading-6 text-zinc-600">
      runtime 取 binary、python 或 node。entrypoint 是 ZIP 内相对路径，限 1–240 字节，用 / 分隔。每级名称以英文字母、数字或下划线开头，后续还允许点和连字符。Python 需要 .py 文件，Node.js 支持 .js、.mjs 和 .cjs。
    </p>
    <p className="text-sm leading-6 text-zinc-600">
      versionId 和 revision 使用最新查询结果。返回 202 表示已受理，可轮询 GET 查看进度。状态变为 running 后，前往<Link href="/hub/agents#tools" className="text-blue-700 underline">工具管理</Link>逐项授权。重新部署或移除部署会撤销此版本的授权。
    </p>
  </section>
<section className="space-y-3"><h2 className="text-lg font-semibold">请求与返回</h2><p className="text-sm leading-7 text-zinc-600">保存必填 <code>slug、type、name、description、visibility、version</code>；创建的 <code>revision</code> 为 0 或省略，更新必须使用读取响应中的 revision。MCP 的 mcp_transport 支持 stdio / streamable-http，mcp_auth_scheme 为 none / bearer。stdio 必须不填 Endpoint、鉴权为 none。HTTP 可选 Endpoint，不得含凭证、查询参数或片段。Endpoint 和程序包至少有一个；tools 声明工具清单。</p><p className="text-sm leading-7 text-zinc-600">MCP 上传使用 multipart 的 metadata JSON 与单个 files ZIP，单次请求最大 100 MiB（更大的包最多 500 MiB，请在网页端分片上传），最多 20000 条目、解压后 2 GiB，不支持加密、符号链接或不安全路径。建议附 README、依赖和启动说明。Skill 上传多个源文件，相对路径放在 filename 中，最多 50 文件、共 10 MiB。上传会替换该草稿版本的完整包；同一未发布版本可不带 files 保留原包，新版本需要重新上传或提供远程 MCP Endpoint。审核上线后可供下载，符合条件的 MCP 程序包可由管理员另行部署。</p><p className="text-sm leading-7 text-zinc-600">visibility 为 org / department / allowlist。部门使用 <code>department_id</code>（飞书 open_department_id），名称由服务端确认；名单用 <code>allowlist</code> 中的 open_id。指定部门时，该部门及其所有下级部门的成员可见，上级和平级部门不可见。所选部门和用户必须在绑定账号的飞书可见范围内，且账号已完成通讯录授权。名称不用于匹配新的部门权限。</p>
    <Code>{`// 保存响应（节选）；读回实际值，勿硬编码 revision 或 ID
{"slug":"team-search","status":"draft","revision":1,
 "draft_version_id":"<uuid>","is_owner":true,"versions":[{"id":"<uuid>","version":"1.0.0"}]}
// 动作请求
{"revision":1,"version_id":"<uuid>","reason":"可选说明"}
// 分页响应
{"items":[],"has_more":false}`}</Code>
  </section>
  <section id="examples" className="space-y-5"><h2 className="text-lg font-semibold">调用示例（Bash / curl）</h2><h3 className="font-medium">注册远程 MCP</h3><Code>{mcp}</Code><h3 className="font-medium">上传 MCP 程序包</h3><Code>{mcpPackage}</Code><h3 className="font-medium">上传 Skill 完整包</h3><Code>{skill}</Code><h3 className="font-medium">提交审核</h3><Code>{submit}</Code><h3 className="font-medium">更新已发布能力</h3><Code>{update}</Code></section>
  <section className="space-y-3"><h2 className="text-lg font-semibold">错误与重试</h2><p className="text-sm leading-7 text-zinc-600">400：字段、文件路径或 Skill 发布格式不合法；401：凭证缺失、无效、过期或撤销；403：凭证权限、账号角色或飞书目录权限不足；404：资源不存在或对账号不可见；409：revision、状态或版本冲突；502：飞书目录暂不可用。错误为 <code>{'{"error":{"code":"…","message":"…","request_id":"…"}}'}</code>。</p><p className="text-sm leading-7 text-zinc-600">遇到 409 应重新读取并确认差异后提交。网络中断时先 GET 确认保存/提交是否成功，再决定重试；重复创建同一 slug、重复覆盖已发布版本均会冲突。服务不承诺任意写请求可盲目重试。</p></section>
</div>}

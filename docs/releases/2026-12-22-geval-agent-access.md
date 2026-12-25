# G-Eval 检索评测与 Agent 接入层 A1

本批交付两项功能。知识库 Owner 和管理员可以用 G-Eval 复核检索结果。外部 Agent 可以通过 MCP 检索授权知识、读取上线 Skill 和查看 MCP 接入信息。本批不包含托管 Agent 运行时。

## 公司打包与上线检查

1. 在公司电脑的干净 `main` 工作区执行 `git pull --ff-only origin main`，再执行 `bash deploy/company/build-release.sh`。本批的 `MIGRATION_VERSION` 应为 `28`。上传整个发版目录，按[公司发版流程](../../deploy/company/README.md)执行备份、迁移验证和升级。
2. **单独检查服务器的 Caddy 路由。** 公司离线包不替换网关配置。若现有匹配器为 `@backend path /api/* /healthz`，在原行追加 ` /mcp`，保留原有域名、端口和安全设置。验证配置并重载网关。若前面还有一层反向代理，同样要转发该路径与 Authorization 请求头。
3. 从客户端验证公开入口。将下方地址替换为公司站点。故意不带凭证的请求应返回 **401** 和 `WWW-Authenticate: Bearer`。如果收到网页或 404，先检查网关。直接在浏览器打开该路径会发 GET，返回 405 属于预期。

   ```bash
   curl -i -X POST 'https://hub.example.com/mcp' -H 'Content-Type: application/json' -d '{}'
   ```

4. **G-Eval 默认关闭。** 如需演示，在服务器 `config/backend.env` 同时配置 `KNOWLEDGE_JUDGE_BASE_URL`、`KNOWLEDGE_JUDGE_API_KEY`、`KNOWLEDGE_JUDGE_MODEL`，按发版流程重建后端。只填部分配置会阻止启动。选择允许处理该资料且支持 `top_logprobs` 的模型，用无敏感信息的样例先试跑一次。无需为此替换正在使用的向量模型。

回退前核对备份。存在带 `knowledge:search` 的个人凭证时，0028 会拒绝回退，撤销凭证仍会保留记录。0027 回退会移除裁判数据。

## 同事演示顺序

1. **看权限。** 在 `/hub/api-docs` 展示 [MCP 接入配置](../agent-access.md)。给演示账号的个人凭证勾选 `knowledge:search` 和 `capabilities:read`，让客户端从环境变量读密钥。提前完成签发，投屏时只展示配置模板。个人凭证可见 5 个工具，知识库应用凭证只可见 2 个知识工具。
2. **查资料。** 让客户端列出可读库，检索一条预先准备的问题，核对原文、标题、版本和定位。再搜索一个已上线的 Skill，读取 SKILL.md 和附件清单。平台不执行包内脚本，也不下发第三方 MCP 密钥。
3. **复核检索。** 在知识库评测页对同一问题运行单题追踪。启用裁判后，先看每个片段是否相关，再看合起来能否回答。规则通过却证据不足时检查切块和文档。规则失败却证据充分时复核标注。原有归因与三项检索指标保持不变，在线检索不会调用裁判。

## 验证范围

后端 565 项测试与前端 141 项测试通过。Codex CLI 在隔离环境调用了全部 5 个工具。G-Eval 已通过模拟模型验证，实际评分步骤待人工审定，真实模型 8+6 题校准尚未完成，结论仅作参考。详见 [G-Eval 验证记录](../tasks/completed/2026-12-22-01-knowledge-eval-geval-judge.md)和 [A1 验证记录](../tasks/completed/2026-12-22-02-agent-access-mcp-server.md)。

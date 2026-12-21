# 知识服务的 Redis 配置与验收

[检索与取图接口](knowledge-api.md)沿用现有鉴权和响应格式。Redis 在各后端之间共享并发名额、分钟计数和查询向量。PostgreSQL 继续保存授权、索引和审计，River 继续执行异步任务。

## WMS 试用建议

以 100～200 名可能提问的工厂人员为例。假设 200 人在 5 分钟内各问一次、每问触发一次检索，平均是 40 次/分钟。先按三倍流量预留到 120 次/分钟。若每次检索平均占用 5 秒，持续每秒 2 次约需 10 个并发名额，首轮可试 16 个。按每问加载 4 张图估算，每分钟约 480 次取图，可先试 40 并发、600 次/分钟。

这些数字是试用起点。若 200 人集中在一分钟内提问，120 次的额度必然不足。助手拆分问题、重试、反复加载同一张图都会增加请求数。原问题和改写问题可能分别调用一次向量模型，在全未命中且每次都产生有效改写时，120 次检索最多触发 240 次查询向量调用，另有改写、重排和离线索引开销。上线前先核对模型供应商的额度和内网带宽。

## 配置后端

1. 单独准备后端可达的 Redis 主节点或可写服务地址。公司离线包不携带 Redis。使用专用访问账号，在受控网络中部署，跨主机优先使用 `rediss://`。避免向公网发布端口。Redis 的向量也属于内部数据。
2. 在管理账号的 `GET /api/v1/knowledge/applications` 响应中确认 WMS 对应的 `id`，使用知识应用 UUID。不要用飞书应用 ID、凭证 ID 或 `kh_` 令牌。若多个助手共用同一知识应用，它们共享全部额度。
3. 按[公司部署流程](../deploy/company/README.md)备份并修改 `config/backend.env`。以下为 Compose 的 raw 环境文件示例，替换地址、认证信息和示例 UUID。使用 shell 载入时将整个 JSON 值用单引号包住。

```dotenv
KNOWLEDGE_REDIS_URL=rediss://<user>:<url-encoded-password>@<redis-host>:6379/0
KNOWLEDGE_REDIS_PREFIX=hub-company-prod
KNOWLEDGE_EMBEDDING_CACHE_TTL=1h
KNOWLEDGE_APP_QUOTAS=[{"id":"10000000-0000-4000-8000-000000000001","search":{"concurrent":16,"per_minute":120},"image":{"concurrent":40,"per_minute":600}}]
```

每个副本使用相同的 Redis 地址、数据库、前缀、模型和配额。测试与生产使用不同前缀。地址支持 `redis://` 和 `rediss://`，不附加查询参数。前缀默认 `capability-hub`，限 1～64 个英文字母、数字、冒号、下划线或短横线。应用覆盖项必须完整，重复应用 ID、非法配额或未知字段会导致启动失败。

| 变量 | 默认值 | 作用范围 |
| --- | ---: | --- |
| `KNOWLEDGE_SEARCH_CONCURRENCY` | 4 | 检索并发 |
| `KNOWLEDGE_SEARCH_RPM` | 60 | 每分钟检索次数 |
| `KNOWLEDGE_IMAGE_CONCURRENCY` | 20 | 图片并发 |
| `KNOWLEDGE_IMAGE_RPM` | 300 | 每分钟取图次数 |

以上默认值分别应用于每个知识应用和每个登录用户，取值为 1～1000000 的整数。`KNOWLEDGE_APP_QUOTAS` 只覆盖指定应用。凭证轮换不会重置计数。配置未指定 Redis 地址时沿用进程内限制，重启重置，不启用向量缓存。

## 工作方式和故障处理

- 配额由 Lua 脚本原子检查。第一次放行开启 60 秒固定窗口。拒绝不扣次数，已放行的请求即使失败或取消也计一次。跨窗口的并发仍计入，完成或取消后按唯一标识释放，异常退出遗留的名额在 90 秒后过期。在线检索、人员诊断和图片请求受限，River 后台评测沿用自己的 worker 并发。
- 每次先鉴权并检查知识库授权和索引兼容性，再按应用或用户、提供商与地址、模型、维度、实际输入文本的摘要读写查询向量。缓存不保存问题原文、凭证、片段、答案或签名链接。命中不会跳过授权、限流、混合检索、版本复核、审计或重新生成签名。诊断、批量评测和文档入库直接调用模型。
- 向量有效期默认 1 小时，可配 `1s` 到 `24h`。`0` 关闭缓存并保留分布式限流。已有键按原 TTL 过期。若相同模型名和地址背后的模型发生变化，先关闭缓存并遵守索引重建要求，等原 TTL 结束或只清理本环境的向量键后再启用。不要清空共享数据库。
- 1024 维向量每条值 4128 字节。以每分钟 120 次、每次两个全新向量估算，1 小时约 57 MiB，另计键、Redis 元数据、其他应用及用户。建议专用实例并使用 `noeviction` 避免逐出配额键，预留余量并监测内存、写入拒绝和连接错误。内存耗尽也可能导致限流写入失败。Redis 数据丢失会重置额度。
- 配置 Redis 后启动时验证连接和实际脚本读写。账号需要 `PING`、`EVALSHA`、`EVAL`、`TIME`、`ZREMRANGEBYSCORE`、`ZCARD`、`ZADD`、`ZREM`、`GET`、`INCR`、`PEXPIRE` 和 `SET`。缓存读写失败时回源或跳过写入。限流不可用时返回 503，超额返回 429。客户端应遵守 `Retry-After` 并加随机退避，避免集中重试。

## 上线检查

1. 重建后端，检查 `knowledge traffic configured` 日志中的 `limiter=redis`、`app_overrides` 和 `embedding_cache_ttl`。`/healthz` 只验证进程存活。
2. 用同一应用在两个副本先后检索同一授权问题，确认响应与审计各有不同请求编号。短时启用 debug 日志，按 `knowledge vector cache lookup` 的 `hit` 字段区分命中与未命中。每次检索可能有两次查找。用另一应用验证授权隔离，撤权后再问验证拒绝访问。
3. 试用期间按应用观察高峰每分钟请求数、成功请求 P95、429、503 和上游超时。结合供应商额度分步提高上限。对 WMS 助手可在调用方做短队列，超时或用户取消就移除请求。这里的并发控制直接拒绝超额请求。
4. 回退时可只设 `KNOWLEDGE_EMBEDDING_CACHE_TTL=0`。若需停用共享配额，先收缩到单副本再移除 `KNOWLEDGE_REDIS_URL`，重启后验证 `limiter=local`。无需回退数据库。

自动化测试使用专用 `KNOWLEDGE_TEST_REDIS_URL`。在 `backend/` 运行 `go test -race -count=1 ./internal/infra/knowledgeredis ./internal/knowledge ./internal/http ./cmd/server`。Redis 测试用独立随机前缀和短效键。`TestKnowledgeRedisSharedAppBurst` 以两个 Gin 路由、两个 Redis 客户端和模拟检索服务同时发起 200 次请求，固定占用 16 个名额以验证拒绝、释放和审计，不能推算在线模型吞吐量。

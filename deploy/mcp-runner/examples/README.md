# 离线仓库查询示例

这两份简单的 MCP 服务只返回固定演示数据，用来检查离线运行时、工具发现和调用。它们只用标准库，无需安装第三方包，也不会访问业务系统。

| 运行时 | 源文件 | ZIP 根目录入口 |
| --- | --- | --- |
| Python 3 | [python/server.py](python/server.py) | `server.py` |
| Node.js | [node/server.cjs](node/server.cjs) | `server.cjs` |

先确认运行节点已有对应的离线镜像。任选一份脚本单独打成 ZIP，保持入口文件在根目录。市场登记时选择 `stdio` 和无认证，填写 `stock`、`location` 两个工具，两者共用下面的输入 Schema。审核上线后，部署时选择对应运行时和表中的入口。

```json
{
  "type": "object",
  "properties": { "sku": { "type": "string", "enum": ["A", "B"] } },
  "required": ["sku"],
  "additionalProperties": false
}
```

| 调用参数 | `stock` 返回 | `location` 返回 |
| --- | --- | --- |
| `{"sku":"A"}` | 库存 16 | 库位 A-01 |
| `{"sku":"B"}` | 库存 8 | 库位 B-02 |

脚本按行读写 MCP JSON-RPC 消息。直接运行时会等待客户端握手。接入 Agent 前，管理员还需逐个确认只读权限并授权。

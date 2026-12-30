// Small offline MCP stdio demo with fixed warehouse data.
const { createInterface } = require("node:readline");

const values = {
  location: { A: "库位 A-01", B: "库位 B-02" },
  stock: { A: "库存 16", B: "库存 8" },
};
const inputSchema = {
  type: "object",
  properties: { sku: { type: "string", enum: ["A", "B"] } },
  required: ["sku"],
  additionalProperties: false,
};

function handle(method, params) {
  switch (method) {
    case "initialize":
      return {
        result: {
          protocolVersion: "2025-11-25",
          capabilities: { tools: {} },
          serverInfo: { name: "warehouse-node", version: "1.0.0" },
        },
      };
    case "ping":
      return { result: {} };
    case "tools/list":
      return { result: { tools: Object.keys(values).map((name) => ({ name, inputSchema })) } };
    case "tools/call": {
      const { name, arguments: args } = params;
      if (
        (name === "stock" || name === "location") &&
        args && typeof args === "object" &&
        Object.keys(args).length === 1 &&
        (args.sku === "A" || args.sku === "B")
      ) {
        return { result: { content: [{ type: "text", text: values[name][args.sku] }] } };
      }
      return { error: { code: -32602, message: "Invalid params" } };
    }
    default:
      return { error: { code: -32601, message: "Method not found" } };
  }
}

const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
lines.on("line", (line) => {
  let request;
  try {
    request = JSON.parse(line);
  } catch {
    return;
  }
  if (request?.jsonrpc !== "2.0" || request.id === undefined) return;
  const response = handle(request.method, request.params ?? {});
  process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: request.id, ...response }) + "\n");
});

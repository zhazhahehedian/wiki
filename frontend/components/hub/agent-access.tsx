"use client";

import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { apiURL } from "@/lib/api/client";
import { cn } from "@/lib/utils";

const clients = {
  Codex: "~/.codex/config.toml",
  "Claude Code": ".mcp.json",
  Cursor: ".cursor/mcp.json",
};
type Client = keyof typeof clients;

function configFor(client: Client, url: string) {
  if (client === "Codex") {
    return `[mcp_servers.capability-hub]
url = "${url}"
bearer_token_env_var = "CAPABILITY_HUB_TOKEN"`;
  }
  const authorization =
    client === "Cursor"
      ? "Bearer ${env:CAPABILITY_HUB_TOKEN}"
      : "Bearer ${CAPABILITY_HUB_TOKEN}";
  return JSON.stringify(
    {
      mcpServers: {
        "capability-hub": {
          type: client === "Claude Code" ? "http" : undefined,
          url,
          headers: { Authorization: authorization },
        },
      },
    },
    null,
    2,
  );
}

function CopyButton({ label, value }: { label: string; value: string }) {
  const [status, setStatus] = useState<"idle" | "copied" | "failed">("idle");
  useEffect(() => {
    if (status !== "copied") return;
    const timer = setTimeout(() => setStatus("idle"), 2000);
    return () => clearTimeout(timer);
  }, [status]);
  return (
    <button
      type="button"
      className="inline-flex shrink-0 items-center gap-1.5 rounded-md px-2 py-1 text-xs font-medium text-blue-700 hover:bg-blue-50"
      aria-live="polite"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setStatus("copied");
        } catch {
          setStatus("failed");
        }
      }}
    >
      {status === "copied" ? (
        <Check className="size-3.5" />
      ) : (
        <Copy className="size-3.5" />
      )}
      {status === "copied"
        ? "已复制"
        : status === "failed"
          ? "复制失败，请手动复制"
          : label}
    </button>
  );
}

export function AgentAccess() {
  const [url, setURL] = useState("");
  const [client, setClient] = useState<Client>("Codex");
  useEffect(() => {
    const origin = new URL(apiURL("/"), window.location.origin).origin;
    setURL(`${origin}/mcp`);
  }, []);
  const config = configFor(client, url);
  return (
    <section
      id="agent-access"
      className="scroll-mt-20 space-y-4 rounded-xl border border-zinc-200 bg-white p-5 sm:p-6"
    >
      <div>
        <h2 className="text-lg font-semibold">MCP 接入</h2>
        <p className="mt-2 text-sm leading-6 text-zinc-600">
          个人凭证勾选 <code>knowledge:search</code> 可检索本人可读的知识库。
          勾选 <code>capabilities:read</code> 可搜索已上线的能力、读取 Skill
          和查看 MCP 信息。知识库应用凭证仅可检索已授权的库。
        </p>
      </div>
      {url && (
        <>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-lg bg-zinc-50 px-3 py-2">
            <span className="text-xs font-medium text-zinc-500">
              Streamable HTTP
            </span>
            <code className="mr-auto select-all break-all text-sm">{url}</code>
            <CopyButton label="复制地址" value={url} />
          </div>
          <p className="text-sm leading-6 text-zinc-600">
            启动客户端前，将密钥保存到环境变量 <code>CAPABILITY_HUB_TOKEN</code>，
            再将下方片段合并到对应配置文件。请勿将密钥写入配置文件或提交到仓库。
          </p>
          <div
            className="flex flex-wrap gap-1"
            role="group"
            aria-label="选择 MCP 客户端"
          >
            {(Object.keys(clients) as Client[]).map((name) => (
              <button
                type="button"
                key={name}
                aria-pressed={client === name}
                onClick={() => setClient(name)}
                className={cn(
                  "rounded-lg px-3 py-1.5 text-sm font-medium",
                  client === name
                    ? "bg-blue-50 text-blue-800"
                    : "text-zinc-600 hover:bg-zinc-50",
                )}
              >
                {name}
              </button>
            ))}
          </div>
          <div className="overflow-hidden rounded-lg border border-zinc-200">
            <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
              <code className="text-xs text-zinc-600">{clients[client]}</code>
              <CopyButton key={client} label="复制配置" value={config} />
            </div>
            <pre className="whitespace-pre-wrap bg-zinc-950 p-4 text-xs leading-6 text-zinc-100">
              <code>{config}</code>
            </pre>
          </div>
        </>
      )}
    </section>
  );
}

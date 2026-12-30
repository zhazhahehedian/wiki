import { apiFetch } from "./client";

export type RuntimeKind = "binary" | "python" | "node";
export type RuntimeStatus =
  | "none" | "deploying" | "starting" | "running" | "stopping"
  | "stopped" | "removing" | "failed";

export interface McpRuntime {
  configured: boolean;
  eligible: boolean;
  reason: string;
  versionId: string;
  version: string;
  transport: "stdio" | "streamable-http";
  status: RuntimeStatus;
  revision: number;
  runtime: RuntimeKind | "";
  entrypoint: string;
  tools: string[];
  message: string;
  updatedAt?: string;
}

export type RuntimeCommand =
  | { action: "deploy"; runtime: RuntimeKind; entrypoint: string }
  | { action: "start" | "stop" | "restart" | "remove" };

const path = (slug: string) => `/api/v1/registry/${encodeURIComponent(slug)}/runtime`;

export function getMcpRuntime(slug: string, signal: AbortSignal) {
  return apiFetch<McpRuntime>(path(slug), { signal });
}

export function changeMcpRuntime(
  slug: string,
  { versionId, revision }: McpRuntime,
  { action, ...settings }: RuntimeCommand,
) {
  return apiFetch<{ accepted: boolean }>(`${path(slug)}/${action}`, {
    method: "POST",
    body: JSON.stringify({ versionId, revision, ...settings }),
  });
}

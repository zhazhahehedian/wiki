import { apiFetch, apiURL } from "./client";

export interface ModelProfile {
  id: string;
  name: string;
  model: string;
  protocol: "openai" | "anthropic";
  baseUrl?: string;
  maxConcurrency: number;
  enabled: boolean;
  version: number;
}

export interface AgentConfig {
  name: string;
  description: string;
  instructions: string;
  modelId: string;
  maxTokens: number;
  knowledgeBaseIds: string[];
  memoryTurns?: number;
  tools?: ToolRef[];
}

export interface ToolRef {
  versionId: string;
  name: string;
}

export interface AgentTool extends ToolRef {
  slug: string;
  serviceName: string;
  endpoint?: string;
  hosted?: boolean;
  version: string;
  description: string;
  authScheme: "none" | "bearer";
  enabled: boolean;
  trusted: boolean;
  revision: number;
}

export function sameTool(a: ToolRef, b: ToolRef) {
  return a.versionId === b.versionId && a.name === b.name;
}

export interface TrialResponse {
  output: string;
  version: number;
  tools: string[];
}

export interface FeishuBot {
  id: string;
  appId: string;
  enabled: boolean;
  allowGroups: boolean;
  status: "connecting" | "connected" | "error" | "disabled";
  revision: number;
  updatedAt: string;
}
type FeishuSettings = Pick<FeishuBot, "enabled" | "allowGroups">;

export interface Agent {
  slug: string;
  ownerName: string;
  canManage: boolean;
  revision: number;
  status: "draft" | "in_review" | "published" | "rejected";
  reason: string;
  isLive: boolean;
  running: boolean;
  publishedVersion: number;
  updatedAt: string;
  draft: AgentConfig;
  published?: AgentConfig;
}

export interface Workspace {
  isAdmin: boolean;
  canReview: boolean;
  items: Agent[];
  models: ModelProfile[];
  bases: { id: string; name: string }[];
  tools: AgentTool[];
}

export type AgentAction = "submit" | "withdraw" | "approve" | "reject" | "online" | "offline" | "start" | "stop";

export interface Binding {
  id: string;
  name: string;
  channel: "feishu" | "custom";
  botId: string;
  prefix: string;
  expiresAt: string;
  lastUsedAt: string | null;
  revokedAt: string | null;
}

export type IssuedToken = { binding: Binding; token: string };
type CreateProfile = Pick<ModelProfile, "name" | "model" | "protocol" | "maxConcurrency"> & { baseUrl: string; apiKey: string };
type EditProfile = Pick<ModelProfile, "version" | "enabled" | "maxConcurrency"> & { apiKey?: string };

const root = "/api/v1/agents";
const profiles = "/api/v1/agent-models";
const agentPath = (slug: string) => `${root}/${encodeURIComponent(slug)}`;
const feishuPath = (slug: string) => `${agentPath(slug)}/feishu`;
const feishuBotPath = (slug: string, bot: FeishuBot) => `${feishuPath(slug)}/${encodeURIComponent(bot.id)}`;
const channelPath = (slug: string, id: string) => `${agentPath(slug)}/bots/${encodeURIComponent(id)}`;
const post = (value: object) => ({ method: "POST", body: JSON.stringify(value) });

export const agents = {
  list: (signal: AbortSignal) => apiFetch<Workspace>(root, { signal }),
  create: (slug: string, config: AgentConfig) =>
    apiFetch<{ slug: string }>(root, post({ slug, ...config })),
  save: ({ slug, revision }: Agent, config: AgentConfig) =>
    apiFetch<{ slug: string }>(agentPath(slug), { method: "PUT", body: JSON.stringify({ revision, ...config }) }),
  action: ({ slug, revision }: Agent, action: AgentAction, reason?: string) =>
    apiFetch<{ slug: string }>(`${agentPath(slug)}/${action}`, post({ revision, reason })),
  test: ({ slug, revision }: Agent, request: { input?: string; conversationId?: string; reset?: boolean }, signal: AbortSignal) =>
    apiFetch<TrialResponse>(`${agentPath(slug)}/test`, { ...post({ revision, ...request }), signal }),
  updateTool: ({ versionId, name, revision }: AgentTool, values: { enabled: boolean; readOnly: boolean; bearer?: string }) =>
    apiFetch<void>("/api/v1/agent-tools", { method: "PUT", body: JSON.stringify({ versionId, name, revision, ...values }) }),
  feishu: (slug: string, signal: AbortSignal) =>
    apiFetch<{ items: FeishuBot[] }>(feishuPath(slug), { signal }),
  bindFeishu: (slug: string, value: FeishuSettings & { appId: string; appSecret: string }) =>
    apiFetch<void>(feishuPath(slug), post(value)),
  updateFeishu: (slug: string, bot: FeishuBot, value: FeishuSettings & { appSecret?: string }) =>
    apiFetch<void>(feishuBotPath(slug, bot), { method: "PUT", body: JSON.stringify({ revision: bot.revision, ...value }) }),
  unbindFeishu: (slug: string, bot: FeishuBot) =>
    apiFetch<void>(`${feishuBotPath(slug, bot)}?revision=${bot.revision}`, { method: "DELETE" }),
  createModel: (value: CreateProfile) => apiFetch<ModelProfile>(profiles, post(value)),
  updateModel: (id: string, value: EditProfile) =>
    apiFetch<ModelProfile>(`${profiles}/${encodeURIComponent(id)}`, { method: "PUT", body: JSON.stringify(value) }),
  bots: (slug: string, signal: AbortSignal) =>
    apiFetch<{ items: Binding[] }>(`${agentPath(slug)}/bots`, { signal }),
  issue: (slug: string, bot: Pick<Binding, "name" | "channel" | "botId">) =>
    apiFetch<IssuedToken>(`${agentPath(slug)}/bots`, post(bot)),
  rotate: (slug: string, id: string) =>
    apiFetch<IssuedToken>(`${channelPath(slug, id)}/rotate`, { method: "POST" }),
  revoke: (slug: string, id: string) =>
    apiFetch<void>(channelPath(slug, id), { method: "DELETE" }),
  invokeURL: (slug: string) =>
    new URL(apiURL(`${agentPath(slug)}/invoke`), window.location.origin).href,
};

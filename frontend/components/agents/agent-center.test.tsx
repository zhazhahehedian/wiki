import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ConfirmDialogHost } from "@/components/ui/confirm-dialog";
import type { Agent, AgentTool, FeishuBot, Workspace } from "@/lib/api/agents";
import { AgentCenter } from "./agent-center";

const draft = {
  name: "设备助手", description: "", modelId: "model-1", maxTokens: 1024,
  instructions: "先询问设备型号。", knowledgeBaseIds: ["kb-1"],
};
const agent: Agent = {
  slug: "equipment-help", ownerName: "王工", canManage: true, status: "draft", reason: "",
  revision: 5, isLive: true, running: true, publishedVersion: 1, updatedAt: "2026-12-30",
  draft, published: { ...draft, instructions: "先询问产线。" },
};

function mount(overrides: Partial<Workspace> = {}, respond?: (path: string, init: RequestInit) => Response | Promise<Response>) {
  const workspace: Workspace = {
    isAdmin: false, canReview: false, tools: [], items: [agent], bases: [{ id: "kb-1", name: "设备手册" }],
    models: [{ id: "model-1", name: "通用模型", protocol: "openai", model: "chat", enabled: true, maxConcurrency: 4, version: 2 }],
    ...overrides,
  };
  const requests: { path: string; init: RequestInit }[] = [];
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const parsed = new URL(url, location.origin);
    const path = parsed.pathname + parsed.search;
    if (path === "/api/v1/agents" && init.method === "GET") return Response.json(workspace);
    requests.push({ path, init });
    return respond?.(path, init) ?? Response.json({ slug: agent.slug });
  });
  document.cookie = "it_wiki_csrf=agent-test; path=/";
  render(<QueryClientProvider client={client}><AgentCenter /><ConfirmDialogHost /></QueryClientProvider>);
  return { user: userEvent.setup(), requests, client };
}

afterEach(() => {
  vi.unstubAllGlobals();
  document.cookie = "it_wiki_csrf=; Max-Age=0; path=/";
});

it("creates a draft with explicit knowledge grants, platform model and CSRF", async () => {
  const { user, requests } = mount({ items: [] });
  await user.click(await screen.findByRole("button", { name: "新建 Agent" }));
  const form = within(screen.getByRole("dialog"));
  await user.type(form.getByLabelText("名称"), draft.name);
  await user.type(form.getByLabelText("调用标识"), agent.slug);
  await user.type(form.getByLabelText("系统提示词"), draft.instructions);
  const grant = form.getByRole("checkbox", { name: "设备手册" });
  expect(grant).not.toBeChecked();
  await user.click(grant);
  await user.click(form.getByRole("button", { name: "保存草稿" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0]).toMatchObject({
    path: "/api/v1/agents",
    init: { method: "POST", credentials: "include", headers: { "X-CSRF-Token": "agent-test" } },
  });
  expect(JSON.parse(String(requests[0].init.body))).toEqual({ slug: agent.slug, ...draft, memoryTurns: 5, tools: [] });
});

it("separates the approved snapshot from a draft and targets lifecycle changes at the current revision", async () => {
  const { user, requests } = mount();
  expect(await screen.findByText(draft.instructions)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "已发布 v1" }));
  expect(screen.getByText("先询问产线。")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "提交审核" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "停止" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0].path).toBe("/api/v1/agents/equipment-help/stop");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({ revision: 5 });
});

it("allows reviewing without runtime, credential or admin controls", async () => {
  const { user, requests } = mount({ canReview: true, items: [{ ...agent, canManage: false, status: "in_review" }] });
  expect(await screen.findByRole("button", { name: "通过并上线" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /停止|下线|试运行|外部 API|飞书机器人|编辑配置|模型池|工具管理|撤回审核/ })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "驳回" }));
  await user.type(screen.getByLabelText("驳回原因"), "请补充适用范围。");
  await user.click(screen.getByRole("button", { name: "确认驳回" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0].path).toBe("/api/v1/agents/equipment-help/reject");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({ revision: 5, reason: "请补充适用范围。" });
});

it("shows a Feishu bot token once without adding it to query or mutation data", async () => {
  const { user, requests, client } = mount({}, (_, init) => init.method === "POST"
    ? Response.json({ token: "fixture-only-credential", binding: { name: "设备群", expiresAt: "2099-01-01" } })
    : Response.json({ items: [] }));
  await user.click(await screen.findByRole("button", { name: "外部 API" }));
  expect(screen.queryByRole("button", { name: "飞书机器人" })).not.toBeInTheDocument();
  expect(screen.getByText(/POST .*equipment-help\/invoke/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "签发凭证" }));
  const form = within(screen.getByRole("dialog"));
  await user.type(form.getByLabelText("显示名称"), "设备群");
  await user.type(form.getByLabelText(/飞书应用 ID/), "cli_001");
  await user.click(form.getByRole("button", { name: "签发凭证" }));
  expect(await screen.findByText("fixture-only-credential")).toBeInTheDocument();
  const issued = requests.find(({ init }) => init.method === "POST")!;
  expect(issued.path).toBe("/api/v1/agents/equipment-help/bots");
  expect(JSON.parse(String(issued.init.body))).toEqual({ name: "设备群", channel: "feishu", botId: "cli_001" });
  await user.click(screen.getByRole("button", { name: "已保存，关闭" }));
  expect(screen.queryByText("fixture-only-credential")).not.toBeInTheDocument();
  expect(JSON.stringify(client.getQueriesData({}))).not.toContain("fixture-only-credential");
  expect(client.getMutationCache().getAll()).toHaveLength(0);
});

it("allows revocation while offline but blocks new issuance and rotation", async () => {
  const { user, requests } = mount({ items: [{ ...agent, running: false, isLive: false }] }, (_, init) =>
    init.method === "DELETE" ? new Response(null, { status: 204 }) : Response.json({
      items: [{ id: "c1", channel: "feishu", name: "设备群", botId: "cli_001", prefix: "agt_test", expiresAt: "2099-01-01" }],
    }));
  await user.click(await screen.findByRole("button", { name: "外部 API" }));
  expect(await screen.findByRole("button", { name: "轮换" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "签发凭证" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "吊销" }));
  expect(requests.some(({ init }) => init.method === "DELETE")).toBe(false);
  await user.click(screen.getByRole("button", { name: "确认吊销" }));
  await waitFor(() => expect(requests.find(({ init }) => init.method === "DELETE")?.path)
    .toBe("/api/v1/agents/equipment-help/bots/c1"));
});

it("cancels a trial on close without caching the question", async () => {
  const { user, requests, client } = mount({}, (_, init) => new Promise((_, reject) => {
    init.signal?.addEventListener("abort", () => reject(new Error("aborted")));
  }));
  await user.click(await screen.findByRole("button", { name: "试运行" }));
  await user.type(screen.getByLabelText("测试问题"), "private question");
  await user.click(screen.getByRole("button", { name: "发送测试" }));
  expect(requests[0].path).toBe("/api/v1/agents/equipment-help/test");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({ revision: 5, input: "private question" });
  await user.click(screen.getByRole("button", { name: "取消请求" }));
  expect(requests[0].init.signal?.aborted).toBe(true);
  expect(JSON.stringify(client.getQueriesData({}))).not.toContain("private question");
});

it("updates concurrency without replaying the model key or changing the endpoint", async () => {
  const { user, requests } = mount({ isAdmin: true });
  await user.click(await screen.findByRole("button", { name: "模型池" }));
  await user.click(screen.getByRole("button", { name: "管理模型" }));
  const limit = screen.getByRole("spinbutton");
  await user.clear(limit);
  await user.type(limit, "12");
  await user.click(screen.getByRole("button", { name: "保存设置" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0].path).toBe("/api/v1/agent-models/model-1");
  expect(requests[0].init.method).toBe("PUT");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({ version: 2, enabled: true, maxConcurrency: 12 });
});

it("guides an administrator through adding the first model and keeps the key out of cached data", async () => {
  const { user, requests, client } = mount({ isAdmin: true, models: [], items: [] });
  await user.click(await screen.findByRole("button", { name: "管理模型池" }));
  await user.click(screen.getByRole("button", { name: "添加模型" }));
  await user.type(screen.getByLabelText("显示名称"), "工厂模型");
  await user.type(screen.getByLabelText(/服务地址/), "https://example.org/v1");
  await user.type(screen.getByLabelText("模型 ID"), "m1");
  await user.type(screen.getByLabelText("模型密钥"), "fixture-model-secret");
  await user.click(screen.getByRole("button", { name: "添加并启用" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0].path).toBe("/api/v1/agent-models");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({
    name: "工厂模型", model: "m1", protocol: "openai", maxConcurrency: 4,
    baseUrl: "https://example.org/v1", apiKey: "fixture-model-secret",
  });
  expect(JSON.stringify(client.getQueriesData({}))).not.toContain("fixture-model-secret");
  expect(client.getMutationCache().getAll()).toHaveLength(0);
});

it("keeps unsaved configuration and the original revision after a conflicting edit", async () => {
  const { user, requests } = mount({}, () => Response.json({
    error: { code: "agent_conflict", message: "配置已变化，请刷新后重试" },
  }, { status: 409 }));
  await user.click(await screen.findByRole("button", { name: "编辑配置" }));
  const form = within(screen.getByRole("dialog"));
  await user.type(form.getByLabelText("系统提示词"), "请引用来源。");
  await user.click(form.getByRole("button", { name: "保存草稿" }));
  expect(await form.findByRole("alert")).toHaveTextContent("配置已变化，请刷新后重试");
  const instructions = draft.instructions + "请引用来源。";
  expect(form.getByLabelText("系统提示词")).toHaveValue(instructions);
  expect(requests[0].init.method).toBe("PUT");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({ ...draft, revision: 5, instructions, memoryTurns: 0, tools: [] });
});

const tool: AgentTool = {
  versionId: "version-1", name: "check_stock", version: "1.0.0", slug: "wms", serviceName: "库存系统",
  description: "查询库存", authScheme: "bearer", trusted: true, enabled: true, revision: 2,
};
const bot: FeishuBot = {
  id: "binding-1", appId: "cli_robot1", allowGroups: false, enabled: true, revision: 4,
  updatedAt: "2026-12-30T00:00:00Z", status: "connected",
};

it("binds a Feishu app without group access, storing no app secret in the UI cache", async () => {
  const { user, requests, client } = mount({ isAdmin: true }, (_, init) => init.method === "GET"
    ? Response.json({ items: [] }) : new Response(null, { status: 204 }));
  await user.click(await screen.findByRole("button", { name: "飞书机器人" }));
  await user.click(screen.getByRole("button", { name: "绑定机器人" }));
  await user.type(screen.getByLabelText("App ID"), bot.appId);
  await user.type(screen.getByLabelText("App Secret"), "fixture-only-secret");
  expect(screen.getByRole("checkbox", { name: /允许群聊/ })).not.toBeChecked();
  await user.click(screen.getByRole("button", { name: "验证并绑定" }));
  await waitFor(() => expect(screen.queryByLabelText("App Secret")).not.toBeInTheDocument());
  const created = requests.find(({ init }) => init.method === "POST")!;
  expect(created.path).toBe("/api/v1/agents/equipment-help/feishu");
  expect(JSON.parse(String(created.init.body))).toEqual({
    appId: bot.appId, appSecret: "fixture-only-secret", enabled: true, allowGroups: false,
  });
  expect(JSON.stringify(client.getQueriesData({}))).not.toContain("fixture-only-secret");
  expect(client.getMutationCache().getAll()).toHaveLength(0);
});

it("changes group policy without replaying a secret, and requires a revision when unbinding", async () => {
  const { user, requests } = mount({ isAdmin: true }, (_, init) => init.method === "GET"
    ? Response.json({ items: [bot] }) : new Response(null, { status: 204 }));
  await user.click(await screen.findByRole("button", { name: "飞书机器人" }));
  expect(await screen.findByText("已连接")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "设置与换密" }));
  await user.click(screen.getByRole("checkbox", { name: /允许群聊/ }));
  await user.click(screen.getByRole("button", { name: "保存设置" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  const saved = requests.find(({ init }) => init.method === "PUT")!;
  expect(saved.path).toBe("/api/v1/agents/equipment-help/feishu/binding-1");
  expect(JSON.parse(String(saved.init.body))).toEqual({ enabled: true, allowGroups: true, revision: 4 });
  await user.click(screen.getByRole("button", { name: "解绑" }));
  expect(requests.some(({ init }) => init.method === "DELETE")).toBe(false);
  await user.click(screen.getByRole("button", { name: "确认解绑" }));
  await waitFor(() => expect(requests.find(({ init }) => init.method === "DELETE")?.path)
    .toBe("/api/v1/agents/equipment-help/feishu/binding-1?revision=4"));
});

it("requires read-only consent and never reuses a Bearer token as agent configuration", async () => {
  const { user, requests, client } = mount({ isAdmin: true, tools: [{ ...tool, enabled: false }] });
  await user.click(await screen.findByRole("button", { name: "工具管理" }));
  await user.click(screen.getByRole("button", { name: "启用工具" }));
  await user.type(screen.getByLabelText("Bearer 令牌"), "fixture-bearer");
  await user.click(screen.getByRole("button", { name: "确认启用" }));
  expect(requests).toHaveLength(0);
  await user.click(screen.getByRole("checkbox", { name: /我已确认/ }));
  await user.click(screen.getByRole("button", { name: "确认启用" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0].path).toBe("/api/v1/agent-tools");
  expect(JSON.parse(String(requests[0].init.body))).toEqual({
    name: "check_stock", versionId: "version-1", revision: 2, enabled: true, readOnly: true, bearer: "fixture-bearer",
  });
  expect(JSON.stringify(client.getQueriesData({}))).not.toContain("fixture-bearer");
  expect(client.getMutationCache().getAll()).toHaveLength(0);
});

it("links a hosted MCP to its runtime, and grants it without accepting a credential", async () => {
  window.location.hash = "tools";
  try {
    const { user, requests } = mount({
      isAdmin: true,
      tools: [{ ...tool, enabled: false, authScheme: "none", hosted: true }],
    });
    expect(await screen.findByText("平台托管")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "库存系统" })).toHaveAttribute("href", "/hub/registry/wms/market#runtime");
    await user.click(screen.getByRole("button", { name: "启用工具" }));
    expect(screen.queryByLabelText("Bearer 令牌")).not.toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: /我已确认/ }));
    await user.click(screen.getByRole("button", { name: "确认启用" }));
    await waitFor(() => expect(requests).toHaveLength(1));
    expect(JSON.parse(String(requests[0].init.body))).toEqual({
      name: "check_stock", versionId: "version-1", revision: 2, enabled: true, readOnly: true,
    });
  } finally {
    window.location.hash = "";
  }
});

it("pins only trusted enabled tools and keeps disabled memory off for old drafts", async () => {
  const { user, requests } = mount({ tools: [
    tool, { ...tool, name: "not_trusted", trusted: false }, { ...tool, name: "disabled", enabled: false },
  ] });
  await user.click(await screen.findByRole("button", { name: "编辑配置" }));
  expect(screen.queryByRole("checkbox", { name: /not_trusted|disabled/ })).not.toBeInTheDocument();
  expect(screen.getByLabelText("记忆轮数")).toHaveValue(0);
  await user.click(screen.getByRole("checkbox", { name: /check_stock/ }));
  await user.click(screen.getByRole("button", { name: "保存草稿" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(JSON.parse(String(requests[0].init.body))).toEqual({
    ...draft, revision: 5, memoryTurns: 0, tools: [{ name: "check_stock", versionId: "version-1" }],
  });
});

it("keeps follow-ups together, renders actual tool calls, and clears server memory before starting a fresh conversation", async () => {
  const { user, requests } = mount({ items: [{ ...agent, draft: { ...draft, memoryTurns: 3 } }] },
    () => Response.json({ output: "库存 8 件", tools: ["check_stock"] }));
  await user.click(await screen.findByRole("button", { name: "试运行" }));
  async function ask(message: string) {
    await user.type(screen.getByLabelText("测试问题"), message);
    await user.click(screen.getByRole("button", { name: "发送测试" }));
    await waitFor(() => expect(screen.getByLabelText("测试问题")).toHaveValue(""));
  }
  await ask("查库存");
  expect(screen.getByText("已调用 check_stock")).toBeInTheDocument();
  await ask("还有多少？");
  const id = JSON.parse(String(requests[0].init.body)).conversationId;
  expect(id).toMatch(/^[a-f0-9]{32}$/);
  expect(JSON.parse(String(requests[1].init.body)).conversationId).toBe(id);
  await user.click(screen.getByRole("button", { name: "清空记忆" }));
  await waitFor(() => expect(screen.queryByRole("log")).not.toBeInTheDocument());
  expect(JSON.parse(String(requests[2].init.body))).toEqual({ revision: 5, conversationId: id, reset: true });
  await ask("再次查询");
  expect(JSON.parse(String(requests[3].init.body)).conversationId).not.toBe(id);
});

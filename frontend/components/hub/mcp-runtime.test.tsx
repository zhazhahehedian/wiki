import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ConfirmDialogHost } from "@/components/ui/confirm-dialog";
import type { McpRuntime, RuntimeStatus } from "@/lib/api/mcp-runtime";
import { MarketDetailPage } from "./market-detail";

const base: McpRuntime = {
  configured: true, eligible: true, reason: "", versionId: "active", version: "2.0",
  transport: "stdio", status: "none", revision: 0, runtime: "", entrypoint: "",
  tools: ["fetch_status"], message: "",
};

function mount(overrides: Partial<McpRuntime> = {}, admin = true, conflict = false) {
  const requests: { path: string; init: RequestInit }[] = [];
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let state = { ...base, ...overrides };
  document.cookie = "it_wiki_csrf=runtime-test; path=/";
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const path = new URL(url, location.origin).pathname;
    if (path.endsWith("/governance/me")) return Response.json({ is_admin: admin });
    if (path.endsWith("/catalog/inventory")) return Response.json({
      type: "mcp", slug: "inventory", status: "published", name: "库存系统", current_version_id: "active",
      versions: [{ id: "active", version: "2.0", has_bundle: true, mcp_transport: state.transport, mcp_auth_scheme: "none" }],
    });
    if (path.endsWith("/files")) return Response.json({ files: [] });
    requests.push({ path, init });
    if (init.method === "GET") return Response.json(state);
    if (conflict) {
      state = { ...state, versionId: "new", version: "3.0" };
      return Response.json({ error: { code: "runtime_conflict", message: "运行版本已变更" } }, { status: 409 });
    }
    const action = path.split("/").pop()!;
    const statuses: Record<string, RuntimeStatus> = { deploy: "deploying", stop: "stopping", restart: "starting", start: "starting", remove: "removing" };
    state = { ...state, status: statuses[action], revision: state.revision + 1 };
    return Response.json({ accepted: true }, { status: 202 });
  });
  render(
    <QueryClientProvider client={client}>
      <MarketDetailPage slug="inventory" />
      <ConfirmDialogHost />
    </QueryClientProvider>,
  );
  return { user: userEvent.setup(), requests, setState: (changes: Partial<McpRuntime>) => { state = { ...state, ...changes }; } };
}

afterEach(() => {
  vi.unstubAllGlobals();
  document.cookie = "it_wiki_csrf=; Max-Age=0; path=/";
});

it("does not request administrative metadata for ordinary catalog users", async () => {
  const { requests } = mount({}, false);
  expect(await screen.findByText(/程序包中没有 README/)).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "MCP 运行托管" })).not.toBeInTheDocument();
  expect(requests).toHaveLength(0);
});

it("validates entry paths, pins deployment to version and revision and polls until the transition completes", async () => {
  const { user, requests, setState } = mount({ transport: "streamable-http" });
  const deploy = await screen.findByRole("button", { name: "部署并启动" });
  expect(screen.getByText(/127\.0\.0\.1:8080\/mcp/)).toBeInTheDocument();
  expect(deploy).toBeDisabled();
  const input = screen.getByLabelText("入口文件");
  await user.type(input, "../main.py");
  expect(deploy).toBeDisabled();
  await user.clear(input);
  await user.type(input, "src/main.py");
  await user.click(screen.getByRole("combobox", { name: "运行环境" }));
  await user.click(await screen.findByRole("option", { name: "Python" }));
  await user.type(input, ".txt");
  expect(deploy).toBeDisabled();
  await user.clear(input);
  await user.type(input, "src/main.py");
  await user.click(deploy);
  expect(await screen.findByText("部署中")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "启动服务" })).not.toBeInTheDocument();
  expect(requests[0].path).toBe("/api/v1/registry/inventory/runtime");
  expect(requests[1]).toMatchObject({
    path: "/api/v1/registry/inventory/runtime/deploy",
    init: { method: "POST", credentials: "include", headers: { "X-CSRF-Token": "runtime-test" } },
  });
  expect(JSON.parse(String(requests[1].init.body))).toEqual({
    versionId: "active", revision: 0, runtime: "python", entrypoint: "src/main.py",
  });
  setState({ status: "running", entrypoint: "src/main.py", runtime: "python" });
  expect(await screen.findByText("运行中", {}, { timeout: 3500 })).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "工具管理" })).toHaveAttribute("href", "/hub/agents#tools");
});

it.each([
  ["running", "停止服务", "stop", "停止中"],
  ["running", "重启服务", "restart", "启动中"],
  ["stopped", "启动服务", "start", "启动中"],
  ["failed", "移除部署", "remove", "移除中"],
] as const)("submits %s → %s against the latest revision, without redeploying", async (status, label, action, next) => {
  const { user, requests } = mount({ status, revision: 8, runtime: "node", entrypoint: "server.js" });
  await user.click(await screen.findByRole("button", { name: label }));
  if (action !== "start") {
    expect(requests.filter(({ init }) => init.method === "POST")).toHaveLength(0);
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: label }));
  }
  expect(await screen.findByText(next)).toBeInTheDocument();
  const post = requests.find(({ init }) => init.method === "POST")!;
  expect(post.path).toBe(`/api/v1/registry/inventory/runtime/${action}`);
  expect(JSON.parse(String(post.init.body))).toEqual({ versionId: "active", revision: 8 });
});

it("keeps failed deployment settings for correction but blocks a retry after a concurrent publication", async () => {
  const { user, requests } = mount({
    status: "failed", revision: 4, message: "工具清单不匹配", runtime: "node", entrypoint: "index.js",
  }, true, true);
  expect(await screen.findByText("工具清单不匹配")).toBeInTheDocument();
  expect(screen.getByLabelText("入口文件")).toHaveValue("index.js");
  await user.click(screen.getByRole("button", { name: "重新部署" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "重新加载市场详情" })).toBeInTheDocument());
  expect(screen.queryByRole("button", { name: "重新部署" })).not.toBeInTheDocument();
  expect(requests.filter(({ init }) => init.method === "POST")).toHaveLength(1);
});

it.each([{ configured: false }, { eligible: false }])("explains why an unavailable deployment is blocked", async (state) => {
  mount({ ...state, reason: "当前版本不可托管" });
  expect(await screen.findByText("当前版本不可托管")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "部署并启动" })).not.toBeInTheDocument();
  expect(screen.getByRole("link", { name: "下载 MCP 程序包" })).toBeInTheDocument();
});

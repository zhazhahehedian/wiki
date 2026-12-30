"use client";

import Link from "next/link";
import { useState } from "react";
import { Search, Wrench } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import { Input } from "@/components/ui/input";
import { agents, type AgentTool } from "@/lib/api/agents";
import { AgentError, AgentForm, fieldClass, hintClass, useSubmission, value } from "./shared";

export function ToolManager({ tools, reload }: { tools: AgentTool[]; reload: () => void }) {
  const [editing, setEditing] = useState<AgentTool>();
  const [search, setSearch] = useState("");
  const { busy, error, submit } = useSubmission();
  const visible = tools.filter((tool) =>
    [tool.name, tool.slug, tool.serviceName, tool.description].some((text) => text.toLowerCase().includes(search.trim().toLowerCase())),
  );

  async function disable(tool: AgentTool) {
    if (!await confirm({
      title: `停用「${tool.name}」？`,
      description: tool.authScheme === "bearer"
        ? "绑定此工具的 Agent 将无法使用它。已保存的 Bearer 令牌会被清除，重新启用时需要再次填写。"
        : "绑定此工具的 Agent 将无法使用它。",
      destructive: true,
      confirmText: "确认停用",
    })) return;
    void submit(async () => {
      await agents.updateTool(tool, { enabled: false, readOnly: false });
      toast.success("已停用工具");
      reload();
    });
  }

  return (
    <section className="rounded-xl border bg-card shadow-2xs">
      <div className="flex flex-wrap items-start justify-between gap-3 border-b p-5">
        <div className="flex-1 basis-72 space-y-1">
          <h2 className="font-semibold">MCP 工具管理</h2>
          <p className={hintClass}>
            为远程服务或平台托管的 MCP 程序包逐项授权。使用 ZIP 时，请先在
            <Link className="text-primary underline underline-offset-2" href="/hub/registry">能力市场</Link>打开服务详情，部署并启动对应版本。
          </p>
        </div>
        <div className="relative w-full sm:w-60">
          <Search className="absolute left-2.5 top-2.5 size-3.5 text-muted-foreground" />
          <Input type="search" aria-label="搜索工具" placeholder="搜索服务或工具" className="h-9 pl-8"
            value={search} onChange={(event) => setSearch(event.target.value)} />
        </div>
      </div>
      {tools.some((tool) => !tool.hosted && !tool.trusted) && (
        <p className="mx-5 mt-4 rounded-lg bg-amber-50 p-3 text-xs leading-5 text-amber-900">
          未受信任的服务无法启用。请先核实服务地址，并在后端环境变量 <code className="break-all">AGENT_MCP_TRUSTED_ORIGINS</code> 中加入该服务的来源。
        </p>
      )}
      <AgentError error={error} />
      <ul className="divide-y">
        {visible.map((tool) => (
          <li key={`${tool.versionId}:${tool.name}`} className="flex flex-wrap items-center gap-3 px-5 py-4">
            <span className="hidden rounded-xl bg-muted p-2.5 text-primary sm:block"><Wrench className="size-5" /></span>
            <div className="min-w-0 flex-1 basis-48 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="break-all font-mono text-sm font-medium">{tool.name}</h3>
                <Badge variant={!tool.trusted ? "warning" : tool.enabled ? "success" : "muted"}>
                  {!tool.trusted ? tool.hosted ? "未运行" : "未受信任" : tool.enabled ? "已启用" : "未启用"}
                </Badge>
                {tool.hosted && <Badge variant="info">平台托管</Badge>}
              </div>
              <p className="break-all text-xs text-muted-foreground">
                <Link className="text-primary underline underline-offset-2" href={`/hub/registry/${encodeURIComponent(tool.slug)}/market${tool.hosted ? "#runtime" : ""}`}>
                  {tool.serviceName}
                </Link> · {tool.version} · {tool.authScheme === "bearer" ? "Bearer 鉴权" : "无需凭证"}
              </p>
              <p className="break-words text-sm">{tool.description}</p>
            </div>
            <div className="flex flex-wrap gap-2">
              {(!tool.enabled || tool.authScheme === "bearer") && (
                <Button disabled={!tool.trusted || busy} variant={tool.enabled ? "outline" : "default"} onClick={() => setEditing(tool)}>
                  {tool.enabled ? "更换令牌" : "启用工具"}
                </Button>
              )}
              {tool.enabled && <Button disabled={busy} variant="destructive" onClick={() => disable(tool)}>停用工具</Button>}
            </div>
          </li>
        ))}
      </ul>
      {!visible.length && (
        <p className="px-4 py-12 text-center text-sm text-muted-foreground">
          {tools.length ? "没有符合条件的工具。" : "暂无候选工具。请先发布声明工具清单的远程 MCP 服务，或部署并启动已上线的 MCP 程序包。"}
        </p>
      )}
      {editing && (
        <AgentForm
          title={editing.enabled ? "更换工具令牌" : "授权只读工具"}
          description="所有能在市场看到此服务的 Agent 创建者都可用它试运行草稿，获批后也能提供给机器人。请核对服务来源和数据范围，仅授予必要的只读权限。"
          close={() => setEditing(undefined)}
          action={editing.enabled ? "确认更换" : "确认启用"}
          onSubmit={async (data) => {
            await agents.updateTool(editing, {
              enabled: true,
              readOnly: data.has("readOnly"),
              bearer: editing.authScheme === "bearer" ? value(data, "bearer") : undefined,
            });
            toast.success(editing.enabled ? "已更换令牌" : "已启用工具");
            setEditing(undefined);
            reload();
          }}
        >
          <div className="space-y-1 break-all rounded-lg bg-muted p-3">
            <p className="font-medium">{editing.serviceName} · {editing.version} · {editing.name}</p>
            {editing.hosted && <p className={hintClass}>平台托管程序包</p>}
            {editing.endpoint && <p className={hintClass}>{editing.endpoint}</p>}
            <p className={hintClass}>{editing.description}</p>
          </div>
          {editing.authScheme === "bearer" && (
            <label className={fieldClass}>
              <span>Bearer 令牌</span>
              <Input name="bearer" type="password" autoComplete="new-password" required placeholder="仅填写令牌，无需 Bearer 前缀" />
            </label>
          )}
          <label className="flex items-start gap-2">
            <input name="readOnly" type="checkbox" required className="mt-1 size-4 shrink-0 accent-primary" />
            我已确认此工具只读取数据，不会写入或触发其他操作，并允许机器人调用。
          </label>
        </AgentForm>
      )}
    </section>
  );
}

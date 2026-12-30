"use client";

import Link from "next/link";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, Box, LoaderCircle, Play, RefreshCw, RotateCw, Square, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import { Select } from "@/components/ui/select";
import { APIError } from "@/lib/api/client";
import {
  changeMcpRuntime, getMcpRuntime,
  type McpRuntime, type RuntimeCommand, type RuntimeKind, type RuntimeStatus,
} from "@/lib/api/mcp-runtime";
import { Field, fieldClass, RegistryError } from "./registry-shared";

const statusText: Record<RuntimeStatus, string> = {
  none: "未部署", deploying: "部署中", starting: "启动中", running: "运行中",
  stopping: "停止中", stopped: "已停止", removing: "移除中", failed: "运行失败",
};
const runtimeNames = { binary: "Linux 可执行文件", python: "Python", node: "Node.js" };
const examples = { binary: "server", python: "main.py", node: "server.js" };
const transitioning = (status: RuntimeStatus) =>
  status === "deploying" || status === "starting" || status === "stopping" || status === "removing";

const confirmations = {
  stop: { title: "停止服务", description: "依赖此服务的 Agent 将无法调用它，重新启动后可恢复使用。" },
  restart: { title: "重启服务", description: "重启期间，使用此服务的 Agent 可能无法正常回答。" },
  remove: { title: "移除部署", description: "将撤销此版本的工具授权并删除运行实例。市场中的已发布版本和 ZIP 程序包会保留。" },
};

export function McpRuntimeCard({ slug, versionId, reload }: {
  slug: string;
  versionId: string;
  reload: () => void;
}) {
  const query = useQuery({
    queryKey: ["registry", "runtime", slug, versionId],
    queryFn: ({ signal }) => getMcpRuntime(slug, signal),
    gcTime: 0,
    retry: false,
    refetchInterval: (q) => {
      if (q.state.status !== "success" || !q.state.data || q.state.data.versionId !== versionId) return false;
      if (transitioning(q.state.data.status)) return 2000;
      return q.state.data.status === "running" ? 15000 : false;
    },
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const state = query.data;

  async function run(current: McpRuntime, command: RuntimeCommand) {
    if (busy) return;
    if (command.action !== "deploy" && command.action !== "start") {
      const { title, description } = confirmations[command.action];
      if (!await confirm({
        title: `${title} · ${slug} v${current.version}？`, description, confirmText: title,
        destructive: command.action === "remove",
      })) return;
    }
    setBusy(true);
    setError(undefined);
    try {
      const result = await changeMcpRuntime(slug, current, command);
      if (!result.accepted) throw new Error("runtime command not accepted");
      toast.success("已提交操作，请查看运行状态。");
      await query.refetch();
    } catch (e) {
      setError(e);
      if (e instanceof APIError && [403, 404, 409].includes(e.status)) await query.refetch();
    } finally {
      setBusy(false);
    }
  }

  const matching = state?.versionId === versionId;
  const pending = state && transitioning(state.status);
  return (
    <section id="runtime" aria-label="MCP 运行托管" className="scroll-mt-20 space-y-4 rounded-xl border bg-card p-5 shadow-2xs sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="flex items-center gap-2 font-semibold"><Box className="size-5 text-primary" />MCP 运行托管</h2>
        <div className="flex items-center gap-2">
          {state && matching && !query.isError && (
            <span role="status">
              <Badge variant={state.status === "running" ? "success" : state.status === "failed" ? "destructive" : pending ? "info" : "muted"}>
                {pending && <LoaderCircle className="animate-spin" />}{statusText[state.status]}
              </Badge>
            </span>
          )}
          <Button size="icon-sm" variant="outline" aria-label="刷新运行状态"
            disabled={busy || query.isFetching} onClick={() => { setError(undefined); void query.refetch(); }}>
            <RefreshCw className={query.isFetching ? "animate-spin" : ""} />
          </Button>
        </div>
      </div>
      {query.isPending ? <p role="status" className="text-sm text-muted-foreground">正在读取运行状态…</p>
        : query.isError ? <RegistryError error={query.error} retry={() => void query.refetch()} />
        : !matching ? (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-sm">
            上线版本已变化，请重新核对程序包和工具清单。
            <Button size="sm" variant="outline" onClick={reload}>重新加载市场详情</Button>
          </div>
        ) : state && (
          <>
            <div className="space-y-2 text-xs leading-5 text-muted-foreground">
              <p className="break-all">v{state.version} · {state.transport}
                {state.runtime && ` · ${runtimeNames[state.runtime]}`}
                {state.entrypoint && <> · <code>{state.entrypoint}</code></>}
                {state.updatedAt && <> · 更新于 {new Date(state.updatedAt).toLocaleString("zh-CN")}</>}
              </p>
              {!!state.tools?.length && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <span>登记工具</span>
                  {state.tools.map((name) => <code key={name} className="max-w-full break-all rounded bg-muted px-2 py-0.5">{name}</code>)}
                </div>
              )}
            </div>
            {state.message && <p className="break-words rounded-lg bg-muted px-3 py-2 text-sm">{state.message}</p>}
            {(!state.configured || !state.eligible) ? (
              <p className="rounded-lg bg-amber-50 px-3 py-2 text-sm leading-6 text-amber-900">
                {state.reason || (state.configured ? "当前版本不符合托管条件。" : "平台尚未配置 MCP 运行环境。")}
              </p>
            ) : pending ? (
              <p className="text-sm text-muted-foreground">正在处理，页面每 2 秒刷新状态。</p>
            ) : (
              <>
                {(state.status === "none" || state.status === "failed") && (
                  <DeployForm key={state.revision} state={state} busy={busy} deploy={(command) => void run(state, command)} />
                )}
                {state.status !== "none" && (
                  <div className="flex flex-wrap items-center gap-2">
                    {state.status === "stopped" && (
                      <Button disabled={busy} onClick={() => run(state, { action: "start" })}><Play />启动服务</Button>
                    )}
                    {(state.status === "running" || state.status === "failed") && (
                      <Button variant="outline" disabled={busy} onClick={() => run(state, { action: "stop" })}><Square />停止服务</Button>
                    )}
                    {state.status === "running" && (
                      <Button variant="outline" disabled={busy} onClick={() => run(state, { action: "restart" })}><RotateCw />重启服务</Button>
                    )}
                    <Button variant="destructive" disabled={busy} onClick={() => run(state, { action: "remove" })}><Trash2 />移除部署</Button>
                  </div>
                )}
                {state.status === "running" && (
                  <p className="text-sm leading-6 text-muted-foreground">
                    要让 Agent 使用此服务，请前往
                    <Link className="inline-flex items-center text-primary underline underline-offset-2" href="/hub/agents#tools">
                      工具管理<ArrowUpRight className="size-3.5" />
                    </Link>核实并启用只读工具，再编辑 Agent 绑定对应版本。
                  </p>
                )}
              </>
            )}
            {!!error && <RegistryError error={error} />}
          </>
        )}
    </section>
  );
}

function DeployForm({ state, busy, deploy }: {
  state: McpRuntime;
  busy: boolean;
  deploy: (command: Extract<RuntimeCommand, { action: "deploy" }>) => void;
}) {
  const [runtime, setRuntime] = useState<RuntimeKind>(state.runtime || "binary");
  const [entrypoint, setEntrypoint] = useState(state.entrypoint ?? "");
  const path = entrypoint.trim();
  const invalidPath = path.length > 240 || path.split("/").some((part) => !/^[a-zA-Z0-9_][a-zA-Z0-9._-]*$/.test(part));
  const issue = !path ? "" : invalidPath
    ? "长度限 240 位，每级名称以英文字母、数字或下划线开头，其余字符还可使用点和连字符。"
    : runtime === "python" && !path.endsWith(".py")
      ? "Python 入口文件应以 .py 结尾。"
      : runtime === "node" && !/\.(js|mjs|cjs)$/.test(path)
        ? "Node.js 入口文件应以 .js、.mjs 或 .cjs 结尾。" : "";
  return (
    <form className="space-y-3" onSubmit={(event) => {
      event.preventDefault();
      if (!busy && path && !issue) deploy({ action: "deploy", runtime, entrypoint: path });
    }}>
      <div className="grid gap-3 sm:grid-cols-[11rem_minmax(0,1fr)]">
        <Field label="运行环境">
          <Select value={runtime} disabled={busy} className={fieldClass}
            options={Object.entries(runtimeNames).map(([value, label]) => ({ value, label }))}
            onValueChange={(kind) => setRuntime(kind as RuntimeKind)} />
        </Field>
        <Field label="入口文件" hint="相对于 ZIP 根目录，如 src/server.js。只填写路径，不带命令或参数。">
          <input value={entrypoint} required disabled={busy} className={fieldClass} placeholder={examples[runtime]}
            aria-invalid={!!issue} onChange={(event) => setEntrypoint(event.target.value)} />
        </Field>
      </div>
      {issue && <p role="alert" className="text-sm text-destructive">{issue}</p>}
      <p className="text-xs leading-5 text-muted-foreground">
        仅运行已核对来源和文件内容的程序包。托管环境不能访问互联网，依赖需随包提供或由管理员预装在镜像中。
        {state.transport === "stdio"
          ? "程序通过标准输入和输出收发 MCP 消息。"
          : "HTTP 服务需监听 127.0.0.1:8080/mcp。"}
      </p>
      {state.status === "failed" && <p className="text-xs text-amber-800">重新部署会撤销此版本已有的工具授权，成功后请重新授权。</p>}
      <Button type="submit" disabled={busy || !path || !!issue}><Play />{state.status === "failed" ? "重新部署" : "部署并启动"}</Button>
    </form>
  );
}

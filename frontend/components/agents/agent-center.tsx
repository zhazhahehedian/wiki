"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Bot, Cpu, Plus, RefreshCw, Search, Wrench } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { agents, type Agent } from "@/lib/api/agents";
import { cn } from "@/lib/utils";
import { AgentDetail, statusLabels } from "./agent-detail";
import { AgentEditor } from "./agent-editor";
import { ModelPool } from "./model-pool";
import { ToolManager } from "./tool-manager";
import { AgentError, hintClass } from "./shared";

export function AgentCenter() {
  const query = useQuery({
    queryKey: ["agents", "workspace"],
    queryFn: ({ signal }) => agents.list(signal),
    gcTime: 0,
    refetchOnReconnect: false,
  });
  const [page, setPage] = useState<"agents" | "models" | "tools">("agents");
  useEffect(() => {
    if (window.location.hash === "#tools") setPage("tools");
  }, []);
  const [editing, setEditing] = useState<Agent | "new" | null>(null);
  const [slug, setSlug] = useState("");
  const [search, setSearch] = useState("");
  const [reviews, setReviews] = useState(false);
  const reload = () => void query.refetch();

  if (query.isPending) return <Skeleton className="mx-auto h-80 max-w-6xl" role="status" aria-label="正在加载 Agent" />;
  if (!query.data) return <AgentError error={query.error} retry={reload} />;

  const workspace = query.data;
  const { items, isAdmin, canReview, models } = workspace;
  const section = isAdmin ? page : "agents";
  const ready = models.some((m) => m.enabled);
  const pending = items.filter((item) => item.status === "in_review");
  const visible = (canReview && reviews ? pending : items).filter((item) =>
    [item.draft.name, item.slug, item.ownerName].some((value) => value.toLowerCase().includes(search.trim().toLowerCase())),
  );
  const current = visible.find((item) => item.slug === slug) ?? visible[0];
  const newButton = (
    <Button size="lg" onClick={() => setEditing("new")}><Plus />新建 Agent</Button>
  );

  return (
    <div className="mx-auto max-w-6xl space-y-5 text-foreground">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Agent 中心</h1>
          <p className="mt-1 text-sm leading-6 text-muted-foreground">为助手配置知识库、记忆和 MCP 工具，通过飞书或外部 API 提供服务。</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="icon-lg" variant="outline" aria-label="刷新列表" onClick={reload} disabled={query.isFetching}>
            <RefreshCw className={cn(query.isFetching && "animate-spin")} />
          </Button>
          {section !== "agents" && (
            <Button size="lg" variant="outline" onClick={() => setPage("agents")}>
              <Bot />返回 Agent 列表
            </Button>
          )}
          {isAdmin && section !== "models" && (
            <Button size="lg" variant="outline" onClick={() => setPage("models")}><Cpu />模型池</Button>
          )}
          {isAdmin && section !== "tools" && (
            <Button size="lg" variant="outline" onClick={() => setPage("tools")}><Wrench />工具管理</Button>
          )}
          {section === "agents" && ready && items.length > 0 && newButton}
        </div>
      </div>
      <AgentError error={query.error} retry={reload} />
      {section === "agents" && !ready && (
        <div className="flex flex-wrap items-center gap-3 rounded-xl border border-amber-200 bg-amber-50 px-4 py-3 text-sm text-amber-900">
          <Cpu className="size-5 shrink-0" />
          <p className="flex-1 basis-52">暂无可用模型。{isAdmin ? "请先添加或启用平台模型。" : "请联系平台管理员添加或启用模型。"}</p>
          {isAdmin && <Button size="sm" variant="outline" onClick={() => setPage("models")}>管理模型池</Button>}
        </div>
      )}
      {section === "tools" ? (
        <ToolManager tools={workspace.tools} reload={reload} />
      ) : section === "models" ? (
        <ModelPool models={models} reload={reload} />
      ) : !items.length ? (
        <section className="hub-dot-surface flex flex-col items-center gap-4 rounded-2xl border bg-card px-6 py-16 text-center">
          <span className="rounded-2xl bg-secondary p-4 text-primary"><Bot className="size-8" /></span>
          <div>
            <h2 className="text-lg font-semibold">创建第一个 Agent</h2>
            <p className="mx-auto mt-2 max-w-sm text-sm leading-6 text-muted-foreground">
              选择平台模型，写下助手的任务和回答要求。保存草稿后，即可用实际问题测试效果。
            </p>
          </div>
          {ready && newButton}
        </section>
      ) : (
        <div className="grid items-start gap-4 md:grid-cols-[14rem_minmax(0,1fr)] xl:grid-cols-[17rem_minmax(0,1fr)]">
          <section aria-label="Agent 列表" className="min-w-0 rounded-xl border bg-card p-3 shadow-2xs">
            <div className="mb-3 flex items-center justify-between gap-2">
              <h2 className="text-sm font-medium">全部 Agent <span className="text-muted-foreground">{items.length}</span></h2>
              {canReview && (
                <Button size="xs" variant={reviews ? "default" : "secondary"} aria-pressed={reviews} onClick={() => setReviews(!reviews)}>
                  待审核 {pending.length}
                </Button>
              )}
            </div>
            <div className="relative">
              <Search className="absolute left-2.5 top-2.5 size-3.5 text-muted-foreground" />
              <Input className="h-9 pl-8 text-sm" type="search" value={search} onChange={(event) => setSearch(event.target.value)}
                placeholder="名称、标识或负责人" aria-label="搜索 Agent" />
            </div>
            <div className="mt-3 max-h-48 space-y-1 overflow-y-auto md:max-h-[calc(100dvh-21rem)]">
              {visible.map((item) => (
                <button key={item.slug} type="button" onClick={() => setSlug(item.slug)}
                  aria-current={current?.slug === item.slug ? "true" : undefined}
                  className={cn("flex w-full items-center gap-2.5 rounded-lg border border-transparent px-2.5 py-3 text-left hover:bg-muted",
                    current?.slug === item.slug && "border-primary/15 bg-secondary text-secondary-foreground")}>
                  <span className={cn("size-2 shrink-0 rounded-full bg-slate-300", item.isLive && "bg-amber-500", item.running && "bg-emerald-500")} />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium">{item.draft.name}</span>
                    <span className={cn("block truncate", hintClass)}>{item.running ? "运行中" : item.isLive ? "已停止" : item.publishedVersion ? "已下线" : "未上线"} · {statusLabels[item.status]}</span>
                  </span>
                </button>
              ))}
              {!visible.length && <p className="py-4 text-center text-sm text-muted-foreground">没有匹配的 Agent</p>}
            </div>
          </section>
          {current ? (
            <AgentDetail key={current.slug} agent={current} workspace={workspace} edit={() => setEditing(current)} reload={reload} />
          ) : (
            <p className="rounded-xl border bg-card py-20 text-center text-sm text-muted-foreground">
              {reviews && !pending.length ? "当前没有待审核的 Agent。" : "更换搜索词，或取消筛选条件。"}
            </p>
          )}
        </div>
      )}
      {editing && (
        <AgentEditor agent={editing === "new" ? undefined : editing} workspace={workspace} close={() => setEditing(null)}
          saved={(next) => {
            setEditing(null);
            setReviews(false);
            setSearch("");
            setSlug(next);
            reload();
          }} />
      )}
    </div>
  );
}

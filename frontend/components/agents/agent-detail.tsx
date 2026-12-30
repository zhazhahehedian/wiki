"use client";

import { useState } from "react";
import { Bot, FlaskConical, KeyRound, MessageCircle, Pencil, Play, Settings2, Square } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import { Textarea } from "@/components/ui/textarea";
import { agents, sameTool, type Agent, type AgentAction, type Workspace } from "@/lib/api/agents";
import { cn } from "@/lib/utils";
import { BotCredentials } from "./bot-credentials";
import { FeishuBots } from "./feishu-bots";
import { Trial } from "./trial";
import { AgentError, AgentForm, fieldClass, hintClass, useSubmission, value } from "./shared";

export const statusLabels = {
  draft: "草稿", in_review: "待审核", published: "已发布", rejected: "已驳回",
};

type View = "draft" | "published" | "feishu" | "bots";

export function AgentDetail({ agent, workspace, edit, reload }: {
  agent: Agent;
  workspace: Workspace;
  edit: () => void;
  reload: () => void;
}) {
  const [tab, setTab] = useState<View>("draft");
  const [testing, setTesting] = useState(false);
  const [rejecting, setRejecting] = useState(false);
  const { canManage, status, isLive, running, publishedVersion, published, draft } = agent;
  const { canReview, models, bases } = workspace;
  const { busy, error, submit } = useSubmission();
  const pending = status === "in_review";
  const tabs = [
    { key: "draft", label: status === "published" ? "当前配置" : "待发布配置", icon: Settings2 },
    ...(published && status !== "published" ? [{ key: "published", label: `已发布 v${publishedVersion}`, icon: Bot }] : []),
    ...(workspace.isAdmin ? [{ key: "feishu", label: "飞书机器人", icon: MessageCircle }] : []),
    ...(canManage ? [{ key: "bots", label: "外部 API", icon: KeyRound }] : []),
  ] as const;
  const view = tabs.some((t) => t.key === tab) ? tab : "draft";
  const config = view === "published" && published ? published : draft;
  const model = models.find((m) => m.id === config.modelId);
  const draftReady = models.some((m) => m.id === draft.modelId && m.enabled);
  const liveReady = models.some((m) => m.id === published?.modelId && m.enabled);

  async function act(action: AgentAction) {
    if (action === "offline" && !await confirm({
      title: `下线「${published?.name}」？`, description: "下线会同时停止运行，并暂停机器人调用和新凭证签发。重新上线后还需要手动启动。",
      destructive: true, confirmText: "确认下线",
    })) return;
    if (action === "approve" && !await confirm({
      title: `审核通过并上线「${draft.name}」？`,
      description: running ? "已有机器人发来的新请求将使用此次配置。" : "发布后处于停止状态，负责人可手动启动。",
      confirmText: "通过并上线",
    })) return;
    await submit(async () => {
      await agents.action(agent, action);
      toast.success("已更新 Agent 状态");
      reload();
    });
  }

  return (
    <section className="min-w-0 rounded-xl border bg-card shadow-2xs">
      <div className="flex flex-wrap items-start justify-between gap-4 p-4 sm:p-5">
        <div className="flex min-w-0 flex-1 basis-48 items-start gap-3">
          <span className="rounded-xl bg-secondary p-2.5 text-primary"><Bot className="size-5" /></span>
          <div className="min-w-0">
            <h2 className="break-all text-lg font-semibold">{draft.name}</h2>
            <p className={cn(hintClass, "break-all")}><code>{agent.slug}</code> · {agent.ownerName || "未具名负责人"}</p>
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          <Badge variant={pending ? "warning" : status === "rejected" ? "destructive" : "muted"}>{statusLabels[status]}</Badge>
          <Badge variant={isLive ? "info" : "muted"}>{isLive ? "已上线" : publishedVersion ? "已下线" : "未上线"}</Badge>
          {isLive && <Badge variant={running ? "success" : "warning"}>{running ? "运行中" : "已停止"}</Badge>}
        </div>
      </div>
      {published && (
        <div className="mx-4 mb-4 flex flex-wrap items-center gap-3 rounded-lg bg-muted px-3 py-3 sm:mx-5">
          <div className="min-w-0 flex-1 basis-40">
            <p className="break-all text-sm font-medium">v{publishedVersion} · {published.name}</p>
            <p className={hintClass}>
              {!liveReady ? "此版本绑定的模型不可用，机器人暂时无法调用。" : running ? "已授权的机器人可调用此版本。" : isLive ? "启动后，已授权的机器人即可调用。" : "重新上线将恢复此版本，默认停止。"}
            </p>
          </div>
          {canManage && (
            <div className="flex flex-wrap gap-2">
              {isLive && (running
                ? <Button variant="outline" disabled={busy} onClick={() => act("stop")}><Square />停止</Button>
                : <Button disabled={busy || !liveReady} onClick={() => act("start")}><Play />启动</Button>)}
              {isLive
                ? <Button variant="destructive" disabled={busy} onClick={() => act("offline")}>下线</Button>
                : <Button disabled={busy || !liveReady} onClick={() => act("online")}>重新上线</Button>}
            </div>
          )}
        </div>
      )}
      <div className="flex flex-wrap gap-x-4 border-b px-4 sm:px-5">
        {tabs.map(({ key, label, icon: Icon }) => (
          <button key={key} type="button" aria-pressed={key === view} onClick={() => setTab(key as View)}
            className={cn("flex items-center gap-1.5 border-b-2 border-transparent py-3 text-sm text-muted-foreground hover:text-foreground",
              key === view && "border-primary font-medium text-primary")}>
            <Icon className="size-4" />{label}
          </button>
        ))}
      </div>
      <div className="space-y-4 p-4 sm:p-5">
        <AgentError error={error} retry={reload} />
        {view === "feishu" ? <FeishuBots agent={agent} /> : view === "bots" ? <BotCredentials agent={agent} /> : (
          <>
            {view === "draft" && (
              <div className="space-y-3">
                {status === "rejected" && <p className="break-all rounded-lg bg-destructive/10 p-3 text-sm text-destructive">驳回原因 · {agent.reason}</p>}
                <div className="flex flex-wrap gap-2">
                  {canManage && !pending && <Button variant="outline" disabled={busy} onClick={edit}><Pencil />编辑配置</Button>}
                  {canManage && <Button variant="outline" disabled={busy || !draftReady} onClick={() => setTesting(true)}><FlaskConical />试运行</Button>}
                  {canManage && pending && <Button variant="outline" disabled={busy} onClick={() => act("withdraw")}>撤回审核</Button>}
                  {canManage && (status === "draft" || status === "rejected") &&
                    <Button disabled={busy || !draftReady} onClick={() => act("submit")}>提交审核</Button>}
                  {canReview && pending && (
                    <>
                      <Button variant="destructive" disabled={busy} onClick={() => setRejecting(true)}>驳回</Button>
                      <Button disabled={busy || !draftReady} onClick={() => act("approve")}>通过并上线</Button>
                    </>
                  )}
                </div>
              </div>
            )}
            {config.description && <p className="whitespace-pre-wrap break-all text-sm leading-6">{config.description}</p>}
            <dl className="grid gap-4 rounded-lg border p-4 text-sm sm:grid-cols-[minmax(0,1fr)_auto]">
              <div>
                <dt className={hintClass}>平台模型</dt>
                <dd className="mt-1 break-all">
                  {model ? `${model.name} · ${model.model}` : config.modelId}
                  {!model?.enabled && <span className="text-destructive">（不可用）</span>}
                </dd>
              </div>
              <div>
                <dt className={hintClass}>输出上限</dt>
                <dd className="mt-1 tabular-nums">{config.maxTokens} Token</dd>
              </div>
              <div className="border-t pt-3 sm:col-span-2">
                <dt className={hintClass}>对话记忆</dt>
                <dd className="mt-1">{config.memoryTurns ? `最近 ${config.memoryTurns} 轮 · 24 小时后失效` : "已关闭"}</dd>
              </div>
              <div className="border-t pt-3 sm:col-span-2">
                <dt className={hintClass}>授权知识库</dt>
                <dd className="mt-1 flex flex-wrap gap-1.5">
                  {!config.knowledgeBaseIds.length && "未关联"}
                  {config.knowledgeBaseIds.map((id) => (
                    <span key={id} className="break-all rounded-md bg-muted px-2 py-1 text-xs">{bases.find((base) => base.id === id)?.name ?? id}</span>
                  ))}
                </dd>
              </div>
              <div className="min-w-0 border-t pt-3 sm:col-span-2">
                <dt className={hintClass}>MCP 工具</dt>
                <dd className="mt-1 space-y-2">
                  {!config.tools?.length && "未关联"}
                  {config.tools?.map((ref) => {
                    const tool = workspace.tools.find((item) => sameTool(ref, item));
                    return (
                      <div key={`${ref.versionId}:${ref.name}`} className="break-all">
                        <code>{ref.name}</code> · {tool ? `${tool.serviceName} · ${tool.version}` : ref.versionId}
                        {(!tool?.enabled || !tool.trusted) && <span className="text-destructive">（不可用）</span>}
                        {tool?.description && <p className={hintClass}>{tool.description}</p>}
                      </div>
                    );
                  })}
                </dd>
              </div>
            </dl>
            <div>
              <h3 className="mb-2 text-sm font-medium">系统提示词</h3>
              <p className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted p-4 text-sm leading-6">{config.instructions}</p>
            </div>
          </>
        )}
      </div>
      {rejecting && (
        <AgentForm title="驳回配置" description="请说明需要调整的内容，便于负责人修改后再次提交。" action="确认驳回"
          close={() => setRejecting(false)} onSubmit={async (data) => {
            await agents.action(agent, "reject", value(data, "reason"));
            setRejecting(false);
            reload();
          }}>
          <label className={fieldClass}><span>驳回原因</span><Textarea name="reason" required maxLength={500} /></label>
        </AgentForm>
      )}
      {testing && <Trial agent={agent} close={() => setTesting(false)} />}
    </section>
  );
}

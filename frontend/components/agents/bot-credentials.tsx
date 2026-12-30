"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Copy, KeyRound, Plus } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { agents, type Agent, type Binding, type IssuedToken } from "@/lib/api/agents";
import { AgentError, AgentForm, fieldClass, hintClass, useSubmission, value } from "./shared";

function bindStatus(bot: Binding) {
  if (bot.revokedAt) return "已吊销";
  if (Date.parse(bot.expiresAt) <= Date.now()) return "已过期";
  return "有效";
}

function localDate(value: string) {
  return new Date(value).toLocaleString("zh-CN", { hour12: false });
}

function CopyButton({ label, text }: { label: string; text: string }) {
  return (
    <Button variant="outline" size="sm" onClick={async () => {
      try {
        await navigator.clipboard.writeText(text);
        toast.success("已复制");
      } catch {
        toast.error("复制失败，请选中文字手动复制。");
      }
    }}><Copy />{label}</Button>
  );
}

export function BotCredentials({ agent }: { agent: Agent }) {
  const { slug, isLive, running } = agent;
  const query = useQuery({
    queryKey: ["agents", "bots", slug],
    queryFn: ({ signal }) => agents.bots(slug, signal),
    gcTime: 0,
  });
  const [creating, setCreating] = useState(false);
  const [channel, setChannel] = useState<Binding["channel"]>("feishu");
  const [issued, setIssued] = useState<IssuedToken | null>(null);
  const { submit, busy, error } = useSubmission();

  function showToken(result: IssuedToken) {
    setCreating(false);
    setIssued(result);
    void query.refetch();
  }

  async function change(bot: Binding, rotate: boolean) {
    const verb = rotate ? "轮换" : "吊销";
    if (!await confirm({
      title: `${verb}「${bot.name}」的凭证？`,
      description: rotate
        ? "旧凭证将立即失效，请尽快在机器人服务端替换为新凭证。"
        : "机器人将无法继续调用此 Agent。恢复访问需要重新签发。",
      destructive: true, confirmText: `确认${verb}`,
    })) return;
    await submit(async () => {
      if (rotate) {
        showToken(await agents.rotate(slug, bot.id));
      } else {
        await agents.revoke(slug, bot.id);
        toast.success("已吊销凭证");
        void query.refetch();
      }
    });
  }

  const url = agents.invokeURL(slug);
  return (
    <section className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex-1 basis-64">
          <h3 className="text-sm font-medium">外部 API 凭证</h3>
          <p className={hintClass}>
            供已有服务或自建机器人使用，凭证有效期 90 天。需要平台托管飞书机器人时，请管理员在「飞书机器人」中绑定应用。
            {!isLive ? "Agent 上线后才能签发或轮换凭证。" : !running && "当前已停止，启动后才能调用。"}
          </p>
        </div>
        <Button disabled={!isLive || busy} onClick={() => { setChannel("feishu"); setCreating(true); }}><Plus />签发凭证</Button>
      </div>
      <AgentError error={error} />
      <AgentError error={query.error} retry={() => void query.refetch()} />
      {query.isPending && <p role="status" className={hintClass}>正在读取凭证…</p>}
      {query.data?.items.length === 0 && (
        <div className="rounded-xl border border-dashed py-7 text-center text-sm text-muted-foreground">
          <KeyRound className="mx-auto mb-2 size-5" />还没有签发过机器人凭证
        </div>
      )}
      <ul className="divide-y">
        {query.data?.items.map((bot) => {
          const status = bindStatus(bot);
          return (
            <li key={bot.id} className="flex flex-wrap items-center gap-3 py-3">
              <div className="min-w-0 flex-1 basis-56 space-y-1 break-all">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium">{bot.name}</span>
                  <Badge variant={status === "有效" ? "success" : "muted"}>{status}</Badge>
                </div>
                <p className={hintClass}>
                  {bot.channel === "feishu" ? "飞书" : "自定义"} · {bot.botId} · <code>{bot.prefix}…</code>
                </p>
                <p className={hintClass}>
                  {bot.revokedAt ? `吊销于 ${localDate(bot.revokedAt)}` : `到期时间 ${localDate(bot.expiresAt)}`}
                  {" · "}{bot.lastUsedAt ? `最近使用 ${localDate(bot.lastUsedAt)}` : "从未使用"}
                </p>
              </div>
              {!bot.revokedAt && (
                <div className="flex gap-2">
                  <Button variant="outline" size="sm" disabled={!isLive || busy || query.isFetching} onClick={() => change(bot, true)}>轮换</Button>
                  <Button variant="destructive" size="sm" disabled={busy || query.isFetching} onClick={() => change(bot, false)}>吊销</Button>
                </div>
              )}
            </li>
          );
        })}
      </ul>
      <div className="space-y-3 rounded-xl bg-muted p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-medium">外部服务调用</h3>
          <CopyButton label="复制地址" text={url} />
        </div>
        <p className={hintClass}>
          将凭证保存到机器人后端的密钥配置。收到消息后，用下方请求获取 output 字段并回复发送人。
          请在机器人端校验发送人的权限，切勿将凭证发到群聊或填写到飞书回调地址。
        </p>
        <pre className="whitespace-pre-wrap break-all rounded-lg bg-slate-950 p-3 font-mono text-xs leading-6 text-slate-100">{`POST ${url}
Authorization: Bearer <机器人凭证>
Content-Type: application/json

{"input":"用户的问题","conversationId":"user-1.chat-1"}`}</pre>
        <p className={hintClass}>
          成功后读取 output、version 和 tools。启用记忆后，请为每位用户的每个会话分配独立的 conversationId。
          省略该字段时独立回答。发送 <code className="break-all">{'{"conversationId":"user-1.chat-1","reset":true}'}</code> 清空该会话记忆。
        </p>
      </div>
      {creating && (
        <AgentForm title="签发外部 API 凭证" action="签发凭证" close={() => setCreating(false)}
          description="请填写机器人信息，方便识别和单独吊销。凭证持有者可调用本 Agent 的已发布版本。"
          onSubmit={async (data) => {
            const result = await agents.issue(slug, { channel, botId: value(data, "botId"), name: value(data, "name") });
            showToken(result);
          }}>
          <div className={fieldClass}>
            <label htmlFor="bot-channel">接入渠道</label>
            <Select id="bot-channel" value={channel} options={[{ value: "feishu", label: "飞书机器人" }, { value: "custom", label: "自定义服务" }]}
              onValueChange={(v) => setChannel(v === "feishu" ? "feishu" : "custom")} />
          </div>
          <label className={fieldClass}>
            <span>显示名称</span>
            <Input name="name" required maxLength={80} placeholder="例如 设备部群机器人" />
          </label>
          <label className={fieldClass}>
            <span>{channel === "feishu" ? "飞书应用 ID（App ID）" : "服务标识"}</span>
            <Input name="botId" required key={channel} pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}"
              placeholder={channel === "feishu" ? "cli_xxxxxx" : "my-service"} aria-describedby="bot-hint" />
          </label>
          <p className={hintClass} id="bot-hint">限 128 位英文字母、数字、点、下划线或连字符，以字母或数字开头。无需提供飞书 App Secret。</p>
        </AgentForm>
      )}
      {issued && (
        <Dialog open>
          <DialogContent showCloseButton={false} className="max-h-[90dvh] overflow-y-auto sm:max-w-lg">
            <DialogHeader>
              <DialogTitle className="break-all leading-6">{issued.binding.name} 的调用凭证</DialogTitle>
              <DialogDescription>完整凭证只显示这一次，请立即保存到机器人服务端。到期时间为 {localDate(issued.binding.expiresAt)}。</DialogDescription>
            </DialogHeader>
            <code className="select-all break-all rounded-lg bg-muted p-3">{issued.token}</code>
            <DialogFooter>
              <CopyButton label="复制凭证" text={issued.token} />
              <Button onClick={() => setIssued(null)}>已保存，关闭</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </section>
  );
}

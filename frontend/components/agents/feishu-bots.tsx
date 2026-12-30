"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { MessageCircle, Plus, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import { Input } from "@/components/ui/input";
import { agents, type Agent, type FeishuBot } from "@/lib/api/agents";
import { AgentError, AgentForm, fieldClass, hintClass, useSubmission, value } from "./shared";

const connectionLabels = {
  connected: "已连接",
  connecting: "连接中",
  error: "连接异常",
  disabled: "已停用",
};

export function FeishuBots({ agent }: { agent: Agent }) {
  const { slug, running, isLive } = agent;
  const [editing, setEditing] = useState<FeishuBot | "new" | null>(null);
  const { busy, error, submit } = useSubmission();
  const query = useQuery({
    queryKey: ["agents", "feishu", slug],
    queryFn: ({ signal }) => agents.feishu(slug, signal),
    gcTime: 0,
    refetchInterval: 5000,
  });
  const reload = () => void query.refetch();

  async function disconnect(bot: FeishuBot) {
    if (!await confirm({
      title: `解绑 ${bot.appId}？`,
      description: "平台将断开此机器人的连接。需要更换 Agent 时，请在目标 Agent 里重新绑定。",
      destructive: true,
      confirmText: "确认解绑",
    })) return;
    await submit(async () => {
      await agents.unbindFeishu(slug, bot);
      toast.success("已解绑飞书机器人");
      reload();
    });
  }

  function toggle(bot: FeishuBot) {
    void submit(async () => {
      await agents.updateFeishu(slug, bot, { enabled: !bot.enabled, allowGroups: bot.allowGroups });
      toast.success(bot.enabled ? "已停用机器人" : "已启用机器人");
      reload();
    });
  }

  return (
    <section className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex-1 basis-56">
          <h3 className="text-sm font-medium">飞书机器人</h3>
          <p className={hintClass}>平台通过长连接收发消息，无需单独编写机器人服务。连接状态每 5 秒刷新。</p>
        </div>
        <div className="flex gap-2">
          <Button size="icon" variant="outline" onClick={reload} disabled={query.isFetching} aria-label="刷新连接状态">
            <RefreshCw className={query.isFetching ? "animate-spin" : ""} />
          </Button>
          <Button onClick={() => setEditing("new")}><Plus />绑定机器人</Button>
        </div>
      </div>
      {(!isLive || !running) && (
        <p className="rounded-lg bg-amber-50 px-3 py-2 text-sm leading-6 text-amber-900">
          可以先绑定并建立连接。{isLive ? "启动 Agent 后" : "Agent 上线并启动后"}，机器人才会回复消息。
        </p>
      )}
      <AgentError error={error} />
      <AgentError error={query.error} retry={reload} />
      {query.isPending && <p role="status" className={hintClass}>正在获取连接状态…</p>}
      {query.data?.items.length === 0 && (
        <div className="rounded-xl border border-dashed p-6 text-center text-sm text-muted-foreground">
          <MessageCircle className="mx-auto mb-2 size-6" />还没有绑定飞书机器人
        </div>
      )}
      <ul className="divide-y">
        {query.data?.items.map((bot) => (
          <li key={bot.id} className="flex flex-wrap items-center gap-3 py-3">
            <div className="min-w-0 flex-1 basis-56 space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <code className="break-all text-sm">{bot.appId}</code>
                <Badge variant={bot.status === "connected" ? "success" : bot.status === "error" ? "destructive" : bot.status === "connecting" ? "warning" : "muted"}>
                  {connectionLabels[bot.status]}
                </Badge>
              </div>
              <p className={hintClass}>
                {bot.allowGroups ? "单聊和群聊 @ 机器人" : "仅单聊"} · 更新于 {new Date(bot.updatedAt).toLocaleString("zh-CN")}
              </p>
              {bot.status === "error" && (
                <p className="text-xs leading-5 text-destructive">请检查应用凭证和长连接配置，确认平台可访问飞书。</p>
              )}
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="outline" disabled={busy} onClick={() => toggle(bot)}>{bot.enabled ? "停用" : "启用"}</Button>
              <Button size="sm" variant="outline" disabled={busy} onClick={() => setEditing(bot)}>设置与换密</Button>
              <Button size="sm" variant="destructive" disabled={busy} onClick={() => disconnect(bot)}>解绑</Button>
            </div>
          </li>
        ))}
      </ul>
      <div className="space-y-2 rounded-xl bg-muted p-4">
        <h4 className="text-sm font-medium">飞书应用配置</h4>
        <ol className="list-decimal space-y-2 pl-4 text-xs leading-5 text-muted-foreground [&_code]:break-all">
          <li>在飞书开放平台为企业自建应用开启机器人能力，按业务授权范围设置应用可用人员。</li>
          <li>开通单聊消息读取 <code>im:message.p2p_msg:readonly</code> 和发送消息 <code>im:message:send_as_bot</code>。需要群聊时再开通 <code>im:message.group_at_msg:readonly</code>。</li>
          <li>在本页绑定 App ID 和 App Secret 并启用。在飞书选择长连接订阅 <code>im.message.receive_v1</code> 接收消息事件，发布应用版本。无需填写回调地址。</li>
          <li>待连接正常且 Agent 正在运行后，向机器人发送文字测试。发送 <code>/reset</code> 可清空当前发送人在本会话的记忆。</li>
        </ol>
      </div>
      {editing && (
        <BindingForm slug={slug} bot={editing === "new" ? undefined : editing}
          close={() => setEditing(null)} saved={() => { setEditing(null); reload(); }} />
      )}
    </section>
  );
}

function BindingForm({ slug, bot, close, saved }: {
  slug: string; bot?: FeishuBot; close: () => void; saved: () => void;
}) {
  return (
    <AgentForm
      title={bot ? "飞书机器人设置" : "绑定飞书机器人"}
      description="每个飞书应用只能绑定一个 Agent。请在飞书限制应用可用范围，确保使用者有权获取 Agent 返回的信息。"
      close={close}
      action={bot ? "保存设置" : "验证并绑定"}
      onSubmit={async (data) => {
        const settings = { enabled: data.has("enabled"), allowGroups: data.has("allowGroups") };
        const appSecret = value(data, "appSecret");
        if (bot) {
          await agents.updateFeishu(slug, bot, { ...settings, appSecret: appSecret || undefined });
        } else {
          await agents.bindFeishu(slug, { ...settings, appId: value(data, "appId"), appSecret });
        }
        toast.success(bot ? "已保存机器人设置" : "已绑定飞书机器人");
        saved();
      }}
    >
      <label className={fieldClass}>
        <span>App ID</span>
        <Input name="appId" required disabled={!!bot} defaultValue={bot?.appId} autoComplete="off" placeholder="cli_xxxxxx"
          pattern="cli_[a-zA-Z0-9_\-]{1,120}" title="请填写以 cli_ 开头的飞书应用 ID" />
      </label>
      <label className={fieldClass}>
        <span>{bot ? "新 App Secret（留空保留现有密钥）" : "App Secret"}</span>
        <Input name="appSecret" required={!bot} type="password" autoComplete="new-password" maxLength={1024} placeholder="提交后加密保存，不再显示" />
      </label>
      <label className="flex items-center gap-2">
        <input type="checkbox" name="enabled" defaultChecked={bot?.enabled ?? true} className="size-4 accent-primary" />启用长连接
      </label>
      <div className="space-y-1">
        <label className="flex items-center gap-2">
          <input type="checkbox" name="allowGroups" defaultChecked={bot?.allowGroups ?? false} className="size-4 accent-primary" />
          允许群聊中 @ 机器人
        </label>
        <p className={hintClass}>默认仅回复单聊。开启后，回复对全群可见。请勿将涉及内部资料的机器人加入外部群。</p>
      </div>
    </AgentForm>
  );
}

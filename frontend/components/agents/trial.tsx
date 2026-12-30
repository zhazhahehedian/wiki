"use client";

import { useEffect, useRef, useState } from "react";
import { Eraser, Send, Wrench } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";
import { agents, type Agent, type TrialResponse } from "@/lib/api/agents";
import { AgentError, fieldClass, hintClass, useSubmission, value } from "./shared";

function newConversationId() {
  // Also works when the intranet is served without a secure browser context.
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

type Turn = { input: string; response: TrialResponse };

export function Trial({ agent, close }: { agent: Agent; close: () => void }) {
  const memoryTurns = agent.draft.memoryTurns ?? 0;
  const [conversationId, setConversationId] = useState(() => memoryTurns ? newConversationId() : undefined);
  const [turns, setTurns] = useState<Turn[]>([]);
  const { submit, busy, error } = useSubmission();
  const request = useRef<AbortController | null>(null);
  const transcript = useRef<HTMLDivElement | null>(null);

  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => {
    if (transcript.current) transcript.current.scrollTop = transcript.current.scrollHeight;
  }, [turns]);

  function reset() {
    void submit(async () => {
      if (conversationId) {
        request.current = new AbortController();
        await agents.test(agent, { conversationId, reset: true }, request.current.signal);
        setConversationId(newConversationId());
      }
      setTurns([]);
      toast.success(conversationId ? "本次试运行的记忆已清空" : "已清空对话");
    });
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="max-h-[92dvh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader className="pr-7">
          <DialogTitle>试运行</DialogTitle>
          <DialogDescription>
            {memoryTurns ? `模型将参考最近 ${memoryTurns} 轮问答。记忆 24 小时后失效，重新打开时开始新会话。` : "记忆已关闭，每个问题独立回答。"}
            试运行会消耗模型额度，并可能实际调用已绑定的工具。
          </DialogDescription>
        </DialogHeader>
        {turns.length > 0 && (
          <div ref={transcript} role="log" aria-label="试运行记录"
            className="max-h-[40dvh] space-y-4 overflow-y-auto overscroll-contain rounded-lg bg-muted p-3">
            {turns.map(({ input, response }, index) => (
              <div key={index} className="space-y-2">
                <p className="ml-auto w-fit max-w-[90%] whitespace-pre-wrap break-words rounded-xl rounded-tr-sm bg-primary px-3 py-2 text-primary-foreground">{input}</p>
                <div className="w-fit max-w-[95%] space-y-2 rounded-xl rounded-tl-sm border bg-card px-3 py-2">
                  {!!response.tools?.length && (
                    <p className="flex items-start gap-1.5 break-all text-xs text-primary">
                      <Wrench className="mt-0.5 size-3 shrink-0" />已调用 {response.tools.join(" → ")}
                    </p>
                  )}
                  <p className="whitespace-pre-wrap break-words leading-6">{response.output}</p>
                </div>
              </div>
            ))}
          </div>
        )}
        <AgentError error={error} />
        <form className="space-y-3" onSubmit={(event) => {
          event.preventDefault();
          const form = event.currentTarget;
          const input = value(new FormData(form), "input");
          if (!input) return;
          void submit(async () => {
            request.current = new AbortController();
            const response = await agents.test(agent, { conversationId, input }, request.current.signal);
            setTurns((previous) => [...previous.slice(-49), { input, response }]);
            form.reset();
          });
        }}>
          <label className={fieldClass}>
            <span>测试问题</span>
            <Textarea name="input" required maxLength={2000} disabled={busy} className="max-h-40"
              placeholder={turns.length && memoryTurns ? "继续追问，验证上下文是否准确" : "输入问题，查看回答和工具调用"} />
          </label>
          {turns.length === 50 && <p className={hintClass}>窗口仅展示最近 50 轮测试记录。</p>}
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="ghost" className="mr-auto" type="button" disabled={busy || !turns.length} onClick={reset}>
              <Eraser />{memoryTurns ? "清空记忆" : "清空对话"}
            </Button>
            <Button variant="outline" type="button" onClick={close}>{busy ? "取消请求" : "完成"}</Button>
            <Button type="submit" disabled={busy}><Send />{busy ? "处理中…" : "发送测试"}</Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

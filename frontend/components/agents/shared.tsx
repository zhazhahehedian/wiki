"use client";

import { useState, type ReactNode } from "react";
import { CircleAlert } from "lucide-react";
import { APIError } from "@/lib/api/client";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

export function AgentError({ error, retry }: { error: unknown; retry?: () => void }) {
  if (!error) return null;
  return (
    <div role="alert" className="flex items-start gap-2 rounded-lg bg-destructive/10 px-3 py-2 text-sm text-destructive">
      <CircleAlert className="mt-0.5 size-4 shrink-0" />
      <span className="flex-1">{error instanceof APIError && error.message ? error.message : "请求失败，请检查网络后重试。"}</span>
      {retry && <Button variant="ghost" size="xs" onClick={retry}>重新加载</Button>}
    </div>
  );
}

// Keep submitted prompts, model keys and one-time tokens out of the query/mutation cache.
export function useSubmission() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  async function submit(task: () => Promise<void>) {
    if (busy) return;
    setError(undefined);
    setBusy(true);
    try {
      await task();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }
  return { busy, error, submit };
}

export function AgentForm({
  title, description, action, disabled, close, onSubmit, children,
}: {
  title: string;
  description: string;
  action: string;
  disabled?: boolean;
  close: () => void;
  onSubmit: (data: FormData) => Promise<void>;
  children: ReactNode;
}) {
  const { busy, error, submit } = useSubmission();
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) close(); }}>
      <DialogContent showCloseButton={!busy} className="max-h-[92dvh] overflow-y-auto sm:max-w-xl">
        <DialogHeader className="pr-7">
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <form className="space-y-4" onSubmit={(event) => {
          event.preventDefault();
          const data = new FormData(event.currentTarget);
          void submit(() => onSubmit(data));
        }}>
          <fieldset disabled={busy} className="min-w-0 space-y-4">{children}</fieldset>
          <AgentError error={error} />
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={close}>取消</Button>
            <Button type="submit" disabled={busy || disabled}>{busy ? "正在提交…" : action}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function value(data: FormData, name: string) {
  return String(data.get(name) ?? "").trim();
}

export const fieldClass = "block space-y-1.5 text-sm font-medium [&_input]:h-9 [&_input]:font-normal [&_textarea]:font-normal";
export const hintClass = "text-xs leading-5 text-muted-foreground";

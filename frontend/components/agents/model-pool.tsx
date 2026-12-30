"use client";

import { useState } from "react";
import { Cpu, Plus } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { agents, type ModelProfile } from "@/lib/api/agents";
import { AgentForm, fieldClass, hintClass, value } from "./shared";

export function ModelPool({ models, reload }: {
  models: ModelProfile[];
  reload: () => void;
}) {
  const [editing, setEditing] = useState<ModelProfile | "new" | null>(null);
  const profile = editing === "new" ? null : editing;

  return (
    <section className="overflow-hidden rounded-xl border bg-card shadow-2xs">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b p-5">
        <div>
          <h2 className="font-semibold">平台模型池</h2>
          <p className={hintClass}>同一模型可供多个 Agent 使用。停用或更换密钥会影响所有关联的 Agent。</p>
        </div>
        <Button onClick={() => setEditing("new")}><Plus />添加模型</Button>
      </div>
      <ul className="divide-y">
        {models.map((model) => (
          <li key={model.id} className="flex flex-wrap items-center gap-3 px-5 py-4">
            <span className="hidden rounded-xl bg-muted p-2.5 text-primary sm:block"><Cpu className="size-5" /></span>
            <div className="min-w-0 flex-1 basis-48">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="break-all text-sm font-medium">{model.name}</h3>
                <Badge variant={model.enabled ? "success" : "muted"}>{model.enabled ? "已启用" : "已停用"}</Badge>
              </div>
              <p className="mt-1 break-all text-xs leading-5 text-muted-foreground">
                {model.protocol === "openai" ? "OpenAI 兼容" : "Anthropic"} · {model.model} · 并发上限 {model.maxConcurrency}
              </p>
              <p className="break-all font-mono text-xs text-muted-foreground">{model.baseUrl}</p>
            </div>
            <Button variant="outline" onClick={() => setEditing(model)}>管理模型</Button>
          </li>
        ))}
      </ul>
      {!models.length && <p className="p-10 text-center text-sm text-muted-foreground">先添加平台模型，成员就能在新建 Agent 时选择它。</p>}
      {editing && (
        <AgentForm
          title={profile ? "管理模型" : "添加模型"}
          description={profile ? "更换模型或服务地址时，请添加新模型，再编辑对应的 Agent。" : "平台会加密保管模型密钥。其他成员只能选择模型。"}
          close={() => setEditing(null)}
          action={profile ? "保存设置" : "添加并启用"}
          onSubmit={async (data) => {
            const apiKey = value(data, "apiKey");
            const maxConcurrency = Number(data.get("maxConcurrency"));
            if (profile) {
              const enabled = data.has("enabled");
              if (profile.enabled && !enabled && !await confirm({
                title: `停用「${profile.name}」？`, description: "所有依赖此模型的 Agent 将无法继续调用它。", destructive: true, confirmText: "停用模型",
              })) return;
              await agents.updateModel(profile.id, { enabled, version: profile.version, maxConcurrency, apiKey: apiKey || undefined });
            } else {
              await agents.createModel({
                name: value(data, "name"), model: value(data, "model"), baseUrl: value(data, "baseUrl"),
                protocol: value(data, "protocol") === "anthropic" ? "anthropic" : "openai", maxConcurrency, apiKey,
              });
            }
            toast.success("已保存平台模型");
            setEditing(null);
            reload();
          }}
        >
          {profile ? (
            <>
              <div className="space-y-1 break-all rounded-lg bg-muted p-3">
                <p className="font-medium">{profile.name} · {profile.model}</p>
                <p className={hintClass}>{profile.baseUrl}</p>
              </div>
              <label className="flex items-center gap-2">
                <input name="enabled" type="checkbox" defaultChecked={profile.enabled} className="size-4 accent-primary" />启用模型
              </label>
            </>
          ) : <ModelFields />}
          <label className={fieldClass}>
            <span>{profile ? "新密钥（留空保留当前密钥）" : "模型密钥"}</span>
            <Input name="apiKey" type="password" autoComplete="new-password" required={!profile} maxLength={8192} />
          </label>
          <label className={fieldClass}>
            <span>最大并发数（1–64）</span>
            <Input name="maxConcurrency" type="number" required min={1} max={64} defaultValue={profile?.maxConcurrency ?? 4} />
          </label>
        </AgentForm>
      )}
    </section>
  );
}

function ModelFields() {
  const [protocol, setProtocol] = useState("openai");
  return (
    <>
      <div className="grid gap-4 sm:grid-cols-2">
        <label className={fieldClass}>
          <span>显示名称</span>
          <Input name="name" required maxLength={80} placeholder="例如 通用问答" />
        </label>
        <div className={fieldClass}>
          <label htmlFor="model-protocol">接口协议</label>
          <Select name="protocol" id="model-protocol" value={protocol} onValueChange={setProtocol}
            options={[{ value: "openai", label: "OpenAI 兼容" }, { value: "anthropic", label: "Anthropic" }]} />
        </div>
      </div>
      <label className={fieldClass}>
        <span>服务地址（Base URL）</span>
        <Input name="baseUrl" type="url" required placeholder={protocol === "openai" ? "https://api.example.com/v1" : "https://api.example.com"} />
      </label>
      <label className={fieldClass}>
        <span>模型 ID</span>
        <Input name="model" required maxLength={200} placeholder="填写服务商提供的模型名称" />
      </label>
    </>
  );
}

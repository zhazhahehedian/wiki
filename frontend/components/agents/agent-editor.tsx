"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { agents, sameTool, type Agent, type ToolRef, type Workspace } from "@/lib/api/agents";
import { AgentForm, fieldClass, hintClass, value } from "./shared";

export function AgentEditor({
  agent, workspace, close, saved,
}: {
  agent?: Agent;
  workspace: Workspace;
  close: () => void;
  saved: (slug: string) => void;
}) {
  const draft = agent?.draft;
  const { models, bases } = workspace;
  const enabled = models.filter((model) => model.enabled);
  const [modelId, setModelId] = useState(draft?.modelId ?? enabled[0]?.id ?? "");
  const [ids, setIds] = useState(draft?.knowledgeBaseIds ?? []);
  const [selected, setSelected] = useState<ToolRef[]>(draft?.tools ?? []);
  const tools = workspace.tools.filter((tool) => tool.enabled && tool.trusted);
  const stale = selected.filter((ref) => !tools.some((tool) => sameTool(tool, ref)));
  const [toolSearch, setToolSearch] = useState("");
  const visible = tools.filter((tool) => [tool.serviceName, tool.name, tool.slug, tool.description]
    .some((text) => text.toLowerCase().includes(toolSearch.trim().toLowerCase())));

  function unselect(tool: ToolRef) {
    setSelected((items) => items.filter((ref) => !sameTool(tool, ref)));
  }
  const missing = ids.filter((id) => !bases.some((base) => base.id === id));
  const choices = [...missing.map((id) => ({ id, name: `已不可管理 · ${id}` })), ...bases];
  const modelAvailable = enabled.some((model) => model.id === modelId);

  return (
    <AgentForm
      title={agent ? "编辑 Agent" : "新建 Agent"}
      description={agent?.publishedVersion
        ? "保存后生成待审核的草稿。已发布版本保持不变。"
        : "设置模型和系统提示词。保存后可以先试运行，再提交审核。"}
      close={close}
      action="保存草稿"
      disabled={!modelAvailable || missing.length > 0 || stale.length > 0}
      onSubmit={async (data) => {
        const config = {
          name: value(data, "name"),
          description: value(data, "description"),
          modelId,
          maxTokens: Number(data.get("maxTokens")),
          instructions: value(data, "instructions"),
          knowledgeBaseIds: ids,
          memoryTurns: Number(data.get("memoryTurns")),
          tools: selected,
        };
        const result = agent
          ? await agents.save(agent, config)
          : await agents.create(value(data, "slug"), config);
        toast.success("已保存草稿");
        saved(result.slug);
      }}
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <label className={fieldClass}>
          <span>名称</span>
          <Input name="name" required maxLength={80} defaultValue={draft?.name} placeholder="例如 设备运维助手" />
        </label>
        <label className={fieldClass}>
          <span>调用标识</span>
          <Input name="slug" required disabled={!!agent} defaultValue={agent?.slug}
            placeholder="equipment-help" pattern="[a-z][a-z0-9\-]{1,63}" aria-describedby="slug-hint" />
        </label>
      </div>
      <p className={hintClass} id="slug-hint">调用标识以小写字母开头，限 2–64 位小写字母、数字或连字符。创建后不可修改。</p>
      <label className={fieldClass}>
        <span>简介（选填）</span>
        <Input name="description" maxLength={500} defaultValue={draft?.description} placeholder="这个 Agent 适合解决哪些问题？" />
      </label>
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-[minmax(0,1fr)_9rem_7rem]">
        <div className={`${fieldClass} col-span-2 min-w-0 sm:col-span-1`}>
          <label htmlFor="agent-model">平台模型</label>
          <Select id="agent-model" value={modelId} onValueChange={setModelId} options={models.map((model) => ({
            value: model.id,
            label: `${model.name} · ${model.model}${model.enabled ? "" : "（已停用）"}`,
            disabled: !model.enabled,
          }))} />
        </div>
        <label className={fieldClass}>
          <span>输出上限（Token）</span>
          <Input name="maxTokens" type="number" required min={1} max={8192} defaultValue={draft?.maxTokens ?? 1024} />
        </label>
        <label className={fieldClass}>
          <span>记忆轮数</span>
          <Input name="memoryTurns" type="number" required min={0} max={10} defaultValue={draft ? draft.memoryTurns ?? 0 : 5}
            aria-describedby="agent-memory-hint" />
        </label>
      </div>
      <p className={hintClass} id="agent-memory-hint">
        设为 0 关闭记忆，最多保留最近 10 轮问答，24 小时后失效。飞书对话按机器人、会话和发送人隔离。
      </p>
      {!modelAvailable && <p className="text-sm text-destructive">请选择可用的模型，或联系管理员启用模型。</p>}
      <label className={fieldClass}>
        <span>系统提示词</span>
        <Textarea name="instructions" required maxLength={16000} defaultValue={draft?.instructions}
          placeholder="描述角色、任务范围和回答要求。请勿填写密钥或凭证。" className="max-h-64 min-h-32 leading-6" />
      </label>
      <fieldset className="space-y-2">
        <legend className="text-sm font-medium">授权知识库（选填，已选 {ids.length}/5）</legend>
        <p className={hintClass}>
          {choices.length
            ? "仅可授权 Agent 负责人能管理的知识库。匹配的片段会发送给模型，飞书用户和外部调用方都可获得基于这些资料的回答。"
            : "暂无可管理的知识库，可以先使用模型和提示词。"}
        </p>
        {!!missing.length && <p className="text-sm text-destructive">请取消勾选已不可管理的知识库后再保存。</p>}
        {!!choices.length && (
          <div className="grid max-h-40 gap-1.5 overflow-auto rounded-lg border p-2.5 sm:grid-cols-2">
            {choices.map(({ id, name }) => (
              <label key={id} className="flex items-start gap-2 break-all text-sm">
                <input type="checkbox" className="mt-1 accent-primary" checked={ids.includes(id)}
                  disabled={ids.length >= 5 && !ids.includes(id)}
                  onChange={(event) => setIds(event.target.checked ? [...ids, id] : ids.filter((x) => x !== id))} />
                {name}
              </label>
            ))}
          </div>
        )}
      </fieldset>
      <fieldset className="min-w-0 space-y-2">
        <legend className="text-sm font-medium">MCP 工具（选填，已选 {selected.length}/8）</legend>
        <p className={hintClass}>
          {tools.length
            ? "模型会根据问题自动选择工具，每次回答最多调用 4 次。请选择支持工具调用的模型，确认可将工具返回的数据发送给它。"
            : "暂无可用工具。请管理员在「工具管理」中授权已上线的只读工具。"}
        </p>
        {!!stale.length && (
          <div className="space-y-1 rounded-lg bg-destructive/5 p-2 text-xs text-destructive">
            <p>下列工具的原版本已不可用，请取消勾选后重新选择。</p>
            {stale.map((ref) => (
              <label key={`${ref.versionId}:${ref.name}`} className="flex items-start gap-2 break-all">
                <input type="checkbox" checked onChange={() => unselect(ref)} />
                {ref.name} · {ref.versionId}
              </label>
            ))}
          </div>
        )}
        {tools.length > 5 && (
          <Input type="search" aria-label="搜索可用工具" placeholder="搜索工具或服务" value={toolSearch}
            onChange={(event) => setToolSearch(event.target.value)} />
        )}
        {!!tools.length && (
          <div className="max-h-48 divide-y overflow-y-auto rounded-lg border px-3">
            {visible.map((tool) => {
              const checked = selected.some((ref) => sameTool(tool, ref));
              return (
                <label key={`${tool.versionId}:${tool.name}`} className="flex items-start gap-2 py-2">
                  <input type="checkbox" className="mt-1 accent-primary" checked={checked} disabled={!checked && selected.length >= 8}
                    onChange={() => checked ? unselect(tool) : setSelected([...selected, { versionId: tool.versionId, name: tool.name }])} />
                  <span className="min-w-0 break-all text-sm">
                    <span className="font-medium">{tool.name}</span> · {tool.serviceName} · {tool.version}
                    <span className={`block ${hintClass}`}>{tool.description}</span>
                  </span>
                </label>
              );
            })}
            {!visible.length && <p className={`py-2 ${hintClass}`}>没有找到匹配工具。</p>}
          </div>
        )}
      </fieldset>
    </AgentForm>
  );
}

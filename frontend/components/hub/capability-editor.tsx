"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Save } from "lucide-react";
import { Select } from "@/components/ui/select";
import { confirm } from "@/components/ui/confirm-dialog";
import {
  getCapability,
  saveCapability,
  type CapabilityDetail,
  type CapabilityInput,
  type MCPTool,
} from "@/lib/api/registry";
import { APIError } from "@/lib/api/client";
import { forgetBundleUpload } from "@/lib/api/bundle-upload";
import { DirectoryPicker } from "./directory-picker";
import { PackageUploadStatus, usePackageUpload, validPackageFile } from "./package-upload";
import {
  Field,
  fieldClass,
  primaryClass,
  secondaryClass,
  RegistryError,
} from "./registry-shared";

const pending = "程序包尚未上传完成，请等待上传和校验结束后再保存。";
const blank: CapabilityInput = {
  slug: "",
  type: "mcp",
  name: "",
  description: "",
  department: "",
  department_id: "",
  visibility: "org",
  allowlist: [],
  revision: 0,
  version: "1.0.0",
  changelog: "",
  mcp_endpoint: "",
  mcp_transport: "stdio",
  mcp_auth_scheme: "none",
  tools: [],
};
function initial(detail?: CapabilityDetail): CapabilityInput {
  if (!detail) return { ...blank };
  const version =
    detail.versions.find((v) => v.id === detail.draft_version_id) ??
    detail.versions.find((v) => v.id === detail.current_version_id);
  return {
    slug: detail.slug,
    type: detail.type,
    name: detail.name,
    description: detail.description,
    department: detail.department,
    department_id: detail.department_id ?? "",
    visibility: detail.visibility,
    allowlist: detail.allowlist ?? [],
    revision: detail.revision,
    version: version?.published_at ? "" : (version?.version ?? "1.0.0"),
    changelog: version?.changelog ?? "",
    mcp_endpoint: version?.mcp_endpoint ?? "",
    mcp_transport: version?.mcp_transport ?? "streamable-http",
    mcp_auth_scheme: version?.mcp_auth_scheme ?? "bearer",
    tools: version?.tools ?? [],
  };
}
export function CapabilityEditorPage({ slug }: { slug?: string }) {
  const query = useQuery({
    queryKey: ["registry", "detail", slug],
    queryFn: ({ signal }) => getCapability(slug!, signal),
    enabled: !!slug,
  });
  if (slug && query.isPending) return <p role="status">正在加载草稿…</p>;
  if (slug && query.isError)
    return (
      <RegistryError error={query.error} retry={() => void query.refetch()} />
    );
  if (slug && (query.data?.status !== "draft" || !query.data?.is_owner))
    return (
      <p>
        当前状态不可编辑。
        <Link href={`/hub/registry/${slug}`} className="ml-2 text-zinc-600">
          返回详情
        </Link>
      </p>
    );
  // Existing edits retain their loaded revision on refetch, so a conflict cannot
  // silently replace user input. Explicit reload is offered below.
  return <CapabilityEditor key={slug ?? "new"} detail={query.data} />;
}
export function CapabilityEditor({ detail }: { detail?: CapabilityDetail }) {
  const router = useRouter();
  const client = useQueryClient();
  const [form, setForm] = useState(() => initial(detail));
  const [toolsText, setToolsText] = useState(() =>
    JSON.stringify(form.tools, null, 2),
  );
  const [allowlist, setAllowlist] = useState(form.allowlist.join("\n"));
  const [files, setFiles] = useState<File[]>([]);
  const pkg = usePackageUpload();
  useEffect(() => {
    if (pkg.state.status === "done") setLocalError((e) => (e === pending ? "" : e));
  }, [pkg.state.status]);
  const [error, setError] = useState<unknown>();
  const [localError, setLocalError] = useState("");
  const [saving, setSaving] = useState(false);
  const current = detail?.versions.find((v) => v.id === detail.draft_version_id);
  const retainsBundle = current?.has_bundle && !current.published_at && current.version === form.version;
  function set<K extends keyof CapabilityInput>(
    key: K,
    value: CapabilityInput[K],
  ) {
    setForm((prev) => ({ ...prev, [key]: value }));
  }
  async function reload() {
    if (
      await confirm({
        title: "重新加载页面？",
        description: "当前未保存的表单内容将被丢弃。",
        confirmText: "重新加载",
        destructive: true,
      })
    )
      window.location.reload();
  }
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (saving) return;
    setError(undefined);
    setLocalError("");
    if (form.slug === "new" || form.slug === "create-skill") {
      setLocalError("new 和 create-skill 是保留标识，请使用其他名称。");
      return;
    }
    let tools: MCPTool[] = [];
    if (form.type === "mcp") {
      try {
        tools = JSON.parse(toolsText);
        if (
          !Array.isArray(tools) ||
          tools.some(
            (t) =>
              !t ||
              typeof t.name !== "string" ||
              typeof t.description !== "string" ||
              !t.inputSchema ||
              t.inputSchema.type !== "object",
          )
        )
          throw new Error();
      } catch {
        setLocalError(
          "工具清单需要 JSON 数组，每项包含 name、description 和 type 为 object 的 inputSchema。",
        );
        return;
      }
    }
    if (
      form.type === "skill" &&
      (files.length > 50 || files.reduce((n, f) => n + f.size, 0) > 10 * 1024 * 1024)
    ) {
      setLocalError("附件最多 50 个，总大小不能超过 10 MB。");
      return;
    }
    if (form.type === "mcp") {
      if (pkg.file && !validPackageFile(pkg.file)) {
        setLocalError("请选择一个不超过 500 MiB 的 MCP ZIP 程序包。");
        return;
      }
      if (pkg.file && pkg.state.status !== "done") {
        setLocalError(pending);
        return;
      }
      if (!form.mcp_endpoint && !pkg.file && !retainsBundle) {
        setLocalError("请上传 MCP ZIP 程序包，或填写已部署服务的 Endpoint；新版本需要重新上传程序包。");
        return;
      }
    }
    if (
      form.type === "skill" &&
      (!current?.has_bundle ||
        current.version !== form.version ||
        files.length > 0) &&
      !files.some((f) => f.name === "SKILL.md")
    ) {
      setLocalError(
        "请选择 SKILL.md，可同时选择附件；新版本需要上传完整文件包。",
      );
      return;
    }
    const input: CapabilityInput = {
      ...form,
      tools,
      allowlist:
        form.visibility === "allowlist"
          ? allowlist.split(/[\s,，]+/).filter(Boolean)
          : [],
    };
    if (form.type === "mcp" && pkg.state.status === "done")
      input.bundle_upload_id = pkg.state.upload.id;
    if (form.type === "skill")
      Object.assign(input, {
        mcp_endpoint: "",
        mcp_transport: "",
        mcp_auth_scheme: "",
        tools: [],
      });
    setSaving(true);
    try {
      const saved = await saveCapability(
        input,
        form.type === "skill" ? files : [],
        detail?.slug,
      );
      if (pkg.file) forgetBundleUpload(pkg.file);
      client.setQueryData(["registry", "detail", saved.slug], saved);
      await client.invalidateQueries({ queryKey: ["registry"] });
      router.push(`/hub/registry/${saved.slug}`);
    } catch (err) {
      setError(err);
    } finally {
      setSaving(false);
    }
  }
  return (
    <div className="mx-auto max-w-4xl space-y-6">
      <Link
        href={detail ? `/hub/registry/${detail.slug}` : "/hub/registry"}
        className="inline-flex items-center gap-2 text-sm text-zinc-500"
      >
        <ArrowLeft className="size-4" />
        {detail ? "返回详情" : "能力市场"}
      </Link>
      <header>
        {!detail && (
          <Link
            href="/hub/registry/create-skill"
            className="mb-3 inline-flex text-sm text-zinc-600 hover:underline"
          >
            用对话创建 Skill →
          </Link>
        )}
        <h1 className="text-2xl font-semibold">
          {detail ? "编辑能力" : "发布能力"}
        </h1>
        <p className="mt-2 text-sm text-zinc-500">
          完善信息并保存草稿，再从详情页提交审核。已上线版本在新版审核期间保持可用。
        </p>
      </header>
      <form onSubmit={(e) => void submit(e)} className="space-y-6">
        <fieldset disabled={saving} className="space-y-6 disabled:opacity-70">
          <section className="space-y-5 rounded-xl border border-zinc-200 bg-white p-6">
            <h2 className="font-semibold">基本信息</h2>
            <div className="grid gap-5 sm:grid-cols-2">
              <Field label="名称">
                <input
                  required
                  maxLength={120}
                  className={fieldClass}
                  value={form.name}
                  onChange={(e) => set("name", e.target.value)}
                  placeholder="例如：研发知识检索"
                />
              </Field>
              <Field
                label="唯一标识"
                hint="小写字母、数字和连字符；Skill 最长 64，MCP 最长 80。不能使用 new 或 create-skill，创建后不可修改。"
              >
                <input
                  required
                  pattern="[a-z0-9]+(-[a-z0-9]+)*"
                  maxLength={form.type === "skill" ? 64 : 80}
                  disabled={!!detail}
                  className={fieldClass}
                  value={form.slug}
                  onChange={(e) => set("slug", e.target.value)}
                  placeholder="engineering-search"
                />
              </Field>
              <Field label="能力类型">
                <Select
                  disabled={!!detail || saving}
                  className={fieldClass}
                  value={form.type}
                  onValueChange={(value) => {
                    set("type", value as CapabilityInput["type"]);
                    setFiles([]);
                    pkg.discard();
                  }}
                  options={[
                    { value: "mcp", label: "MCP 服务" },
                    { value: "skill", label: "Skill" },
                  ]}
                />
              </Field>
              <Field label="部门">
                <DirectoryPicker kind="department" value={form.department_id ?? ""} label={form.department} onChange={(id, name) => setForm(prev => ({...prev, department_id:id, department:name}))} />
                {!form.department_id && form.department && <p className="text-xs text-amber-700">原部门：{form.department}。请重新选择对应的飞书部门。</p>}
              </Field>
            </div>
            <Field label="能力描述">
              <textarea
                required
                maxLength={10000}
                rows={4}
                className={fieldClass}
                value={form.description}
                onChange={(e) => set("description", e.target.value)}
                placeholder="说明能力的用途、适用场景和使用方式。"
              />
            </Field>
          </section>
          <section className="space-y-5 rounded-xl border border-zinc-200 bg-white p-6">
            <h2 className="font-semibold">
              {form.type === "mcp" ? "MCP 程序包与接入方式" : "Skill 文件"}
            </h2>
            {form.type === "mcp" ? (
              <>
                <Field
                  label="MCP 程序包（ZIP）"
                  hint="上传一个 ZIP，最大 500 MiB，最多 20000 条目、解压后 2 GiB。选择后立即分片上传，中断后可继续。建议包含 README、依赖、启动命令和配置示例。审核发布后，有权限的用户可直接下载并自行运行。"
                >
                  <input
                    key="mcp-package"
                    type="file"
                    accept=".zip,application/zip"
                    disabled={saving}
                    className={fieldClass}
                    onChange={(e) => pkg.select(e.target.files?.[0])}
                  />
                </Field>
                {pkg.file ? (
                  <PackageUploadStatus file={pkg.file} state={pkg.state} onPause={pkg.pause} onResume={pkg.resume} />
                ) : (
                <p className="text-xs leading-6 text-zinc-500">
                  {retainsBundle
                      ? "当前草稿已有程序包；不选择文件将保留原包。新版本需要重新上传。"
                      : "尚未选择程序包。没有已部署服务地址时，必须上传程序包。"}
                </p>
                )}
                <details className="rounded-lg border bg-muted/50 px-4 py-3 text-sm">
                  <summary className="cursor-pointer font-medium">需要平台托管运行？查看 ZIP 打包要求</summary>
                  <ul className="mt-2 list-disc space-y-1 pl-4 text-xs leading-5 text-muted-foreground">
                    <li>上传 ZIP，留空 Endpoint，选择「无需鉴权」。请勿打包访问令牌等秘密。</li>
                    <li>在 README 中注明 Linux 可执行文件、Python 或 Node.js 的入口文件路径，例如 server、main.py 或 src/server.js。环境不能访问互联网，依赖须随包提供或预装在管理员镜像中。</li>
                    <li>stdio 通过标准输入输出收发消息。Streamable HTTP 服务需监听 127.0.0.1:8080/mcp。</li>
                    <li>下方工具清单至少声明一个工具，名称必须与程序实际提供的工具一致，inputSchema 用于校验调用参数。</li>
                    <li>审核上线后管理员在市场详情部署，再到 Agent 中心逐项授权只读工具。仅供下载的程序包无需托管。</li>
                  </ul>
                </details>
                <Field label="传输协议">
                  <Select
                    className={fieldClass}
                    value={form.mcp_transport}
                    disabled={saving}
                    onValueChange={(value) => {
                      setForm((prev) => ({
                        ...prev,
                        mcp_transport: value,
                        ...(value === "stdio" ? { mcp_endpoint: "", mcp_auth_scheme: "none" } : {}),
                      }));
                    }}
                    options={[
                      { value: "stdio", label: "stdio · 本地进程" },
                      { value: "streamable-http", label: "Streamable HTTP · HTTP 服务" },
                    ]}
                  />
                </Field>
                {form.mcp_transport === "streamable-http" && <>
                <Field
                  label="Endpoint（已部署时选填）"
                  hint="已部署的 HTTP / HTTPS 服务地址，不含凭证、查询参数或片段。仅分发程序包时可以留空。"
                >
                  <input
                    type="url"
                    maxLength={2048}
                    className={fieldClass}
                    value={form.mcp_endpoint}
                    onChange={(e) => set("mcp_endpoint", e.target.value)}
                    placeholder="https://mcp.example.com/mcp"
                  />
                </Field>
                  <Field label="鉴权方式">
                    <Select
                      className={fieldClass}
                      value={form.mcp_auth_scheme}
                      onValueChange={(value) => set("mcp_auth_scheme", value)}
                      disabled={saving}
                      options={[
                        { value: "bearer", label: "Bearer" },
                        { value: "none", label: "无需鉴权" },
                      ]}
                    />
                  </Field>
                </>}
                <Field
                  label="工具清单 JSON"
                  hint={
                    '示例：[{"name":"search","description":"搜索内容","inputSchema":{"type":"object","properties":{"query":{"type":"string"}}}}]'
                  }
                >
                  <textarea
                    spellCheck={false}
                    rows={8}
                    maxLength={250000}
                    className={`${fieldClass} font-mono text-xs`}
                    value={toolsText}
                    onChange={(e) => setToolsText(e.target.value)}
                  />
                </Field>
              </>
            ) : (
              <>
                <Field
                  label="SKILL.md 与附件"
                  hint="同时选择 SKILL.md 和全部附件，最多 50 个文件、合计 10 MB。SKILL.md 需有 YAML 文件头：name 与标识一致、description 说明用途；提交时检查包内引用。编辑当前草稿时不选文件可保留原包，选择文件会替换整个包。"
                >
                  <input
                    type="file"
                    multiple
                    className={fieldClass}
                    onChange={(e) => setFiles(Array.from(e.target.files ?? []))}
                  />
                  {files.length > 0 && (
                    <span className="mt-2 block text-xs text-zinc-500">
                      {files
                        .map((f) => f.webkitRelativePath || f.name)
                        .join("、")}
                    </span>
                  )}
                </Field>
                <Field
                  label="Skill 文件夹"
                  hint="也可以选择整个文件夹，保留子目录。文件夹根目录需要有 SKILL.md；此选择会替换上面的文件选择。"
                >
                  <input
                    type="file"
                    multiple
                    {...{ webkitdirectory: "", directory: "" }}
                    className={fieldClass}
                    onChange={(e) => setFiles(Array.from(e.target.files ?? []))}
                  />
                </Field>
              </>
            )}
          </section>
          <section className="space-y-5 rounded-xl border border-zinc-200 bg-white p-6">
            <h2 className="font-semibold">版本与可见范围</h2>
            <div className="grid gap-5 sm:grid-cols-2">
              <Field
                label="版本号"
                hint="修改当前版本号会创建新版本；历史版本不可覆盖。"
              >
                <input
                  required
                  pattern="[a-zA-Z0-9][a-zA-Z0-9._+\-]{0,63}"
                  maxLength={64}
                  className={fieldClass}
                  value={form.version}
                  onChange={(e) => set("version", e.target.value)}
                />
              </Field>
              <Field label="上线后可见范围" hint="指定部门时，该部门及其所有下级部门的成员可见，上级和平级部门不可见。">
                <Select
                  className={fieldClass}
                  value={form.visibility}
                  onValueChange={(value) =>
                    set("visibility", value as CapabilityInput["visibility"])
                  }
                  disabled={saving}
                  options={[
                    { value: "org", label: "全公司" },
                    { value: "department", label: "指定部门" },
                    { value: "allowlist", label: "指定用户" },
                  ]}
                />
              </Field>
            </div>
            {form.visibility === "allowlist" && (
              <Field
                label="可见用户"
                hint="从当前账号可见的飞书人员中选择，最多 200 人。"
              >
                <DirectoryPicker kind="users" value={allowlist.split(/\s+/).filter(Boolean)} onChange={ids => setAllowlist(ids.join("\n"))} />
              </Field>
            )}
            <Field label="版本说明">
              <textarea
                rows={3}
                maxLength={10000}
                className={fieldClass}
                value={form.changelog}
                onChange={(e) => set("changelog", e.target.value)}
              />
            </Field>
            <p className="text-xs text-zinc-600">
                草稿供你维护，提交后由管理员或审核员审核；保存不会向消费者公开。
            </p>
          </section>
        </fieldset>
        {localError && (
          <p
            role="alert"
            className="rounded-xl bg-red-50 p-4 text-sm text-red-700"
          >
            {localError}
          </p>
        )}
        {!!error && <RegistryError error={error} />}
        {error instanceof APIError && error.status === 409 && (
          <button type="button" className={secondaryClass} onClick={reload}>
            重新加载最新草稿
          </button>
        )}
        <div className="flex items-center justify-end gap-3 pb-8">
          <Link
            className={secondaryClass}
            href={detail ? `/hub/registry/${detail.slug}` : "/hub/registry"}
          >
            取消
          </Link>
          <button disabled={saving} className={primaryClass}>
            <Save className="size-4" />
            {saving ? "正在保存…" : "保存草稿"}
          </button>
        </div>
      </form>
    </div>
  );
}

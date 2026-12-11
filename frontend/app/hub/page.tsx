"use client";

import Link from "next/link";
import {
  ArrowRight,
  BookOpen,
  Compass,
  FilePlus2,
  FlaskConical,
  Library,
  Search,
  Send,
  Sparkles,
} from "lucide-react";
import { useAuth } from "@/lib/hooks/use-auth";
import { primaryClass, secondaryClass } from "@/components/hub/registry-shared";

const quickActions = [
  {
    title: "可用能力",
    tag: "MCP · Skill",
    text: "浏览你有权访问的 MCP 服务与 Skill，下载安装包或复制为自己的版本。",
    href: "/hub/registry",
    icon: Library,
    accent: "bg-[#486484]/10 text-[#486484] ring-[#486484]/15",
    action: "浏览能力市场",
  },
  {
    title: "知识服务",
    tag: "文档 · 检索 · 评测",
    text: "上传业务文档与 FAQ、验证带图检索命中，并用评测归因台逐阶段排查召回质量。",
    href: "/hub/knowledge",
    icon: BookOpen,
    accent: "bg-emerald-50 text-emerald-700 ring-emerald-200/70",
    action: "进入知识服务",
  },
  {
    title: "我的发布",
    tag: "草稿 · 版本",
    text: "继续编辑能力草稿、提交平台审核，并安全发布新版本而不影响线上可用。",
    href: "/hub/publications",
    icon: Send,
    accent: "bg-amber-50 text-amber-700 ring-amber-200/70",
    action: "管理我的能力",
  },
  {
    title: "模型游乐场",
    tag: "OpenAI · Anthropic",
    text: "绑定个人模型密钥，调节参数并随时发起低延迟的临时流式对话测试。",
    href: "/hub/playground",
    icon: FlaskConical,
    accent: "bg-violet-50 text-violet-700 ring-violet-200/70",
    action: "打开游乐场",
  },
];

const workflowSteps = [
  {
    step: "01",
    title: "创建草稿或导入知识",
    description: "填写 MCP 服务规范、上传程序包/Skill，或在知识库上传业务文档。",
  },
  {
    step: "02",
    title: "审核校验与质量归因",
    description: "能力经审核员核对可见范围与格式；知识库通过预览诊断与评测归因验收。",
  },
  {
    step: "03",
    title: "安全上线与持续复用",
    description: "审核通过后原子切换上线快照；业务应用通过独立凭证稳定调用检索接口。",
  },
];

export default function Dashboard() {
  const { data: user } = useAuth();
  return (
    <div className="mx-auto max-w-6xl space-y-6">
      <section className="hub-dot-surface relative overflow-hidden rounded-2xl border border-slate-200/80 bg-white px-6 py-7 shadow-xs sm:px-8">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute -right-24 -top-24 size-72 rounded-full bg-[#486484]/[0.07] blur-3xl"
        />
        <div className="relative flex flex-wrap items-start justify-between gap-5">
          <div className="max-w-2xl">
            <span className="inline-flex items-center gap-1.5 rounded-full border border-[#486484]/20 bg-[#486484]/[0.06] px-2.5 py-0.5 text-[11px] font-medium text-[#36506d]">
              <Sparkles className="size-3" aria-hidden="true" />
              企业内部能力市场与知识服务台
            </span>
            <h1 className="mt-3 text-2xl font-semibold tracking-tight text-slate-900 sm:text-[26px]">
              欢迎回来，{user?.display_name || "飞书用户"}
            </h1>
            <p className="mt-2 text-sm leading-6 text-slate-500">
              在一个工作台里发现团队沉淀的 MCP 与 Skill、构建可验证的高质量知识库，或调试你的个人模型接口。
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2.5">
            <Link href="/hub/knowledge/search" className={secondaryClass}>
              <Search className="size-4" />
              检索测试
            </Link>
            <Link href="/hub/registry/new" className={primaryClass}>
              <FilePlus2 className="size-4" />
              创建能力
            </Link>
          </div>
        </div>

        <Link
          href="/hub/guide"
          className="relative mt-6 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[#486484]/15 bg-[#486484]/[0.04] px-4 py-3 text-sm text-slate-700 transition hover:border-[#486484]/30 hover:bg-[#486484]/[0.07]"
        >
          <span className="flex items-center gap-2.5">
            <Compass className="size-4 shrink-0 text-[#486484]" aria-hidden="true" />
            <span>
              <strong className="font-semibold text-slate-900">第一次使用？</strong>
              <span className="ml-2 text-slate-600">
                查看操作说明，了解能力复用、知识检索评测和模型配置。
              </span>
            </span>
          </span>
          <span className="inline-flex items-center gap-1.5 text-xs font-medium text-[#36506d]">
            查看操作说明
            <ArrowRight className="size-3.5" />
          </span>
        </Link>
      </section>

      <section aria-label="常用操作" className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {quickActions.map(({ title, tag, text, href, icon: Icon, accent, action }) => (
          <Link
            key={href}
            href={href}
            className="group flex flex-col rounded-2xl border border-slate-200/80 bg-white p-5 shadow-2xs transition-all duration-200 hover:-translate-y-0.5 hover:border-[#486484]/40 hover:shadow-md focus-visible:outline-2 focus-visible:outline-primary"
          >
            <div className="flex items-center justify-between gap-2">
              <span
                className={`flex size-10 items-center justify-center rounded-xl ring-1 ${accent}`}
              >
                <Icon className="size-5" aria-hidden="true" />
              </span>
              <span className="rounded-full bg-slate-100/90 px-2 py-0.5 text-[10px] font-medium text-slate-500">
                {tag}
              </span>
            </div>
            <h2 className="mt-4 text-[15px] font-semibold text-slate-900 group-hover:text-[#36506d]">
              {title}
            </h2>
            <p className="mt-1.5 flex-1 text-xs leading-6 text-slate-500">
              {text}
            </p>
            <span className="mt-5 inline-flex items-center gap-1.5 text-xs font-medium text-slate-700 group-hover:text-[#486484]">
              {action}
              <ArrowRight className="size-3.5 transition-transform duration-200 group-hover:translate-x-1" />
            </span>
          </Link>
        ))}
      </section>

      <section className="overflow-hidden rounded-2xl border border-slate-200/80 bg-white shadow-2xs">
        <div className="flex items-center justify-between border-b border-slate-100 px-6 py-4">
          <h2 className="text-sm font-semibold text-slate-900">发布一份能力</h2>
          <span className="text-xs text-slate-400">标准治理与上线流程</span>
        </div>
        <ol className="grid gap-6 p-6 md:grid-cols-3">
          {workflowSteps.map(({ step, title, description }) => (
            <li key={step} className="relative flex gap-3.5">
              <span className="tabular-nums flex size-7 shrink-0 items-center justify-center rounded-lg border border-[#486484]/20 bg-[#486484]/[0.07] font-mono text-xs font-semibold text-[#36506d]">
                {step}
              </span>
              <div>
                <h3 className="text-sm font-semibold text-slate-900">{title}</h3>
                <p className="mt-1.5 text-xs leading-6 text-slate-500">
                  {description}
                </p>
              </div>
            </li>
          ))}
        </ol>
      </section>
    </div>
  );
}

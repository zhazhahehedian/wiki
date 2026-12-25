"use client";

import {
  AlertCircle,
  CheckCircle2,
  Database,
  Filter,
  GitMerge,
  Layers,
  Search,
  Sparkles,
  Target,
  XCircle,
} from "lucide-react";
import {
  locationLabel,
  type EvalJudge,
  type EvalStageCandidate,
  type EvalTargetProbe,
  type Match,
  type RetrievalInfo,
  type RetrievalTrace,
} from "@/lib/api/knowledge";
import { Badge } from "@/components/ui/badge";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import { ImageGallery } from "./image-gallery";
import { JudgePanel } from "./eval-judge";

export const CAUSE_META: Record<
  string,
  { label: string; tone: "emerald" | "amber" | "red" | "slate" | "blue"; bar: string }
> = {
  passed: {
    label: "通过",
    tone: "emerald",
    bar: "bg-emerald-500",
  },
  target_document_missing: {
    label: "目标文档缺失",
    tone: "red",
    bar: "bg-red-500",
  },
  target_evidence_missing_in_chunks: {
    label: "切块缺失证据",
    tone: "red",
    bar: "bg-rose-500",
  },
  missed_vector_below_threshold: {
    label: "向量分低于阈值",
    tone: "amber",
    bar: "bg-amber-500",
  },
  missed_vector_outside_topk: {
    label: "向量召回未进候选池",
    tone: "amber",
    bar: "bg-orange-500",
  },
  dropped_by_rerank_cutoff: {
    label: "融合截断未送重排",
    tone: "amber",
    bar: "bg-yellow-500",
  },
  filtered_by_model_rerank: {
    label: "模型重排过滤",
    tone: "blue",
    bar: "bg-indigo-500",
  },
  filtered_by_no_vector_floor: {
    label: "无重排被向量底线过滤",
    tone: "amber",
    bar: "bg-amber-600",
  },
  ranked_below_top_k: {
    label: "排名落于 Top-K 之外",
    tone: "blue",
    bar: "bg-sky-500",
  },
  not_ranked_first: {
    label: "未排至首条",
    tone: "blue",
    bar: "bg-cyan-500",
  },
  citation_locator_mismatch: {
    label: "引用定位偏差",
    tone: "amber",
    bar: "bg-orange-400",
  },
  false_positive_vector_too_loose: {
    label: "无答案向量误召回",
    tone: "red",
    bar: "bg-red-600",
  },
  false_positive_rerank_overconfident: {
    label: "无答案重排误放行",
    tone: "red",
    bar: "bg-fuchsia-600",
  },
  execution_error: {
    label: "执行异常",
    tone: "red",
    bar: "bg-slate-600",
  },
  traced: {
    label: "已完成追踪",
    tone: "slate",
    bar: "bg-slate-400",
  },
};

export const FACTOR_LABELS: Record<string, string> = {
  rewrite_rejected: "改写被限定词守卫拒绝",
  rewrite_fallback: "改写模型降级",
  rewrite_not_configured: "未配置改写模型",
  rerank_fallback: "重排模型降级",
  rerank_not_configured: "未配置重排模型",
  lexical_missed: "词项通道未命中目标块",
  judge_insufficient: "裁判认为证据不充分",
  judge_label_suspect: "裁判建议复核标注",
};

const toneClasses: Record<string, string> = {
  emerald: "border-emerald-200 bg-emerald-50 text-emerald-800",
  amber: "border-amber-200 bg-amber-50 text-amber-800",
  red: "border-red-200 bg-red-50 text-red-700",
  blue: "border-sky-200 bg-sky-50 text-sky-800",
  slate: "border-slate-200 bg-slate-100 text-slate-700",
};

export function causeInfo(code: string) {
  return (
    CAUSE_META[code] ?? {
      label: code || "未知原因",
      tone: "slate" as const,
      bar: "bg-slate-400",
    }
  );
}

export function CauseBadge({ code }: { code: string }) {
  const meta = causeInfo(code);
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-xs font-medium",
        toneClasses[meta.tone],
      )}
    >
      {code === "passed" ? (
        <CheckCircle2 className="size-3" />
      ) : (
        <AlertCircle className="size-3" />
      )}
      {meta.label}
    </span>
  );
}

export interface AttributionInspectorBodyProps {
  query: string;
  judge?: EvalJudge | null;
  passed?: boolean;
  primaryCause: string;
  contributingFactors: string[];
  summary: string;
  retrievalInfo?: RetrievalInfo;
  stageTrace: RetrievalTrace;
  matches: Match[];
  minScore?: number;
  expectedTitle?: string;
  expectedEvidence?: string[];
  noAnswer?: boolean;
}

export function AttributionInspectorBody({
  query,
  judge,
  passed,
  primaryCause,
  contributingFactors,
  summary,
  retrievalInfo,
  stageTrace,
  matches,
  minScore,
  expectedTitle,
  expectedEvidence,
  noAnswer,
}: AttributionInspectorBodyProps) {
  const probe = stageTrace.target_probe;

  return (
    <div className="space-y-5">
      {/* Primary diagnosis summary */}
      <div
        className={cn(
          "rounded-xl border p-4",
          passed === true
            ? "border-emerald-200 bg-emerald-50/70"
            : passed === false
              ? "border-red-200 bg-red-50/70"
              : "border-slate-200 bg-slate-50/70",
        )}
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <CauseBadge code={primaryCause} />
            {noAnswer && <Badge variant="outline">无答案负例</Badge>}
            {expectedTitle && (
              <Badge variant="muted">期望文档：{expectedTitle}</Badge>
            )}
          </div>
          {retrievalInfo && (
            <span className="font-mono text-[11px] text-slate-500">
              {retrievalInfo.strategy} · rewrite={retrievalInfo.rewrite} · rerank=
              {retrievalInfo.rerank}
            </span>
          )}
        </div>
        <p className="mt-2.5 text-sm font-medium text-slate-900">
          问题：{query}
        </p>
        {summary && (
          <p className="mt-1.5 text-sm leading-6 text-slate-700">{summary}</p>
        )}
        {!!expectedEvidence?.length && (
          <div className="mt-2.5 flex flex-wrap items-center gap-1.5 text-xs text-slate-600">
            <span>期望证据词：</span>
            {expectedEvidence.map((ev) => (
              <span
                key={ev}
                className="rounded bg-white px-2 py-0.5 font-mono text-[11px] ring-1 ring-slate-200"
              >
                {ev}
              </span>
            ))}
          </div>
        )}
        {contributingFactors.length > 0 && (
          <div className="mt-3 flex flex-wrap items-center gap-1.5">
            <span className="text-xs text-slate-500">次要影响因素：</span>
            {contributingFactors.map((f) => (
              <Badge key={f} variant="outline" className="bg-white text-[11px]">
                {FACTOR_LABELS[f] ?? f}
              </Badge>
            ))}
          </div>
        )}
      </div>

      {judge && <JudgePanel judge={judge} matches={matches} />}

      {/* Target Chunk Database Probe */}
      {probe && <TargetProbeCard probe={probe} minScore={minScore} />}

      {/* Stage 1: Rewrite & Terms */}
      <StageCard
        step="01"
        icon={Sparkles}
        title="问题改写与词项切分"
        badge={stageTrace.rewrite_status || "unknown"}
      >
        <div className="space-y-2.5 text-xs">
          <div className="grid gap-2 sm:grid-cols-2">
            <div className="rounded-lg bg-slate-50 p-2.5">
              <p className="text-[11px] text-slate-400">原始问题</p>
              <p className="mt-1 text-slate-800">{stageTrace.original_query}</p>
            </div>
            <div className="rounded-lg bg-slate-50 p-2.5">
              <p className="text-[11px] text-slate-400">
                改写问题
                {stageTrace.rewrite_reject_reason && (
                  <span className="ml-1.5 text-amber-700">
                    （{stageTrace.rewrite_reject_reason}）
                  </span>
                )}
              </p>
              <p className="mt-1 text-slate-800">
                {stageTrace.rewritten_query || "未改写 / 保留原问"}
              </p>
            </div>
          </div>
          {stageTrace.search_terms?.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[11px] text-slate-400">检索词项：</span>
              {stageTrace.search_terms.map((t) => (
                <span
                  key={t}
                  className="rounded-md bg-slate-100 px-1.5 py-0.5 font-mono text-[11px] text-slate-700"
                >
                  {t}
                </span>
              ))}
            </div>
          )}
        </div>
      </StageCard>

      {/* Stage 2: Vector Recall */}
      <StageCard
        step="02"
        icon={Search}
        title="向量召回候选（原问 / 改写）"
        badge={`原问 ${stageTrace.original_vector_candidates?.length ?? 0} 条${
          stageTrace.rewritten_vector_candidates?.length
            ? ` · 改写 ${stageTrace.rewritten_vector_candidates.length} 条`
            : ""
        }`}
      >
        <CandidateTable
          candidates={stageTrace.original_vector_candidates ?? []}
          scoreLabel="余弦相似度"
          emptyText="原问题无达到阈值的向量候选"
        />
        {!!stageTrace.rewritten_vector_candidates?.length && (
          <div className="mt-3 border-t border-slate-100 pt-3">
            <p className="mb-2 text-xs font-medium text-slate-600">
              改写问题向量候选
            </p>
            <CandidateTable
              candidates={stageTrace.rewritten_vector_candidates}
              scoreLabel="余弦相似度"
              emptyText="无"
            />
          </div>
        )}
      </StageCard>

      {/* Stage 3: Lexical Recall */}
      <StageCard
        step="03"
        icon={Filter}
        title="关键词通道召回"
        badge={`${stageTrace.lexical_candidates?.length ?? 0} 条`}
      >
        <CandidateTable
          candidates={stageTrace.lexical_candidates ?? []}
          scoreLabel="词项覆盖"
          emptyText="关键词通道未召回候选"
        />
      </StageCard>

      {/* Stage 4: RRF Fusion */}
      <StageCard
        step="04"
        icon={GitMerge}
        title="RRF 融合与基础重排"
        badge={`${stageTrace.fused_candidates?.length ?? 0} 条`}
      >
        <CandidateTable
          candidates={stageTrace.fused_candidates ?? []}
          scoreLabel="融合分"
          emptyText="无融合候选"
          showRerankFlag
        />
      </StageCard>

      {/* Stage 5: Model Rerank */}
      <StageCard
        step="05"
        icon={Layers}
        title="模型相关性重排（阈值 ≥ 0.50）"
        badge={`${stageTrace.rerank_candidates?.length ?? 0} 条`}
      >
        <CandidateTable
          candidates={stageTrace.rerank_candidates ?? []}
          scoreLabel="相关性分"
          emptyText="本次未执行模型重排或无候选进入重排"
          showThresholdFlag
        />
      </StageCard>

      {/* Stage 6: Final Matches */}
      <StageCard
        step="06"
        icon={Target}
        title="最终返回 Top-K 命中"
        badge={`${matches.length} 条`}
      >
        {matches.length === 0 ? (
          <p className="text-xs text-slate-500">最终未返回任何片段。</p>
        ) : (
          <ol className="space-y-3">
            {matches.map((m, idx) => (
              <li
                key={m.chunk_id}
                className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge variant="muted" className="tabular-nums">
                      #{idx + 1}
                    </Badge>
                    <span className="font-semibold text-slate-900">
                      {m.title}
                    </span>
                    <span className="text-slate-500">
                      {locationLabel(m.locator)}
                    </span>
                  </div>
                  <span className="tabular-nums font-mono font-semibold text-[#36506d]">
                    {m.score.toFixed(3)}
                  </span>
                </div>
                <p className="mt-2 whitespace-pre-wrap break-words text-xs leading-5 text-slate-700">
                  {m.content}
                </p>
                {!!m.images?.length && (
                  <ImageGallery
                    images={m.images}
                    title="随命中返回的文档截图"
                    compact
                    className="mt-3 border-t border-slate-200/70 pt-2.5"
                  />
                )}
              </li>
            ))}
          </ol>
        )}
      </StageCard>
    </div>
  );
}

function TargetProbeCard({
  probe,
  minScore,
}: {
  probe: EvalTargetProbe;
  minScore?: number;
}) {
  return (
    <div className="rounded-xl border border-[#486484]/25 bg-[#486484]/[0.04] p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-[#2c435c]">
          <Database className="size-3.5" />
          目标证据块数据库反查探针
        </span>
        <div className="flex items-center gap-1.5 text-xs">
          <Badge
            variant="outline"
            className={
              probe.document_found
                ? "border-emerald-200 bg-emerald-50 text-emerald-700"
                : "border-red-200 bg-red-50 text-red-700"
            }
          >
            {probe.document_found ? "活动文档存在" : "未找到活动文档"}
          </Badge>
          <Badge
            variant="outline"
            className={
              probe.chunk_found
                ? "border-emerald-200 bg-emerald-50 text-emerald-700"
                : "border-red-200 bg-red-50 text-red-700"
            }
          >
            {probe.chunk_found ? "包含全部证据词" : "切块未完整包含证据"}
          </Badge>
        </div>
      </div>

      {probe.chunk_found && (
        <div className="mt-3 space-y-2.5">
          <div className="grid gap-2 sm:grid-cols-3">
            <div className="rounded-lg bg-white p-2.5 ring-1 ring-slate-200/70">
              <p className="text-[11px] text-slate-400">
                原问真实余弦分{minScore !== undefined ? `（阈值 ${minScore}）` : ""}
              </p>
              <p className="tabular-nums mt-0.5 font-mono text-sm font-semibold text-slate-900">
                {probe.original_vector_score !== undefined
                  ? probe.original_vector_score.toFixed(4)
                  : "—"}
              </p>
            </div>
            <div className="rounded-lg bg-white p-2.5 ring-1 ring-slate-200/70">
              <p className="text-[11px] text-slate-400">改写真实余弦分</p>
              <p className="tabular-nums mt-0.5 font-mono text-sm font-semibold text-slate-900">
                {probe.rewritten_vector_score !== undefined
                  ? probe.rewritten_vector_score.toFixed(4)
                  : "—"}
              </p>
            </div>
            <div className="rounded-lg bg-white p-2.5 ring-1 ring-slate-200/70">
              <p className="text-[11px] text-slate-400">词项覆盖率</p>
              <p className="tabular-nums mt-0.5 font-mono text-sm font-semibold text-slate-900">
                {probe.lexical_coverage !== undefined
                  ? `${Math.round(probe.lexical_coverage * 100)}%`
                  : "—"}
              </p>
            </div>
          </div>
          {probe.locator && (
            <p className="text-xs text-slate-600">
              目标块位置：{probe.title} · {locationLabel(probe.locator)}
            </p>
          )}
          {probe.content_excerpt && (
            <p className="rounded-lg bg-white px-3 py-2 text-xs leading-5 text-slate-700 ring-1 ring-slate-200/70">
              {probe.content_excerpt}
            </p>
          )}
        </div>
      )}
    </div>
  );
}

function StageCard({
  step,
  icon: Icon,
  title,
  badge,
  children,
}: {
  step: string;
  icon: React.ComponentType<{ className?: string }>;
  title: string;
  badge: string;
  children: React.ReactNode;
}) {
  return (
    <section className="overflow-hidden rounded-xl border border-slate-200/80 bg-white">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-100 bg-slate-50/70 px-4 py-2.5">
        <div className="flex items-center gap-2">
          <span className="tabular-nums rounded bg-[#486484]/10 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-[#36506d]">
            {step}
          </span>
          <Icon className="size-3.5 text-[#486484]" />
          <h3 className="text-xs font-semibold text-slate-800">{title}</h3>
        </div>
        <Badge variant="muted" className="tabular-nums text-[11px]">
          {badge}
        </Badge>
      </div>
      <div className="p-3.5">{children}</div>
    </section>
  );
}

function CandidateTable({
  candidates,
  scoreLabel,
  emptyText,
  showRerankFlag,
  showThresholdFlag,
}: {
  candidates: EvalStageCandidate[];
  scoreLabel: string;
  emptyText: string;
  showRerankFlag?: boolean;
  showThresholdFlag?: boolean;
}) {
  if (!candidates.length) {
    return <p className="text-xs text-slate-500">{emptyText}</p>;
  }
  return (
    <ul className="space-y-2">
      {candidates.slice(0, 12).map((c) => (
        <li
          key={`${c.chunk_id}-${c.rank}`}
          className={cn(
            "rounded-lg border px-3 py-2 text-xs",
            c.is_target
              ? "border-emerald-300 bg-emerald-50/60"
              : "border-slate-100 bg-slate-50/50",
          )}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <span className="tabular-nums font-mono text-[11px] font-semibold text-slate-500">
                #{c.rank}
              </span>
              <span className="truncate font-medium text-slate-900">
                {c.title}
              </span>
              {c.is_target && (
                <Badge className="bg-emerald-600 text-[10px] text-white">
                  目标证据块
                </Badge>
              )}
              {showRerankFlag && c.sent_to_rerank !== undefined && (
                <Badge variant="outline" className="text-[10px]">
                  {c.sent_to_rerank ? "已送重排" : "被截断"}
                </Badge>
              )}
              {showThresholdFlag && c.passed_threshold !== undefined && (
                <span
                  className={cn(
                    "inline-flex items-center gap-0.5 text-[11px] font-medium",
                    c.passed_threshold ? "text-emerald-700" : "text-red-600",
                  )}
                >
                  {c.passed_threshold ? (
                    <CheckCircle2 className="size-3" />
                  ) : (
                    <XCircle className="size-3" />
                  )}
                  {c.passed_threshold ? "通过" : "淘汰"}
                </span>
              )}
            </div>
            <span className="tabular-nums shrink-0 font-mono text-[11px] text-slate-700">
              {scoreLabel} <strong>{c.score.toFixed(3)}</strong>
            </span>
          </div>
          <p className="mt-1 text-[11px] text-slate-500">
            {locationLabel(c.locator)}
          </p>
          {c.content_excerpt && (
            <p className="mt-1 line-clamp-2 text-[11px] leading-4 text-slate-600">
              {c.content_excerpt}
            </p>
          )}
        </li>
      ))}
      {candidates.length > 12 && (
        <p className="text-center text-[11px] text-slate-400">
          已展示前 12 条（共 {candidates.length} 条候选）
        </p>
      )}
    </ul>
  );
}

export function AttributionInspectorSheet({
  open,
  onClose,
  title,
  bodyProps,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  bodyProps: AttributionInspectorBodyProps | null;
}) {
  return (
    <Sheet
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <SheetContent className="w-full gap-0 sm:max-w-3xl data-[side=right]:sm:max-w-3xl">
        <SheetHeader className="border-b border-slate-100 px-5 py-4 pr-12">
          <SheetTitle>{title}</SheetTitle>
          <SheetDescription>
            展示原问改写、向量召回、词项召回、RRF 融合、模型重排与目标块反查明细。
          </SheetDescription>
        </SheetHeader>
        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          {bodyProps && <AttributionInspectorBody {...bodyProps} />}
        </div>
      </SheetContent>
    </Sheet>
  );
}

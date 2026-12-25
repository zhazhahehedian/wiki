"use client";

import Link from "next/link";
import { useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  ArrowDownRight,
  ArrowUpRight,
  CheckCircle2,
  ChevronRight,
  Clock,
  FileJson,
  FlaskConical,
  Loader2,
  Play,
  Plus,
  Search,
  Settings2,
  Trash2,
  XCircle,
} from "lucide-react";
import { toast } from "sonner";
import {
  knowledge,
  type EvalCaseInput,
  type EvalRunCase,
  type EvalSuiteDetail,
  type EvalTraceRequest,
} from "@/lib/api/knowledge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { confirm } from "@/components/ui/confirm-dialog";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { fieldClass } from "@/components/hub/registry-shared";
import { cn } from "@/lib/utils";
import {
  AttributionInspectorBody,
  AttributionInspectorSheet,
  CauseBadge,
  causeInfo,
} from "./eval-attribution-inspector";
import { JudgeMetrics, JudgeToggle, verdictInfo } from "./eval-judge";
import { ErrorMessage, errorText, useKnowledgeBases } from "./shared";

interface RawImportCase {
  id?: string;
  case_key?: string;
  query?: string;
  title?: string;
  expected_title?: string;
  evidence?: string[];
  expected_evidence?: string[];
  line?: number;
  expected_line?: number;
  heading?: string;
  expected_heading?: string;
  first?: boolean;
  require_first?: boolean;
  no_answer?: boolean;
}

/** Normalizes both testdata/*.json and canonical API case JSON arrays. */
export function parseImportedCases(raw: string): EvalCaseInput[] {
  const parsed: unknown = JSON.parse(raw);
  if (!Array.isArray(parsed) || parsed.length === 0) {
    throw new Error("请提供非空的 JSON 用例数组");
  }
  return parsed.map((item, idx) => {
    const c = item as RawImportCase;
    const query = (c.query ?? "").trim();
    if (!query) {
      throw new Error(`第 ${idx + 1} 条用例缺少 query 字段`);
    }
    const evidence = Array.isArray(c.expected_evidence)
      ? c.expected_evidence
      : Array.isArray(c.evidence)
        ? c.evidence
        : [];
    return {
      case_key: (c.case_key ?? c.id ?? `case-${idx + 1}`).trim(),
      query,
      expected_title: (c.expected_title ?? c.title ?? "").trim(),
      expected_evidence: evidence.map((s) => String(s).trim()).filter(Boolean),
      expected_line: Number(c.expected_line ?? c.line ?? 0) || 0,
      expected_heading: (c.expected_heading ?? c.heading ?? "").trim(),
      require_first: Boolean(c.require_first ?? c.first ?? false),
      no_answer: Boolean(c.no_answer ?? false),
      sort_order: idx + 1,
    };
  });
}

function pct(v: number) {
  return `${(v * 100).toFixed(1)}%`;
}

function caseDiffKey(c: EvalRunCase) {
  return c.case_id || c.case_snapshot.case_key || c.case_snapshot.query;
}

export function KnowledgeEvaluations({ id }: { id: string }) {
  const queryClient = useQueryClient();
  const bases = useKnowledgeBases();
  const base = bases.data?.find((b) => b.id === id);

  const [mode, setMode] = useState<"suites" | "sandbox">("suites");
  const [selectedSuiteID, setSelectedSuiteID] = useState("");
  const [selectedRunID, setSelectedRunID] = useState("");
  const [compareRunID, setCompareRunID] = useState("");
  const [filter, setFilter] = useState<{ kind: "cause" | "verdict"; code: string } | null>(null);
  const [judgeRun, setJudgeRun] = useState(false);
  const [inspectedCase, setInspectedCase] = useState<EvalRunCase | null>(null);

  // Suite create / edit modal state
  const [suiteDialog, setSuiteDialog] = useState<
    null | { mode: "create" } | { mode: "edit"; suite: EvalSuiteDetail }
  >(null);
  const [suiteName, setSuiteName] = useState("");
  const [suiteDesc, setSuiteDesc] = useState("");
  const [casesJSON, setCasesJSON] = useState("");
  const [importError, setImportError] = useState("");
  const jsonFileRef = useRef<HTMLInputElement>(null);

  // Live trace sandbox state
  const [traceQuery, setTraceQuery] = useState("");
  const [traceTitle, setTraceTitle] = useState("");
  const [traceEvidence, setTraceEvidence] = useState("");
  const [traceNoAnswer, setTraceNoAnswer] = useState(false);
  const [traceTopK, setTraceTopK] = useState(5);
  const [judgeTrace, setJudgeTrace] = useState(false);

  const capabilities = useQuery({
    queryKey: ["knowledge", "eval-capabilities"],
    queryFn: ({ signal }) => knowledge.evalCapabilities(signal),
    enabled: !!base?.manage,
    retry: false,
  });
  const canJudge = capabilities.data?.judge === true && !capabilities.isError;

  const suites = useQuery({
    queryKey: ["knowledge", "eval-suites", id],
    queryFn: ({ signal }) => knowledge.evalSuites(id, signal),
    enabled: !!base?.manage,
  });

  const activeSuiteID = selectedSuiteID || suites.data?.[0]?.id || "";

  const suiteDetail = useQuery({
    queryKey: ["knowledge", "eval-suite", activeSuiteID],
    queryFn: ({ signal }) => knowledge.evalSuite(activeSuiteID, signal),
    enabled: !!activeSuiteID,
  });

  const runs = useQuery({
    queryKey: ["knowledge", "eval-runs", activeSuiteID],
    queryFn: ({ signal }) => knowledge.evalRuns(activeSuiteID, signal),
    enabled: !!activeSuiteID,
    refetchInterval: (q) =>
      q.state.data?.some(
        (r) => r.status === "pending" || r.status === "running",
      )
        ? 2500
        : false,
  });

  const activeRunID = selectedRunID || runs.data?.[0]?.id || "";

  const runDetail = useQuery({
    queryKey: ["knowledge", "eval-run", activeRunID],
    queryFn: ({ signal }) => knowledge.evalRun(activeRunID, signal),
    enabled: !!activeRunID,
    refetchInterval: (q) => {
      const st = q.state.data?.run.status;
      return st === "pending" || st === "running" ? 2500 : false;
    },
  });

  const compareDetail = useQuery({
    queryKey: ["knowledge", "eval-run", compareRunID],
    queryFn: ({ signal }) => knowledge.evalRun(compareRunID, signal),
    enabled: !!compareRunID && compareRunID !== activeRunID,
  });

  const invalidateEval = () =>
    Promise.all([
      queryClient.invalidateQueries({
        queryKey: ["knowledge", "eval-suites", id],
      }),
      queryClient.invalidateQueries({
        queryKey: ["knowledge", "eval-suite", activeSuiteID],
      }),
      queryClient.invalidateQueries({
        queryKey: ["knowledge", "eval-runs", activeSuiteID],
      }),
      queryClient.invalidateQueries({
        queryKey: ["knowledge", "eval-run", activeRunID],
      }),
    ]);

  const saveSuite = useMutation({
    mutationFn: async () => {
      const cases = parseImportedCases(casesJSON);
      if (suiteDialog?.mode === "edit") {
        return knowledge.updateEvalSuite(suiteDialog.suite.id, {
          name: suiteName.trim(),
          description: suiteDesc.trim(),
          cases,
        });
      }
      return knowledge.createEvalSuite(id, {
        name: suiteName.trim(),
        description: suiteDesc.trim(),
        cases,
      });
    },
    onSuccess: async (saved) => {
      toast.success(
        suiteDialog?.mode === "edit" ? "评测集已更新" : "评测集已创建",
      );
      setSuiteDialog(null);
      setImportError("");
      setSelectedSuiteID(saved.id);
      setSelectedRunID("");
      setFilter(null);
      setJudgeRun(false);
      await invalidateEval();
    },
    onError: (e) => setImportError(errorText(e)),
  });

  const deleteSuite = useMutation({
    mutationFn: (suiteID: string) => knowledge.deleteEvalSuite(suiteID),
    onSuccess: async () => {
      toast.success("评测集已删除");
      setSelectedSuiteID("");
      setSelectedRunID("");
      setFilter(null);
      setJudgeRun(false);
      await invalidateEval();
    },
    onError: (e) => toast.error(`删除失败：${errorText(e)}`),
  });

  const startRun = useMutation({
    mutationFn: (suiteID: string) => knowledge.startEvalRun(suiteID, 5, canJudge && judgeRun),
    onSuccess: async (run) => {
      toast.success("评测任务已入队，正在执行全链路检索归因");
      setSelectedRunID(run.id);
      setFilter(null);
      await invalidateEval();
    },
    onError: (e) => toast.error(`发起评测失败：${errorText(e)}`),
  });

  const runLiveTrace = useMutation({
    mutationFn: (input: EvalTraceRequest) => knowledge.evalTrace(id, input),
  });
  const traceResult = runLiveTrace.data;

  function openCreateDialog() {
    setSuiteName("");
    setSuiteDesc("");
    setCasesJSON(
      JSON.stringify(
        [
          {
            id: "faq-1",
            query: "报销需要哪些材料？",
            title: "报销制度.md",
            evidence: ["发票", "审批单"],
            line: 0,
            first: false,
            no_answer: false,
          },
        ],
        null,
        2,
      ),
    );
    setImportError("");
    setSuiteDialog({ mode: "create" });
  }

  function openEditDialog(detail: EvalSuiteDetail) {
    setSuiteName(detail.name);
    setSuiteDesc(detail.description);
    setCasesJSON(
      JSON.stringify(
        detail.cases.map((c) => ({
          case_key: c.case_key,
          query: c.query,
          expected_title: c.expected_title,
          expected_evidence: c.expected_evidence,
          expected_line: c.expected_line,
          expected_heading: c.expected_heading,
          require_first: c.require_first,
          no_answer: c.no_answer,
        })),
        null,
        2,
      ),
    );
    setImportError("");
    setSuiteDialog({ mode: "edit", suite: detail });
  }

  async function handleRemoveSuite(suiteID: string, name: string) {
    if (
      await confirm({
        title: `删除评测集“${name}”？`,
        description: "评测集及其历史运行归因记录将被移除。",
        confirmText: "删除",
        destructive: true,
      })
    ) {
      deleteSuite.mutate(suiteID);
    }
  }

  const compareMap = useMemo(() => {
    const m = new Map<string, EvalRunCase>();
    for (const c of compareDetail.data?.cases ?? []) {
      m.set(caseDiffKey(c), c);
    }
    return m;
  }, [compareDetail.data]);

  const currentRun = runDetail.data?.run;
  const runCases = runDetail.data?.cases ?? [];
  const filteredCases = filter
    ? runCases.filter((c) =>
        (filter.kind === "cause" ? c.primary_cause : c.judge?.verdict) === filter.code,
      )
    : runCases;

  const verdictEntries = Object.entries(currentRun?.verdict_breakdown ?? {})
    .filter(([, count]) => count > 0)
    .sort((a, b) => b[1] - a[1]);

  const causeEntries = useMemo(() => {
    const breakdown = currentRun?.cause_breakdown ?? {};
    return Object.entries(breakdown)
      .filter(([, count]) => count > 0)
      .sort((a, b) => {
        if (a[0] === "passed") return 1;
        if (b[0] === "passed") return -1;
        return b[1] - a[1];
      });
  }, [currentRun]);

  const isRunning =
    currentRun?.status === "pending" || currentRun?.status === "running";

  if (base && !base.manage) {
    return (
      <div className="mx-auto max-w-4xl space-y-4">
        <div className="rounded-2xl border border-slate-200 bg-white p-8 text-center">
          <Activity className="mx-auto size-8 text-slate-300" />
          <h1 className="mt-3 text-lg font-semibold text-slate-900">
            仅知识库管理者可使用评测归因台
          </h1>
          <p className="mt-1.5 text-sm text-slate-500">
            请联系该知识库的 Owner 或平台管理员执行检索质量评测与全链路归因诊断。
          </p>
          <Link
            href={`/hub/knowledge/${id}`}
            className="mt-5 inline-flex items-center gap-1.5 rounded-lg bg-[#486484] px-4 py-2 text-sm font-medium text-white"
          >
            返回文档列表
          </Link>
        </div>
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-6xl space-y-6">
      <nav
        aria-label="面包屑"
        className="flex items-center gap-1 text-sm text-slate-500"
      >
        <Link
          href="/hub/knowledge"
          className="rounded px-1.5 py-0.5 hover:bg-slate-200/60 hover:text-slate-900"
        >
          知识库
        </Link>
        <ChevronRight className="size-3.5" />
        <Link
          href={`/hub/knowledge/${id}`}
          className="truncate rounded px-1.5 py-0.5 hover:bg-slate-200/60 hover:text-slate-900"
        >
          {base?.name ?? "文档"}
        </Link>
        <ChevronRight className="size-3.5" />
        <span className="px-1 font-medium text-slate-900">评测归因</span>
      </nav>

      <header className="hub-dot-surface rounded-2xl border border-slate-200/80 bg-white px-6 py-5 shadow-2xs">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="text-2xl font-semibold tracking-tight text-slate-900">
                检索评测与全链路归因
              </h1>
              {base?.model && (
                <Badge variant="muted" className="font-mono text-[11px]">
                  {base.model} · {base.dim}d
                </Badge>
              )}
            </div>
            <p className="mt-1.5 text-sm text-slate-500">
              管理业务 FAQ 评测集，逐阶段追踪改写、向量、词项、RRF 与模型重排，精准定位每道失败题的根因。
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div
              role="tablist"
              aria-label="评测模式"
              className="inline-flex rounded-xl bg-slate-100 p-1"
            >
              <button
                type="button"
                role="tab"
                aria-selected={mode === "suites"}
                onClick={() => setMode("suites")}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition",
                  mode === "suites"
                    ? "bg-white text-slate-900 shadow-2xs"
                    : "text-slate-500 hover:text-slate-800",
                )}
              >
                <Activity className="size-3.5" />
                评测集回归
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={mode === "sandbox"}
                onClick={() => setMode("sandbox")}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition",
                  mode === "sandbox"
                    ? "bg-white text-slate-900 shadow-2xs"
                    : "text-slate-500 hover:text-slate-800",
                )}
              >
                <FlaskConical className="size-3.5" />
                单题实时追踪
              </button>
            </div>
            {mode === "suites" && (
              <Button size="lg" className="px-3.5" onClick={openCreateDialog}>
                <Plus />
                新建 / 导入评测集
              </Button>
            )}
          </div>
        </div>
      </header>

      <ErrorMessage error={suites.error || runs.error || runDetail.error} />

      {mode === "sandbox" ? (
        <section className="space-y-5">
          <form
            className="space-y-4 rounded-2xl border border-slate-200/90 bg-white p-5 shadow-2xs sm:p-6"
            onSubmit={(e) => {
              e.preventDefault();
              runLiveTrace.mutate({
                query: traceQuery.trim(),
                top_k: traceTopK,
                expected_title: traceTitle.trim() || undefined,
                expected_evidence: traceEvidence
                  .split(/[,，\n]/)
                  .map((s) => s.trim())
                  .filter(Boolean),
                no_answer: traceNoAnswer,
                judge: (canJudge && judgeTrace) || undefined,
              });
            }}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-slate-900">
                单题实时归因沙盒（不落库）
              </h2>
              <span className="text-xs text-slate-400">
                输入问题与可选期望条件，即时透视召回漏斗与目标块真实相似度
              </span>
            </div>
            <label className="block text-sm font-medium text-slate-700">
              测试问题
              <textarea
                required
                rows={2}
                maxLength={4000}
                className={fieldClass}
                value={traceQuery}
                onChange={(e) => setTraceQuery(e.target.value)}
                placeholder="例如：物料超期怎么解除隔离？"
              />
            </label>
            <div className="grid gap-4 md:grid-cols-3">
              <label className="block text-xs font-medium text-slate-700">
                期望文档标题（可选，用于探针反查）
                <input
                  className={fieldClass}
                  value={traceTitle}
                  onChange={(e) => setTraceTitle(e.target.value)}
                  placeholder="例如：WMS-FAQ.docx"
                />
              </label>
              <label className="block text-xs font-medium text-slate-700">
                期望证据关键词（可选，逗号分隔）
                <input
                  className={fieldClass}
                  value={traceEvidence}
                  onChange={(e) => setTraceEvidence(e.target.value)}
                  placeholder="例如：解除隔离, QA审批"
                />
              </label>
              <div className="flex items-end gap-4">
                <label className="block w-24 text-xs font-medium text-slate-700">
                  Top-K
                  <input
                    type="number"
                    min={1}
                    max={20}
                    className={fieldClass}
                    value={traceTopK}
                    onChange={(e) =>
                      setTraceTopK(Math.max(1, Math.min(20, Number(e.target.value) || 5)))
                    }
                  />
                </label>
                <label className="mb-2 flex cursor-pointer items-center gap-2 text-xs text-slate-700">
                  <input
                    type="checkbox"
                    checked={traceNoAnswer}
                    onChange={(e) => setTraceNoAnswer(e.target.checked)}
                    className="size-4 rounded border-slate-300 accent-[#486484]"
                  />
                  按无答案负例校验
                </label>
              </div>
            </div>
            <ErrorMessage error={runLiveTrace.error} />
            <div className="flex flex-wrap justify-end gap-3">
              {canJudge && (
                <JudgeToggle checked={judgeTrace} onChange={setJudgeTrace} disabled={runLiveTrace.isPending} />
              )}
              <Button
                type="submit"
                size="lg"
                disabled={runLiveTrace.isPending || !traceQuery.trim()}
              >
                {runLiveTrace.isPending ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Search />
                )}
                {runLiveTrace.isPending ? "追踪中…" : "运行全链路追踪"}
              </Button>
            </div>
          </form>

          {traceResult && runLiveTrace.variables && (
            <div className="rounded-2xl border border-slate-200/90 bg-white p-5 shadow-2xs">
              <AttributionInspectorBody
                query={runLiveTrace.variables.query}
                judge={traceResult.judge}
                passed={traceResult.passed}
                primaryCause={traceResult.primary_cause}
                contributingFactors={traceResult.contributing_factors}
                summary={traceResult.summary}
                retrievalInfo={traceResult.retrieval_info}
                stageTrace={traceResult.stage_trace}
                matches={traceResult.matches}
                expectedTitle={runLiveTrace.variables.expected_title}
                expectedEvidence={runLiveTrace.variables.expected_evidence}
                noAnswer={runLiveTrace.variables.no_answer}
              />
            </div>
          )}
        </section>
      ) : (
        <div className="space-y-5">
          {suites.isPending && (
            <div className="grid gap-4 sm:grid-cols-3">
              <Skeleton className="h-24 rounded-2xl" />
              <Skeleton className="h-24 rounded-2xl" />
              <Skeleton className="h-24 rounded-2xl" />
            </div>
          )}

          {suites.data?.length === 0 && (
            <div className="flex flex-col items-center rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-14 text-center">
              <span className="flex size-12 items-center justify-center rounded-2xl bg-[#486484]/10 text-[#486484]">
                <FileJson className="size-6" />
              </span>
              <h2 className="mt-4 font-semibold text-slate-900">
                还没有评测集
              </h2>
              <p className="mt-1.5 max-w-md text-sm text-slate-500">
                导入真实业务问题与标准证据（兼容仓库 `evaluation.json` / `faq-evaluation.json` 格式），即可一键追踪检索召回率与失败根因。
              </p>
              <Button size="lg" className="mt-5" onClick={openCreateDialog}>
                <Plus />
                创建第一个评测集
              </Button>
            </div>
          )}

          {!!suites.data?.length && (
            <>
              {/* Suite switcher + actions */}
              <section className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200/90 bg-white px-5 py-4 shadow-2xs">
                <div className="flex flex-wrap items-center gap-2">
                  {suites.data.map((s) => {
                    const active = s.id === activeSuiteID;
                    return (
                      <button
                        key={s.id}
                        type="button"
                        onClick={() => {
                          setSelectedSuiteID(s.id);
                          setSelectedRunID("");
                          setCompareRunID("");
                          setFilter(null);
                          setJudgeRun(false);
                        }}
                        className={cn(
                          "inline-flex items-center gap-2 rounded-xl border px-3.5 py-2 text-xs font-medium transition",
                          active
                            ? "border-[#486484] bg-[#486484]/10 text-[#2c435c]"
                            : "border-slate-200 bg-white text-slate-600 hover:bg-slate-50",
                        )}
                      >
                        <span>{s.name}</span>
                        <span className="tabular-nums rounded-full bg-white/80 px-1.5 py-0.5 text-[10px] text-slate-500">
                          {s.case_count} 题
                        </span>
                      </button>
                    );
                  })}
                </div>

                {suiteDetail.data && (
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => openEditDialog(suiteDetail.data)}
                    >
                      <Settings2 />
                      编辑用例
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() =>
                        void handleRemoveSuite(
                          suiteDetail.data.id,
                          suiteDetail.data.name,
                        )
                      }
                    >
                      <Trash2 />
                      删除
                    </Button>
                    <div className="flex flex-wrap items-center gap-2">
                      {canJudge && (
                        <JudgeToggle
                          checked={judgeRun}
                          onChange={setJudgeRun}
                          disabled={startRun.isPending || isRunning}
                        />
                      )}
                      <Button
                        size="sm"
                        disabled={startRun.isPending || isRunning}
                        onClick={() => startRun.mutate(suiteDetail.data.id)}
                      >
                        {startRun.isPending || isRunning ? (
                          <Loader2 className="animate-spin" />
                        ) : (
                          <Play />
                        )}
                        {isRunning ? "评测执行中…" : "发起评测"}
                      </Button>
                    </div>
                  </div>
                )}
              </section>

              {/* Run selector + Compare selector */}
              {!!runs.data?.length && (
                <section className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200/80 bg-white px-4 py-3 text-xs">
                  <div className="flex flex-wrap items-center gap-3">
                    <span className="font-medium text-slate-600">当前批次</span>
                    <div className="w-60">
                      <Select
                        aria-label="选择评测运行批次"
                        value={activeRunID}
                        onValueChange={(v) => {
                          setSelectedRunID(v);
                          setFilter(null);
                        }}
                        options={runs.data.map((r, i) => ({
                          value: r.id,
                          label: `#${runs.data.length - i} · ${r.status === "completed" ? `${r.passed_cases}/${r.total_cases} 通过` : r.status} · ${new Date(r.created_at).toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" })}`,
                        }))}
                      />
                    </div>
                    {runs.data.length > 1 && (
                      <>
                        <span className="font-medium text-slate-500">
                          对比基线
                        </span>
                        <div className="w-56">
                          <Select
                            aria-label="选择对比历史批次"
                            value={compareRunID}
                            onValueChange={setCompareRunID}
                            options={[
                              { value: "", label: "不对比" },
                              ...runs.data
                                .filter((r) => r.id !== activeRunID)
                                .map((r) => ({
                                  value: r.id,
                                  label: `${r.passed_cases}/${r.total_cases} · ${new Date(r.created_at).toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" })}`,
                                })),
                            ]}
                          />
                        </div>
                      </>
                    )}
                  </div>
                  {currentRun && (
                    <span className="tabular-nums font-mono text-[11px] text-slate-400">
                      top_k={currentRun.top_k} · min_score={currentRun.min_score}
                      {currentRun.optimizer_model
                        ? ` · optimizer=${currentRun.optimizer_model}`
                        : " · 无优化模型"}
                    </span>
                  )}
                </section>
              )}

              {/* Run status banner */}
              {currentRun && isRunning && (
                <div
                  role="status"
                  className="flex items-center gap-3 rounded-2xl border border-[#486484]/25 bg-[#486484]/[0.06] px-5 py-4 text-sm text-[#2c435c]"
                >
                  <Loader2 className="size-4 animate-spin" />
                  正在异步执行评测归因（River 队列），页面会自动刷新进度…
                </div>
              )}

              {currentRun?.status === "failed" && (
                <div
                  role="alert"
                  className="rounded-2xl border border-red-200 bg-red-50 px-5 py-4 text-sm text-red-700"
                >
                  {currentRun.error_code === "judge_logprobs_unsupported"
                    ? "裁判模型未返回 logprobs。请使用支持返回候选分数概率的模型并重新发起评测。"
                    : currentRun.error_code === "judge_preflight_failed"
                      ? "裁判预检失败。请检查模型配置及服务状态后重新发起评测。"
                      : `评测执行失败：${currentRun.error_code || "内部错误"}，请检查模型配置或稍后重新发起。`}
                </div>
              )}

              {/* KPI Grid */}
              {currentRun?.status === "completed" && (
                <>
                  <section className="grid gap-4 min-[360px]:grid-cols-2 lg:grid-cols-4">
                    <KpiCard
                      label="用例通过率"
                      value={`${currentRun.passed_cases} / ${currentRun.total_cases}`}
                      sub={
                        currentRun.total_cases > 0
                          ? pct(currentRun.passed_cases / currentRun.total_cases)
                          : "—"
                      }
                      good={
                        currentRun.total_cases > 0 &&
                        currentRun.passed_cases === currentRun.total_cases
                      }
                    />
                    <KpiCard
                      label={`Recall@${currentRun.top_k}`}
                      value={pct(currentRun.recall_at_k)}
                      sub="门槛 ≥ 90.0%"
                      good={currentRun.recall_at_k >= 0.9}
                    />
                    <KpiCard
                      label="引用定位准确率"
                      value={pct(currentRun.citation_accuracy)}
                      sub="门槛 = 100.0%"
                      good={currentRun.citation_accuracy >= 1}
                    />
                    <KpiCard
                      label="无答案误召回率"
                      value={pct(currentRun.no_answer_fp_rate)}
                      sub="门槛 = 0.0%"
                      good={currentRun.no_answer_fp_rate === 0}
                    />
                  </section>

                  {currentRun.judge_enabled && <JudgeMetrics run={currentRun} />}

                  <div className={cn("grid gap-4", verdictEntries.length && "lg:grid-cols-2")}>
                    {causeEntries.length > 0 && (
                      <Breakdown
                        title="归因分布"
                        entries={causeEntries}
                        info={causeInfo}
                        total={runCases.length}
                        selected={filter?.kind === "cause" ? filter.code : ""}
                        select={(code) => setFilter(code ? { kind: "cause", code } : null)}
                      />
                    )}
                    {verdictEntries.length > 0 && (
                      <Breakdown
                        title="G-Eval 结论分布"
                        entries={verdictEntries}
                        info={verdictInfo}
                        total={runCases.length}
                        selected={filter?.kind === "verdict" ? filter.code : ""}
                        select={(code) => setFilter(code ? { kind: "verdict", code } : null)}
                      />
                    )}
                  </div>

                  {/* Per-case attribution table */}
                  <section className="overflow-hidden rounded-2xl border border-slate-200/90 bg-white shadow-2xs">
                    <div className="hidden grid-cols-[4rem_minmax(0,1.4fr)_10rem_minmax(0,1.3fr)_6.5rem] gap-4 border-b border-slate-100 bg-slate-50/80 px-5 py-3 text-xs font-medium text-slate-500 md:grid">
                      <span>用例</span>
                      <span>问题</span>
                      <span>主归因</span>
                      <span>诊断摘要</span>
                      <span className="text-right">明细</span>
                    </div>
                    <ul className="divide-y divide-slate-100">
                      {filteredCases.map((c) => {
                        const prev = compareRunID
                          ? compareMap.get(caseDiffKey(c))
                          : undefined;
                        const diff =
                          prev && prev.passed !== c.passed
                            ? c.passed
                              ? "fixed"
                              : "regressed"
                            : null;
                        return (
                          <li
                            key={c.id}
                            className="grid gap-3 px-5 py-4 transition hover:bg-slate-50/70 md:grid-cols-[4rem_minmax(0,1.4fr)_10rem_minmax(0,1.3fr)_6.5rem] md:items-center md:gap-4"
                          >
                            <div className="flex items-center gap-1.5">
                              {c.passed ? (
                                <CheckCircle2 className="size-4 shrink-0 text-emerald-600" />
                              ) : (
                                <XCircle className="size-4 shrink-0 text-red-500" />
                              )}
                              <span className="tabular-nums truncate font-mono text-xs text-slate-500">
                                {c.case_snapshot.case_key || `#${c.seq}`}
                              </span>
                            </div>
                            <div className="min-w-0">
                              <p className="text-sm font-medium text-slate-900">
                                {c.case_snapshot.query}
                              </p>
                              <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-slate-400">
                                {c.case_snapshot.no_answer ? (
                                  <span>无答案负例</span>
                                ) : (
                                  c.case_snapshot.expected_title && (
                                    <span>
                                      期望：{c.case_snapshot.expected_title}
                                    </span>
                                  )
                                )}
                                <span className="tabular-nums inline-flex items-center gap-0.5">
                                  <Clock className="size-3" />
                                  {c.duration_ms}ms
                                </span>
                                {diff === "fixed" && (
                                  <span className="inline-flex items-center gap-0.5 rounded bg-emerald-50 px-1.5 py-0.5 font-medium text-emerald-700">
                                    <ArrowUpRight className="size-3" />
                                    新修复
                                  </span>
                                )}
                                {diff === "regressed" && (
                                  <span className="inline-flex items-center gap-0.5 rounded bg-red-50 px-1.5 py-0.5 font-medium text-red-700">
                                    <ArrowDownRight className="size-3" />
                                    新退化
                                  </span>
                                )}
                              </div>
                            </div>
                            <div>
                              <CauseBadge code={c.primary_cause} />
                              {c.judge && (
                                <p className="mt-1.5 text-xs text-slate-600">
                                  G-Eval · {verdictInfo(c.judge.verdict).label}
                                </p>
                              )}
                            </div>
                            <p className="line-clamp-2 text-xs leading-5 text-slate-600">
                              {c.summary || "—"}
                            </p>
                            <div className="flex md:justify-end">
                              <Button
                                variant="outline"
                                size="sm"
                                onClick={() => setInspectedCase(c)}
                              >
                                全链路归因
                              </Button>
                            </div>
                          </li>
                        );
                      })}
                    </ul>
                  </section>
                </>
              )}

              {!runs.isPending && runs.data?.length === 0 && (
                <div className="rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-12 text-center">
                  <p className="font-medium text-slate-900">
                    该评测集尚未运行过评测
                  </p>
                  <p className="mt-1 text-sm text-slate-500">
                    点击右上角「发起评测」运行全链路检索并生成归因报告。
                  </p>
                </div>
              )}
            </>
          )}
        </div>
      )}

      {/* Create / Edit Suite Dialog */}
      <Dialog
        open={suiteDialog !== null}
        onOpenChange={(open) => {
          if (!open) setSuiteDialog(null);
        }}
      >
        <DialogContent className="max-h-[90vh] overflow-y-auto p-5 sm:max-w-2xl">
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              saveSuite.mutate();
            }}
          >
            <DialogHeader>
              <DialogTitle>
                {suiteDialog?.mode === "edit" ? "编辑评测集" : "新建 / 导入评测集"}
              </DialogTitle>
              <DialogDescription>
                支持粘贴或上传 `.json` 用例数组，自动兼容仓库 `evaluation.json` / `faq-evaluation.json` 字段格式。
              </DialogDescription>
            </DialogHeader>
            <div className="grid gap-4 sm:grid-cols-2">
              <label className="block text-sm font-medium">
                评测集名称
                <input
                  required
                  maxLength={120}
                  className={fieldClass}
                  value={suiteName}
                  onChange={(e) => setSuiteName(e.target.value)}
                  placeholder="例如：WMS FAQ 核心回归集"
                />
              </label>
              <label className="block text-sm font-medium">
                说明（可选）
                <input
                  maxLength={400}
                  className={fieldClass}
                  value={suiteDesc}
                  onChange={(e) => setSuiteDesc(e.target.value)}
                  placeholder="覆盖高频问答与无答案拒答"
                />
              </label>
            </div>
            <div>
              <div className="mb-1.5 flex items-center justify-between">
                <label
                  htmlFor="eval-cases-json"
                  className="text-sm font-medium"
                >
                  用例 JSON（最多 200 题）
                </label>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => jsonFileRef.current?.click()}
                >
                  <FileJson />
                  从 JSON 文件导入
                </Button>
                <input
                  ref={jsonFileRef}
                  type="file"
                  accept=".json,application/json"
                  className="sr-only"
                  onChange={(e) => {
                    const f = e.target.files?.[0];
                    e.target.value = "";
                    if (!f) return;
                    void f.text().then((text) => {
                      setCasesJSON(text);
                      if (!suiteName) {
                        setSuiteName(f.name.replace(/\.json$/i, ""));
                      }
                      setImportError("");
                    });
                  }}
                />
              </div>
              <textarea
                id="eval-cases-json"
                required
                rows={12}
                className={cn(fieldClass, "font-mono text-xs leading-5")}
                value={casesJSON}
                onChange={(e) => {
                  setCasesJSON(e.target.value);
                  setImportError("");
                }}
              />
            </div>
            {importError && (
              <p
                role="alert"
                className="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700"
              >
                {importError}
              </p>
            )}
            <DialogFooter className="-mx-5 -mb-5">
              <Button
                type="button"
                variant="outline"
                size="lg"
                onClick={() => setSuiteDialog(null)}
              >
                取消
              </Button>
              <Button
                type="submit"
                size="lg"
                disabled={saveSuite.isPending || !suiteName.trim()}
              >
                {saveSuite.isPending ? "保存中…" : "保存评测集"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Case Attribution Inspector Drawer */}
      <AttributionInspectorSheet
        open={inspectedCase !== null}
        onClose={() => setInspectedCase(null)}
        title={
          inspectedCase
            ? `全链路归因 · ${inspectedCase.case_snapshot.case_key || `#${inspectedCase.seq}`}`
            : "全链路归因"
        }
        bodyProps={
          inspectedCase
            ? {
                query: inspectedCase.case_snapshot.query,
                judge: inspectedCase.judge,
                passed: inspectedCase.passed,
                primaryCause: inspectedCase.primary_cause,
                contributingFactors: inspectedCase.contributing_factors,
                summary: inspectedCase.summary,
                retrievalInfo: inspectedCase.retrieval_info,
                stageTrace: inspectedCase.stage_trace,
                matches: inspectedCase.matches,
                minScore: currentRun?.min_score,
                expectedTitle: inspectedCase.case_snapshot.expected_title,
                expectedEvidence: inspectedCase.case_snapshot.expected_evidence,
                noAnswer: inspectedCase.case_snapshot.no_answer,
              }
            : null
        }
      />
    </div>
  );
}

function Breakdown({
  title,
  entries,
  info,
  total,
  selected,
  select,
}: {
  title: string;
  entries: [string, number][];
  info: (code: string) => { label: string; bar: string };
  total: number;
  selected: string;
  select: (code: string) => void;
}) {
  return (
    <section className="space-y-3 rounded-2xl border border-slate-200/90 bg-white p-5 shadow-2xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold text-slate-900">{title}（点击筛选用例）</h2>
        {selected && (
          <button
            type="button"
            onClick={() => select("")}
            className="text-xs font-medium text-[#486484] hover:underline"
          >
            清除筛选（共 {total} 题）
          </button>
        )}
      </div>
      <div className="flex h-2.5 w-full overflow-hidden rounded-full bg-slate-100">
        {entries.map(([code, count]) => (
          <div
            key={code}
            title={`${info(code).label}: ${count}`}
            className={cn("h-full transition-all", info(code).bar)}
            style={{ width: total > 0 ? pct(count / total) : 0 }}
          />
        ))}
      </div>
      <div className="flex flex-wrap gap-2">
        {entries.map(([code, count]) => {
          const meta = info(code);
          const active = selected === code;
          return (
            <button
              key={code}
              type="button"
              aria-pressed={active}
              onClick={() => select(active ? "" : code)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition",
                active
                  ? "border-[#486484] bg-[#486484] text-white"
                  : "border-slate-200 bg-slate-50/80 text-slate-700 hover:bg-slate-100",
              )}
            >
              <span className={cn("size-2 rounded-full", active ? "bg-white" : meta.bar)} />
              <span>{meta.label}</span>
              <span className="tabular-nums opacity-80">{count}</span>
            </button>
          );
        })}
      </div>
    </section>
  );
}

function KpiCard({
  label,
  value,
  sub,
  good,
}: {
  label: string;
  value: string;
  sub: string;
  good: boolean;
}) {
  return (
    <div className="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-slate-500">{label}</span>
        <span
          className={cn(
            "size-2 rounded-full",
            good ? "bg-emerald-500" : "bg-amber-500",
          )}
        />
      </div>
      <p className="tabular-nums mt-2 text-2xl font-semibold tracking-tight text-slate-900">
        {value}
      </p>
      <p
        className={cn(
          "mt-1 text-xs font-medium",
          good ? "text-emerald-700" : "text-amber-700",
        )}
      >
        {sub}
      </p>
    </div>
  );
}

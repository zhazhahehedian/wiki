import { Badge } from "@/components/ui/badge";
import {
  locationLabel,
  type EvalJudge,
  type EvalRunSummary,
  type JudgeVerdict,
  type Match,
} from "@/lib/api/knowledge";

const verdicts = {
  agree: {
    label: "与规则一致",
    bar: "bg-emerald-500",
    hint: "裁判对片段充分性的判断与规则结论一致。",
  },
  semantic_insufficient: {
    label: "证据不充分",
    bar: "bg-amber-500",
    hint: "规则已通过，但命中片段仍不足以回答问题。请检查切块是否割裂了关键条件，或补充缺失的文档。",
  },
  label_suspect: {
    label: "疑似标注问题",
    bar: "bg-indigo-500",
    hint: "规则未通过，但裁判认为已有足够证据。请核对用例标注，检查同义表述、其他有效片段及无答案设定。",
  },
  judge_only: {
    label: "仅裁判评分",
    bar: "bg-sky-500",
    hint: "未设置期望条件，仅展示裁判评分。",
  },
  skipped: {
    label: "已跳过",
    bar: "bg-slate-400",
    hint: "没有可评分的命中片段，本题跳过裁判。",
  },
  error: {
    label: "评分出错",
    bar: "bg-red-500",
    hint: "部分评分缺失或无效，本题不计入充分率与一致率。规则归因及检索指标仍有效。",
  },
} satisfies Record<JudgeVerdict, { label: string; bar: string; hint: string }>;

export function verdictInfo(code: string) {
  return (
    verdicts[code as JudgeVerdict] ?? {
      label: code,
      bar: "bg-slate-400",
      hint: "",
    }
  );
}

export function JudgeToggle({
  checked,
  onChange,
  disabled,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled: boolean;
}) {
  return (
    <div className="flex flex-col justify-center gap-1 px-1">
      <label className="flex cursor-pointer items-center gap-2 text-xs font-medium text-slate-700">
        <input
          type="checkbox"
          className="size-4 rounded accent-[#486484]"
          checked={checked}
          disabled={disabled}
          onChange={(event) => onChange(event.target.checked)}
        />
        启用 G-Eval 裁判
      </label>
      {checked && (
        <span className="text-[11px] text-slate-500">
          裁判模型将读取问题和最多 5 条命中片段
        </span>
      )}
    </div>
  );
}

function percent(value?: number | null) {
  return value == null ? "—" : `${(value * 100).toFixed(1)}%`;
}

export function JudgeMetrics({ run }: { run: EvalRunSummary }) {
  const metrics = [
    ["平均相关度", run.avg_context_relevance, "片段得分归一化后取平均"],
    ["片段精确率", run.context_precision, "相关度 ≥ 3.5 的片段占比"],
    ["充分率", run.sufficiency_rate, "充分性 ≥ 3.5 的题目占比"],
    ["裁判一致率", run.judge_agreement_rate, "与规则结论一致的题目占比"],
  ] as const;
  return (
    <section className="space-y-4 rounded-2xl border border-slate-200/90 bg-white p-5 shadow-2xs">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-sm font-semibold text-slate-900">
          G-Eval 参考指标
        </h2>
        <span className="mr-auto break-all font-mono text-xs text-slate-500">
          {run.judge_model} · {run.judge_prompt_version}
        </span>
        {!!run.judge_error_count && (
          <Badge variant="warning">{run.judge_error_count} 题评分出错</Badge>
        )}
      </div>
      <dl className="grid grid-cols-2 gap-4 lg:grid-cols-4">
        {metrics.map(([label, value, hint]) => (
          <div key={label} className="space-y-1">
            <dt className="text-xs font-medium text-slate-600">{label}</dt>
            <dd className="text-xl font-semibold tabular-nums text-[#2c435c]">
              {percent(value)}
            </dd>
            <dd className="text-xs text-slate-500">{hint}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

export function JudgePanel({
  judge,
  matches,
}: {
  judge: EvalJudge;
  matches: Match[];
}) {
  const verdict = verdictInfo(judge.verdict);
  const sufficiency = judge.sufficiency;
  return (
    <section className="space-y-3 rounded-xl border border-slate-200 bg-white p-4 text-xs text-slate-700">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-sm font-semibold text-slate-900">G-Eval</h3>
        <Badge variant="outline">
          <span className={`size-2 rounded-full ${verdict.bar}`} />
          {verdict.label}
        </Badge>
        <span className="break-all font-mono text-[11px] text-slate-500">
          {judge.model} · {judge.prompt_version} · {judge.duration_ms}ms
        </span>
      </div>
      <p className="leading-5">{verdict.hint}</p>
      {judge.status !== "skipped" && (
        <div className="grid gap-4 border-t border-slate-100 pt-3 sm:grid-cols-2">
          <div>
            <h4 className="mb-2 font-medium text-slate-900">
              上下文充分性
              <span className="ml-2 font-semibold tabular-nums">
                {sufficiency?.status === "ok" && sufficiency.score != null
                  ? `${sufficiency.score.toFixed(2)} / 5`
                  : "评分无效"}
              </span>
            </h4>
            {sufficiency?.status === "ok" && sufficiency.distribution && (
              <ol
                aria-label="充分性分数概率分布"
                className="space-y-1.5 tabular-nums"
              >
                {[1, 2, 3, 4, 5].map((score) => {
                  const probability = sufficiency.distribution?.[score] ?? 0;
                  return (
                    <li key={score} className="flex items-center gap-2">
                      <span>{score} 分</span>
                      <span className="h-2 flex-1 overflow-hidden rounded-full bg-slate-100">
                        <span
                          className="block h-full rounded-full bg-[#486484]"
                          style={{ width: percent(probability) }}
                        />
                      </span>
                      <span className="w-12 text-right">
                        {percent(probability)}
                      </span>
                    </li>
                  );
                })}
              </ol>
            )}
          </div>
          <div className="min-w-0">
            <h4 className="mb-2 font-medium text-slate-900">
              片段相关度（最多前 5 条）
            </h4>
            <ol className="space-y-1.5">
              {judge.relevance?.map((item) => {
                const match = matches.find((m) => m.chunk_id === item.chunk_id);
                return (
                  <li
                    key={item.rank}
                    className="flex items-baseline gap-2 tabular-nums"
                  >
                    <span className="text-slate-500">#{item.rank}</span>
                    <span className="flex-1 break-all">
                      {match
                        ? `${match.title} ${locationLabel(match.locator)}`
                        : item.chunk_id}
                    </span>
                    <span className="shrink-0 font-medium">
                      {item.status === "ok" && item.score != null
                        ? `${item.score.toFixed(2)} / 5`
                        : "评分无效"}
                    </span>
                  </li>
                );
              })}
            </ol>
          </div>
        </div>
      )}
    </section>
  );
}

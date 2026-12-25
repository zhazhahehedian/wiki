import { apiFetch } from "./client";

export interface KnowledgeBase {
  id: string;
  name: string;
  description: string;
  visibility: string;
  department: string;
  department_id?: string;
  members: string[];
  manage: boolean;
  model: string;
  dim: number;
}
export interface KnowledgeDocument {
  id: string;
  title: string;
  status: string;
  error: string;
  active_version_id: string;
  pending_version_id: string;
}
export interface Locator {
  page?: number;
  paragraph?: number;
  paragraph_end?: number;
  line?: number;
  line_end?: number;
  heading?: string;
  part?: number;
}
export interface MatchImage {
  id: string;
  index: number;
  mime_type: string;
  width: number;
  height: number;
  alt?: string;
  heading?: string;
  paragraph?: number;
  url: string;
}
export interface Block {
  content: string;
  locator: Locator;
}
export interface Version {
  id: string;
  title: string;
  status: string;
  error: string;
  model: string;
  dim: number;
  checksum: string;
  images?: MatchImage[];
  preview: {
    blocks: Block[];
    diagnostics: {
      code: string;
      message: string;
      page?: number;
      blocking: boolean;
    }[];
  };
}
export interface Match extends Block {
  knowledge_base_id: string;
  document_id: string;
  document_version_id: string;
  chunk_id: string;
  title: string;
  score: number;
  images?: MatchImage[];
}
export interface RetrievalInfo {
  strategy: string;
  rewrite: string;
  rerank: string;
  warnings: string[];
}
export interface Application {
  id: string;
  name: string;
  enabled: boolean;
  knowledge_base_ids: string[];
  owner_name?: string;
  credential_prefix: string;
  expires_at?: string;
  last_used_at?: string;
}

export interface EvalCaseInput {
  id?: string;
  case_key?: string;
  query: string;
  expected_title?: string;
  expected_evidence?: string[];
  expected_line?: number;
  expected_heading?: string;
  require_first?: boolean;
  no_answer?: boolean;
  sort_order?: number;
}

export interface EvalCase extends EvalCaseInput {
  id: string;
  case_key: string;
  expected_title: string;
  expected_evidence: string[];
  expected_line: number;
  expected_heading: string;
  require_first: boolean;
  no_answer: boolean;
  sort_order: number;
}

export type JudgeVerdict =
  | "agree"
  | "semantic_insufficient"
  | "label_suspect"
  | "judge_only"
  | "skipped"
  | "error";

export interface JudgeScore {
  status: "ok" | "invalid" | "error";
  score?: number;
  normalized?: number;
  coverage?: number;
  distribution?: Record<string, number>;
}

export interface EvalJudge {
  status: "ok" | "skipped" | "error";
  verdict: JudgeVerdict;
  model: string;
  prompt_version: string;
  duration_ms: number;
  sufficiency?: JudgeScore;
  relevance?: (JudgeScore & { chunk_id: string; rank: number })[];
}

export interface EvalRunSummary {
  id: string;
  suite_id: string;
  kb_id: string;
  status: "pending" | "running" | "completed" | "failed";
  top_k: number;
  min_score: number;
  embed_model: string;
  optimizer_model: string;
  total_cases: number;
  passed_cases: number;
  recall_at_k: number;
  citation_accuracy: number;
  no_answer_fp_rate: number;
  cause_breakdown: Record<string, number>;
  judge_enabled?: boolean;
  judge_model?: string;
  judge_prompt_version?: string;
  avg_context_relevance?: number | null;
  context_precision?: number | null;
  sufficiency_rate?: number | null;
  judge_agreement_rate?: number | null;
  judge_error_count?: number | null;
  verdict_breakdown?: Partial<Record<JudgeVerdict, number>> | null;
  error_code: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
}

export interface EvalSuiteSummary {
  id: string;
  kb_id: string;
  name: string;
  description: string;
  case_count: number;
  updated_at: string;
  latest_run?: EvalRunSummary;
}

export interface EvalSuiteDetail extends EvalSuiteSummary {
  cases: EvalCase[];
}

export interface EvalStageCandidate {
  chunk_id: string;
  document_id?: string;
  version_id?: string;
  title: string;
  heading?: string;
  locator: Locator;
  content_excerpt?: string;
  score: number;
  rank: number;
  passed_threshold?: boolean;
  matched_terms?: string[];
  rrf_score?: number;
  content_coverage?: number;
  heading_coverage?: number;
  sent_to_rerank?: boolean;
  is_target?: boolean;
}

export interface EvalTargetProbe {
  document_found: boolean;
  chunk_found: boolean;
  chunk_id?: string;
  version_id?: string;
  title?: string;
  locator?: Locator;
  content_excerpt?: string;
  original_vector_score?: number;
  rewritten_vector_score?: number;
  lexical_coverage?: number;
  matched_terms?: string[];
  missing_terms?: string[];
}

export interface RetrievalTrace {
  original_query: string;
  rewritten_query?: string;
  rewrite_status: string;
  rewrite_reject_reason?: string;
  search_terms: string[];
  original_vector_candidates: EvalStageCandidate[];
  rewritten_vector_candidates?: EvalStageCandidate[];
  lexical_candidates: EvalStageCandidate[];
  fused_candidates: EvalStageCandidate[];
  rerank_candidates?: EvalStageCandidate[];
  final_matches: Match[];
  target_probe?: EvalTargetProbe;
}

export interface EvalRunCase {
  id: string;
  case_id?: string;
  seq: number;
  case_snapshot: EvalCaseInput;
  passed: boolean;
  primary_cause: string;
  contributing_factors: string[];
  summary: string;
  retrieval_info: RetrievalInfo;
  stage_trace: RetrievalTrace;
  matches: Match[];
  duration_ms: number;
  judge?: EvalJudge | null;
}

export interface EvalRunDetail {
  run: EvalRunSummary;
  cases: EvalRunCase[];
}

export interface EvalTraceRequest {
  query: string;
  judge?: boolean;
  top_k?: number;
  expected_title?: string;
  expected_evidence?: string[];
  expected_line?: number;
  expected_heading?: string;
  require_first?: boolean;
  no_answer?: boolean;
}

export interface EvalTraceResponse {
  judge?: EvalJudge | null;
  passed?: boolean;
  primary_cause: string;
  contributing_factors: string[];
  summary: string;
  retrieval_info: RetrievalInfo;
  stage_trace: RetrievalTrace;
  matches: Match[];
  duration_ms: number;
}

const root = "/api/v1/knowledge";
export const knowledge = {
  audit: (signal?: AbortSignal) =>
    apiFetch<
      {
        request_id: string;
        knowledge_base_ids: string[];
        application_id: string;
        status: string;
        result_count: number;
        duration_ms: number;
        created_at: string;
      }[]
    >(`${root}/audit`, { signal }),
  bases: (signal?: AbortSignal) =>
    apiFetch<KnowledgeBase[]>(`${root}/bases`, { signal }),
  saveBase: (id: string, body: Partial<KnowledgeBase>) =>
    apiFetch<KnowledgeBase>(`${root}/bases${id ? `/${id}` : ""}`, {
      method: id ? "PUT" : "POST",
      body: JSON.stringify(body),
    }),
  deleteBase: (id: string) =>
    apiFetch(`${root}/bases/${id}`, { method: "DELETE" }),
  documents: (id: string, signal?: AbortSignal) =>
    apiFetch<KnowledgeDocument[]>(`${root}/bases/${id}/documents`, { signal }),
  upload: (id: string, file: File, documentID = "") => {
    const body = new FormData();
    body.append("file", file);
    return apiFetch<KnowledgeDocument>(
      `${root}/bases/${id}/documents${documentID ? `/${documentID}/versions` : ""}`,
      { method: "POST", body },
    );
  },
  deleteDocument: (id: string) =>
    apiFetch(`${root}/documents/${id}`, { method: "DELETE" }),
  retry: (id: string) =>
    apiFetch(`${root}/documents/${id}/retry`, { method: "POST" }),
  preview: (id: string, signal?: AbortSignal) =>
    apiFetch<Version>(`${root}/versions/${id}`, { signal }),
  search: (ids: string[], query: string, signal?: AbortSignal) =>
    apiFetch<{ request_id: string; matches: Match[]; retrieval?: RetrievalInfo }>(
      `${root}/test-search`,
      {
        method: "POST",
        body: JSON.stringify({ knowledge_base_ids: ids, query, top_k: 5 }),
        signal,
      },
    ),
  applications: (signal?: AbortSignal) =>
    apiFetch<Application[]>(`${root}/applications`, { signal }),
  saveApplication: (
    id: string,
    body: Pick<Application, "name" | "enabled" | "knowledge_base_ids">,
  ) =>
    apiFetch<Application>(`${root}/applications${id ? `/${id}` : ""}`, {
      method: id ? "PUT" : "POST",
      body: JSON.stringify(body),
    }),
  rotate: (id: string) =>
    apiFetch<{ token: string; prefix: string; expires_at: string }>(
      `${root}/applications/${id}/credentials`,
      { method: "POST" },
    ),
  revoke: (id: string) =>
    apiFetch(`${root}/applications/${id}/credentials`, { method: "DELETE" }),

  evalCapabilities: (signal?: AbortSignal) =>
    apiFetch<{ judge: boolean }>(`${root}/eval-capabilities`, { signal }),
  evalSuites: (kbID: string, signal?: AbortSignal) =>
    apiFetch<EvalSuiteSummary[]>(`${root}/bases/${kbID}/eval-suites`, {
      signal,
    }),
  createEvalSuite: (
    kbID: string,
    body: { name: string; description?: string; cases?: EvalCaseInput[] },
  ) =>
    apiFetch<EvalSuiteDetail>(`${root}/bases/${kbID}/eval-suites`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  evalSuite: (suiteID: string, signal?: AbortSignal) =>
    apiFetch<EvalSuiteDetail>(`${root}/eval-suites/${suiteID}`, { signal }),
  updateEvalSuite: (
    suiteID: string,
    body: { name: string; description?: string; cases: EvalCaseInput[] },
  ) =>
    apiFetch<EvalSuiteDetail>(`${root}/eval-suites/${suiteID}`, {
      method: "PUT",
      body: JSON.stringify(body),
    }),
  deleteEvalSuite: (suiteID: string) =>
    apiFetch(`${root}/eval-suites/${suiteID}`, { method: "DELETE" }),
  startEvalRun: (suiteID: string, topK = 5, judge = false) =>
    apiFetch<EvalRunSummary>(`${root}/eval-suites/${suiteID}/runs`, {
      method: "POST",
      body: JSON.stringify({ top_k: topK, judge: judge || undefined }),
    }),
  evalRuns: (suiteID: string, signal?: AbortSignal) =>
    apiFetch<EvalRunSummary[]>(`${root}/eval-suites/${suiteID}/runs`, {
      signal,
    }),
  evalRun: (runID: string, signal?: AbortSignal) =>
    apiFetch<EvalRunDetail>(`${root}/eval-runs/${runID}`, { signal }),
  evalTrace: (kbID: string, body: EvalTraceRequest, signal?: AbortSignal) =>
    apiFetch<EvalTraceResponse>(`${root}/bases/${kbID}/eval-trace`, {
      method: "POST",
      body: JSON.stringify(body),
      signal,
    }),
};

export function locationLabel(l: Locator) {
  return [
    l.heading,
    l.page && `第 ${l.page} 页`,
    l.paragraph &&
      `第 ${l.paragraph}${l.paragraph_end && l.paragraph_end !== l.paragraph ? `–${l.paragraph_end}` : ""} 段`,
    l.line &&
      `第 ${l.line}${l.line_end && l.line_end !== l.line ? `–${l.line_end}` : ""} 行`,
    l.part && `片段 ${l.part}`,
  ]
    .filter(Boolean)
    .join(" · ");
}

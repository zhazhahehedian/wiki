import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  knowledge,
  type EvalJudge,
  type EvalRunDetail,
} from "@/lib/api/knowledge";
import {
  KnowledgeEvaluations,
  parseImportedCases,
} from "./knowledge-evaluations";

vi.mock("@/lib/api/knowledge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api/knowledge")>()),
  knowledge: {
    bases: vi.fn(),
    evalCapabilities: vi.fn(),
    evalSuites: vi.fn(),
    evalSuite: vi.fn(),
    createEvalSuite: vi.fn(),
    updateEvalSuite: vi.fn(),
    deleteEvalSuite: vi.fn(),
    evalRuns: vi.fn(),
    evalRun: vi.fn(),
    startEvalRun: vi.fn(),
    evalTrace: vi.fn(),
  },
}));

function mount(node: React.ReactNode) {
  return render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: {
            queries: { retry: false },
            mutations: { retry: false },
          },
        })
      }
    >
      {node}
    </QueryClientProvider>,
  );
}

const managedKB = {
  id: "kb-1",
  name: "WMS 知识库",
  description: "仓储 FAQ",
  visibility: "private",
  department: "",
  members: [],
  manage: true,
  model: "text-embedding-v4",
  dim: 1024,
};

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(knowledge.bases).mockResolvedValue([managedKB]);
  vi.mocked(knowledge.evalCapabilities).mockResolvedValue({ judge: false });
});

describe("parseImportedCases", () => {
  it("normalizes legacy testdata/*.json fields to canonical EvalCaseInput", () => {
    const out = parseImportedCases(
      JSON.stringify([
        {
          id: "faq-1",
          query: "如何解除物料隔离？",
          title: "WMS-FAQ.docx",
          evidence: ["解除隔离", "QA审批"],
          line: 12,
          first: true,
          no_answer: false,
        },
      ]),
    );
    expect(out).toEqual([
      {
        case_key: "faq-1",
        query: "如何解除物料隔离？",
        expected_title: "WMS-FAQ.docx",
        expected_evidence: ["解除隔离", "QA审批"],
        expected_line: 12,
        expected_heading: "",
        require_first: true,
        no_answer: false,
        sort_order: 1,
      },
    ]);
  });
});

describe("KnowledgeEvaluations", () => {
  const judge: EvalJudge = {
    status: "ok",
    verdict: "semantic_insufficient",
    model: "fixture",
    prompt_version: "geval-v1",
    duration_ms: 567,
    sufficiency: {
      status: "ok",
      score: 2.2,
      distribution: { 1: 0.1, 2: 0.6, 3: 0.3 },
    },
    relevance: [{ chunk_id: "c1", rank: 1, status: "ok", score: 4.56 }],
  };

  it("blocks read-only users from using the evaluation studio", async () => {
    vi.mocked(knowledge.bases).mockResolvedValue([
      { ...managedKB, manage: false },
    ]);
    mount(<KnowledgeEvaluations id="kb-1" />);
    expect(
      await screen.findByText("仅知识库管理者可使用评测归因台"),
    ).toBeInTheDocument();
    expect(knowledge.evalCapabilities).not.toHaveBeenCalled();
  });

  function mockSuite(withJudge = false) {
    const suite = {
      id: "suite-1",
      kb_id: "kb-1",
      name: "WMS FAQ 回归集",
      description: "核心问答",
      case_count: 2,
      updated_at: "2026-12-11T00:00:00Z",
    };
    vi.mocked(knowledge.evalSuites).mockResolvedValue([suite]);
    vi.mocked(knowledge.evalSuite).mockResolvedValue({ ...suite, cases: [] });
    const detail: EvalRunDetail = {
      run: {
        ...(withJudge && {
          judge_enabled: true,
          judge_model: "fixture",
          judge_prompt_version: "geval-v1",
          avg_context_relevance: 0.88,
          context_precision: 0.67,
          sufficiency_rate: 0.5,
          judge_agreement_rate: 0,
          judge_error_count: 0,
          verdict_breakdown: { semantic_insufficient: 1, label_suspect: 1 },
        }),
        id: "run-1",
        suite_id: "suite-1",
        kb_id: "kb-1",
        status: "completed",
        top_k: 5,
        min_score: 0.5,
        embed_model: "text-embedding-v4",
        optimizer_model: "deepseek-chat",
        total_cases: 2,
        passed_cases: 1,
        recall_at_k: 0.5,
        citation_accuracy: 1,
        no_answer_fp_rate: 0,
        cause_breakdown: {
          passed: 1,
          missed_vector_below_threshold: 1,
        },
        error_code: "",
        created_at: "2026-12-11T00:00:00Z",
      },
      cases: [
        {
          id: "rc-1",
          judge: withJudge ? judge : undefined,
          seq: 1,
          case_snapshot: {
            case_key: "faq-1",
            query: "报销需要哪些材料？",
            expected_title: "报销.md",
            expected_evidence: ["发票"],
          },
          passed: true,
          primary_cause: "passed",
          contributing_factors: [],
          summary: "命中首位且引用正确",
          retrieval_info: {
            strategy: "hybrid_rrf",
            rewrite: "applied",
            rerank: "model",
            warnings: [],
          },
          stage_trace: {
            original_query: "报销需要哪些材料？",
            rewrite_status: "applied",
            search_terms: ["报销", "材料"],
            original_vector_candidates: [],
            lexical_candidates: [],
            fused_candidates: [],
            final_matches: [],
          },
          matches: [],
          duration_ms: 120,
        },
        {
          id: "rc-2",
          judge: withJudge
            ? {
                ...judge,
                verdict: "label_suspect",
                sufficiency: { status: "ok", score: 4.2 },
              }
            : undefined,
          seq: 2,
          case_snapshot: {
            case_key: "faq-2",
            query: "超期物料怎么解除隔离？",
            expected_title: "WMS-FAQ.docx",
            expected_evidence: ["解除隔离"],
          },
          passed: false,
          primary_cause: "missed_vector_below_threshold",
          contributing_factors: ["lexical_missed"],
          summary: "目标块真实向量分 0.43 低于阈值 0.50",
          retrieval_info: {
            strategy: "hybrid_rrf",
            rewrite: "unchanged",
            rerank: "local",
            warnings: [],
          },
          stage_trace: {
            original_query: "超期物料怎么解除隔离？",
            rewrite_status: "unchanged",
            search_terms: ["超期", "物料", "解除", "隔离"],
            original_vector_candidates: [],
            lexical_candidates: [],
            fused_candidates: [],
            final_matches: [],
            target_probe: {
              document_found: true,
              chunk_found: true,
              title: "WMS-FAQ.docx",
              locator: { heading: "Q2.3 解除物料隔离", paragraph: 8 },
              original_vector_score: 0.4321,
              lexical_coverage: 0.25,
            },
          },
          matches: [],
          duration_ms: 215,
        },
      ],
    };
    vi.mocked(knowledge.evalRuns).mockResolvedValue([detail.run]);
    vi.mocked(knowledge.evalRun).mockResolvedValue(detail);
    return detail;
  }

  it("renders KPIs, filters by failure cause, and opens the full-stage attribution inspector", async () => {
    mockSuite();
    mount(<KnowledgeEvaluations id="kb-1" />);

    expect(await screen.findByText("1 / 2")).toBeInTheDocument();
    expect(screen.queryByText(/G-Eval/)).not.toBeInTheDocument();
    expect(screen.getByText("超期物料怎么解除隔离？")).toBeInTheDocument();

    // Filter by cause
    fireEvent.click(screen.getByRole("button", { name: /向量分低于阈值\s*1/ }));
    expect(screen.queryByText("报销需要哪些材料？")).not.toBeInTheDocument();
    expect(screen.getByText("超期物料怎么解除隔离？")).toBeInTheDocument();

    // Open full-stage attribution inspector drawer
    fireEvent.click(screen.getByRole("button", { name: "全链路归因" }));
    await waitFor(() =>
      expect(screen.getByText("目标证据块数据库反查探针")).toBeInTheDocument(),
    );
    expect(screen.getByText("0.4321")).toBeInTheDocument();
  });

  it("exposes verdict filtering and prior results even if the judge is now unavailable", async () => {
    mockSuite(true);
    mount(<KnowledgeEvaluations id="kb-1" />);
    expect(await screen.findByText("88.0%")).toBeInTheDocument();
    expect(screen.getByText("67.0%")).toBeInTheDocument();
    expect(screen.getByText("裁判一致率")).toBeInTheDocument();
    expect(screen.queryByText("启用 G-Eval 裁判")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /证据不充分\s*1/ }));
    expect(screen.getByText("报销需要哪些材料？")).toBeInTheDocument();
    expect(
      screen.queryByText("超期物料怎么解除隔离？"),
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /疑似标注问题\s*1/ }));
    expect(screen.queryByText("报销需要哪些材料？")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "全链路归因" }));
    expect(await screen.findByText(/请核对用例标注/)).toBeInTheDocument();
    expect(screen.getByText("4.20 / 5")).toBeInTheDocument();
  });

  it("opts in per mode and displays trace distribution and relevance for the submitted query", async () => {
    const { run, cases } = mockSuite();
    vi.mocked(knowledge.evalCapabilities).mockResolvedValue({ judge: true });
    vi.mocked(knowledge.startEvalRun).mockResolvedValue(run);
    vi.mocked(knowledge.evalTrace).mockResolvedValue({ ...cases[0], judge });
    mount(<KnowledgeEvaluations id="kb-1" />);

    const toggle = await screen.findByRole("checkbox", {
      name: "启用 G-Eval 裁判",
    });
    expect(toggle).not.toBeChecked();
    fireEvent.click(toggle);
    fireEvent.click(screen.getByRole("button", { name: "发起评测" }));
    await waitFor(() =>
      expect(knowledge.startEvalRun).toHaveBeenCalledWith("suite-1", 5, true),
    );

    fireEvent.click(screen.getByRole("tab", { name: "单题实时追踪" }));
    const traceToggle = screen.getByRole("checkbox", {
      name: "启用 G-Eval 裁判",
    });
    expect(traceToggle).not.toBeChecked();
    fireEvent.click(traceToggle);
    const input = screen.getByLabelText("测试问题");
    fireEvent.change(input, { target: { value: "报销需要哪些材料？" } });
    fireEvent.click(screen.getByRole("button", { name: "运行全链路追踪" }));
    expect(await screen.findByText(/检查切块/)).toBeInTheDocument();
    expect(knowledge.evalTrace).toHaveBeenCalledWith(
      "kb-1",
      expect.objectContaining({ judge: true, query: "报销需要哪些材料？" }),
    );
    expect(screen.getByText("2.20 / 5")).toBeInTheDocument();
    expect(screen.getByText("4.56 / 5")).toBeInTheDocument();
    expect(screen.getByLabelText("充分性分数概率分布")).toHaveTextContent(
      "2 分60.0%",
    );
    fireEvent.change(input, { target: { value: "换一个问题" } });
    expect(screen.getByText("问题：报销需要哪些材料？")).toBeInTheDocument();
  });

  it("shows invalid and skipped judgments without turning missing metrics into zero", async () => {
    const { run, cases } = mockSuite(true);
    vi.mocked(knowledge.evalRun).mockResolvedValue({
      run: {
        ...run,
        sufficiency_rate: null,
        judge_agreement_rate: null,
        judge_error_count: 1,
        verdict_breakdown: { error: 1, skipped: 1 },
      },
      cases: [
        {
          ...cases[0],
          judge: {
            ...judge,
            status: "error",
            verdict: "error",
            sufficiency: { status: "invalid" },
          },
        },
        {
          ...cases[1],
          judge: { ...judge, status: "skipped", verdict: "skipped" },
        },
      ],
    });
    mount(<KnowledgeEvaluations id="kb-1" />);
    expect(await screen.findByText("1 题评分出错")).toBeInTheDocument();
    expect(screen.getAllByText("—")).toHaveLength(2);
    expect(screen.getByText("G-Eval · 已跳过")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /评分出错\s*1/ }));
    fireEvent.click(screen.getByRole("button", { name: "全链路归因" }));
    expect(await screen.findByText("评分无效")).toBeInTheDocument();
    expect(screen.getByText(/规则归因及检索指标仍有效/)).toBeInTheDocument();
  });
});

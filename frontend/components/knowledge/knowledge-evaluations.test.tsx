import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { knowledge } from "@/lib/api/knowledge";
import {
  KnowledgeEvaluations,
  parseImportedCases,
} from "./knowledge-evaluations";

vi.mock("@/lib/api/knowledge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api/knowledge")>()),
  knowledge: {
    bases: vi.fn(),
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
  it("blocks read-only users from using the evaluation studio", async () => {
    vi.mocked(knowledge.bases).mockResolvedValue([
      { ...managedKB, manage: false },
    ]);
    mount(<KnowledgeEvaluations id="kb-1" />);
    expect(
      await screen.findByText("仅知识库管理者可使用评测归因台"),
    ).toBeInTheDocument();
  });

  it("renders KPIs, filters by failure cause, and opens the full-stage attribution inspector", async () => {
    vi.mocked(knowledge.evalSuites).mockResolvedValue([
      {
        id: "suite-1",
        kb_id: "kb-1",
        name: "WMS FAQ 回归集",
        description: "核心问答",
        case_count: 2,
        updated_at: "2026-12-11T00:00:00Z",
      },
    ]);
    vi.mocked(knowledge.evalSuite).mockResolvedValue({
      id: "suite-1",
      kb_id: "kb-1",
      name: "WMS FAQ 回归集",
      description: "核心问答",
      case_count: 2,
      updated_at: "2026-12-11T00:00:00Z",
      cases: [],
    });
    vi.mocked(knowledge.evalRuns).mockResolvedValue([
      {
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
    ]);
    vi.mocked(knowledge.evalRun).mockResolvedValue({
      run: {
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
    });

    mount(<KnowledgeEvaluations id="kb-1" />);

    expect(await screen.findByText("1 / 2")).toBeInTheDocument();
    expect(screen.getByText("超期物料怎么解除隔离？")).toBeInTheDocument();

    // Filter by cause
    fireEvent.click(
      screen.getByRole("button", { name: /向量分低于阈值\s*1/ }),
    );
    expect(screen.queryByText("报销需要哪些材料？")).not.toBeInTheDocument();
    expect(screen.getByText("超期物料怎么解除隔离？")).toBeInTheDocument();

    // Open full-stage attribution inspector drawer
    fireEvent.click(screen.getByRole("button", { name: "全链路归因" }));
    await waitFor(() =>
      expect(
        screen.getByText("目标证据块数据库反查探针"),
      ).toBeInTheDocument(),
    );
    expect(screen.getByText("0.4321")).toBeInTheDocument();
  });
});

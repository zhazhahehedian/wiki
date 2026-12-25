package knowledge

import (
	"context"
	"time"
)

type EvalCase struct {
	// A batch positive with no narrower expectation accepts any cited match.
	batchPositive    bool
	ID               string   `json:"id"`
	CaseKey          string   `json:"case_key"`
	Query            string   `json:"query"`
	ExpectedTitle    string   `json:"expected_title"`
	ExpectedEvidence []string `json:"expected_evidence"`
	ExpectedLine     int32    `json:"expected_line"`
	ExpectedHeading  string   `json:"expected_heading"`
	RequireFirst     bool     `json:"require_first"`
	NoAnswer         bool     `json:"no_answer"`
	SortOrder        int32    `json:"sort_order"`
}

type EvalSuiteInput struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Cases       []EvalCase `json:"cases"`
}

type EvalSuiteSummary struct {
	ID          string          `json:"id"`
	KBID        string          `json:"kb_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	CaseCount   int             `json:"case_count"`
	UpdatedAt   time.Time       `json:"updated_at"`
	LatestRun   *EvalRunSummary `json:"latest_run,omitempty"`
}

type EvalRunSummary struct {
	ID                  string         `json:"id"`
	SuiteID             string         `json:"suite_id"`
	KBID                string         `json:"kb_id"`
	Status              string         `json:"status"`
	TopK                int            `json:"top_k"`
	MinScore            float32        `json:"min_score"`
	EmbedModel          string         `json:"embed_model"`
	OptimizerModel      string         `json:"optimizer_model"`
	TotalCases          int            `json:"total_cases"`
	PassedCases         int            `json:"passed_cases"`
	RecallAtK           float64        `json:"recall_at_k"`
	CitationAccuracy    float64        `json:"citation_accuracy"`
	NoAnswerFPRate      float64        `json:"no_answer_fp_rate"`
	CauseBreakdown      map[string]int `json:"cause_breakdown"`
	JudgeEnabled        bool           `json:"judge_enabled,omitempty"`
	JudgeModel          string         `json:"judge_model,omitempty"`
	JudgePromptVersion  string         `json:"judge_prompt_version,omitempty"`
	AvgContextRelevance *float64       `json:"avg_context_relevance,omitempty"`
	ContextPrecision    *float64       `json:"context_precision,omitempty"`
	SufficiencyRate     *float64       `json:"sufficiency_rate,omitempty"`
	JudgeAgreementRate  *float64       `json:"judge_agreement_rate,omitempty"`
	JudgeErrorCount     *int           `json:"judge_error_count,omitempty"`
	VerdictBreakdown    map[string]int `json:"verdict_breakdown,omitempty"`
	ErrorCode           string         `json:"error_code"`
	StartedAt           *time.Time     `json:"started_at,omitempty"`
	FinishedAt          *time.Time     `json:"finished_at,omitempty"`
	CreatedAt           time.Time      `json:"created_at"`
}

type EvalStageCandidate struct {
	ChunkID         string   `json:"chunk_id"`
	DocumentID      string   `json:"document_id,omitempty"`
	VersionID       string   `json:"version_id,omitempty"`
	Title           string   `json:"title"`
	Heading         string   `json:"heading,omitempty"`
	Locator         Locator  `json:"locator"`
	ContentExcerpt  string   `json:"content_excerpt,omitempty"`
	Score           float32  `json:"score"`
	Rank            int      `json:"rank"`
	PassedThreshold *bool    `json:"passed_threshold,omitempty"`
	MatchedTerms    []string `json:"matched_terms,omitempty"`
	RRFScore        *float32 `json:"rrf_score,omitempty"`
	ContentCoverage *float32 `json:"content_coverage,omitempty"`
	HeadingCoverage *float32 `json:"heading_coverage,omitempty"`
	SentToRerank    *bool    `json:"sent_to_rerank,omitempty"`
	IsTarget        bool     `json:"is_target,omitempty"`
}

type EvalTargetProbe struct {
	DocumentID           string   `json:"-"`
	DocumentFound        bool     `json:"document_found"`
	ChunkFound           bool     `json:"chunk_found"`
	ChunkID              string   `json:"chunk_id,omitempty"`
	VersionID            string   `json:"version_id,omitempty"`
	Title                string   `json:"title,omitempty"`
	Locator              *Locator `json:"locator,omitempty"`
	ContentExcerpt       string   `json:"content_excerpt,omitempty"`
	OriginalVectorScore  *float32 `json:"original_vector_score,omitempty"`
	RewrittenVectorScore *float32 `json:"rewritten_vector_score,omitempty"`
	LexicalCoverage      *float32 `json:"lexical_coverage,omitempty"`
	MatchedTerms         []string `json:"matched_terms,omitempty"`
	MissingTerms         []string `json:"missing_terms,omitempty"`
}

type RetrievalTrace struct {
	OriginalQuery                   string               `json:"original_query"`
	RewrittenQuery                  string               `json:"rewritten_query,omitempty"`
	RewriteStatus                   string               `json:"rewrite_status"`
	RewriteRejectReason             string               `json:"rewrite_reject_reason,omitempty"`
	SearchTerms                     []string             `json:"search_terms"`
	OriginalVectorCandidates        []EvalStageCandidate `json:"original_vector_candidates"`
	RewrittenVectorCandidates       []EvalStageCandidate `json:"rewritten_vector_candidates,omitempty"`
	LexicalCandidates               []EvalStageCandidate `json:"lexical_candidates"`
	FusedCandidates                 []EvalStageCandidate `json:"fused_candidates"`
	RerankCandidates                []EvalStageCandidate `json:"rerank_candidates,omitempty"`
	FinalMatches                    []Match              `json:"final_matches"`
	TargetProbe                     *EvalTargetProbe     `json:"target_probe,omitempty"`
	survivorRank                    int
	survivorID                      string
	background                      bool
	target                          EvalCase
	originalVector, rewrittenVector []float32
}

type EvalDiagnosis struct {
	Judge               *JudgeResult   `json:"judge,omitempty"`
	PrimaryCause        string         `json:"primary_cause"`
	ContributingFactors []string       `json:"contributing_factors"`
	Summary             string         `json:"summary"`
	RetrievalInfo       RetrievalInfo  `json:"retrieval_info"`
	StageTrace          RetrievalTrace `json:"stage_trace"`
	Matches             []Match        `json:"matches"`
	DurationMS          int64          `json:"duration_ms"`
}

type JudgeScore struct {
	Status       string          `json:"status"`
	Score        float64         `json:"score"`
	Normalized   float64         `json:"normalized"`
	Coverage     float64         `json:"coverage"`
	Distribution map[int]float64 `json:"distribution,omitempty"`
}

type RelevanceScore struct {
	ChunkID string `json:"chunk_id"`
	Rank    int    `json:"rank"`
	JudgeScore
}

type JudgeResult struct {
	Status        string           `json:"status"`
	Verdict       string           `json:"verdict"`
	PromptVersion string           `json:"prompt_version"`
	Model         string           `json:"model"`
	Sufficiency   *JudgeScore      `json:"sufficiency,omitempty"`
	Relevance     []RelevanceScore `json:"relevance,omitempty"`
	DurationMS    int64            `json:"duration_ms"`
}

type EvalRunDetail struct {
	Run   EvalRunSummary `json:"run"`
	Cases []EvalRunCase  `json:"cases"`
}

type EvalSuiteDetail struct {
	EvalSuiteSummary
	Cases []EvalCase `json:"cases"`
}
type EvalRunCase struct {
	ID           string   `json:"id"`
	CaseID       string   `json:"case_id,omitempty"`
	Seq          int      `json:"seq"`
	CaseSnapshot EvalCase `json:"case_snapshot"`
	Passed       bool     `json:"passed"`
	EvalDiagnosis
}
type EvalTraceResponse struct {
	Passed *bool `json:"passed,omitempty"`
	EvalDiagnosis
}

type EvalWork struct {
	Run         EvalRunSummary
	TriggeredBy string
	Cases       []EvalCase
}

type EvalRepository interface {
	EvalSuites(context.Context, Principal, string) ([]EvalSuiteSummary, error)
	EvalSuite(context.Context, Principal, string) (EvalSuiteDetail, error)
	SaveEvalSuite(context.Context, Principal, string, string, EvalSuiteInput) (EvalSuiteDetail, error)
	DeleteEvalSuite(context.Context, Principal, string) error
	CreateEvalRun(context.Context, Principal, string, EvalRunSummary) (EvalRunSummary, error)
	EvalRuns(context.Context, Principal, string) ([]EvalRunSummary, error)
	EvalRun(context.Context, Principal, string) (EvalRunDetail, error)
	StartEvalRun(context.Context, string) (EvalWork, error)
	SaveEvalResult(context.Context, Principal, EvalRunSummary, EvalRunCase, bool) error
	FailEvalRun(context.Context, string, string) error
	ProbeTarget(context.Context, string, EvalCase, []string, []float32, []float32, string) (*EvalTargetProbe, error)
}

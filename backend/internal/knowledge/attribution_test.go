package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

type attributionRepo struct {
	*hybridRepo
	probe  EvalTargetProbe
	probes int
}

func (r *attributionRepo) AuthorizeManage(context.Context, Principal, string) error { return r.deny }
func (r *attributionRepo) ProbeTarget(_ context.Context, _ string, _ EvalCase, _ []string, original, rewritten []float32, _ string) (*EvalTargetProbe, error) {
	r.probes++
	if len(original) == 0 {
		return nil, ErrUnavailable
	}
	return &r.probe, nil
}
func TestAttributionPipeline(t *testing.T) {
	const kb = "00000000-0000-0000-0000-000000000001"
	target := Match{ChunkID: "z", VersionID: "v", DocumentID: "d", Content: strings.Repeat("长", 320) + "完整证据", Title: "FAQ", Locator: Locator{Line: 5}}
	competitor := Match{ChunkID: "a", VersionID: "v", DocumentID: "d", Content: "报销材料"}
	for _, want := range []string{"passed", "traced", "target_document_missing", "target_evidence_missing_in_chunks", "missed_vector_below_threshold",
		"missed_vector_outside_topk", "dropped_by_rerank_cutoff", "filtered_by_model_rerank", "filtered_by_no_vector_floor", "ranked_below_top_k", "not_ranked_first",
		"citation_locator_mismatch", "false_positive_vector_too_loose", "false_positive_rerank_overconfident", "execution_error"} {
		t.Run(want, func(t *testing.T) {
			score := float32(0.3)
			r := &attributionRepo{hybridRepo: &hybridRepo{}, probe: EvalTargetProbe{DocumentFound: true, ChunkFound: true, ChunkID: "z", OriginalVectorScore: &score}}
			embed := &testEmbed{}
			s := New(r, nil, embed, 0.5)
			c := EvalCase{Query: "报销材料", ExpectedEvidence: []string{"完整证据"}, ExpectedTitle: "FAQ", ExpectedLine: 5}
			top := 2
			switch want {
			case "passed":
				r.vector = []Match{target}
			case "traced":
				c = EvalCase{Query: c.Query}
			case "target_document_missing":
				r.probe = EvalTargetProbe{}
			case "target_evidence_missing_in_chunks":
				r.probe.ChunkFound = false
			case "missed_vector_below_threshold":
			case "missed_vector_outside_topk":
				score = 0.5
			case "dropped_by_rerank_cutoff":
				for i := 0; i < 20; i++ {
					m := competitor
					m.ChunkID = fmt.Sprint(i)
					r.vector = append(r.vector, m)
				}
				r.lexical = []Match{target}
				s.Optimizer = &fixtureOptimizer{rewrite: c.Query, scores: make([]float32, 20)}
			case "filtered_by_model_rerank":
				r.lexical = []Match{target}
				s.Optimizer = &fixtureOptimizer{rewrite: c.Query, scores: []float32{0.49}}
			case "filtered_by_no_vector_floor":
				r.lexical = []Match{target}
				s.Optimizer = &fixtureOptimizer{rewrite: "报销 2025"}
			case "ranked_below_top_k":
				r.vector = []Match{competitor, target}
				top = 1
			case "not_ranked_first":
				r.vector = []Match{competitor, target}
				c.RequireFirst = true
			case "citation_locator_mismatch":
				r.vector = []Match{target}
				c.ExpectedHeading = "指南"
			case "false_positive_vector_too_loose":
				c.NoAnswer = true
				r.vector = []Match{competitor}
			case "false_positive_rerank_overconfident":
				c.NoAnswer = true
				r.lexical = []Match{competitor}
				s.Optimizer = &fixtureOptimizer{rewrite: c.Query, scores: []float32{0.5}}
			case "execution_error":
				embed.malformed = true
			}
			got, err := s.Trace(context.Background(), Principal{UserID: "owner"}, kb, c, top, false)
			if err != nil || got.PrimaryCause != want || got.Summary == "" {
				t.Fatalf("want %s: %+v %v", want, got, err)
			}
			if want == "traced" {
				if got.Passed != nil {
					t.Fatal(got.Passed)
				}
			} else if got.Passed == nil || *got.Passed != (want == "passed") {
				t.Fatalf("passed %+v", got.Passed)
			}
			probeExpected := want != "passed" && want != "traced" && !c.NoAnswer && want != "execution_error"
			if (r.probes == 1) != probeExpected {
				t.Fatal("unexpected probe count", r.probes)
			}
			if want == "filtered_by_no_vector_floor" {
				if !slices.Contains(got.ContributingFactors, "rewrite_rejected") || !slices.Contains(got.ContributingFactors, "rerank_fallback") || got.StageTrace.RewriteRejectReason != "atom_mismatch" {
					t.Fatal(got.ContributingFactors)
				}
			}
			if want == "dropped_by_rerank_cutoff" {
				candidates := got.StageTrace.FusedCandidates
				last := candidates[len(candidates)-1]
				if len(candidates) != 20 || last.Rank != 21 || !last.IsTarget || last.SentToRerank == nil || *last.SentToRerank {
					t.Fatal(last)
				}
			}
			if want == "filtered_by_model_rerank" {
				hit := got.StageTrace.RerankCandidates[0]
				if !hit.IsTarget || hit.PassedThreshold == nil || *hit.PassedThreshold || len([]rune(hit.ContentExcerpt)) != 300 {
					t.Fatal(hit)
				}
			}
		})
	}
}
func TestTraceAndSearchUseSameRetrieval(t *testing.T) {
	m := Match{ChunkID: "a", DocumentID: "d", VersionID: "v", Title: "FAQ", Content: "报销"}
	r := &attributionRepo{hybridRepo: &hybridRepo{vector: []Match{m}, lexical: []Match{m}}}
	e := &testEmbed{}
	s := New(r, nil, e, 0.5)
	var calls atomic.Int32
	s.Judge = fixtureJudge(t, 2, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(judgeResponse))
	})
	s.Optimizer = &fixtureOptimizer{rewrite: "境内住宿费用办理", scores: []float32{0.9}}
	in := question()
	plain, info, err := s.Search(context.Background(), Principal{}, in)
	if err != nil || r.probes != 0 || len(e.texts) != 2 {
		t.Fatal(err, r.probes, e.texts)
	}
	trace, err := s.Trace(context.Background(), Principal{}, in.KBIDs[0], EvalCase{Query: in.Query}, in.TopK, false)
	if err != nil || r.probes != 0 || len(e.texts) != 4 || trace.RetrievalInfo.Rewrite != info.Rewrite || len(trace.StageTrace.RewrittenVectorCandidates) != 1 {
		t.Fatal(err, trace)
	}
	a, _ := json.Marshal(plain)
	b, _ := json.Marshal(trace.Matches)
	if string(a) != string(b) {
		t.Fatal(string(a), string(b))
	}
	raw, _ := json.Marshal(struct {
		Matches   []Match       `json:"matches"`
		Retrieval RetrievalInfo `json:"retrieval"`
	}{plain, info})
	if strings.Contains(string(raw), "stage_trace") || strings.Contains(string(raw), "original_query") {
		t.Fatal(string(raw))
	}
	if calls.Load() != 0 || trace.Judge != nil {
		t.Fatal("ordinary search must never judge")
	}
	r.errorOnRecheck = ErrForbidden
	if _, err = s.Trace(context.Background(), Principal{}, in.KBIDs[0], EvalCase{Query: in.Query}, in.TopK, true); !errors.Is(err, ErrForbidden) || calls.Load() != 0 {
		t.Fatal("unauthorized data passed to judge", err, calls.Load())
	}
}

func TestJudgeVerdictMatrix(t *testing.T) {
	for _, tc := range []struct {
		cause           string
		score           float64
		verdict, factor string
	}{
		{"passed", 3.5, "agree", ""},
		{"passed", 3.49, "semantic_insufficient", "judge_insufficient"},
		{"target_evidence_missing_in_chunks", 4, "label_suspect", "judge_label_suspect"},
		{"target_evidence_missing_in_chunks", 3, "agree", ""},
		{"false_positive_vector_too_loose", 5, "label_suspect", "judge_label_suspect"},
		{"false_positive_rerank_overconfident", 1, "agree", ""},
		{"traced", 5, "judge_only", ""},
		{"traced", 1, "judge_only", ""},
	} {
		if verdict, factor := judgeVerdict(tc.cause, tc.score); verdict != tc.verdict || factor != tc.factor {
			t.Fatal(tc, verdict, factor)
		}
	}
}

type revokingJudgeRepo struct {
	*attributionRepo
	revoked atomic.Bool
}

func (r *revokingJudgeRepo) AuthorizeManage(context.Context, Principal, string) error {
	if r.revoked.Load() {
		return ErrForbidden
	}
	return nil
}

func TestJudgeTraceRejectsRevocationDuringScoring(t *testing.T) {
	in := question()
	r := &revokingJudgeRepo{attributionRepo: &attributionRepo{hybridRepo: &hybridRepo{
		vector: []Match{{ChunkID: "c", VersionID: "v", DocumentID: "d", Content: "private"}},
	}}}
	s := New(r, nil, &testEmbed{}, 0.5)
	s.Judge = fixtureJudge(t, 1, func(w http.ResponseWriter, _ *http.Request) {
		r.revoked.Store(true)
		_, _ = w.Write([]byte(judgeResponse))
	})
	got, err := s.Trace(context.Background(), Principal{UserID: "owner"}, in.KBIDs[0], EvalCase{Query: in.Query}, 1, true)
	if !errors.Is(err, ErrForbidden) || got.Judge != nil || len(got.Matches) > 0 || len(got.StageTrace.OriginalVectorCandidates) > 0 {
		t.Fatal("trace returned data after revocation", err)
	}
}

func TestJudgePreservesBatchRules(t *testing.T) {
	in := question()
	r := &attributionRepo{hybridRepo: &hybridRepo{}}
	s := New(r, nil, &testEmbed{}, .5)
	var calls atomic.Int32
	var response atomic.Value
	response.Store(strings.Replace(judgeResponse, `"4"`, `"2"`, 1))
	s.Judge = fixtureJudge(t, 2, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(response.Load().(string)))
	})
	trace := func(c EvalCase) EvalTraceResponse {
		t.Helper()
		got, err := s.traceCase(context.Background(), Principal{UserID: "owner"}, in.KBIDs[0], c, in.TopK, true, true)
		if err != nil || got.Judge == nil {
			t.Fatal(err, got)
		}
		return got
	}
	c := EvalCase{Query: in.Query}
	for _, noAnswer := range []bool{true, false} {
		sample := c
		sample.NoAnswer = noAnswer
		got := trace(sample)
		if got.Judge.Verdict != "skipped" || *got.Passed != noAnswer || calls.Load() != 0 {
			t.Fatal(got)
		}
	}
	r.vector = []Match{{ChunkID: "c", VersionID: "v", DocumentID: "d", Content: "报销"}}
	got := trace(c)
	if got.PrimaryCause != "passed" || !*got.Passed || got.Judge.Verdict != "semantic_insufficient" || !slices.Contains(got.ContributingFactors, "judge_insufficient") {
		t.Fatal(got)
	}
	response.Store(judgeResponse)
	got = trace(EvalCase{Query: in.Query, NoAnswer: true})
	if got.PrimaryCause != "false_positive_vector_too_loose" || *got.Passed || got.Judge.Verdict != "label_suspect" || !slices.Contains(got.ContributingFactors, "judge_label_suspect") {
		t.Fatal(got)
	}
	response.Store(strings.Replace(judgeResponse, `"4"`, `"n/a"`, 1))
	got = trace(c)
	if got.PrimaryCause != "passed" || !*got.Passed || got.Judge.Status != "error" || got.Judge.Sufficiency.Status != "invalid" || len(got.ContributingFactors) > 0 {
		t.Fatal(got)
	}
}
func TestEvalRewriteReasons(t *testing.T) {
	for _, tc := range []struct{ a, b, want string }{{"仅限境内", "仅限境外", "qualifier_changed"}, {"编号A", "编号B", "atom_mismatch"}, {"报销", strings.Repeat("中", 4001), "over_budget"}} {
		if got := rewriteRejectReason(tc.a, tc.b); got != tc.want {
			t.Fatalf("%s: %s", tc.want, got)
		}
	}
}
func TestEvalSuiteValidation(t *testing.T) {
	c := EvalCase{Query: "test", NoAnswer: true}
	for _, in := range []EvalSuiteInput{{Cases: []EvalCase{c}}, {Name: "suite", Cases: make([]EvalCase, 201)}, {Name: "suite", Cases: []EvalCase{{Query: " "}}}, {Name: "suite"}} {
		if ValidateEvalSuite(&in, true) == nil {
			t.Fatal("accepted invalid suite")
		}
	}
}

func TestCLIDiagnosticsPreserveEvaluation(t *testing.T) {
	search := func(context.Context, string) ([]Match, error) { return nil, nil }
	plain, e := EvaluateSuite(context.Background(), search, "faq")
	if e != nil {
		t.Fatal(e)
	}
	verbose, e := EvaluateSuiteWithDiagnostics(context.Background(), search, "faq")
	if e != nil {
		t.Fatal(e)
	}
	for i, c := range verbose.Cases {
		if c.Passed == (c.Summary != "") {
			t.Fatalf("unexpected diagnostic for %+v", c)
		}
		verbose.Cases[i].Summary = ""
	}
	a, _ := json.Marshal(plain)
	b, _ := json.Marshal(verbose)
	if string(a) != string(b) || strings.Contains(string(a), "summary") {
		t.Fatal("default CLI schema or evaluation changed")
	}
}

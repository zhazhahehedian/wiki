package knowledge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func (c EvalCase) hasExpectation() bool {
	return c.batchPositive || c.NoAnswer || c.ExpectedTitle != "" || len(c.ExpectedEvidence) > 0 || c.ExpectedLine > 0 || c.ExpectedHeading != "" || c.RequireFirst
}
func (c EvalCase) target(m Match) bool {
	if c.NoAnswer || !c.hasExpectation() || (c.ExpectedTitle != "" && m.Title != c.ExpectedTitle) {
		return false
	}
	for _, s := range c.ExpectedEvidence {
		if !strings.Contains(m.Content, s) {
			return false
		}
	}
	return true
}
func (c EvalCase) citation(m Match) bool {
	return m.ChunkID != "" && m.VersionID != "" && (c.ExpectedLine == 0 || int(c.ExpectedLine) == m.Locator.Line) && (c.ExpectedHeading == "" || m.Locator.Heading == c.ExpectedHeading)
}

func excerpt(s string) string {
	n := 0
	for i := range s {
		if n == 300 {
			return s[:i]
		}
		n++
	}
	return s
}
func MatchTerms(terms []string, text string) (matched, missing []string) {
	text = strings.ToLower(text)
	for _, term := range terms {
		if strings.Contains(text, term) {
			matched = append(matched, term)
		} else {
			missing = append(missing, term)
		}
	}
	return
}
func newTrace(c EvalCase) RetrievalTrace {
	return RetrievalTrace{OriginalQuery: c.Query, target: c, SearchTerms: []string{}, OriginalVectorCandidates: []EvalStageCandidate{},
		LexicalCandidates: []EvalStageCandidate{}, FusedCandidates: []EvalStageCandidate{}, FinalMatches: []Match{}}
}
func (t *RetrievalTrace) candidates(matches []Match) []EvalStageCandidate {
	out := make([]EvalStageCandidate, len(matches))
	for i, m := range matches {
		out[i] = EvalStageCandidate{ChunkID: m.ChunkID, DocumentID: m.DocumentID, VersionID: m.VersionID, Title: m.Title,
			Heading: m.Locator.Heading, Locator: m.Locator, ContentExcerpt: excerpt(m.Content), Score: m.Score, Rank: i + 1, IsTarget: t.target.target(m)}
	}
	return out
}
func (t *RetrievalTrace) markSent(matches []Match) {
	sent := map[string]bool{}
	for _, m := range matches {
		sent[m.ChunkID] = true
	}
	for i := range t.FusedCandidates {
		c := &t.FusedCandidates[i]
		v := sent[c.ChunkID]
		c.SentToRerank = &v
	}
}
func (t *RetrievalTrace) recordRerank(matches []Match, scores []float32) {
	t.RerankCandidates = t.candidates(matches)
	for i, score := range scores {
		c := &t.RerankCandidates[i]
		v := score >= 0.5
		c.Score = score
		c.PassedThreshold = &v
	}
	sort.SliceStable(t.RerankCandidates, func(i, j int) bool { return t.RerankCandidates[i].Score > t.RerankCandidates[j].Score })
	for i := range t.RerankCandidates {
		t.RerankCandidates[i].Rank = i + 1
	}
}

func outcome(c EvalCase, matches []Match) string {
	if !c.hasExpectation() {
		return "traced"
	}
	if c.NoAnswer {
		if len(matches) == 0 {
			return "passed"
		}
		return "false_positive_vector_too_loose"
	}
	cause := ""
	for i, m := range matches {
		if !c.target(m) {
			continue
		}
		if c.RequireFirst && i > 0 {
			if cause == "" {
				cause = "not_ranked_first"
			}
			continue
		}
		if c.citation(m) {
			return "passed"
		}
		cause = "citation_locator_mismatch"
	}
	return cause
}
func firstTarget(list []EvalStageCandidate) *EvalStageCandidate {
	for i := range list {
		if list[i].IsTarget {
			return &list[i]
		}
	}
	return nil
}
func targetID(t *RetrievalTrace) string {
	if t.survivorID != "" {
		return t.survivorID
	}
	for _, list := range [][]EvalStageCandidate{t.RerankCandidates, t.FusedCandidates} {
		if c := firstTarget(list); c != nil {
			return c.ChunkID
		}
	}
	return ""
}
func classify(c EvalCase, t *RetrievalTrace, info RetrievalInfo, min float32, executionFailed bool) (string, string) {
	if executionFailed {
		return "execution_error", "检索或目标探针执行失败，请检查索引就绪状态与上游服务。"
	}
	switch cause := outcome(c, t.FinalMatches); cause {
	case "traced":
		return cause, "已采集本题的检索阶段与最终匹配。"
	case "passed":
		return cause, "本题满足预期召回与引用条件。"
	case "citation_locator_mismatch":
		return cause, "证据已命中，请核对返回片段的行号、章节与预期定位。"
	case "not_ranked_first":
		return cause, "证据已进入最终结果，但首条为其他片段。"
	case "false_positive_vector_too_loose":
		if info.Rerank == "model" {
			return "false_positive_rerank_overconfident", fmt.Sprintf("无答案题首条片段被模型判为相关，重排分 %.3f。", t.FinalMatches[0].Score)
		}
		return cause, fmt.Sprintf("无答案题仍有片段通过向量阈值 %.3f，请检查向量候选与竞争片段。", min)
	}
	p := t.TargetProbe
	if p == nil {
		return "execution_error", "缺少目标块探针结果。"
	}
	if !p.DocumentFound {
		return "target_document_missing", "当前活动版本中未找到预期文档，请检查标题与发布状态。"
	}
	if !p.ChunkFound {
		return "target_evidence_missing_in_chunks", "活动文档中没有同时包含全部预期证据的片段，请检查切块和解析预览。"
	}
	if t.survivorRank > len(t.FinalMatches) {
		return "ranked_below_top_k", fmt.Sprintf("目标块通过筛选后排第 %d，请比较最终结果中排在前面的片段。", t.survivorRank)
	}
	if r := firstTarget(t.RerankCandidates); r != nil {
		if r.Score < 0.5 {
			return "filtered_by_model_rerank", fmt.Sprintf("目标块重排分 %.3f，低于 0.5。", r.Score)
		}
		return "ranked_below_top_k", fmt.Sprintf("目标块重排第 %d 名，请比较排在前面的片段。", r.Rank)
	}
	if f := firstTarget(t.FusedCandidates); f != nil {
		if f.SentToRerank != nil && !*f.SentToRerank {
			return "dropped_by_rerank_cutoff", fmt.Sprintf("目标块融合第 %d 名，未进入模型候选窗口。", f.Rank)
		}
		return "filtered_by_no_vector_floor", "目标块仅由词项召回，本地排序保留通过向量底线的片段。"
	}
	if p.OriginalVectorScore == nil {
		return "execution_error", "缺少目标块的原问题余弦分。"
	}
	best := *p.OriginalVectorScore
	if p.RewrittenVectorScore != nil {
		best = max(best, *p.RewrittenVectorScore)
	}
	if best < min {
		return "missed_vector_below_threshold", fmt.Sprintf("目标块最高余弦分 %.3f，低于阈值 %.3f。", best, min)
	}
	return "missed_vector_outside_topk", fmt.Sprintf("目标块余弦分 %.3f 达到阈值 %.3f，但未进入向量候选池。", best, min)
}
func factors(t *RetrievalTrace, info RetrievalInfo) []string {
	out := []string{}
	switch t.RewriteRejectReason {
	case "negation_guard", "atom_mismatch", "qualifier_changed", "over_budget":
		out = append(out, "rewrite_rejected")
	case "upstream_error":
		out = append(out, "rewrite_fallback")
	}
	if slices.Contains(info.Warnings, "rewrite_embedding_unavailable") {
		out = append(out, "rewrite_fallback")
	}
	if info.Rerank == "fallback" {
		out = append(out, "rerank_fallback")
	}
	if t.TargetProbe != nil && t.TargetProbe.ChunkFound && firstTarget(t.LexicalCandidates) == nil {
		out = append(out, "lexical_missed")
	}
	return out
}

// Trace executes a single authorized search. Only explicit suite runs persist this result.
func (s *Service) Trace(ctx context.Context, p Principal, kb string, c EvalCase, top int, judge bool) (EvalTraceResponse, error) {
	if judge {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
	}
	return s.traceCase(ctx, p, kb, c, top, false, judge)
}
func (s *Service) traceCase(parent context.Context, p Principal, kb string, c EvalCase, top int, background, judge bool) (EvalTraceResponse, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	var result EvalTraceResponse
	if err := s.Repo.AuthorizeManage(ctx, p, kb); err != nil {
		return result, err
	}
	if judge && s.Judge == nil {
		return result, ErrJudgeNotConfigured
	}
	req := SearchRequest{KBIDs: []string{kb}, Query: c.Query, TopK: top}
	if err := ValidateSearch(&req); err != nil || c.ExpectedLine < 0 {
		return result, ErrInvalid
	}
	c.Query = req.Query
	c.batchPositive = background && !c.NoAnswer
	start := time.Now()
	t := newTrace(c)
	t.background = background
	matches, info, err := s.search(ctx, p, req, &t)
	t.RewriteStatus = info.Rewrite
	if matches != nil {
		t.FinalMatches = matches
	}
	if err == nil && !c.NoAnswer && c.hasExpectation() && outcome(c, matches) != "passed" {
		t.TargetProbe, err = s.Repo.ProbeTarget(ctx, kb, c, t.SearchTerms, t.originalVector, t.rewrittenVector, targetID(&t))
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil && !c.hasExpectation() {
		return result, err
	}
	if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrLimited) {
		return result, err
	}
	// Candidates rejected by reranking also contain private content. Revalidate all
	// their versions before exposing a live trace, including on partial failure.
	docs := map[string]Match{}
	for _, list := range [][]EvalStageCandidate{t.OriginalVectorCandidates, t.RewrittenVectorCandidates, t.LexicalCandidates} {
		for _, cand := range list {
			docs[cand.VersionID] = Match{VersionID: cand.VersionID, DocumentID: cand.DocumentID}
		}
	}
	if probe := t.TargetProbe; probe != nil && probe.ChunkFound {
		docs[probe.VersionID] = Match{VersionID: probe.VersionID, DocumentID: probe.DocumentID}
	}
	// Revalidate KB manage permission before exposing any candidate content,
	// including excerpts that were rejected by reranking. This prevents a
	// revoked principal from seeing stage-trace data via the TOCTOU window
	// between the initial AuthorizeManage check and the Recheck call below.
	refs := make([]Match, 0, len(docs))
	for _, m := range docs {
		refs = append(refs, m)
	}
	recheck := func(ctx context.Context) error {
		if e := s.Repo.AuthorizeManage(ctx, p, kb); e != nil || len(refs) == 0 {
			return e
		}
		live, e := s.Repo.Recheck(ctx, p, req.KBIDs, refs)
		if e != nil {
			return e
		}
		if len(live) != len(refs) {
			return ErrConflict
		}
		return nil
	}
	if e := recheck(ctx); e != nil {
		return result, e
	}
	cause, summary := classify(c, &t, info, s.minScore, err != nil)
	if cause != "traced" {
		passed := cause == "passed"
		result.Passed = &passed
	}
	// Keep the public fusion stage within the recall budget. If the diagnostic
	// target fell beyond it, retain its true rank in the last displayed slot.
	limit := max(20, req.TopK*3)
	if len(t.FusedCandidates) > limit {
		tail := t.FusedCandidates[limit:]
		t.FusedCandidates = t.FusedCandidates[:limit]
		if firstTarget(t.FusedCandidates) == nil {
			if target := firstTarget(tail); target != nil {
				t.FusedCandidates[limit-1] = *target
			}
		}
	}
	t.originalVector, t.rewrittenVector = nil, nil
	result.EvalDiagnosis = EvalDiagnosis{PrimaryCause: cause, Summary: summary, ContributingFactors: factors(&t, info), Matches: t.FinalMatches,
		StageTrace: t, RetrievalInfo: info, DurationMS: time.Since(start).Milliseconds()}
	if judge {
		if e := s.Judge.evaluate(parent, c.Query, &result.EvalDiagnosis); e != nil {
			return EvalTraceResponse{}, e
		}
		// A grant or an active version may have changed during upstream calls.
		if result.Judge.Status != "skipped" {
			if e := recheck(parent); e != nil {
				return EvalTraceResponse{}, e
			}
		}
		result.DurationMS = time.Since(start).Milliseconds()
	}
	return result, nil
}

func ValidateEvalSuite(in *EvalSuiteInput, update bool) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 120 || len(in.Cases) > 200 || (update && in.Cases == nil) {
		return ErrInvalid
	}
	keys := map[string]bool{}
	for i := range in.Cases {
		c := &in.Cases[i]
		c.Query = strings.TrimSpace(c.Query)
		c.CaseKey = strings.TrimSpace(c.CaseKey)
		if c.Query == "" || utf8.RuneCountInString(c.Query) > 4000 || c.ExpectedLine < 0 {
			return ErrInvalid
		}
		if c.CaseKey != "" && keys[c.CaseKey] {
			return ErrInvalid
		}
		keys[c.CaseKey] = true
		if c.ExpectedEvidence == nil {
			c.ExpectedEvidence = []string{}
		}
		for _, e := range c.ExpectedEvidence {
			if strings.TrimSpace(e) == "" {
				return ErrInvalid
			}
		}
	}
	return nil
}

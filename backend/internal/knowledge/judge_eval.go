package knowledge

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sync/errgroup"
)

const judgeThreshold = 3.5

// Only a missing logprobs capability aborts sibling requests. Preserve valid
// per-chunk scores if another call fails or returns too little numeric mass.
func (m *JudgeModel) evaluate(ctx context.Context, query string, diagnosis *EvalDiagnosis) error {
	start := time.Now()
	result := &JudgeResult{Model: m.model, PromptVersion: JudgePromptVersion, Status: "skipped", Verdict: "skipped"}
	diagnosis.Judge = result
	n := min(5, len(diagnosis.Matches))
	if n == 0 || diagnosis.PrimaryCause == "execution_error" {
		return nil
	}
	chunks := make([]judgeChunk, n)
	result.Relevance = make([]RelevanceScore, n)
	for i, match := range diagnosis.Matches[:n] {
		chunks[i] = judgeChunk{Title: match.Title, Heading: match.Locator.Heading, Content: match.Content}
		result.Relevance[i] = RelevanceScore{ChunkID: match.ChunkID, Rank: i + 1}
	}

	group, child := errgroup.WithContext(ctx)
	schedule := func(dst *JudgeScore, steps string, docs []judgeChunk) {
		group.Go(func() error {
			score, err := m.score(child, steps, query, docs)
			if errors.Is(err, ErrJudgeLogprobsUnsupported) {
				return err
			}
			if err != nil {
				score = JudgeScore{Status: "error"}
			}
			*dst = score
			return nil
		})
	}
	result.Sufficiency = &JudgeScore{}
	schedule(result.Sufficiency, judgeStepsSufficiencyV1, chunks)
	for i := range chunks {
		schedule(&result.Relevance[i].JudgeScore, judgeStepsRelevanceV1, chunks[i:i+1])
	}
	if err := group.Wait(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result.DurationMS = time.Since(start).Milliseconds()
	result.Status, result.Verdict = "error", "error"
	if result.Sufficiency.Status != "ok" {
		return nil
	}
	for _, r := range result.Relevance {
		if r.Status != "ok" {
			return nil
		}
	}
	result.Status = "ok"
	verdict, factor := judgeVerdict(diagnosis.PrimaryCause, result.Sufficiency.Score)
	result.Verdict = verdict
	if factor != "" {
		diagnosis.ContributingFactors = append(diagnosis.ContributingFactors, factor)
	}
	return nil
}

func judgeVerdict(cause string, score float64) (verdict, factor string) {
	switch {
	case cause == "traced":
		return "judge_only", ""
	case cause == "passed" && score < judgeThreshold:
		return "semantic_insufficient", "judge_insufficient"
	case cause != "passed" && score >= judgeThreshold:
		return "label_suspect", "judge_label_suspect"
	default:
		return "agree", ""
	}
}

type judgeMetrics struct {
	relevanceSum                                                float64
	chunks, relevant, questions, sufficient, comparable, agreed int
}

func (m *judgeMetrics) record(run *EvalRunSummary, result *JudgeResult) {
	if result == nil {
		return
	}
	if run.VerdictBreakdown == nil {
		run.VerdictBreakdown = make(map[string]int)
	}
	run.VerdictBreakdown[result.Verdict]++
	errorCount := run.VerdictBreakdown["error"]
	run.JudgeErrorCount = &errorCount
	for _, r := range result.Relevance {
		if r.Status != "ok" {
			continue
		}
		m.chunks++
		m.relevanceSum += r.Normalized
		if r.Score >= judgeThreshold {
			m.relevant++
		}
	}
	if result.Status == "ok" {
		m.questions++
		if result.Sufficiency.Score >= judgeThreshold {
			m.sufficient++
		}
		switch result.Verdict {
		case "agree":
			m.agreed++
			m.comparable++
		case "semantic_insufficient", "label_suspect":
			m.comparable++
		}
	}
	run.AvgContextRelevance = judgeMean(m.relevanceSum, m.chunks)
	run.ContextPrecision = judgeMean(float64(m.relevant), m.chunks)
	run.SufficiencyRate = judgeMean(float64(m.sufficient), m.questions)
	run.JudgeAgreementRate = judgeMean(float64(m.agreed), m.comparable)
}

func judgeMean(sum float64, count int) *float64 {
	if count == 0 {
		return nil
	}
	v := sum / float64(count)
	return &v
}

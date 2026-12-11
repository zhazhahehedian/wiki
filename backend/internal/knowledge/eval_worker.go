package knowledge

import (
	"context"
	"errors"
	"time"

	"github.com/riverqueue/river"
)

const EvalQueue = "knowledge_eval"

type EvalJob struct {
	RunID string `json:"run_id"`
}

func (EvalJob) Kind() string { return "knowledge_eval_run_v1" }
func (EvalJob) InsertOpts() river.InsertOpts {
	// Each run bills multiple external model calls. An explicit new run is
	// required after failure so River cannot silently repeat them.
	return river.InsertOpts{Queue: EvalQueue, MaxAttempts: 1}
}

type EvalWorker struct {
	river.WorkerDefaults[EvalJob]
	Service *Service
}

func (*EvalWorker) Timeout(*river.Job[EvalJob]) time.Duration { return 15 * time.Minute }
func (w *EvalWorker) Work(ctx context.Context, j *river.Job[EvalJob]) error {
	err := w.Service.executeEval(ctx, j.Args.RunID)
	if err == nil {
		return nil
	}
	code := "execution_error"
	switch {
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotFound):
		code = "knowledge_forbidden"
	case errors.Is(err, context.Canceled):
		code = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		code = "timeout"
	case errors.Is(err, ErrNotReady):
		code = "knowledge_not_ready"
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// FailEvalRun failure is logged but we still return the original code so the
	// River job ends in a terminal state rather than leaving the run in "running".
	w.Service.Repo.FailEvalRun(cleanup, j.Args.RunID, code) //nolint:errcheck
	return errors.New(code)
}
func (s *Service) QueueEval(ctx context.Context, p Principal, suite string, top int) (EvalRunSummary, error) {
	return s.Repo.CreateEvalRun(ctx, p, suite, EvalRunSummary{TopK: top, MinScore: s.minScore, EmbedModel: s.embed.Model(), OptimizerModel: s.OptimizerModel})
}
func (s *Service) executeEval(ctx context.Context, id string) error {
	work, err := s.Repo.StartEvalRun(ctx, id)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	run := work.Run
	p := Principal{UserID: work.TriggeredBy}
	if err = s.Repo.AuthorizeManage(ctx, p, run.KBID); err != nil {
		return err
	}
	if s.minScore != run.MinScore || s.embed.Model() != run.EmbedModel || s.OptimizerModel != run.OptimizerModel {
		return ErrNotReady
	}
	var positives, hits, citations, negatives, falsePositives int
	for i, c := range work.Cases {
		if err := ctx.Err(); err != nil {
			return err
		}
		trace, err := s.traceCase(ctx, p, run.KBID, c, run.TopK, true)
		if err != nil {
			return err
		}
		passed := trace.Passed != nil && *trace.Passed
		if passed {
			run.PassedCases++
		}
		run.CauseBreakdown[trace.PrimaryCause]++
		if c.NoAnswer {
			negatives++
			if len(trace.Matches) > 0 {
				falsePositives++
			}
		} else {
			positives++
			if passed || trace.PrimaryCause == "citation_locator_mismatch" {
				hits++
			}
			if passed {
				citations++
			}
		}
		if positives > 0 {
			run.RecallAtK = float64(hits) / float64(positives)
		}
		if hits > 0 {
			run.CitationAccuracy = float64(citations) / float64(hits)
		}
		if negatives > 0 {
			run.NoAnswerFPRate = float64(falsePositives) / float64(negatives)
		}
		terminal := i+1 == len(work.Cases)
		if terminal {
			run.Status = "completed"
		}
		if trace.PrimaryCause == "execution_error" {
			run.Status = "failed"
			run.ErrorCode = "execution_error"
			terminal = true
		}
		result := EvalRunCase{Seq: i + 1, CaseSnapshot: c, CaseID: c.ID, Passed: passed, EvalDiagnosis: trace.EvalDiagnosis}
		if err = s.Repo.SaveEvalResult(ctx, p, run, result, terminal); err != nil {
			return err
		}
		if run.Status == "failed" {
			return ErrUnavailable
		}
	}
	return nil
}

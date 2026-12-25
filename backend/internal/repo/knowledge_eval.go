package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	g "github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

func evalAccess(ctx context.Context, q *g.Queries, p k.Principal, kb uuid.UUID) error {
	b, err := q.KnowledgeShareLockBase(ctx, kb)
	if errors.Is(err, pgx.ErrNoRows) {
		return k.ErrForbidden
	}
	if err != nil {
		return err
	}
	return access(ctx, q, p, b, true)
}
func managedSuite(ctx context.Context, q *g.Queries, p k.Principal, id string) (g.KnowledgeEvalSuite, error) {
	s, err := q.EvalLockSuite(ctx, ku(id))
	if err != nil {
		return s, ke(err)
	}
	return s, evalAccess(ctx, q, p, s.KbID)
}
func evalSummaries(ctx context.Context, q *g.Queries, kb uuid.UUID, id string) ([]k.EvalSuiteSummary, error) {
	rows, err := q.EvalSummaries(ctx, g.EvalSummariesParams{KbID: kb, SuiteID: kn(id)})
	if err != nil {
		return nil, err
	}
	out := make([]k.EvalSuiteSummary, len(rows))
	for i, r := range rows {
		s := k.EvalSuiteSummary{ID: r.ID.String(), KBID: r.KbID.String(), Name: r.Name, Description: r.Description, UpdatedAt: r.UpdatedAt, CaseCount: int(r.CaseCount)}
		if err = json.Unmarshal(r.LatestRun, &s.LatestRun); err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}
func (r *KnowledgeRepository) EvalSuites(ctx context.Context, p k.Principal, kb string) (out []k.EvalSuiteSummary, err error) {
	err = r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		if err := evalAccess(ctx, q, p, ku(kb)); err != nil {
			return err
		}
		if e := r.reconcileEvalJobs(ctx, q, tx, ku(kb), ""); e != nil {
			return e
		}
		var e error
		out, e = evalSummaries(ctx, q, ku(kb), "")
		return e
	})
	return
}
func evalCases(ctx context.Context, q *g.Queries, suite uuid.UUID) ([]k.EvalCase, error) {
	rows, err := q.EvalCases(ctx, suite)
	if err != nil {
		return nil, err
	}
	out := make([]k.EvalCase, len(rows))
	for i, c := range rows {
		out[i] = k.EvalCase{ID: c.ID.String(), CaseKey: c.CaseKey, Query: c.Query, ExpectedTitle: c.ExpectedTitle,
			ExpectedEvidence: c.ExpectedEvidence, ExpectedHeading: c.ExpectedHeading, ExpectedLine: c.ExpectedLine, RequireFirst: c.RequireFirst, NoAnswer: c.NoAnswer, SortOrder: c.SortOrder}
	}
	return out, nil
}
func suiteDetail(ctx context.Context, q *g.Queries, kb, id uuid.UUID) (k.EvalSuiteDetail, error) {
	var out k.EvalSuiteDetail
	list, err := evalSummaries(ctx, q, kb, id.String())
	if err != nil {
		return out, err
	}
	if len(list) != 1 {
		return out, k.ErrNotFound
	}
	out.EvalSuiteSummary = list[0]
	out.Cases, err = evalCases(ctx, q, id)
	return out, err
}
func (r *KnowledgeRepository) EvalSuite(ctx context.Context, p k.Principal, id string) (out k.EvalSuiteDetail, err error) {
	err = r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		s, e := managedSuite(ctx, q, p, id)
		if e != nil {
			return e
		}
		if e = r.reconcileEvalJobs(ctx, q, tx, s.KbID, id); e != nil {
			return e
		}
		out, e = suiteDetail(ctx, q, s.KbID, s.ID)
		return e
	})
	return
}
func (r *KnowledgeRepository) SaveEvalSuite(ctx context.Context, p k.Principal, kb, id string, in k.EvalSuiteInput) (out k.EvalSuiteDetail, err error) {
	err = r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		var suite, base uuid.UUID
		if id == "" {
			base = ku(kb)
			if e := evalAccess(ctx, q, p, base); e != nil {
				return e
			}
		} else {
			s, e := managedSuite(ctx, q, p, id)
			if e != nil {
				return e
			}
			suite, base = s.ID, s.KbID
		}
		if e := k.ValidateEvalSuite(&in, id != ""); e != nil {
			return e
		}
		if id == "" {
			var e error
			suite, e = q.EvalInsertSuite(ctx, g.EvalInsertSuiteParams{KbID: base, Name: in.Name, Description: in.Description, CreatedBy: ku(p.UserID)})
			if e != nil {
				return e
			}
		} else if e := q.EvalUpdateSuite(ctx, g.EvalUpdateSuiteParams{ID: suite, Name: in.Name, Description: in.Description}); e != nil {
			return e
		}
		if e := replaceEvalCases(ctx, q, suite, in.Cases); e != nil {
			return e
		}
		var e error
		out, e = suiteDetail(ctx, q, base, suite)
		return e
	})
	return
}
func replaceEvalCases(ctx context.Context, q *g.Queries, suite uuid.UUID, cases []k.EvalCase) error {
	existing, err := q.EvalCases(ctx, suite)
	if err != nil {
		return err
	}
	byKey := map[string]uuid.UUID{}
	owned := map[uuid.UUID]bool{}
	for _, c := range existing {
		byKey[c.CaseKey] = c.ID
		owned[c.ID] = true
	}
	keep := make([]uuid.UUID, 0, len(cases))
	used := map[uuid.UUID]bool{}
	for _, c := range cases {
		var id uuid.UUID
		switch {
		case c.ID != "":
			id = ku(c.ID)
			if !owned[id] {
				return k.ErrInvalid
			}
		case c.CaseKey != "":
			id = byKey[c.CaseKey]
		}
		if id == uuid.Nil {
			id = uuid.New()
		}
		if used[id] {
			return k.ErrInvalid
		}
		used[id] = true
		_, err = q.EvalSaveCase(ctx, g.EvalSaveCaseParams{ID: id, SuiteID: suite, CaseKey: c.CaseKey, Query: c.Query, ExpectedEvidence: c.ExpectedEvidence,
			ExpectedLine: c.ExpectedLine, ExpectedHeading: c.ExpectedHeading, ExpectedTitle: c.ExpectedTitle, RequireFirst: c.RequireFirst, NoAnswer: c.NoAnswer, SortOrder: c.SortOrder})
		if err != nil {
			return err
		}
		keep = append(keep, id)
	}
	return q.EvalRemoveCases(ctx, g.EvalRemoveCasesParams{SuiteID: suite, KeepIds: keep})
}
func (r *KnowledgeRepository) DeleteEvalSuite(ctx context.Context, p k.Principal, id string) error {
	return r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		s, e := managedSuite(ctx, q, p, id)
		if e != nil {
			return e
		}
		return q.EvalDeleteSuite(ctx, s.ID)
	})
}
func evalRunSummary(ctx context.Context, q *g.Queries, id uuid.UUID) (k.EvalRunSummary, error) {
	var out k.EvalRunSummary
	row, e := q.EvalRun(ctx, id)
	if e != nil {
		return out, ke(e)
	}
	e = json.Unmarshal(row, &out)
	return out, e
}

// The 0026 JSON array remains valid for pending jobs and unjudged runs.
type judgedInputs struct {
	Cases         []k.EvalCase `json:"cases"`
	Judge         bool         `json:"judge"`
	Model         string       `json:"judge_model"`
	PromptVersion string       `json:"judge_prompt_version"`
}

func (r *KnowledgeRepository) CreateEvalRun(ctx context.Context, p k.Principal, id string, config k.EvalRunSummary) (out k.EvalRunSummary, err error) {
	err = r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		s, e := managedSuite(ctx, q, p, id)
		if e != nil {
			return e
		}
		if e = r.reconcileEvalJobs(ctx, q, tx, s.KbID, id); e != nil {
			return e
		}
		if config.TopK < 1 || config.TopK > 20 {
			return k.ErrInvalid
		}
		if config.JudgeEnabled && (config.JudgeModel == "" || config.JudgePromptVersion == "") {
			return k.ErrJudgeNotConfigured
		}
		cases, e := evalCases(ctx, q, s.ID)
		if e != nil {
			return e
		}
		if len(cases) == 0 {
			return k.ErrInvalid
		}
		var inputs any = cases
		if config.JudgeEnabled {
			inputs = judgedInputs{Cases: cases, Judge: true, Model: config.JudgeModel, PromptVersion: config.JudgePromptVersion}
		}
		raw, e := json.Marshal(inputs)
		if e != nil {
			return e
		}
		run, e := q.EvalInsertRun(ctx, g.EvalInsertRunParams{SuiteID: s.ID, KbID: s.KbID, TriggeredBy: ku(p.UserID), TopK: int32(config.TopK), MinScore: config.MinScore, EmbedModel: config.EmbedModel,
			OptimizerModel: config.OptimizerModel, TotalCases: int32(len(cases)), Inputs: raw,
			JudgeEnabled: config.JudgeEnabled, JudgeModel: config.JudgeModel, JudgePromptVersion: config.JudgePromptVersion})
		if errors.Is(e, pgx.ErrNoRows) {
			return k.ErrConflict
		}
		if e != nil {
			return e
		}
		if r.EvalQueue == nil {
			return k.ErrUnavailable
		}
		job, e := r.EvalQueue.InsertTx(ctx, tx, k.EvalJob{RunID: run.String(), Judge: config.JudgeEnabled}, nil)
		if e != nil {
			return e
		}
		jobID := job.Job.ID
		if e = q.EvalLinkJob(ctx, g.EvalLinkJobParams{ID: run, RiverJobID: &jobID}); e != nil {
			return e
		}
		out, e = evalRunSummary(ctx, q, run)
		return e
	})
	return
}
func (r *KnowledgeRepository) EvalRuns(ctx context.Context, p k.Principal, id string) (out []k.EvalRunSummary, err error) {
	err = r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		s, e := managedSuite(ctx, q, p, id)
		if e != nil {
			return e
		}
		if e = r.reconcileEvalJobs(ctx, q, tx, s.KbID, id); e != nil {
			return e
		}
		rows, e := q.EvalHistory(ctx, s.ID)
		if e != nil {
			return e
		}
		out = make([]k.EvalRunSummary, len(rows))
		for i, raw := range rows {
			if e = json.Unmarshal(raw, &out[i]); e != nil {
				return e
			}
		}
		return nil
	})
	return
}
func (r *KnowledgeRepository) EvalRun(ctx context.Context, p k.Principal, id string) (out k.EvalRunDetail, err error) {
	err = r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		run, e := evalRunSummary(ctx, q, ku(id))
		if e != nil {
			return e
		}
		if _, e = managedSuite(ctx, q, p, run.SuiteID); e != nil {
			return e
		}
		if run.Status == "pending" || run.Status == "running" {
			if e = r.reconcileEvalJobs(ctx, q, tx, ku(run.KBID), run.SuiteID); e != nil {
				return e
			}
		}
		out.Run, e = evalRunSummary(ctx, q, ku(id))
		if e != nil {
			return e
		}
		rows, e := q.EvalResults(ctx, ku(id))
		if e != nil {
			return e
		}
		out.Cases = make([]k.EvalRunCase, len(rows))
		for i, raw := range rows {
			if e = json.Unmarshal(raw, &out.Cases[i]); e != nil {
				return e
			}
		}
		return nil
	})
	return
}
func (r *KnowledgeRepository) StartEvalRun(ctx context.Context, id string) (out k.EvalWork, err error) {
	q := g.New(r.pool)
	row, e := q.EvalStartRun(ctx, ku(id))
	if errors.Is(e, pgx.ErrNoRows) {
		// A duplicate delivery must not fail a run another worker already claimed.
		if _, check := q.EvalRun(ctx, ku(id)); check == nil {
			return out, k.ErrConflict
		}
	}
	if e != nil {
		return out, ke(e)
	}
	out.TriggeredBy = row.TriggeredBy.String()
	out.Run = k.EvalRunSummary{ID: id, KBID: row.KbID.String(), SuiteID: row.SuiteID.String(), TopK: int(row.TopK), MinScore: row.MinScore, EmbedModel: row.EmbedModel,
		OptimizerModel: row.OptimizerModel, CauseBreakdown: map[string]int{}, Status: "running",
		JudgeEnabled: row.JudgeEnabled, JudgeModel: row.JudgeModel, JudgePromptVersion: row.JudgePromptVersion, VerdictBreakdown: map[string]int{}}
	if row.JudgeEnabled {
		var frozen judgedInputs
		if e = json.Unmarshal(row.Inputs, &frozen); e != nil {
			return out, e
		}
		if !frozen.Judge || frozen.Model != row.JudgeModel || frozen.PromptVersion != row.JudgePromptVersion {
			return out, k.ErrNotReady
		}
		out.Cases = frozen.Cases
	} else {
		e = json.Unmarshal(row.Inputs, &out.Cases)
	}
	out.Run.TotalCases = len(out.Cases)
	return out, e
}
func (r *KnowledgeRepository) FailEvalRun(ctx context.Context, id, code string) error {
	return g.New(r.pool).EvalFailRun(ctx, g.EvalFailRunParams{ID: ku(id), ErrorCode: code})
}
func (r *KnowledgeRepository) SaveEvalResult(ctx context.Context, p k.Principal, run k.EvalRunSummary, c k.EvalRunCase, terminal bool) error {
	return r.mutate(ctx, func(q *g.Queries, tx pgx.Tx) error {
		if _, e := managedSuite(ctx, q, p, run.SuiteID); e != nil {
			return e
		}
		raw, e := json.Marshal(c)
		if e != nil {
			return e
		}
		if e = q.EvalStoreResult(ctx, g.EvalStoreResultParams{RunID: ku(run.ID), SuiteID: ku(run.SuiteID), Result: raw}); e != nil {
			return e
		}
		counts, e := json.Marshal(run.CauseBreakdown)
		if e != nil {
			return e
		}
		verdicts, e := json.Marshal(run.VerdictBreakdown)
		if e != nil {
			return e
		}
		n, e := q.EvalUpdateProgress(ctx, g.EvalUpdateProgressParams{ID: ku(run.ID), NextStatus: run.Status, Terminal: terminal, ErrorCode: run.ErrorCode,
			AvgContextRelevance: run.AvgContextRelevance, ContextPrecision: run.ContextPrecision, SufficiencyRate: run.SufficiencyRate,
			JudgeAgreementRate: run.JudgeAgreementRate, JudgeErrorCount: int32(run.VerdictBreakdown["error"]), VerdictBreakdown: verdicts,
			PassedCases: int32(run.PassedCases), RecallAtK: run.RecallAtK, CitationAccuracy: run.CitationAccuracy, NoAnswerFpRate: run.NoAnswerFPRate, CauseBreakdown: counts})
		if e == nil && n != 1 {
			return k.ErrConflict
		}
		return e
	})
}

// A worker killed between claiming its River job and committing progress cannot
// run its cleanup. Reconcile terminal/pruned jobs before polling or requeueing.
func (r *KnowledgeRepository) reconcileEvalJobs(ctx context.Context, q *g.Queries, tx pgx.Tx, kb uuid.UUID, suite string) error {
	jobs, e := q.EvalActiveJobs(ctx, g.EvalActiveJobsParams{KbID: kb, SuiteID: kn(suite)})
	if e != nil {
		return e
	}
	for _, active := range jobs {
		if r.EvalQueue == nil {
			return k.ErrUnavailable
		}
		job, e := r.EvalQueue.JobGetTx(ctx, tx, active.JobID)
		if e != nil && !errors.Is(e, river.ErrNotFound) {
			return e
		}
		if job != nil {
			switch job.State {
			case rivertype.JobStateCancelled, rivertype.JobStateDiscarded, rivertype.JobStateCompleted:
			default:
				continue
			}
		}
		if e = q.EvalFailRun(ctx, g.EvalFailRunParams{ID: active.ID, ErrorCode: "job_interrupted"}); e != nil {
			return e
		}
	}
	return nil
}

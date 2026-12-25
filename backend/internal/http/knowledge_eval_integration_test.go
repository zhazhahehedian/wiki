package http

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func testEvalMigration(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	check := func(present bool) {
		var evalTables int
		var images bool
		err := db.QueryRowContext(ctx, `SELECT count(to_regclass(name)),to_regclass('knowledge_version_images') IS NOT NULL
 FROM unnest(ARRAY['knowledge_eval_suites','knowledge_eval_cases','knowledge_eval_runs','knowledge_eval_run_cases','knowledge_eval_run_summaries']) AS name`).Scan(&evalTables, &images)
		want := 0
		if present {
			want = 5
		}
		if err != nil || evalTables != want || !images {
			t.Fatal("eval migration", present, evalTables, images, err)
		}
	}
	check(true)
	if err := goose.DownToContext(ctx, db, ".", 25); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := goose.UpToContext(ctx, db, ".", 26); err != nil {
		t.Fatal(err)
	}
	check(true)
	t.Run("judge migration 27-26-27", func(t *testing.T) {
		// The parent test created one legacy KB before migrating to 0026.
		_, err := db.ExecContext(ctx, `
WITH u AS (INSERT INTO users(id) VALUES(gen_random_uuid()) RETURNING id),
s AS (INSERT INTO knowledge_eval_suites(kb_id,name,created_by)
      SELECT b.id,'legacy',u.id FROM knowledge_bases b CROSS JOIN u LIMIT 1 RETURNING *),
r AS (INSERT INTO knowledge_eval_runs(suite_id,kb_id,triggered_by,inputs,status,min_score,passed_cases,cause_breakdown)
      SELECT id,kb_id,created_by,'[]','completed',0.5,1,'{"passed":1}' FROM s RETURNING id)
INSERT INTO knowledge_eval_run_cases(run_id,seq,passed,primary_cause,case_snapshot,retrieval_info,stage_trace)
SELECT id,1,true,'passed','{"query":"legacy"}','{}','{}' FROM r`)
		if err != nil {
			t.Fatal(err)
		}
		for _, version := range []int64{27, 26, 27} {
			if version == 26 {
				err = goose.DownToContext(ctx, db, ".", version)
			} else {
				err = goose.UpToContext(ctx, db, ".", version)
			}
			if err != nil {
				t.Fatal(err)
			}
			var ok bool
			err = db.QueryRowContext(ctx, `SELECT r.status='completed' AND r.passed_cases=1 AND r.cause_breakdown='{"passed":1}'
 AND c.passed AND c.primary_cause='passed' AND c.case_snapshot->>'query'='legacy'
 AND (to_jsonb(r) ? 'judge_enabled')=$1 AND (to_jsonb(c) ? 'judge')=$1
 AND coalesce(to_jsonb(r)->>'judge_enabled','false')='false' AND to_jsonb(c)->>'judge' IS NULL
 FROM knowledge_eval_run_summaries r JOIN knowledge_eval_run_cases c ON c.run_id=r.id`, version == 27).Scan(&ok)
			if err != nil || !ok {
				t.Fatal("legacy evaluation lost at migration", version, err)
			}
		}
	})
}

func testEvalLifecycle(t *testing.T, ctx context.Context, pool *pgxpool.Pool, kb, owner, reader, admin string) {
	r := repo.NewKnowledgeRepository(pool, nil)
	embedding := &knowledgeFixtureEmbedder{}
	svc := k.New(r, nil, embedding, 0.5)
	workers := river.NewWorkers()
	river.AddWorker(workers, &k.EvalWorker{Service: svc})
	rc, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{k.EvalQueue: {MaxWorkers: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	route := func(user string) http.Handler {
		hash := sha256.Sum256([]byte("csrf"))
		auth := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{session: domain.Session{UserID: user, CSRFTokenHash: hash[:]}}, fakeUserResolver{user: domain.User{ID: user}})
		return NewCapabilityHubRouter(Handlers{Auth: auth, Knowledge: NewKnowledgeHandler(svc)})
	}
	ownerRoute, readerRoute, adminRoute := route(owner), route(reader), route(admin)
	const root = "/api/v1/knowledge"
	call := func(h http.Handler, method, path, body, mode string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, root+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if mode == "bearer" {
			req.Header.Set("Authorization", "Bearer kh_fixture")
		} else {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "fixture"})
		}
		if mode != "no-origin" {
			req.Header.Set("Origin", "https://app.example.test")
		}
		if mode != "no-csrf" {
			req.Header.Set(CSRFHeaderName, "csrf")
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}
	check := func(res *httptest.ResponseRecorder, want int, out any) {
		t.Helper()
		if res.Code != want {
			t.Fatalf("HTTP %d want %d: %s", res.Code, want, res.Body)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := "/bases/" + kb + "/eval-suites"
	check(call(ownerRoute, "GET", path, "", "bearer"), 401, nil)
	check(call(readerRoute, "GET", path, "", "session"), 403, nil)
	check(call(ownerRoute, "POST", path, `{"name":"test"}`, "no-csrf"), 403, nil)
	check(call(ownerRoute, "POST", path, `{"name":"test"}`, "no-origin"), 403, nil)
	fixture, err := k.EvaluationData.ReadFile("testdata/faq-evaluation.json")
	if err != nil {
		t.Fatal(err)
	}
	var suite k.EvalSuiteDetail
	body := `{"name":"FAQ","cases":` + string(fixture) + `}`
	check(call(ownerRoute, "POST", path, body, "session"), 200, &suite)
	if suite.CaseCount != 3 || suite.Cases[0].CaseKey != "faq-materials" || suite.Cases[0].ExpectedTitle != "faq.md" {
		t.Fatalf("fixture import: %+v", suite)
	}
	sp := "/eval-suites/" + suite.ID
	check(call(readerRoute, "GET", sp, "", "session"), 403, nil)
	// A KB owner in another library can read a company-visible KB but still
	// cannot manage its evaluations, including by supplying foreign case UUIDs.
	other, e := svc.SaveKB(ctx, k.Principal{UserID: reader}, "", k.KB{Name: "Reader's library", Visibility: "company"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Documents(ctx, k.Principal{UserID: owner}, other.ID); e != nil {
		t.Fatal(e)
	}
	otherPath := "/bases/" + other.ID + "/eval-suites"
	var otherSuite k.EvalSuiteDetail
	check(call(readerRoute, "POST", otherPath, body, "session"), 200, &otherSuite)
	check(call(ownerRoute, "GET", otherPath, "", "session"), 403, nil)
	check(call(ownerRoute, "POST", "/eval-suites/"+otherSuite.ID+"/runs", "", "session"), 403, nil)
	check(call(readerRoute, "PUT", "/eval-suites/"+otherSuite.ID, `{"name":"bad","cases":[{"id":"`+suite.Cases[0].ID+`","no_answer":true,"query":"test"}]}`, "session"), 400, nil)
	check(call(adminRoute, "GET", sp, "", "session"), 200, nil)
	check(call(readerRoute, "POST", sp+"/runs", "{}", "session"), 403, nil)
	check(call(readerRoute, "PUT", sp, body, "session"), 403, nil)
	check(call(readerRoute, "DELETE", sp, "", "session"), 403, nil)
	var trace k.EvalTraceResponse
	tp := "/bases/" + kb + "/eval-trace"
	searchBody := `{"knowledge_base_ids":["` + kb + `"],"query":"报销"}`
	res := call(ownerRoute, "POST", "/test-search", searchBody, "session")
	check(res, 200, nil)
	assertKnowledgeSearchWire(t, res.Body.Bytes())
	check(call(readerRoute, "POST", tp, `{"query":"报销"}`, "session"), 403, nil)
	check(call(ownerRoute, "POST", tp, `{"query":"报销"}`, "session"), 200, &trace)
	if trace.Passed != nil || trace.PrimaryCause != "traced" || len(trace.StageTrace.OriginalVectorCandidates) == 0 {
		t.Fatalf("trace %+v", trace)
	}
	check(call(ownerRoute, "POST", tp, `{"query":"请假","expected_title":"policy.md","expected_evidence":["发票"]}`, "session"), 200, &trace)
	probe := trace.StageTrace.TargetProbe
	if trace.PrimaryCause != "missed_vector_below_threshold" || probe == nil || !probe.ChunkFound || probe.OriginalVectorScore == nil || math.Abs(float64(*probe.OriginalVectorScore)-0.0001) > 0.0001 {
		t.Fatalf("target cosine probe %+v / %+v", trace, probe)
	}

	// Fail insertion after the run row was written. Both the snapshot and the
	// active-run conflict must roll back when River cannot accept it.
	r.EvalQueue = nil
	check(call(ownerRoute, "POST", sp+"/runs", "", "session"), 503, nil)
	var history []k.EvalRunSummary
	check(call(ownerRoute, "GET", sp+"/runs", "", "session"), 200, &history)
	if len(history) != 0 {
		t.Fatal("orphaned run")
	}
	r.EvalQueue = rc
	const judgedBody = `{"judge":true}`
	const judgedQuery = `{"query":"报销","judge":true}`
	var capabilities map[string]bool
	check(call(ownerRoute, "GET", "/eval-capabilities", "", "bearer"), 401, nil)
	check(call(ownerRoute, "GET", "/eval-capabilities", "", "session"), 200, &capabilities)
	if capabilities["judge"] {
		t.Fatal("unexpected judge capability")
	}
	for _, res := range []*httptest.ResponseRecorder{
		call(ownerRoute, "POST", sp+"/runs", judgedBody, "session"),
		call(ownerRoute, "POST", tp, judgedQuery, "session"),
	} {
		check(res, 409, nil)
		if !strings.Contains(res.Body.String(), "judge_not_configured") {
			t.Fatal(res.Body)
		}
	}
	var judgeCalls atomic.Int32
	var mode atomic.Value
	mode.Store("ok")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		call := judgeCalls.Add(1)
		switch mode.Load() {
		case "unsupported":
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"5"}}]}`))
			return
		case "partial":
			if call == 2 {
				http.Error(w, "fake upstream secret", 503)
				return
			}
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"length","logprobs":{"content":[{"top_logprobs":[{"token":"4","logprob":0}]}]}}]}`))
	}))
	defer upstream.Close()
	svc.Judge, e = k.NewJudgeModel(upstream.URL, "fixture", "old-model", 2)
	if e != nil {
		t.Fatal(e)
	}
	check(call(ownerRoute, "GET", "/eval-capabilities", "", "session"), 200, &capabilities)
	if !capabilities["judge"] {
		t.Fatal("judge capability unavailable")
	}
	check(call(readerRoute, "POST", tp, judgedQuery, "session"), 403, nil)
	check(call(readerRoute, "POST", sp+"/runs", judgedBody, "session"), 403, nil)
	check(call(ownerRoute, "POST", sp+"/runs", judgedBody, "no-csrf"), 403, nil)
	check(call(ownerRoute, "POST", tp, judgedQuery, "no-origin"), 403, nil)
	check(call(ownerRoute, "POST", "/test-search", searchBody, "session"), 200, nil)
	check(call(ownerRoute, "POST", tp, `{"query":"报销"}`, "session"), 200, nil)
	if judgeCalls.Load() != 0 {
		t.Fatal("implicit or unauthorized judge calls")
	}
	// Freeze a second suite, then replace the configured judge before the
	// worker starts. This job must fail without calling the new model.
	var driftSuite k.EvalSuiteDetail
	check(call(ownerRoute, "POST", path, `{"name":"drift","cases":[{"query":"报销"}]}`, "session"), 200, &driftSuite)
	var drift k.EvalRunSummary
	check(call(ownerRoute, "POST", "/eval-suites/"+driftSuite.ID+"/runs", judgedBody, "session"), 202, &drift)
	var frozen bool
	if e = pool.QueryRow(ctx, `SELECT (inputs->>'judge')::bool AND inputs->>'judge_model'='old-model'
 AND inputs->>'judge_prompt_version'=$2 AND inputs->'cases'->0->>'query'='报销'
 FROM knowledge_eval_runs WHERE id=$1`, drift.ID, k.JudgePromptVersion).Scan(&frozen); e != nil || !frozen {
		t.Fatal("judge config not frozen", e)
	}
	svc.Judge, e = k.NewJudgeModel(upstream.URL, "fixture", "fixture-judge", 2)
	if e != nil {
		t.Fatal(e)
	}
	// Simulate a lost worker whose River job was subsequently pruned.
	var interrupted k.EvalRunSummary
	check(call(readerRoute, "POST", "/eval-suites/"+otherSuite.ID+"/runs", "", "session"), 202, &interrupted)
	if _, e = pool.Exec(ctx, "DELETE FROM river_job WHERE id=(SELECT river_job_id FROM knowledge_eval_runs WHERE id=$1)", interrupted.ID); e != nil {
		t.Fatal(e)
	}
	var lost k.EvalRunDetail
	check(call(readerRoute, "GET", "/eval-runs/"+interrupted.ID, "", "session"), 200, &lost)
	if lost.Run.Status != "failed" || lost.Run.ErrorCode != "job_interrupted" {
		t.Fatal(lost.Run)
	}
	// A second run is now permitted. Revoke the KB before its job starts.
	check(call(readerRoute, "POST", "/eval-suites/"+otherSuite.ID+"/runs", "", "session"), 202, &interrupted)
	if e = r.DeleteKB(ctx, k.Principal{UserID: reader}, other.ID); e != nil {
		t.Fatal(e)
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() { responses <- call(ownerRoute, "POST", sp+"/runs", "", "session") }()
	}
	a, b := <-responses, <-responses
	if a.Code == 409 {
		a, b = b, a
	}
	var run k.EvalRunSummary
	check(a, 202, &run)
	check(b, 409, nil)
	if run.Status != "pending" || run.TopK != 5 || run.TotalCases != 3 {
		t.Fatal(run)
	}
	rp := "/eval-runs/" + run.ID
	check(call(readerRoute, "GET", rp, "", "session"), 403, nil)
	check(call(ownerRoute, "PUT", sp, `{"name":"edited","cases":[{"case_key":"new","query":"报销","no_answer":true}]}`, "session"), 200, nil)
	if err = rc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := rc.Stop(stop); err != nil {
			t.Error(err)
		}
	}()
	wait := func(path string) k.EvalRunDetail {
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
			var detail k.EvalRunDetail
			check(call(ownerRoute, "GET", path, "", "session"), 200, &detail)
			if detail.Run.Status == "completed" || detail.Run.Status == "failed" {
				return detail
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatal("River did not finish eval")
		return k.EvalRunDetail{}
	}
	d := wait(rp)
	driftResult := wait("/eval-runs/" + drift.ID)
	if driftResult.Run.Status != "failed" || driftResult.Run.ErrorCode != "knowledge_not_ready" || judgeCalls.Load() != 0 {
		t.Fatal("judge drift or unintended calls", driftResult.Run, judgeCalls.Load())
	}
	check(call(ownerRoute, "DELETE", "/eval-suites/"+driftSuite.ID, "", "session"), 200, nil)
	var code string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if e = pool.QueryRow(ctx, "SELECT error_code FROM knowledge_eval_runs WHERE id=$1", interrupted.ID).Scan(&code); e != nil {
			t.Fatal(e)
		}
		if code != "" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if code != "knowledge_forbidden" {
		t.Fatalf("worker did not reject deleted KB: %q", code)
	}
	if d.Run.Status != "completed" || len(d.Cases) != 3 || d.Cases[0].CaseSnapshot.CaseKey != "faq-materials" || d.Cases[0].CaseID != "" || d.Cases[0].StageTrace.OriginalQuery == "" || d.Run.CauseBreakdown["target_document_missing"] != 2 || d.Run.PassedCases != 1 {
		t.Fatalf("frozen report %+v", d)
	}
	var summaries []k.EvalSuiteSummary
	check(call(adminRoute, "GET", path, "", "session"), 200, &summaries)
	if len(summaries) != 1 || summaries[0].LatestRun == nil || summaries[0].LatestRun.ID != run.ID {
		t.Fatal(summaries)
	}
	check(call(ownerRoute, "POST", sp+"/runs", `{"top_k":2}`, "session"), 202, &run)
	d = wait("/eval-runs/" + run.ID)
	if d.Run.TopK != 2 || d.Run.NoAnswerFPRate != 1 || d.Run.CauseBreakdown["false_positive_vector_too_loose"] != 1 {
		t.Fatal(d.Run)
	}
	check(call(ownerRoute, "GET", sp+"/runs", "", "session"), 200, &history)
	if len(history) != 2 || history[0].ID != run.ID {
		t.Fatal(history)
	}
	check(call(ownerRoute, "PUT", sp, `{"name":"smoke","cases":[{"query":"报销"}]}`, "session"), 200, nil)
	check(call(ownerRoute, "POST", sp+"/runs", "", "session"), 202, &run)
	d = wait("/eval-runs/" + run.ID)
	if d.Run.PassedCases != 1 || d.Run.RecallAtK != 1 || d.Run.CitationAccuracy != 1 {
		t.Fatal(d.Run)
	}
	if d.Run.JudgeEnabled || d.Run.JudgeErrorCount != nil || d.Cases[0].Judge != nil || judgeCalls.Load() != 0 {
		t.Fatal("judge disabled", d.Run)
	}
	var single k.EvalTraceResponse
	check(call(adminRoute, "POST", tp, judgedQuery, "session"), 200, &single)
	if single.Passed != nil || single.Judge == nil || single.Judge.Verdict != "judge_only" || single.Judge.Sufficiency.Score != 4 {
		t.Fatal(single.Judge)
	}
	for _, scenario := range []string{"unsupported", "partial", "ok"} {
		mode.Store(scenario)
		judgeCalls.Store(0)
		var queued k.EvalRunSummary
		check(call(ownerRoute, "POST", sp+"/runs", judgedBody, "session"), 202, &queued)
		got := wait("/eval-runs/" + queued.ID)
		if !got.Run.JudgeEnabled || got.Run.JudgeModel != "fixture-judge" || got.Run.JudgePromptVersion != k.JudgePromptVersion {
			t.Fatal(got.Run)
		}
		if scenario == "unsupported" {
			if got.Run.Status != "failed" || got.Run.ErrorCode != "judge_logprobs_unsupported" || len(got.Cases) != 0 || judgeCalls.Load() != 1 {
				t.Fatal("expected failed preflight", got.Run)
			}
			check(call(ownerRoute, "POST", tp, judgedQuery, "session"), 502, nil)
			continue
		}
		if got.Run.Status != "completed" || len(got.Cases) != 1 || got.Run.RecallAtK != d.Run.RecallAtK || got.Run.NoAnswerFPRate != d.Run.NoAnswerFPRate || got.Run.CitationAccuracy != d.Run.CitationAccuracy || got.Run.PassedCases != d.Run.PassedCases || !reflect.DeepEqual(got.Run.CauseBreakdown, d.Run.CauseBreakdown) || got.Cases[0].PrimaryCause != d.Cases[0].PrimaryCause {
			t.Fatal("judge changed rules", got.Run, d.Run)
		}
		result := got.Cases[0].Judge
		if result == nil || got.Run.JudgeErrorCount == nil || len(result.Relevance) != len(got.Cases[0].Matches) || int(judgeCalls.Load()) != 2+len(result.Relevance) {
			t.Fatal("judge data missing", result)
		}
		if scenario == "partial" {
			if result.Status != "error" || *got.Run.JudgeErrorCount != 1 || got.Run.VerdictBreakdown["error"] != 1 || got.Run.SufficiencyRate != nil || got.Run.JudgeAgreementRate != nil {
				t.Fatal("partial judge failure", got.Run)
			}
		} else if result.Status != "ok" || result.Verdict != "agree" || result.Sufficiency.Distribution[4] != 1 || got.Run.VerdictBreakdown["agree"] != 1 || *got.Run.JudgeErrorCount != 0 || *got.Run.AvgContextRelevance != 0.75 || *got.Run.ContextPrecision != 1 || *got.Run.SufficiencyRate != 1 || *got.Run.JudgeAgreementRate != 1 {
			t.Fatal("judge scores", got.Run, result)
		}
	}
	embedding.fail.Store(true)
	check(call(ownerRoute, "POST", sp+"/runs", "", "session"), 202, &run)
	d = wait("/eval-runs/" + run.ID)
	if d.Run.Status != "failed" || d.Run.ErrorCode != "execution_error" || len(d.Cases) != 1 || d.Cases[0].PrimaryCause != "execution_error" {
		t.Fatal(d.Run)
	}
	check(call(ownerRoute, "DELETE", sp, "", "session"), 200, nil)
	check(call(ownerRoute, "GET", sp, "", "session"), 404, nil)
	check(call(ownerRoute, "GET", rp, "", "session"), 404, nil)
}

func assertKnowledgeSearchWire(t *testing.T, raw []byte) {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 3 || body["matches"] == nil || body["retrieval"] == nil || body["request_id"] == nil {
		t.Fatal("unexpected search response schema")
	}
	var info map[string]json.RawMessage
	if err := json.Unmarshal(body["retrieval"], &info); err != nil || len(info) != 4 || info["strategy"] == nil || info["rewrite"] == nil || info["rerank"] == nil || info["warnings"] == nil {
		t.Fatal("unexpected retrieval schema", err)
	}
}

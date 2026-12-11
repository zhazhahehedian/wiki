package http

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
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

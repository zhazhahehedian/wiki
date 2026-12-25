-- name: EvalInsertSuite :one
INSERT INTO knowledge_eval_suites(kb_id,name,description,created_by) VALUES($1,$2,$3,$4) RETURNING id;

-- name: EvalLockSuite :one
SELECT * FROM knowledge_eval_suites WHERE id=$1 AND deleted_at IS NULL FOR UPDATE;

-- name: EvalSummaries :many
SELECT s.id,s.kb_id,s.name,s.description,s.updated_at,
 (SELECT count(*)::int FROM knowledge_eval_cases c WHERE c.suite_id=s.id) AS case_count,
 coalesce((SELECT to_jsonb(r) FROM knowledge_eval_run_summaries r WHERE r.suite_id=s.id
 ORDER BY r.created_at DESC,r.id LIMIT 1),'null'::jsonb)::jsonb AS latest_run
FROM knowledge_eval_suites s WHERE s.kb_id=$1 AND s.deleted_at IS NULL
AND (sqlc.narg(suite_id)::uuid IS NULL OR s.id=sqlc.narg(suite_id)) ORDER BY s.updated_at DESC,s.id;

-- name: EvalUpdateSuite :exec
UPDATE knowledge_eval_suites SET name=$2,description=$3,updated_at=now() WHERE id=$1;

-- name: EvalDeleteSuite :exec
UPDATE knowledge_eval_suites SET deleted_at=now() WHERE id=$1;

-- name: EvalCases :many
SELECT * FROM knowledge_eval_cases WHERE suite_id=$1 ORDER BY sort_order,id;

-- name: EvalSaveCase :one
INSERT INTO knowledge_eval_cases(id,suite_id,case_key,query,expected_title,expected_evidence,expected_line,expected_heading,require_first,no_answer,sort_order)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
ON CONFLICT(id) DO UPDATE SET case_key=excluded.case_key,query=excluded.query,expected_title=excluded.expected_title,
expected_evidence=excluded.expected_evidence,expected_line=excluded.expected_line,expected_heading=excluded.expected_heading,
require_first=excluded.require_first,no_answer=excluded.no_answer,sort_order=excluded.sort_order,updated_at=now()
WHERE knowledge_eval_cases.suite_id=excluded.suite_id RETURNING id;

-- name: EvalRemoveCases :exec
DELETE FROM knowledge_eval_cases WHERE suite_id=$1 AND NOT (id=ANY(sqlc.arg(keep_ids)::uuid[]));

-- name: EvalInsertRun :one
INSERT INTO knowledge_eval_runs(suite_id,kb_id,triggered_by,top_k,min_score,embed_model,optimizer_model,total_cases,inputs,
    judge_enabled,judge_model,judge_prompt_version)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
ON CONFLICT (suite_id) WHERE status IN ('pending','running') DO NOTHING RETURNING id;

-- name: EvalHistory :many
SELECT to_jsonb(r)::jsonb AS summary FROM knowledge_eval_run_summaries r WHERE suite_id=$1 ORDER BY created_at DESC,id LIMIT 20;

-- name: EvalRun :one
SELECT to_jsonb(r)::jsonb AS summary FROM knowledge_eval_run_summaries r JOIN knowledge_eval_suites s ON s.id=r.suite_id
WHERE r.id=$1 AND s.deleted_at IS NULL;

-- name: EvalResults :many
SELECT to_jsonb(c)::jsonb AS result FROM knowledge_eval_run_cases c WHERE run_id=$1 ORDER BY seq;

-- name: EvalStartRun :one
UPDATE knowledge_eval_runs SET status='running',started_at=now() WHERE knowledge_eval_runs.id=$1 AND status='pending'
AND EXISTS (SELECT 1 FROM knowledge_eval_suites s WHERE s.id=knowledge_eval_runs.suite_id AND s.deleted_at IS NULL)
RETURNING kb_id,suite_id,triggered_by,top_k,min_score,embed_model,optimizer_model,inputs,
    judge_enabled,judge_model,judge_prompt_version;

-- name: EvalStoreResult :exec
INSERT INTO knowledge_eval_run_cases(run_id,seq,case_id,case_snapshot,passed,primary_cause,contributing_factors,summary,retrieval_info,stage_trace,matches,duration_ms,judge)
SELECT sqlc.arg(run_id)::uuid,r.seq,c.id,r.case_snapshot,r.passed,r.primary_cause,r.contributing_factors,r.summary,r.retrieval_info,r.stage_trace,r.matches,r.duration_ms,r.judge
FROM jsonb_populate_record(NULL::knowledge_eval_run_cases,sqlc.arg(result)::jsonb - 'id') AS r
LEFT JOIN knowledge_eval_cases c ON c.id=r.case_id AND c.suite_id=sqlc.arg(suite_id)::uuid;

-- name: EvalUpdateProgress :execrows
UPDATE knowledge_eval_runs SET status=sqlc.arg(next_status),finished_at=CASE WHEN sqlc.arg(terminal)::boolean THEN now() ELSE NULL END,
error_code=sqlc.arg(error_code),passed_cases=$2,recall_at_k=$3,
citation_accuracy=$4,no_answer_fp_rate=$5,cause_breakdown=$6,
avg_context_relevance=sqlc.narg(avg_context_relevance),context_precision=sqlc.narg(context_precision),
sufficiency_rate=sqlc.narg(sufficiency_rate),judge_agreement_rate=sqlc.narg(judge_agreement_rate),
judge_error_count=sqlc.arg(judge_error_count),verdict_breakdown=sqlc.arg(verdict_breakdown),
inputs=CASE WHEN sqlc.arg(terminal) THEN '[]'::jsonb ELSE inputs END WHERE id=$1 AND status='running';

-- name: EvalFailRun :exec
UPDATE knowledge_eval_runs SET status='failed',finished_at=now(),error_code=$2,inputs='[]'
WHERE id=$1 AND status IN ('running','pending');

-- name: EvalLinkJob :exec
UPDATE knowledge_eval_runs SET river_job_id=$2 WHERE id=$1;

-- name: EvalActiveJobs :many
SELECT id,coalesce(river_job_id,0)::bigint AS job_id FROM knowledge_eval_runs
WHERE kb_id=$1 AND status IN ('pending','running')
AND (sqlc.narg(suite_id)::uuid IS NULL OR suite_id=sqlc.narg(suite_id));

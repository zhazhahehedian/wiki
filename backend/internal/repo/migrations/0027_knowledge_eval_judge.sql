-- +goose Up
ALTER TABLE knowledge_eval_runs
    ADD COLUMN judge_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN judge_model text NOT NULL DEFAULT '',
    ADD COLUMN judge_prompt_version text NOT NULL DEFAULT '',
    ADD COLUMN avg_context_relevance double precision,
    ADD COLUMN context_precision double precision,
    ADD COLUMN sufficiency_rate double precision,
    ADD COLUMN judge_agreement_rate double precision,
    ADD COLUMN judge_error_count int NOT NULL DEFAULT 0,
    ADD COLUMN verdict_breakdown jsonb NOT NULL DEFAULT '{}';
ALTER TABLE knowledge_eval_run_cases ADD COLUMN judge jsonb;

DROP VIEW knowledge_eval_run_summaries;
CREATE VIEW knowledge_eval_run_summaries AS
SELECT id,suite_id,kb_id,status,top_k,min_score,embed_model,optimizer_model,total_cases,passed_cases,
       recall_at_k,citation_accuracy,no_answer_fp_rate,cause_breakdown,error_code,started_at,finished_at,created_at,
       judge_enabled,judge_model,judge_prompt_version,avg_context_relevance,context_precision,
       sufficiency_rate,judge_agreement_rate,
       CASE WHEN judge_enabled THEN judge_error_count END AS judge_error_count,verdict_breakdown
FROM knowledge_eval_runs;

-- +goose Down
DROP VIEW knowledge_eval_run_summaries;
CREATE VIEW knowledge_eval_run_summaries AS
SELECT id,suite_id,kb_id,status,top_k,min_score,embed_model,optimizer_model,total_cases,passed_cases,
       recall_at_k,citation_accuracy,no_answer_fp_rate,cause_breakdown,error_code,started_at,finished_at,created_at
FROM knowledge_eval_runs;

ALTER TABLE knowledge_eval_run_cases DROP COLUMN judge;
ALTER TABLE knowledge_eval_runs
    DROP COLUMN judge_enabled,
    DROP COLUMN judge_model,
    DROP COLUMN judge_prompt_version,
    DROP COLUMN avg_context_relevance,
    DROP COLUMN context_precision,
    DROP COLUMN sufficiency_rate,
    DROP COLUMN judge_agreement_rate,
    DROP COLUMN judge_error_count,
    DROP COLUMN verdict_breakdown;

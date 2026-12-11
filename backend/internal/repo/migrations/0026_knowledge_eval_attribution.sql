-- +goose Up
CREATE TABLE knowledge_eval_suites (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kb_id uuid NOT NULL REFERENCES knowledge_bases(id),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    description text NOT NULL DEFAULT '',
    created_by uuid NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE INDEX knowledge_eval_suite_base ON knowledge_eval_suites(kb_id,updated_at DESC) WHERE deleted_at IS NULL;

CREATE TABLE knowledge_eval_cases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    suite_id uuid NOT NULL REFERENCES knowledge_eval_suites(id) ON DELETE CASCADE,
    case_key text NOT NULL DEFAULT '',
    query text NOT NULL CHECK (length(query) BETWEEN 1 AND 4000),
    expected_title text NOT NULL DEFAULT '',
    expected_evidence text[] NOT NULL DEFAULT '{}',
    expected_line int NOT NULL DEFAULT 0 CHECK (expected_line >= 0),
    expected_heading text NOT NULL DEFAULT '',
    require_first boolean NOT NULL DEFAULT false,
    no_answer boolean NOT NULL DEFAULT false,
    sort_order int NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX knowledge_eval_case_order ON knowledge_eval_cases(suite_id,sort_order,id);

CREATE TABLE knowledge_eval_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    suite_id uuid NOT NULL REFERENCES knowledge_eval_suites(id) ON DELETE CASCADE,
    kb_id uuid NOT NULL REFERENCES knowledge_bases(id),
    triggered_by uuid NOT NULL REFERENCES users(id),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','completed','failed')),
    top_k int NOT NULL DEFAULT 5 CHECK (top_k BETWEEN 1 AND 20),
    min_score real NOT NULL,
    embed_model text NOT NULL DEFAULT '',
    optimizer_model text NOT NULL DEFAULT '',
    total_cases int NOT NULL DEFAULT 0,
    passed_cases int NOT NULL DEFAULT 0,
    recall_at_k double precision NOT NULL DEFAULT 0,
    citation_accuracy double precision NOT NULL DEFAULT 0,
    no_answer_fp_rate double precision NOT NULL DEFAULT 0,
    cause_breakdown jsonb NOT NULL DEFAULT '{}',
    error_code text NOT NULL DEFAULT '',
    started_at timestamptz,
    finished_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    river_job_id bigint,
    inputs jsonb NOT NULL
);
CREATE UNIQUE INDEX knowledge_eval_active_run ON knowledge_eval_runs(suite_id) WHERE status IN ('pending','running');
CREATE INDEX knowledge_eval_history ON knowledge_eval_runs(suite_id,created_at DESC,id);

CREATE VIEW knowledge_eval_run_summaries AS
SELECT id,suite_id,kb_id,status,top_k,min_score,embed_model,optimizer_model,total_cases,passed_cases,
       recall_at_k,citation_accuracy,no_answer_fp_rate,cause_breakdown,error_code,started_at,finished_at,created_at
FROM knowledge_eval_runs;

CREATE TABLE knowledge_eval_run_cases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id uuid NOT NULL REFERENCES knowledge_eval_runs(id) ON DELETE CASCADE,
    case_id uuid REFERENCES knowledge_eval_cases(id) ON DELETE SET NULL,
    case_snapshot jsonb NOT NULL,
    passed boolean NOT NULL,
    primary_cause text NOT NULL,
    contributing_factors text[] NOT NULL DEFAULT '{}',
    summary text NOT NULL DEFAULT '',
    retrieval_info jsonb NOT NULL,
    stage_trace jsonb NOT NULL,
    matches jsonb NOT NULL DEFAULT '[]',
    duration_ms bigint NOT NULL DEFAULT 0,
    seq int NOT NULL,
    UNIQUE(run_id,seq)
);

-- +goose Down
DROP TABLE knowledge_eval_run_cases;
DROP VIEW knowledge_eval_run_summaries;
DROP TABLE knowledge_eval_runs;
DROP TABLE knowledge_eval_cases;
DROP TABLE knowledge_eval_suites;

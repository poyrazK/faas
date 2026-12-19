-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261217222500. Metadata only. No capture or provider credentials.
CREATE TABLE IF NOT EXISTS outbound_ai_task_studies (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    task_type text NOT NULL CHECK (task_type ~ '^[a-z][a-z0-9_-]{0,47}$'),
    control_route uuid NOT NULL,
    candidate_route uuid NOT NULL,
    control_revision timestamptz NOT NULL,
    candidate_revision timestamptz NOT NULL,
    min_completion_percent integer NOT NULL CHECK (min_completion_percent BETWEEN 1 AND 100),
    min_quality_percent integer NOT NULL CHECK (min_quality_percent BETWEEN 1 AND 100),
    max_p95_ms bigint NOT NULL CHECK (max_p95_ms BETWEEN 1 AND 604800000),
    deadline_minutes integer NOT NULL CHECK (deadline_minutes BETWEEN 1 AND 10080),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (control_route <> candidate_route),
    UNIQUE (id, app_id)
);
CREATE INDEX IF NOT EXISTS outbound_ai_study_scope ON outbound_ai_task_studies (account_id,app_id,created_at);

-- One row per logical task. Cost and call counts advance in the gateway's
-- lease-keyed settlement transaction, even after the outcome arrives.
CREATE TABLE IF NOT EXISTS outbound_ai_tasks (
    app_id uuid NOT NULL,
    study_id uuid NOT NULL,
    task_id uuid NOT NULL,
    trace_id text NOT NULL UNIQUE,
    candidate boolean NOT NULL,
    started_at timestamptz NOT NULL DEFAULT now(),
    event_id uuid,
    completed boolean,
    quality_passed boolean,
    reported_at timestamptz,
    calls bigint NOT NULL DEFAULT 0,
    attempts bigint NOT NULL DEFAULT 0,
    failed_calls bigint NOT NULL DEFAULT 0,
    cost_millicents bigint NOT NULL DEFAULT 0,
    uncertain boolean NOT NULL DEFAULT false,
    off_route boolean NOT NULL DEFAULT false,
    first_call_at timestamptz,
    model text,
    prompt_id uuid,
    prompt_version integer,
    deployment_id uuid,
    -- A task ID (often a stable ticket ID) may be in several of an app's
    -- studies; each study keeps its own row and outcome.
    PRIMARY KEY (study_id,task_id),
    UNIQUE (study_id,event_id),
    FOREIGN KEY (study_id,app_id) REFERENCES outbound_ai_task_studies(id,app_id) ON DELETE CASCADE,
    CHECK ((event_id IS NULL) = (reported_at IS NULL) AND
           (event_id IS NULL) = (completed IS NULL) AND
           (completed IS TRUE) = (quality_passed IS NOT NULL)),
    CHECK (calls >= 0 AND attempts >= 0 AND failed_calls BETWEEN 0 AND calls AND cost_millicents >= 0)
);
CREATE INDEX IF NOT EXISTS outbound_ai_tasks_study ON outbound_ai_tasks (study_id,started_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE outbound_ai_tasks, outbound_ai_task_studies;

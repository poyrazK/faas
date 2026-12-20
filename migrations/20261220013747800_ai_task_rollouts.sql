-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261217234800. Independent of the observational task study tables.
CREATE TABLE IF NOT EXISTS outbound_ai_rollouts (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    config jsonb NOT NULL,
    prompt_name text NOT NULL,
    control_revision timestamptz NOT NULL,
    candidate_revision timestamptz NOT NULL,
    starts_at timestamptz NOT NULL DEFAULT now(),
    closes_at timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running','stopped','promoted')),
    reason text NOT NULL DEFAULT '',
    revision bigint NOT NULL DEFAULT 1,
    decided_at timestamptz,
    -- Tasks with a row, bounded by the enrollment cap; tasks past it are
    -- served untracked, so a busy app never sees the cap as a failure.
    enrolled integer NOT NULL DEFAULT 0 CHECK (enrolled >= 0)
);
CREATE INDEX IF NOT EXISTS outbound_ai_rollouts_app ON outbound_ai_rollouts(account_id,app_id,starts_at);

CREATE TABLE IF NOT EXISTS outbound_ai_rollout_tasks (
    rollout_id uuid NOT NULL REFERENCES outbound_ai_rollouts(id) ON DELETE CASCADE,
    task_id uuid NOT NULL,
    arm text NOT NULL CHECK (arm IN ('control','candidate','normal','promoted')),
    trace_id text NOT NULL UNIQUE,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    event_id uuid,
    reported_at timestamptz,
    completed boolean,
    quality_passed boolean,
    PRIMARY KEY (rollout_id,task_id),
    UNIQUE(rollout_id,event_id),
    CHECK ((event_id IS NULL) = (reported_at IS NULL) AND (completed IS NULL) = (reported_at IS NULL)
           AND (completed IS TRUE) = (quality_passed IS NOT NULL))
);

-- A logical model call may settle several targets before a final response.
CREATE TABLE IF NOT EXISTS outbound_ai_rollout_calls (
    id uuid PRIMARY KEY,
    rollout_id uuid NOT NULL,
    task_id uuid NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    status integer,
    FOREIGN KEY(rollout_id,task_id) REFERENCES outbound_ai_rollout_tasks(rollout_id,task_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS outbound_ai_rollout_call_task ON outbound_ai_rollout_calls(rollout_id,task_id,started_at);

CREATE TABLE IF NOT EXISTS outbound_ai_rollout_charges (
    lease_id uuid PRIMARY KEY,
    call_id uuid NOT NULL REFERENCES outbound_ai_rollout_calls(id) ON DELETE CASCADE,
    target_position integer NOT NULL,
    integration_id uuid NOT NULL,
    model text NOT NULL,
    cost_millicents bigint NOT NULL CHECK(cost_millicents >= 0),
    attempts integer NOT NULL,
    failed boolean NOT NULL,
    uncertain boolean NOT NULL
);
CREATE INDEX IF NOT EXISTS outbound_ai_rollout_charge_call ON outbound_ai_rollout_charges(call_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE outbound_ai_rollout_charges, outbound_ai_rollout_calls, outbound_ai_rollout_tasks, outbound_ai_rollouts;

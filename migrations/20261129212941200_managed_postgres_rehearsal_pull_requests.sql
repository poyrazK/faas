-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_rehearsal_pull_requests (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    binding_id uuid NOT NULL,
    pr_number bigint NOT NULL CHECK (pr_number > 0),
    base_sha text NOT NULL DEFAULT '',
    head_sha text NOT NULL DEFAULT '',
    attempt_id uuid,
    opted_in boolean NOT NULL DEFAULT false,
    status text NOT NULL DEFAULT 'checking'
        CHECK (status IN ('checking', 'stale', 'waiting', 'queued', 'running', 'passed', 'failed', 'blocked', 'skipped', 'expired')),
    code text NOT NULL DEFAULT '',
    published text NOT NULL DEFAULT '',
    next_poll_at timestamptz DEFAULT now(),
    lease_id uuid,
    lease_until timestamptz,
    attempt_namespace uuid NOT NULL DEFAULT gen_random_uuid(),
    wake_version bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (app_id, binding_id, pr_number)
);

CREATE INDEX IF NOT EXISTS managed_postgres_rehearsal_pr_due
    ON managed_postgres_rehearsal_pull_requests (next_poll_at)
    WHERE next_poll_at IS NOT NULL;

-- +goose Down
DROP TABLE managed_postgres_rehearsal_pull_requests;

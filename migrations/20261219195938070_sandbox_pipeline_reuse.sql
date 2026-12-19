-- filename: 20261219195938070_sandbox_pipeline_reuse.sql
-- migration-compat: expand
-- Workflow receipts outlive the source job. Only executed rows can seed reuse.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_pipeline_reuse (
    event_name text PRIMARY KEY,
    receipt_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
    run_id uuid NOT NULL REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    step_name text NOT NULL,
    generation integer NOT NULL CHECK (generation >= 0),
    job_id uuid NOT NULL,
    mode text NOT NULL CHECK (mode IN ('executed','joined','reused')),
    fingerprint text NOT NULL CHECK (length(fingerprint) = 64),
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 86400),
    decision jsonb NOT NULL,
    delivered boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, generation, step_name)
);
CREATE INDEX IF NOT EXISTS sandbox_pipeline_reuse_lookup_idx ON sandbox_pipeline_reuse
    (account_id,app_id,fingerprint,created_at DESC) WHERE mode='executed';
CREATE INDEX IF NOT EXISTS sandbox_pipeline_reuse_followers_idx ON sandbox_pipeline_reuse
    (account_id,job_id) WHERE mode='joined' AND NOT delivered;

-- +goose Down
DROP TABLE IF EXISTS sandbox_pipeline_reuse;

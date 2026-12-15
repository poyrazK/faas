-- filename: 20261208094833100_sandbox_jobs.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_jobs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sandbox_id uuid NOT NULL UNIQUE REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    idempotency_key text NOT NULL CHECK (octet_length(idempotency_key) BETWEEN 1 AND 128),
    request jsonb NOT NULL,
    progress jsonb NOT NULL DEFAULT '{}',
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'ready', 'starting', 'running', 'archiving', 'saving_archive', 'closing', 'succeeded', 'failed', 'cancelled')),
    cancel_requested boolean NOT NULL DEFAULT false,
    lease_token text,
    lease_until timestamptz,
    next_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    UNIQUE (account_id, idempotency_key),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL))
);

CREATE INDEX IF NOT EXISTS sandbox_jobs_runnable_idx ON sandbox_jobs (next_at, id)
    WHERE state NOT IN ('succeeded', 'failed', 'cancelled');
CREATE INDEX IF NOT EXISTS sandbox_jobs_expiry_idx ON sandbox_jobs (expires_at)
    WHERE state IN ('succeeded', 'failed', 'cancelled');

-- +goose Down
DROP TABLE sandbox_jobs;

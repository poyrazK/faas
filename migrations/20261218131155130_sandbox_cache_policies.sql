-- filename: 20261218131155130_sandbox_cache_policies.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_job_cache_entries ADD COLUMN restore_until timestamptz;

CREATE TABLE sandbox_cache_policies (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    policy jsonb NOT NULL CHECK (jsonb_typeof(policy) = 'object'),
    next_check_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sandbox_cache_policies_due_idx ON sandbox_cache_policies (next_check_at, account_id);

-- +goose Down
DROP TABLE IF EXISTS sandbox_cache_policies;
ALTER TABLE sandbox_job_cache_entries DROP COLUMN IF EXISTS restore_until;

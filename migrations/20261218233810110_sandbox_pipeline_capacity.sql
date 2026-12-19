-- filename: 20261218233810110_sandbox_pipeline_capacity.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE sandbox_dispatch_turns (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    stage_at timestamptz,
    session_at timestamptz
);
ALTER TABLE sandbox_workflow_stages
    ADD COLUMN capacity_since timestamptz,
    ADD COLUMN capacity_rechecks integer NOT NULL DEFAULT 0,
    ADD COLUMN capacity_reason text;

-- +goose Down
ALTER TABLE sandbox_workflow_stages
    DROP COLUMN IF EXISTS capacity_reason,
    DROP COLUMN IF EXISTS capacity_rechecks,
    DROP COLUMN IF EXISTS capacity_since;
DROP TABLE IF EXISTS sandbox_dispatch_turns;

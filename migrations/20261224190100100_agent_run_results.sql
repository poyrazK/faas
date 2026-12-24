-- filename: 20261224190100100_agent_run_results.sql
-- migration-compat: expand

-- +goose Up
-- The new columns and the replaced CHECK lock each table briefly: nullable
-- columns rewrite nothing, and the constraints are added NOT VALID and
-- validated separately.
SET LOCAL lock_timeout = '5s';
-- ADR-20261224190100: a version may require its runs' result.json to match a
-- JSON Schema.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS result_schema jsonb
    CHECK (result_schema IS NULL OR jsonb_typeof(result_schema) = 'object');
-- One run may ask for its own model spend cap in place of its version's.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS requested_ai_budget_millicents bigint
    CHECK (requested_ai_budget_millicents IS NULL OR requested_ai_budget_millicents > 0);
-- Set when outboundd refuses a call for the cap, and cleared when a later
-- call fits after all.
ALTER TABLE agent_run_ai_spend ADD COLUMN IF NOT EXISTS refused_at timestamptz;
COMMENT ON COLUMN agent_run_ai_spend.refused_at IS
    'ADR-20261224190100: the run''s latest model call was refused by its spend cap.';
-- +goose StatementBegin
DO $do$
BEGIN
    IF position('''github_review''' IN (SELECT pg_get_constraintdef(oid) FROM pg_constraint
        WHERE conrelid = 'agent_deliveries'::regclass AND conname = 'agent_deliveries_destination_check')) = 0 THEN
        ALTER TABLE agent_deliveries DROP CONSTRAINT agent_deliveries_destination_check;
        ALTER TABLE agent_deliveries ADD CONSTRAINT agent_deliveries_destination_check
            CHECK (destination IN ('github_comment', 'bucket', 'email',
                'github_review', 'github_check', 'github_pull_request')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid = 'agent_deliveries'::regclass AND conname = 'agent_deliveries_github_result_check') THEN
        ALTER TABLE agent_deliveries ADD CONSTRAINT agent_deliveries_github_result_check CHECK (
            (destination NOT IN ('github_review', 'github_check')
                OR (installation_id IS NOT NULL AND repository IS NOT NULL AND number IS NOT NULL))
            AND (destination <> 'github_pull_request'
                OR (installation_id IS NOT NULL AND repository IS NOT NULL))) NOT VALID;
    END IF;
END;
$do$;
-- +goose StatementEnd
ALTER TABLE agent_deliveries VALIDATE CONSTRAINT agent_deliveries_destination_check;
ALTER TABLE agent_deliveries VALIDATE CONSTRAINT agent_deliveries_github_result_check;

-- +goose Down
-- Forward-only: keep recorded results.
SELECT 1;

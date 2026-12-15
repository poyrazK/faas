-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = '10min';

-- A later migration replaces the v2 capture-source constraint with v3.
-- +goose StatementBegin
DO $install$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_performance_snapshots'::regclass AND conname = 'release_performance_snapshots_capture_source_v2_check') THEN
        ALTER TABLE release_performance_snapshots VALIDATE CONSTRAINT release_performance_snapshots_capture_source_v2_check;
    END IF;
END;
$install$;
-- +goose StatementEnd
ALTER TABLE release_performance_snapshots VALIDATE CONSTRAINT release_performance_snapshots_evidence_status_v2_check;
ALTER TABLE release_performance_snapshots
    DROP CONSTRAINT IF EXISTS release_performance_snapshots_capture_source_check,
    DROP CONSTRAINT IF EXISTS release_performance_snapshots_evidence_status_check;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('release_performance_snapshots_rollout_stage_idx') AND NOT indisvalid) THEN
        DROP INDEX release_performance_snapshots_rollout_stage_idx;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('deployment_rollout_stages_capture_due_idx') AND NOT indisvalid) THEN
        DROP INDEX deployment_rollout_stages_capture_due_idx;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('deployment_rollout_stages_target_history_idx') AND NOT indisvalid) THEN
        DROP INDEX deployment_rollout_stages_target_history_idx;
    END IF;
END
$$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS release_performance_snapshots_rollout_stage_idx
    ON release_performance_snapshots (app_id, rollout_stage_id) WHERE rollout_stage_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS deployment_rollout_stages_capture_due_idx
    ON deployment_rollout_stages (ended_at, id) WHERE ended_at IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS deployment_rollout_stages_target_history_idx
    ON deployment_rollout_stages (app_id, target_id, started_at, id);

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS deployment_rollout_stages_target_history_idx;
DROP INDEX CONCURRENTLY IF EXISTS deployment_rollout_stages_capture_due_idx;
DROP INDEX CONCURRENTLY IF EXISTS release_performance_snapshots_rollout_stage_idx;

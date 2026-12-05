-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_performance_snapshots
    ADD COLUMN IF NOT EXISTS rollout_stage_id uuid;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_performance_snapshots'::regclass AND conname IN ('release_performance_snapshots_capture_source_v2_check', 'release_performance_snapshots_capture_source_v3_check')) THEN
        ALTER TABLE release_performance_snapshots
            ADD CONSTRAINT release_performance_snapshots_capture_source_v2_check CHECK (
                (capture_source IN ('manual', 'automatic_handoff') AND rollout_stage_id IS NULL)
                OR (capture_source = 'automatic_rollout_stage' AND rollout_stage_id IS NOT NULL)
            ) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_performance_snapshots'::regclass AND conname = 'release_performance_snapshots_evidence_status_v2_check') THEN
        ALTER TABLE release_performance_snapshots
            ADD CONSTRAINT release_performance_snapshots_evidence_status_v2_check CHECK (
                evidence_status IN ('available', 'insufficient_evidence')
                OR (evidence_status = 'no_complete_minutes' AND capture_source = 'automatic_rollout_stage')
            ) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
DELETE FROM release_performance_snapshots WHERE capture_source = 'automatic_rollout_stage';
ALTER TABLE release_performance_snapshots
    DROP CONSTRAINT IF EXISTS release_performance_snapshots_capture_source_check,
    DROP CONSTRAINT IF EXISTS release_performance_snapshots_evidence_status_check,
    DROP CONSTRAINT release_performance_snapshots_capture_source_v2_check,
    DROP CONSTRAINT release_performance_snapshots_evidence_status_v2_check,
    DROP COLUMN rollout_stage_id,
    ADD CONSTRAINT release_performance_snapshots_capture_source_check CHECK (capture_source IN ('manual', 'automatic_handoff')) NOT VALID,
    ADD CONSTRAINT release_performance_snapshots_evidence_status_check CHECK (evidence_status IN ('available', 'insufficient_evidence')) NOT VALID;

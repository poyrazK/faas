-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_performance_snapshots ADD COLUMN IF NOT EXISTS promotion_id uuid;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_performance_snapshots'::regclass AND conname = 'release_performance_snapshots_capture_source_v3_check') THEN
        ALTER TABLE release_performance_snapshots
            ADD CONSTRAINT release_performance_snapshots_capture_source_v3_check CHECK (
                (capture_source IN ('manual', 'automatic_handoff') AND rollout_stage_id IS NULL AND promotion_id IS NULL)
                OR (capture_source = 'automatic_rollout_stage' AND rollout_stage_id IS NOT NULL AND promotion_id IS NULL)
                OR (capture_source = 'automatic_promotion' AND rollout_stage_id IS NULL AND promotion_id IS NOT NULL)
            ) NOT VALID;
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DELETE FROM release_performance_snapshots WHERE capture_source = 'automatic_promotion';
ALTER TABLE release_performance_snapshots
    DROP CONSTRAINT IF EXISTS release_performance_snapshots_capture_source_v2_check,
    DROP CONSTRAINT release_performance_snapshots_capture_source_v3_check,
    DROP COLUMN promotion_id,
    ADD CONSTRAINT release_performance_snapshots_capture_source_v2_check CHECK (
        (capture_source IN ('manual', 'automatic_handoff') AND rollout_stage_id IS NULL)
        OR (capture_source = 'automatic_rollout_stage' AND rollout_stage_id IS NOT NULL)
    ) NOT VALID;

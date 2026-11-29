-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'response_cache_deploy_plans'::regclass AND attname = 'wake_refill_enabled_at' AND NOT attisdropped
    ) THEN
        ALTER TABLE response_cache_deploy_plans
            ADD COLUMN IF NOT EXISTS wake_refill_controls jsonb NOT NULL DEFAULT '{}'::jsonb,
            ADD COLUMN IF NOT EXISTS wake_refill_enabled_at timestamptz;
        UPDATE response_cache_deploy_plans SET wake_refill_enabled_at = clock_timestamp() WHERE refill_after_wake;

        ALTER TABLE response_cache_wake_refill_observations
            DROP CONSTRAINT response_cache_wake_refill_observations_outcome_check,
            ADD COLUMN IF NOT EXISTS fresh_until timestamptz,
            ADD CONSTRAINT response_cache_wake_refill_observations_outcome_check
                CHECK (outcome IN ('demand', 'used', 'refilled')),
            ADD CONSTRAINT response_cache_wake_refill_observations_freshness_check
                CHECK ((outcome = 'refilled' AND fresh_until IS NOT NULL AND fresh_until > observed_at) OR
                       (outcome <> 'refilled' AND fresh_until IS NULL));
        CREATE INDEX IF NOT EXISTS response_cache_wake_refill_observations_completed_idx
            ON response_cache_wake_refill_observations (rule_id, fresh_until)
            WHERE outcome = 'refilled';
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX response_cache_wake_refill_observations_completed_idx;
DELETE FROM response_cache_wake_refill_observations WHERE outcome = 'refilled';
ALTER TABLE response_cache_wake_refill_observations
    DROP CONSTRAINT response_cache_wake_refill_observations_outcome_check,
    DROP CONSTRAINT response_cache_wake_refill_observations_freshness_check,
    DROP COLUMN fresh_until,
    ADD CONSTRAINT response_cache_wake_refill_observations_outcome_check CHECK (outcome IN ('demand', 'used'));
ALTER TABLE response_cache_deploy_plans DROP COLUMN wake_refill_controls, DROP COLUMN wake_refill_enabled_at;

-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE alert_deferred_fires
    ADD COLUMN IF NOT EXISTS ordinary_due_at timestamptz,
    ADD COLUMN IF NOT EXISTS leased_until timestamptz;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_deferred_fires_dispatch_due_idx') AND NOT indisvalid) THEN
        -- A cancelled concurrent build leaves an invalid index behind.
        EXECUTE 'DROP INDEX alert_deferred_fires_dispatch_due_idx';
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_deferred_fires_dispatch_due_idx
    ON alert_deferred_fires (COALESCE(ordinary_due_at, next_attempt_at));

ALTER TABLE alert_rules
    ADD COLUMN IF NOT EXISTS observation_started_at timestamptz,
    ADD COLUMN IF NOT EXISTS observation_ended_at timestamptz,
    ADD COLUMN IF NOT EXISTS observation_interval_seconds integer NOT NULL DEFAULT 60;

-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_rules r
           SET observation_started_at = COALESCE(
                   (SELECT min(evaluated_at) FROM alert_observation_checks WHERE rule_id = r.id), r.updated_at),
               observation_ended_at = CASE WHEN NOT r.observation_enabled THEN r.updated_at END
         WHERE r.id IN (SELECT id FROM alert_rules WHERE observe_only AND observation_started_at IS NULL ORDER BY id LIMIT 1000)
           AND r.observe_only AND r.observation_started_at IS NULL;
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_channel_stand_downs'::regclass
                   AND conname = 'alert_channel_stand_downs_reason_v2_check') THEN
        ALTER TABLE alert_channel_stand_downs ADD CONSTRAINT alert_channel_stand_downs_reason_v2_check
            CHECK (reason IN ('disabled', 'not_released', 'app_deleted', 'deleted', 'route_changed')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE alert_channel_stand_downs VALIDATE CONSTRAINT alert_channel_stand_downs_reason_v2_check;
ALTER TABLE alert_channel_stand_downs DROP CONSTRAINT IF EXISTS alert_channel_stand_downs_reason_check;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DELETE FROM alert_channel_stand_downs WHERE reason = 'route_changed';
ALTER TABLE alert_channel_stand_downs
    DROP CONSTRAINT alert_channel_stand_downs_reason_v2_check,
    ADD CONSTRAINT alert_channel_stand_downs_reason_check
        CHECK (reason IN ('disabled', 'not_released', 'app_deleted', 'deleted'));

ALTER TABLE alert_rules
    DROP COLUMN observation_interval_seconds,
    DROP COLUMN observation_ended_at,
    DROP COLUMN observation_started_at;

DELETE FROM alert_deferred_fires WHERE ordinary_due_at IS NOT NULL;
DROP INDEX CONCURRENTLY alert_deferred_fires_dispatch_due_idx;
ALTER TABLE alert_deferred_fires DROP COLUMN leased_until, DROP COLUMN ordinary_due_at;

RESET lock_timeout;

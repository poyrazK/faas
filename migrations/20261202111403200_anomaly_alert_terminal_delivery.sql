-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE alert_channel_resolve_retries ADD COLUMN IF NOT EXISTS leased_until timestamptz;

ALTER TABLE alert_webhook_stand_downs
    ADD COLUMN IF NOT EXISTS leased_until timestamptz,
    ADD COLUMN IF NOT EXISTS recovery_due_at timestamptz,
    ADD COLUMN IF NOT EXISTS observed double precision,
    ADD COLUMN IF NOT EXISTS environment_id uuid;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_webhook_stand_downs_delivery_due_idx') AND NOT indisvalid) THEN
        -- A cancelled concurrent build leaves an invalid index behind.
        EXECUTE 'DROP INDEX alert_webhook_stand_downs_delivery_due_idx';
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_webhook_stand_downs_delivery_due_idx
    ON alert_webhook_stand_downs (COALESCE(recovery_due_at, next_attempt_at));

ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS observation_schedule_at timestamptz;
ALTER TABLE alert_observation_checks ADD COLUMN IF NOT EXISTS scheduled_at timestamptz;

-- Use the earliest retained attempt to infer the phase of older sessions.
-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_rules r
           SET observation_schedule_at = (SELECT min(c.evaluated_at) FROM alert_observation_checks c WHERE c.rule_id = r.id)
         WHERE r.id IN (
             SELECT x.id FROM alert_rules x WHERE x.observe_only AND x.observation_started_at IS NOT NULL
               AND x.observation_schedule_at IS NULL
               AND EXISTS (SELECT 1 FROM alert_observation_checks c WHERE c.rule_id = x.id)
             ORDER BY x.id LIMIT 1000
         ) AND r.observe_only AND r.observation_started_at IS NOT NULL AND r.observation_schedule_at IS NULL;
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

ALTER TABLE alert_observation_checks DROP COLUMN scheduled_at;
ALTER TABLE alert_rules DROP COLUMN observation_schedule_at;

DELETE FROM alert_webhook_stand_downs WHERE recovery_due_at IS NOT NULL;
DROP INDEX CONCURRENTLY alert_webhook_stand_downs_delivery_due_idx;
ALTER TABLE alert_webhook_stand_downs
    DROP COLUMN environment_id, DROP COLUMN observed, DROP COLUMN recovery_due_at, DROP COLUMN leased_until;
ALTER TABLE alert_channel_resolve_retries DROP COLUMN leased_until;

RESET lock_timeout;

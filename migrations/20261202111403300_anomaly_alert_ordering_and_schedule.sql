-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

ALTER TABLE alert_rules
    ADD COLUMN IF NOT EXISTS anomaly_checked_at timestamptz,
    ADD COLUMN IF NOT EXISTS anomaly_episode_channels boolean;
ALTER TABLE alert_channel_stand_downs ADD COLUMN IF NOT EXISTS leased_until timestamptz;
ALTER TABLE alert_webhook_stand_downs ADD COLUMN IF NOT EXISTS reason text NOT NULL DEFAULT '';
ALTER TABLE alert_observation_checks
    ADD COLUMN IF NOT EXISTS schedule_anchor timestamptz,
    ADD COLUMN IF NOT EXISTS interval_seconds integer;

-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_observation_checks c
           SET schedule_anchor = r.observation_schedule_at, interval_seconds = r.observation_interval_seconds
          FROM alert_rules r WHERE r.id = c.rule_id AND c.interval_seconds IS NULL
           AND (c.rule_id, c.evaluated_at) IN (
               SELECT rule_id, evaluated_at FROM alert_observation_checks
                WHERE interval_seconds IS NULL ORDER BY rule_id, evaluated_at LIMIT 1000
           );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

ALTER TABLE alert_observation_checks DROP COLUMN interval_seconds, DROP COLUMN schedule_anchor;
ALTER TABLE alert_webhook_stand_downs DROP COLUMN reason;
ALTER TABLE alert_channel_stand_downs DROP COLUMN leased_until;
ALTER TABLE alert_rules DROP COLUMN anomaly_episode_channels, DROP COLUMN anomaly_checked_at;

RESET lock_timeout;

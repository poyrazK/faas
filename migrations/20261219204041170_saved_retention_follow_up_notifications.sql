-- filename: 20261219204041170_saved_retention_follow_up_notifications.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS saved_retention_follow_up_notifications (
    cohort_id uuid NOT NULL REFERENCES saved_retention_follow_up_closeouts(cohort_id) ON DELETE CASCADE,
    channel_id uuid NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    report_id uuid NOT NULL REFERENCES saved_insights(id) ON DELETE CASCADE,
    next_attempt_at timestamptz NOT NULL,
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT 'pending',
    PRIMARY KEY (cohort_id, channel_id),
    CONSTRAINT saved_retention_follow_up_notification_attempts_chk CHECK (attempts >= 0),
    CONSTRAINT saved_retention_follow_up_notification_status_chk CHECK (status IN ('pending', 'delivered', 'abandoned'))
);

CREATE INDEX IF NOT EXISTS saved_retention_follow_up_notifications_channel_idx
    ON saved_retention_follow_up_notifications (channel_id);

CREATE INDEX IF NOT EXISTS saved_retention_follow_up_notifications_due_idx
    ON saved_retention_follow_up_notifications (next_attempt_at, cohort_id, channel_id) WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS saved_retention_follow_up_notifications_report_idx
    ON saved_retention_follow_up_notifications (report_id);

-- Queue delivery in the same commit as the frozen closeout. The fallback
-- handles a closeout written by a worker from before verdicts were stored.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_retention_follow_up_missed_target() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO saved_retention_follow_up_notifications (cohort_id, channel_id, report_id, next_attempt_at)
    SELECT c.id, ch.id, s.id, NEW.closed_at
    FROM saved_account_cohorts c
    JOIN saved_insights s ON s.environment_id = c.environment_id
        AND s.key = (c.source #>> '{retention_follow_up,report_key}')
        AND s.alert_comparison = 'retention_period_drop'
    JOIN saved_retention_alert_history h ON h.saved_insight_id = s.id AND h.id = NEW.alert_id
    JOIN notification_channels ch ON ch.account_id = s.account_id AND ch.id = ANY(s.channel_ids)
    WHERE c.id = NEW.cohort_id
        AND (c.source #>> '{retention_follow_up,notify_if_target_missed}') = 'true'
        AND CASE WHEN NEW.result ? 'target_verdict'
            THEN NEW.result ->> 'target_verdict' = 'target_missed'
            ELSE (NEW.result ->> 'accounts')::bigint > 0
                AND (NEW.result ->> 'returned')::bigint * 10000
                    < (NEW.result ->> 'accounts')::bigint * (c.source #>> '{retention_follow_up,target_return_rate_bps}')::bigint
        END
    ON CONFLICT (cohort_id, channel_id) DO NOTHING;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER queue_retention_follow_up_missed_target
    AFTER UPDATE OF closed_at ON saved_retention_follow_up_closeouts
    FOR EACH ROW
    WHEN (OLD.closed_at IS NULL AND NEW.closed_at IS NOT NULL AND NEW.result ->> 'status' = 'complete')
    EXECUTE FUNCTION queue_retention_follow_up_missed_target();

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP TRIGGER IF EXISTS queue_retention_follow_up_missed_target ON saved_retention_follow_up_closeouts;
DROP FUNCTION IF EXISTS queue_retention_follow_up_missed_target();
DROP TABLE IF EXISTS saved_retention_follow_up_notifications;

RESET lock_timeout;

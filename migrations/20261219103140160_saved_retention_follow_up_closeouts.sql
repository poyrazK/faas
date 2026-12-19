-- filename: 20261219103140160_saved_retention_follow_up_closeouts.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS saved_retention_follow_up_closeouts (
    cohort_id uuid PRIMARY KEY REFERENCES saved_account_cohorts(id) ON DELETE CASCADE,
    alert_id uuid NOT NULL,
    window_end_at timestamptz NOT NULL,
    next_check_at timestamptz NOT NULL,
    lease_until timestamptz,
    closed_at timestamptz,
    result jsonb,
    CONSTRAINT saved_retention_follow_up_result_chk CHECK (
        (closed_at IS NULL AND result IS NULL)
        OR (closed_at IS NOT NULL AND result IS NOT NULL AND jsonb_typeof(result) = 'object')
    )
);

CREATE INDEX IF NOT EXISTS saved_retention_follow_up_closeouts_due
    ON saved_retention_follow_up_closeouts (next_check_at, cohort_id) WHERE closed_at IS NULL;

CREATE INDEX IF NOT EXISTS saved_retention_follow_up_closeouts_alert
    ON saved_retention_follow_up_closeouts (alert_id, window_end_at, cohort_id);

-- Scheduling at insert also covers old API processes during rollout.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION schedule_saved_retention_follow_up_closeout() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    follow_up jsonb := NEW.source -> 'retention_follow_up';
    ends_at timestamptz := (follow_up ->> 'alert_at')::timestamptz
        + (follow_up ->> 'follow_up_days')::int * interval '24 hours';
BEGIN
    INSERT INTO saved_retention_follow_up_closeouts (cohort_id, alert_id, window_end_at, next_check_at)
    VALUES (NEW.id, (follow_up ->> 'alert_id')::uuid, ends_at, ends_at)
    ON CONFLICT (cohort_id) DO NOTHING;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER schedule_saved_retention_follow_up_closeout
    AFTER INSERT ON saved_account_cohorts
    FOR EACH ROW
    WHEN (jsonb_typeof(NEW.source -> 'retention_follow_up') = 'object')
    EXECUTE FUNCTION schedule_saved_retention_follow_up_closeout();

INSERT INTO saved_retention_follow_up_closeouts (cohort_id, alert_id, window_end_at, next_check_at)
SELECT id, (follow_up ->> 'alert_id')::uuid, ends_at, ends_at
FROM (
    SELECT id, source -> 'retention_follow_up' AS follow_up,
        (source #>> '{retention_follow_up,alert_at}')::timestamptz
            + (source #>> '{retention_follow_up,follow_up_days}')::int * interval '24 hours' AS ends_at
    FROM saved_account_cohorts
    WHERE jsonb_typeof(source -> 'retention_follow_up') = 'object'
) c
ON CONFLICT (cohort_id) DO NOTHING;

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP TRIGGER IF EXISTS schedule_saved_retention_follow_up_closeout ON saved_account_cohorts;
DROP FUNCTION IF EXISTS schedule_saved_retention_follow_up_closeout();
DROP TABLE IF EXISTS saved_retention_follow_up_closeouts;

RESET lock_timeout;

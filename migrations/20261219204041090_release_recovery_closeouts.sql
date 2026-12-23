-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_recovery_closeouts (
    cohort_id uuid NOT NULL REFERENCES saved_account_cohorts(id) ON DELETE CASCADE,
    fix_activation_id uuid NOT NULL,
    next_check_at timestamptz NOT NULL,
    lease_until timestamptz,
    closed_at timestamptz,
    counts jsonb,
    monitor_revision uuid,
    dispatch_started_at timestamptz,
    PRIMARY KEY (cohort_id, fix_activation_id)
);

CREATE INDEX IF NOT EXISTS release_recovery_closeouts_due
    ON release_recovery_closeouts (next_check_at, cohort_id, fix_activation_id)
    WHERE closed_at IS NULL;

CREATE INDEX IF NOT EXISTS release_recovery_closeouts_to_send
    ON release_recovery_closeouts (closed_at, cohort_id, fix_activation_id)
    WHERE monitor_revision IS NOT NULL AND dispatch_started_at IS NULL;

-- Keep the closeout in sync even when an older API process changes a fix
-- during a rolling deployment.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION schedule_release_recovery_closeout() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'public'
    AS $$
DECLARE
    activation uuid := (NEW.source #>> '{release_recovery,fix,id}')::uuid;
    recorded_at timestamptz := (NEW.source #>> '{release_recovery,fix,recorded_at}')::timestamptz;
BEGIN
    IF OLD.source #>> '{release_recovery,fix,id}' IS NOT DISTINCT FROM activation::text THEN
        RETURN NEW;
    END IF;

    DELETE FROM release_recovery_closeouts
    WHERE cohort_id = NEW.id AND fix_activation_id IS DISTINCT FROM activation AND closed_at IS NULL;

    IF activation IS NOT NULL AND recorded_at IS NOT NULL THEN
        INSERT INTO release_recovery_closeouts (cohort_id, fix_activation_id, next_check_at)
        VALUES (NEW.id, activation, recorded_at + interval '169 hours') ON CONFLICT DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER schedule_release_recovery_closeout
    AFTER UPDATE OF source ON saved_account_cohorts
    FOR EACH ROW EXECUTE FUNCTION schedule_release_recovery_closeout();

-- Existing fixes have the same seven-day window and one-hour event grace.
INSERT INTO release_recovery_closeouts (cohort_id, fix_activation_id, next_check_at)
SELECT id, (source #>> '{release_recovery,fix,id}')::uuid,
       (source #>> '{release_recovery,fix,recorded_at}')::timestamptz + interval '169 hours'
FROM saved_account_cohorts
WHERE source #>> '{release_recovery,fix,id}' IS NOT NULL
  AND source #>> '{release_recovery,fix,recorded_at}' IS NOT NULL
ON CONFLICT DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER schedule_release_recovery_closeout ON saved_account_cohorts;
DROP FUNCTION schedule_release_recovery_closeout();
DROP TABLE release_recovery_closeouts;

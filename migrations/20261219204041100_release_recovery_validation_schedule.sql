-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_recovery_closeouts
    ADD COLUMN IF NOT EXISTS validation_next_check_at timestamptz,
    ADD COLUMN IF NOT EXISTS validation_lease_until timestamptz,
    ADD COLUMN IF NOT EXISTS validation_unavailable text;

-- Reserve unclaimed summaries for the validation-aware worker. A finite
-- timestamp still records an actual dispatch, including across rollback.
ALTER TABLE release_recovery_closeouts ALTER COLUMN dispatch_started_at SET DEFAULT '-infinity'::timestamptz;
UPDATE release_recovery_closeouts SET dispatch_started_at = '-infinity'::timestamptz WHERE dispatch_started_at IS NULL;

CREATE INDEX IF NOT EXISTS release_recovery_closeouts_validation_due
    ON release_recovery_closeouts (validation_next_check_at, cohort_id, fix_activation_id)
    WHERE validation_next_check_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS release_recovery_closeouts_validation_to_send
    ON release_recovery_closeouts (closed_at, cohort_id, fix_activation_id)
    WHERE monitor_revision IS NOT NULL AND dispatch_started_at = '-infinity'::timestamptz;

-- PostgreSQL runs the closeout trigger first by name. This also schedules a
-- historical fix reselected after the migration during a rolling deployment.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION schedule_release_recovery_validation() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'public'
    AS $$
BEGIN
    IF OLD.source #>> '{release_recovery,fix,id}' IS DISTINCT FROM NEW.source #>> '{release_recovery,fix,id}' THEN
        UPDATE release_recovery_closeouts r
        SET validation_next_check_at = (NEW.source #>> '{release_recovery,fix,recorded_at}')::timestamptz
            + interval '24 hours' + COALESCE(NULLIF(NEW.source #>> '{funnel,window}', '')::interval, interval '168 hours')
        WHERE r.cohort_id = NEW.id AND r.fix_activation_id = (NEW.source #>> '{release_recovery,fix,id}')::uuid
          AND r.validation_next_check_at IS NULL AND r.validation_unavailable IS NULL
          AND NEW.source #> ARRAY['release_recovery', 'validations', r.fix_activation_id::text] IS NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER schedule_release_recovery_validation
    AFTER UPDATE OF source ON saved_account_cohorts
    FOR EACH ROW EXECUTE FUNCTION schedule_release_recovery_validation();

UPDATE release_recovery_closeouts r
SET validation_next_check_at = (c.source #>> '{release_recovery,fix,recorded_at}')::timestamptz
    + interval '24 hours' + COALESCE(NULLIF(c.source #>> '{funnel,window}', '')::interval, interval '168 hours')
FROM saved_account_cohorts c
WHERE c.id = r.cohort_id AND c.source #>> '{release_recovery,fix,id}' = r.fix_activation_id::text
  AND r.validation_next_check_at IS NULL AND r.validation_unavailable IS NULL
  AND c.source #> ARRAY['release_recovery', 'validations', r.fix_activation_id::text] IS NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER schedule_release_recovery_validation ON saved_account_cohorts;
DROP FUNCTION schedule_release_recovery_validation();
DROP INDEX release_recovery_closeouts_validation_due;
DROP INDEX release_recovery_closeouts_validation_to_send;
UPDATE release_recovery_closeouts SET dispatch_started_at = NULL WHERE dispatch_started_at = '-infinity'::timestamptz;
ALTER TABLE release_recovery_closeouts
    ALTER COLUMN dispatch_started_at DROP DEFAULT,
    DROP COLUMN validation_next_check_at,
    DROP COLUMN validation_lease_until,
    DROP COLUMN validation_unavailable;

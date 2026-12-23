-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Older writers replace the schedule UUID and cadence without updating the
-- revision start or invalidating the checked occurrence.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION managed_postgres_restore_drill_schedule_revision_grace() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.schedule_id IS DISTINCT FROM OLD.schedule_id
        AND NEW.check_definitions IS NOT NULL
        AND NEW.revision_started_at IS NOT DISTINCT FROM OLD.revision_started_at THEN
        NEW.revision_started_at := NEW.next_due_at - make_interval(secs => NEW.every_seconds);
        NEW.last_run_id := NULL;
        NEW.checked_run_id := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER managed_postgres_restore_drill_schedule_revision_grace
    BEFORE UPDATE OF schedule_id ON managed_postgres_restore_drill_schedules
    FOR EACH ROW EXECUTE FUNCTION managed_postgres_restore_drill_schedule_revision_grace();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER managed_postgres_restore_drill_schedule_revision_grace ON managed_postgres_restore_drill_schedules;
DROP FUNCTION managed_postgres_restore_drill_schedule_revision_grace();

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_restore_drills ADD COLUMN IF NOT EXISTS row_check_state jsonb;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'managed_postgres_restore_drills'::regclass
          AND conname = 'managed_postgres_restore_drills_confirm_row_checks'
    ) THEN
        ALTER TABLE managed_postgres_restore_drills
            ADD CONSTRAINT managed_postgres_restore_drills_confirm_row_checks
            CHECK (status <> 'passed' OR row_check_state IS NULL OR
                   (NOT (row_check_state ? 'definitions') AND row_check_state ? 'results' AND
                    (row_check_state -> 'results') <> '[]'::jsonb)) NOT VALID;
    END IF;
END;
$$;
-- +goose StatementEnd

-- A previous worker can clean up a checked drill after rollback. Keep its
-- unfinished row checks as failed evidence even if its table-only test passed.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION managed_postgres_restore_drill_legacy_cleanup() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
DECLARE
    verdicts jsonb;
BEGIN
    IF NEW.step NOT IN ('cleanup', 'complete')
        OR NEW.row_check_state IS DISTINCT FROM OLD.row_check_state
        OR NOT COALESCE(NEW.row_check_state ? 'definitions', false) THEN
        RETURN NEW;
    END IF;

    SELECT jsonb_agg(
        COALESCE(NEW.row_check_state -> 'results' -> (ordinality - 1)::int,
            jsonb_build_object('name', item ->> 'name', 'status', 'not_run', 'code', 'restore_drill_row_check_not_run'))
        ORDER BY ordinality)
    INTO verdicts
    FROM jsonb_array_elements(NEW.row_check_state -> 'definitions') WITH ORDINALITY AS checks(item, ordinality);

    NEW.row_check_state := jsonb_build_object('digest', NEW.row_check_state ->> 'digest', 'results', verdicts);
    IF NEW.status = 'passed' THEN
        NEW.status := 'failed';
        NEW.code := 'restore_drill_row_checks_unavailable';
        NEW.checked_at := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER managed_postgres_restore_drill_legacy_cleanup
    BEFORE UPDATE OF step ON managed_postgres_restore_drills
    FOR EACH ROW EXECUTE FUNCTION managed_postgres_restore_drill_legacy_cleanup();

-- +goose Down
DROP TRIGGER managed_postgres_restore_drill_legacy_cleanup ON managed_postgres_restore_drills;
DROP FUNCTION managed_postgres_restore_drill_legacy_cleanup();
ALTER TABLE managed_postgres_restore_drills
    DROP CONSTRAINT managed_postgres_restore_drills_confirm_row_checks,
    DROP COLUMN row_check_state;

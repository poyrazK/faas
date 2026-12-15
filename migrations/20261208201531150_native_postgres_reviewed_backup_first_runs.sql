-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS native_postgres_reviewed_backup_first_runs (
    plan_id uuid PRIMARY KEY REFERENCES native_postgres_backup_schedule_changes(id) ON DELETE CASCADE,
    database_id uuid NOT NULL,
    configuration_id uuid NOT NULL,
    scheduled_at timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'scheduled'
        CHECK (state IN ('scheduled', 'delivering', 'awaiting_verification', 'verifying', 'verified',
                         'delivery_failed', 'verification_failed', 'verification_unavailable', 'superseded')),
    run_id uuid,
    verification_id uuid,
    archive_key text,
    started_at timestamptz,
    delivered_at timestamptz,
    completed_at timestamptz,
    error_code text,
    UNIQUE (database_id, configuration_id, scheduled_at)
);

-- +goose StatementBegin
DO $install$
BEGIN
    IF to_regprocedure('record_reviewed_backup_schedule_progress()') IS NOT NULL THEN
        RETURN;
    END IF;

    CREATE FUNCTION record_reviewed_backup_schedule_progress() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        UPDATE native_postgres_reviewed_backup_first_runs
        SET state = 'superseded', completed_at = clock_timestamp(), error_code = 'schedule_disabled'
        WHERE (database_id, configuration_id, scheduled_at) =
              (OLD.database_id, OLD.configuration_id, OLD.next_run_at)
          AND state IN ('scheduled', 'delivering');

        UPDATE native_postgres_reviewed_backup_first_runs
        SET state = 'verification_unavailable', completed_at = clock_timestamp(), error_code = 'schedule_disabled'
        WHERE (database_id, configuration_id, scheduled_at, archive_key) =
              (OLD.database_id, OLD.last_scheduled_configuration_id, OLD.last_scheduled_at, OLD.last_archive_key)
          AND state = 'awaiting_verification';
        RETURN OLD;
    END IF;

    IF OLD.configuration_id IS DISTINCT FROM NEW.configuration_id THEN
        UPDATE native_postgres_reviewed_backup_first_runs
        SET state = 'superseded', completed_at = clock_timestamp(), error_code = 'schedule_replaced'
        WHERE (database_id, configuration_id, scheduled_at) =
              (OLD.database_id, OLD.configuration_id, OLD.next_run_at)
          AND state IN ('scheduled', 'delivering');
    ELSIF OLD.run_id IS NOT NULL AND NOT OLD.refresh_run AND NEW.run_id IS NULL THEN
        IF (NEW.last_scheduled_configuration_id, NEW.last_scheduled_at) =
           (OLD.configuration_id, OLD.next_run_at)
           AND NEW.last_scheduled_archive_key = NEW.last_archive_key
           AND NEW.last_archive_key LIKE '%/' || OLD.run_id::text || '.dump'
           AND NEW.last_success_at IS NOT NULL THEN
            UPDATE native_postgres_reviewed_backup_first_runs
            SET state = 'awaiting_verification', run_id = OLD.run_id,
                started_at = COALESCE(started_at, OLD.run_deadline - interval '3 hours'),
                archive_key = NEW.last_archive_key, delivered_at = NEW.last_success_at
            WHERE (database_id, configuration_id, scheduled_at) =
                  (OLD.database_id, OLD.configuration_id, OLD.next_run_at)
              AND state IN ('scheduled', 'delivering') AND (run_id IS NULL OR run_id = OLD.run_id);
        ELSE
            UPDATE native_postgres_reviewed_backup_first_runs
            SET state = 'delivery_failed', run_id = OLD.run_id,
                started_at = COALESCE(started_at, OLD.run_deadline - interval '3 hours'),
                completed_at = clock_timestamp(), error_code = COALESCE(NULLIF(NEW.last_error_code, ''), 'delivery_failed')
            WHERE (database_id, configuration_id, scheduled_at) =
                  (OLD.database_id, OLD.configuration_id, OLD.next_run_at)
              AND state IN ('scheduled', 'delivering') AND (run_id IS NULL OR run_id = OLD.run_id);
        END IF;
    END IF;

    IF NEW.run_id IS NOT NULL AND NOT NEW.refresh_run AND NEW.run_id IS DISTINCT FROM OLD.run_id THEN
        UPDATE native_postgres_reviewed_backup_first_runs
        SET state = 'delivering', run_id = NEW.run_id, started_at = clock_timestamp()
        WHERE (database_id, configuration_id, scheduled_at) =
              (NEW.database_id, NEW.configuration_id, NEW.next_run_at)
          AND state = 'scheduled';
    END IF;

    -- Automatic admission has already pinned a verifying run. A waiting
    -- delivery can be displaced by another delivery or by disabling verification.
    IF OLD.last_scheduled_configuration_id IS NOT NULL
       AND (OLD.last_archive_key IS DISTINCT FROM NEW.last_archive_key
            OR (OLD.verification_policy_subject <> '' AND NEW.verification_policy_subject = '')) THEN
        UPDATE native_postgres_reviewed_backup_first_runs
        SET state = 'verification_unavailable', completed_at = clock_timestamp(),
            error_code = CASE WHEN NEW.verification_policy_subject = '' THEN 'verification_disabled'
                              ELSE 'delivery_replaced_before_verification' END
        WHERE (database_id, configuration_id, scheduled_at, archive_key) =
              (OLD.database_id, OLD.last_scheduled_configuration_id, OLD.last_scheduled_at, OLD.last_archive_key)
          AND state = 'awaiting_verification';
    END IF;

    RETURN NEW;
END;
$$;
END;
$install$;

DO $install$
BEGIN
    IF to_regprocedure('record_reviewed_backup_verification_progress()') IS NOT NULL THEN
        RETURN;
    END IF;

    CREATE FUNCTION record_reviewed_backup_verification_progress() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.schedule_configuration_id IS NULL OR NEW.scheduled_at IS NULL THEN
        RETURN NEW;
    END IF;

    UPDATE native_postgres_reviewed_backup_first_runs
    SET verification_id = NEW.id,
        state = CASE NEW.state WHEN 'passed' THEN 'verified' WHEN 'failed' THEN 'verification_failed' ELSE 'verifying' END,
        completed_at = NEW.finished_at,
        error_code = CASE WHEN NEW.state = 'failed' THEN COALESCE(NULLIF(NEW.error_code, ''), 'verification_failed') END
    WHERE (database_id, configuration_id, scheduled_at, archive_key) =
          (NEW.database_id, NEW.schedule_configuration_id, NEW.scheduled_at, NEW.archive_key)
      AND (state = 'awaiting_verification' OR (state = 'verifying' AND verification_id = NEW.id));
    RETURN NEW;
END;
$$;
END;
$install$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'native_postgres_backup_schedules'::regclass AND tgname = 'native_postgres_reviewed_backup_schedule_progress'
    ) THEN
        CREATE TRIGGER native_postgres_reviewed_backup_schedule_progress
        AFTER UPDATE OF configuration_id, next_run_at, run_id, last_archive_key, verification_policy_subject
            OR DELETE ON native_postgres_backup_schedules
        FOR EACH ROW EXECUTE FUNCTION record_reviewed_backup_schedule_progress();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'native_postgres_backup_verifications'::regclass AND tgname = 'native_postgres_reviewed_backup_verification_progress'
    ) THEN
        CREATE TRIGGER native_postgres_reviewed_backup_verification_progress
        AFTER INSERT OR UPDATE OF state ON native_postgres_backup_verifications
        FOR EACH ROW EXECUTE FUNCTION record_reviewed_backup_verification_progress();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER native_postgres_reviewed_backup_verification_progress ON native_postgres_backup_verifications;
DROP TRIGGER native_postgres_reviewed_backup_schedule_progress ON native_postgres_backup_schedules;
DROP FUNCTION record_reviewed_backup_verification_progress();
DROP FUNCTION record_reviewed_backup_schedule_progress();
DROP TABLE native_postgres_reviewed_backup_first_runs;

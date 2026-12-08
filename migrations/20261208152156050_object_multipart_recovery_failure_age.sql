-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout='5s';

ALTER TABLE object_storage_multipart_uploads ADD COLUMN IF NOT EXISTS recovery_first_failed_at timestamptz;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION track_object_multipart_recovery_failure() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state<>OLD.state OR NEW.last_error_code='' THEN
        NEW.recovery_first_failed_at := NULL;
    ELSE
        -- Adopt the last known failure time of a legacy row still in backoff.
        -- A claim resets retry_at and updated_at but keeps the failure timestamp.
        NEW.recovery_first_failed_at := coalesce(
            OLD.recovery_first_failed_at,
            CASE WHEN OLD.last_error_code<>'' AND OLD.retry_at>OLD.updated_at THEN OLD.updated_at END,
            CASE WHEN NEW.retry_at>NEW.updated_at THEN NEW.updated_at END
        );
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- Run after the guards that compare the original upload journal columns.
CREATE OR REPLACE TRIGGER zz_object_multipart_recovery_failure
    BEFORE UPDATE OF state, last_error_code, retry_at ON object_storage_multipart_uploads
    FOR EACH ROW EXECUTE FUNCTION track_object_multipart_recovery_failure();

-- +goose Down
DROP TRIGGER zz_object_multipart_recovery_failure ON object_storage_multipart_uploads;
DROP FUNCTION track_object_multipart_recovery_failure();
ALTER TABLE object_storage_multipart_uploads DROP COLUMN recovery_first_failed_at;

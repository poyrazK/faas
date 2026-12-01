-- filename: 20261201164451300_sandbox_storage_hours_browser_recordings_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261201081510 §4: the metered recording bytes check, added NOT VALID
-- by 20261201164451200_sandbox_storage_hours_browser_recordings.
ALTER TABLE sandbox_storage_hours VALIDATE CONSTRAINT sandbox_storage_hours_browser_recording_bytes_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd

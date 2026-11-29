-- filename: 20261129123725800_sandbox_storage_hours_browser_profiles_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261128180713 §2: the metered profile bytes check, added NOT VALID
-- by 20261129123725700_sandbox_storage_hours_browser_profiles.
ALTER TABLE sandbox_storage_hours VALIDATE CONSTRAINT sandbox_storage_hours_browser_profile_bytes_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd

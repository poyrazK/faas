-- filename: 20261129153006600_sandbox_browser_profiles_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261128180713 §2: the session's profile mode check, added NOT VALID
-- by 20261129153006100_sandbox_browser_profiles.
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_browser_profile_mode_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd

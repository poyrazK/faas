-- filename: 20261129120000200_sandbox_secrets_source_validate.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261129120000: validate the constraints 100 added NOT VALID.
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_secrets_chk;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_source_chk;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd

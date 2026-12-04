-- filename: 20261204061636200_sandbox_desktop_profiles_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261124075005 amendment 10: the profile kind CHECK, added NOT VALID
-- by 20261204061636100_sandbox_desktop_profiles.
ALTER TABLE sandbox_browser_profiles VALIDATE CONSTRAINT sandbox_browser_profiles_kind_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd

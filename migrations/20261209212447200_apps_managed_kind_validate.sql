-- filename: 20261209212447200_apps_managed_kind_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261206194000: validate the check 20261208091824100 added NOT VALID.
-- VALIDATE CONSTRAINT takes a lock that does not block writes.
ALTER TABLE apps VALIDATE CONSTRAINT apps_managed_kind_check;

-- +goose Down
SELECT 1;

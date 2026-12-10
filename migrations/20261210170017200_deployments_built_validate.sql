-- filename: 20261210170017200_deployments_built_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261209221722 amendment 2: validate the check 20261210170017100
-- widened NOT VALID. VALIDATE CONSTRAINT takes a lock that does not block
-- writes.
ALTER TABLE deployments VALIDATE CONSTRAINT deployments_status_check;

-- +goose Down
SELECT 1;

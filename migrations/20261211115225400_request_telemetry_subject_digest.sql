-- migration-compat: expand
-- filename: 20261211115225400_request_telemetry_subject_digest.sql

-- ADR-20261209093623 slice 3c: an exact single-request telemetry row keeps
-- the digest of the end user behind it (the per-account HMAC of
-- platform_tenant_user_minutes), so an issue matched by trace ID counts its
-- user. request_telemetry is partitioned; adding a nullable column without a
-- default changes only the catalog. There is no CHECK: a validated one would
-- scan every partition, and apid is the only writer, of 32-byte digests on
-- rows with a tenant (the insert sets NULL otherwise).

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE request_telemetry ADD COLUMN IF NOT EXISTS subject_digest bytea;
COMMENT ON COLUMN request_telemetry.subject_digest IS
  'HMAC under account_subject_keys of SHA-256 of the verified JWT sub, exact rows with a tenant only (ADR-20261209093623).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE request_telemetry DROP COLUMN IF EXISTS subject_digest;

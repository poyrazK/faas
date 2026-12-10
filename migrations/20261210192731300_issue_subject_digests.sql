-- migration-compat: expand
-- filename: 20261210192731300_issue_subject_digests.sql

-- ADR-20261209093623 slice 3b: an issue counts its end users. A request audit
-- row keeps the digest of the user behind it (the same per-account HMAC as
-- platform_tenant_user_minutes), and an issue event copies it from the audit
-- row of its request when that row names the event's verified tenant. Both
-- columns are nullable and older apids never write them. The checks are added
-- NOT VALID: they hold for every new row without scanning existing ones, which
-- are all NULL.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE request_audit_events ADD COLUMN IF NOT EXISTS subject_digest bytea;
ALTER TABLE issue_events ADD COLUMN IF NOT EXISTS verified_subject_digest bytea;

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'request_audit_events'::regclass AND conname = 'request_audit_events_subject_digest_chk') THEN
  ALTER TABLE request_audit_events ADD CONSTRAINT request_audit_events_subject_digest_chk
    CHECK (subject_digest IS NULL OR (octet_length(subject_digest) = 32 AND platform_tenant_id IS NOT NULL)) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_events'::regclass AND conname = 'issue_events_verified_subject_digest_chk') THEN
  ALTER TABLE issue_events ADD CONSTRAINT issue_events_verified_subject_digest_chk
    CHECK (verified_subject_digest IS NULL OR (octet_length(verified_subject_digest) = 32 AND verified_platform_tenant_id IS NOT NULL)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

COMMENT ON COLUMN request_audit_events.subject_digest IS
  'HMAC under account_subject_keys of SHA-256 of the verified JWT sub (ADR-20261209093623).';
COMMENT ON COLUMN issue_events.verified_subject_digest IS
  'End user digest copied from the request audit row that verified the tenant (ADR-20261209093623).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE issue_events DROP CONSTRAINT IF EXISTS issue_events_verified_subject_digest_chk;
ALTER TABLE issue_events DROP COLUMN IF EXISTS verified_subject_digest;
ALTER TABLE request_audit_events DROP CONSTRAINT IF EXISTS request_audit_events_subject_digest_chk;
ALTER TABLE request_audit_events DROP COLUMN IF EXISTS subject_digest;

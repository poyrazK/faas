-- filename: 20261217095900100_api_consumer_members.sql
-- migration-compat: expand
-- ADR-20261209184216 §1: the people who share one API consumer. The
-- consumer stays the unit of plan, quota and billing; members only carry
-- role, attribution and an optional per-member monthly unit cap. The owner
-- row is created lazily (no backfill).

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS api_consumer_members (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id        uuid NOT NULL,
    app_id            uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    consumer_id       uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    role              text NOT NULL,
    status            text NOT NULL,
    email             text NOT NULL DEFAULT '',
    identity_id       uuid,
    monthly_unit_cap  bigint NOT NULL DEFAULT 0,
    invite_token_hash bytea,
    invite_expires_at timestamptz,
    invited_by        uuid,
    created_at        timestamptz NOT NULL DEFAULT now(),
    joined_at         timestamptz,
    removed_at        timestamptz,
    CONSTRAINT api_consumer_members_role_chk CHECK (role IN ('owner', 'admin', 'member')),
    CONSTRAINT api_consumer_members_status_chk CHECK (status IN ('invited', 'active', 'removed')),
    CONSTRAINT api_consumer_members_email_chk CHECK (char_length(email) <= 320),
    CONSTRAINT api_consumer_members_cap_chk CHECK (monthly_unit_cap >= 0),
    CONSTRAINT api_consumer_members_invited_chk CHECK (
        status <> 'invited' OR (invite_token_hash IS NOT NULL AND invite_expires_at IS NOT NULL AND email <> '')),
    CONSTRAINT api_consumer_members_active_chk CHECK (
        status <> 'active' OR (joined_at IS NOT NULL AND removed_at IS NULL AND invite_token_hash IS NULL)),
    CONSTRAINT api_consumer_members_removed_chk CHECK (
        status <> 'removed' OR (removed_at IS NOT NULL AND invite_token_hash IS NULL)),
    CONSTRAINT api_consumer_members_owner_chk CHECK (role <> 'owner' OR status = 'active')
);
CREATE UNIQUE INDEX IF NOT EXISTS api_consumer_members_owner_uq
    ON api_consumer_members (consumer_id) WHERE role = 'owner';
CREATE UNIQUE INDEX IF NOT EXISTS api_consumer_members_email_uq
    ON api_consumer_members (consumer_id, lower(email)) WHERE status <> 'removed' AND email <> '';
CREATE UNIQUE INDEX IF NOT EXISTS api_consumer_members_identity_uq
    ON api_consumer_members (consumer_id, identity_id) WHERE status <> 'removed' AND identity_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS api_consumer_members_invite_uq
    ON api_consumer_members (invite_token_hash) WHERE invite_token_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS api_consumer_members_app_idx ON api_consumer_members (app_id);
COMMENT ON TABLE api_consumer_members IS 'People sharing one API consumer (ADR-20261209184216): role, status, attribution and per-member monthly unit cap. The consumer stays the billing unit.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS api_consumer_members;

-- migration-compat: expand
-- filename: 20261217095900600_api_consumer_member_admissions.sql

-- ADR-20261209184216 §5: a team member's monthly unit cap is admitted
-- against one counter row per member, locked after the consumer's plan
-- admission row (and its route row) in the same transaction. Older gateways
-- send no member and never touch the table.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS api_consumer_member_admissions (
    member_id   uuid NOT NULL PRIMARY KEY REFERENCES api_consumer_members(id) ON DELETE CASCADE,
    consumer_id uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    month_start timestamptz NOT NULL,
    month_used  bigint NOT NULL DEFAULT 0,
    CONSTRAINT api_consumer_member_admissions_used_chk CHECK (month_used >= 0)
);
CREATE INDEX IF NOT EXISTS api_consumer_member_admissions_consumer_idx
  ON api_consumer_member_admissions (consumer_id);
CREATE INDEX IF NOT EXISTS api_consumer_member_admissions_account_idx
  ON api_consumer_member_admissions (account_id);
-- The plan policy reads a consumer's active members with its limits.
CREATE INDEX IF NOT EXISTS api_consumer_members_active_idx
  ON api_consumer_members (consumer_id) WHERE status = 'active';

COMMENT ON TABLE api_consumer_member_admissions IS
  'Cross-replica admission counters for team member monthly unit caps: units admitted this UTC month.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP INDEX IF EXISTS api_consumer_members_active_idx;
DROP TABLE IF EXISTS api_consumer_member_admissions;

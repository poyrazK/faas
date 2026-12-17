-- filename: 20261217090046400_consumer_member_ids.sql
-- migration-compat: expand
-- ADR-20261209184216 §3: keys and OAuth identities belong to a team member.
-- NULL means the consumer's owner (every row created before teams). Plain
-- columns, no foreign key, so the hot key table takes no extra lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE consumer_keys ADD COLUMN IF NOT EXISTS member_id uuid;
ALTER TABLE api_consumer_identities ADD COLUMN IF NOT EXISTS member_id uuid;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_identities DROP COLUMN IF EXISTS member_id;
ALTER TABLE consumer_keys DROP COLUMN IF EXISTS member_id;

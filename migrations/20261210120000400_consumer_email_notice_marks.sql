-- filename: 20261210120000400_consumer_email_notice_marks.sql
-- migration-compat: expand
-- ADR-20261209184217 §5: consumer_email_since is when the seller last
-- turned consumer email on, so only changes accepted after that are mailed;
-- notices_queued_at marks a breaking contract check whose notices apid has
-- queued. Nullable columns are added without rewriting the tables.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_signup_settings ADD COLUMN IF NOT EXISTS consumer_email_since timestamptz;
ALTER TABLE mcp_contract_checks ADD COLUMN IF NOT EXISTS notices_queued_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE mcp_contract_checks DROP COLUMN IF EXISTS notices_queued_at;
ALTER TABLE api_consumer_signup_settings DROP COLUMN IF EXISTS consumer_email_since;

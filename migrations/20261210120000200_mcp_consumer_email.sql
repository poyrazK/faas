-- filename: 20261210120000200_mcp_consumer_email.sql
-- migration-compat: expand
-- ADR-20261209184217 §5: Gregale emails a server's consumers about breaking
-- tool changes when the seller turns it on, and only at addresses the OAuth
-- issuer verified. Constant defaults add the columns without rewriting the
-- tables. The opt-out table follows in its own migration.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_signup_settings ADD COLUMN IF NOT EXISTS consumer_email boolean NOT NULL DEFAULT false;
ALTER TABLE api_consumer_identities ADD COLUMN IF NOT EXISTS email_verified boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_identities DROP COLUMN IF EXISTS email_verified;
ALTER TABLE api_consumer_signup_settings DROP COLUMN IF EXISTS consumer_email;

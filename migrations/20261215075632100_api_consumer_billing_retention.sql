-- filename: 20261215075632100_api_consumer_billing_retention.sql
-- migration-compat: expand
--
-- ADR-20261213134307: an app's API monetization statements, invoice handoffs,
-- credit grants (with their applications) and credit-pack purchases are kept
-- when the app is purged. They no longer cascade from apps or, through the
-- app's consumers, from api_consumers; their account foreign keys still erase
-- them with the account. Credit applications keep cascading from their grant
-- and statement, which now both stay.
--
-- Each DROP runs in its own transaction (four tables, and each drop also locks
-- the referenced apps/api_consumers briefly), and is re-runnable
-- (TestNewMigrationsAreReplaySafe).
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE api_consumer_usage_statements DROP CONSTRAINT IF EXISTS api_consumer_usage_statements_app_id_fkey;
ALTER TABLE api_consumer_usage_statements DROP CONSTRAINT IF EXISTS api_consumer_usage_statements_consumer_id_fkey;
ALTER TABLE api_consumer_usage_statement_handoffs DROP CONSTRAINT IF EXISTS api_consumer_usage_statement_handoffs_app_id_fkey;
ALTER TABLE api_consumer_usage_statement_handoffs DROP CONSTRAINT IF EXISTS api_consumer_usage_statement_handoffs_consumer_id_fkey;
ALTER TABLE api_consumer_credit_grants DROP CONSTRAINT IF EXISTS api_consumer_credit_grants_consumer_id_fkey;
ALTER TABLE api_consumer_credit_purchases DROP CONSTRAINT IF EXISTS api_consumer_credit_purchases_app_id_fkey;
ALTER TABLE api_consumer_credit_purchases DROP CONSTRAINT IF EXISTS api_consumer_credit_purchases_consumer_id_fkey;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
-- Records retained for purged apps cannot reference them again. Deleting a
-- statement or grant cascades to its handoffs and credit applications. One DO
-- block, so the deletes and the restored keys commit together.
DO $down$
BEGIN
DELETE FROM api_consumer_credit_purchases p
 WHERE NOT EXISTS (SELECT 1 FROM api_consumers c WHERE c.id = p.consumer_id AND c.app_id = p.app_id);
DELETE FROM api_consumer_credit_grants g
 WHERE NOT EXISTS (SELECT 1 FROM api_consumers c WHERE c.id = g.consumer_id);
DELETE FROM api_consumer_usage_statement_handoffs h
 WHERE NOT EXISTS (SELECT 1 FROM api_consumers c WHERE c.id = h.consumer_id AND c.app_id = h.app_id);
DELETE FROM api_consumer_usage_statements s
 WHERE NOT EXISTS (SELECT 1 FROM api_consumers c WHERE c.id = s.consumer_id AND c.app_id = s.app_id);
ALTER TABLE api_consumer_credit_purchases ADD CONSTRAINT api_consumer_credit_purchases_consumer_id_fkey
  FOREIGN KEY (consumer_id) REFERENCES api_consumers(id) ON DELETE CASCADE;
ALTER TABLE api_consumer_credit_purchases ADD CONSTRAINT api_consumer_credit_purchases_app_id_fkey
  FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE CASCADE;
ALTER TABLE api_consumer_credit_grants ADD CONSTRAINT api_consumer_credit_grants_consumer_id_fkey
  FOREIGN KEY (consumer_id) REFERENCES api_consumers(id) ON DELETE CASCADE;
ALTER TABLE api_consumer_usage_statement_handoffs ADD CONSTRAINT api_consumer_usage_statement_handoffs_consumer_id_fkey
  FOREIGN KEY (consumer_id) REFERENCES api_consumers(id) ON DELETE CASCADE;
ALTER TABLE api_consumer_usage_statement_handoffs ADD CONSTRAINT api_consumer_usage_statement_handoffs_app_id_fkey
  FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE CASCADE;
ALTER TABLE api_consumer_usage_statements ADD CONSTRAINT api_consumer_usage_statements_consumer_id_fkey
  FOREIGN KEY (consumer_id) REFERENCES api_consumers(id) ON DELETE CASCADE;
ALTER TABLE api_consumer_usage_statements ADD CONSTRAINT api_consumer_usage_statements_app_id_fkey
  FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE CASCADE;
END
$down$;
-- +goose StatementEnd

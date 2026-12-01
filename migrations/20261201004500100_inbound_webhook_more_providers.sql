-- filename: 20261201004500100_inbound_webhook_more_providers.sql
-- migration-compat: expand
-- Inbound webhook endpoints verify three more senders: Standard Webhooks
-- (and Svix), GitHub and Shopify (2026-11-30 async review). Keep the provider
-- check aligned with api.AllowedInboundWebhookProviders. The widened check
-- replaces inbound_webhook_endpoints_provider_chk online under a new name,
-- inbound_webhook_endpoints_provider_v2_chk: added NOT VALID, validated, then
-- the old one dropped, each step committing on its own and guarded so a rerun
-- converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'inbound_webhook_endpoints'::regclass AND conname = 'inbound_webhook_endpoints_provider_v2_chk') THEN
  ALTER TABLE inbound_webhook_endpoints ADD CONSTRAINT inbound_webhook_endpoints_provider_v2_chk
    CHECK (provider IN ('stripe', 'generic', 'standard_webhooks', 'github', 'shopify')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE inbound_webhook_endpoints VALIDATE CONSTRAINT inbound_webhook_endpoints_provider_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE inbound_webhook_endpoints DROP CONSTRAINT IF EXISTS inbound_webhook_endpoints_provider_chk;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM inbound_webhook_endpoints WHERE provider NOT IN ('stripe', 'generic')) THEN
  RAISE EXCEPTION 'delete standard_webhooks, github and shopify inbound webhook endpoints before rolling back this migration';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'inbound_webhook_endpoints'::regclass AND conname = 'inbound_webhook_endpoints_provider_chk') THEN
  ALTER TABLE inbound_webhook_endpoints ADD CONSTRAINT inbound_webhook_endpoints_provider_chk
    CHECK (provider IN ('stripe', 'generic')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE inbound_webhook_endpoints VALIDATE CONSTRAINT inbound_webhook_endpoints_provider_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE inbound_webhook_endpoints DROP CONSTRAINT IF EXISTS inbound_webhook_endpoints_provider_v2_chk;
-- +goose StatementEnd

-- filename: 20261215085106700_ai_customer_batches.sql
-- AI spend per customer (ADR-20261212122309), amendment 8: an AI batch
-- remembers the customer its creating call named, so its reservation counts
-- against the customer's limits until it settles and its usage is the
-- customer's (code review of #8792). Additive and nullable.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_batches
    ADD COLUMN IF NOT EXISTS platform_tenant_id uuid;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_batches
    DROP COLUMN IF EXISTS platform_tenant_id;
-- +goose StatementEnd

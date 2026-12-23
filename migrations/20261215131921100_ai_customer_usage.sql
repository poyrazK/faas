-- filename: 20261215131921100_ai_customer_usage.sql
-- AI spend per customer (ADR-20261212122309), slice 1: an AI gateway call
-- names its platform tenant with X-Gregale-AI-Customer, and outboundd rolls
-- the call up per integration, UTC day and tenant, and per tenant, calling
-- app and UTC minute. The request log records the tenant. Additive.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE outbound_ai_request_log
    ADD COLUMN IF NOT EXISTS platform_tenant_id uuid;

-- One row per integration, UTC day and tenant. Tenants are bounded by the
-- plan, so there is no overflow row. Backs usage by customer and, later,
-- per-customer limits.
CREATE TABLE IF NOT EXISTS outbound_ai_customer_usage_daily (
    integration_id       uuid NOT NULL REFERENCES outbound_integrations (id) ON DELETE CASCADE,
    usage_date           date NOT NULL,
    platform_tenant_id   uuid NOT NULL,
    requests             bigint NOT NULL DEFAULT 0,
    error_requests       bigint NOT NULL DEFAULT 0,
    input_tokens         bigint NOT NULL DEFAULT 0,
    output_tokens        bigint NOT NULL DEFAULT 0,
    cached_input_tokens  bigint NOT NULL DEFAULT 0,
    cache_write_tokens   bigint NOT NULL DEFAULT 0,
    cost_millicents      bigint NOT NULL DEFAULT 0,
    updated_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (integration_id, usage_date, platform_tenant_id),
    CONSTRAINT outbound_ai_customer_usage_daily_values_chk
        CHECK (requests >= 0 AND error_requests BETWEEN 0 AND requests AND input_tokens >= 0
               AND output_tokens >= 0 AND cached_input_tokens >= 0 AND cache_write_tokens >= 0
               AND cost_millicents >= 0)
);
CREATE INDEX IF NOT EXISTS outbound_ai_customer_usage_daily_prune_idx
    ON outbound_ai_customer_usage_daily (usage_date);
COMMENT ON TABLE outbound_ai_customer_usage_daily IS
    'AI gateway usage per integration, UTC day and platform tenant (ADR-20261212122309); written by outboundd.';

-- One row per account, tenant, integration, calling app and UTC minute. An
-- external caller has no app (app_id NULL). Billing evidence like
-- platform_tenant_usage_minutes, so it has no foreign keys and is kept as
-- long as those rows.
CREATE TABLE IF NOT EXISTS platform_tenant_ai_usage_minutes (
    account_id           uuid NOT NULL,
    platform_tenant_id   uuid NOT NULL,
    integration_id       uuid NOT NULL,
    app_id               uuid,
    window_start         timestamptz NOT NULL,
    requests             bigint NOT NULL DEFAULT 0,
    error_requests       bigint NOT NULL DEFAULT 0,
    input_tokens         bigint NOT NULL DEFAULT 0,
    output_tokens        bigint NOT NULL DEFAULT 0,
    cached_input_tokens  bigint NOT NULL DEFAULT 0,
    cache_write_tokens   bigint NOT NULL DEFAULT 0,
    cost_millicents      bigint NOT NULL DEFAULT 0,
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT platform_tenant_ai_usage_minutes_minute_chk
        CHECK (window_start = date_trunc('minute', window_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
    CONSTRAINT platform_tenant_ai_usage_minutes_values_chk
        CHECK (requests >= 0 AND error_requests BETWEEN 0 AND requests AND input_tokens >= 0
               AND output_tokens >= 0 AND cached_input_tokens >= 0 AND cache_write_tokens >= 0
               AND cost_millicents >= 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_tenant_ai_usage_minutes_key
    ON platform_tenant_ai_usage_minutes (account_id, platform_tenant_id, window_start, integration_id, app_id)
    NULLS NOT DISTINCT;
COMMENT ON TABLE platform_tenant_ai_usage_minutes IS
    'AI gateway usage per platform tenant, integration, calling app and UTC minute (ADR-20261212122309); written by outboundd.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS platform_tenant_ai_usage_minutes;
DROP TABLE IF EXISTS outbound_ai_customer_usage_daily;
ALTER TABLE outbound_ai_request_log DROP COLUMN IF EXISTS platform_tenant_id;
-- +goose StatementEnd

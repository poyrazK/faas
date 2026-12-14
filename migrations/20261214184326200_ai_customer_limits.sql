-- filename: 20261214184326200_ai_customer_limits.sql
-- AI spend per customer (ADR-20261212122309), slice 4: per-customer daily
-- AI limits. Two integration settings cap each customer (platform tenant)
-- per UTC day; outbound_ai_customer_limits overrides them for one customer;
-- a lease carries its customer so live reservations count against that
-- customer's caps. Additive: the CHECKs on existing tables are added NOT
-- VALID and validated by 20261214184326300.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE outbound_integrations
    ADD COLUMN IF NOT EXISTS ai_customer_daily_token_limit bigint,
    ADD COLUMN IF NOT EXISTS ai_customer_daily_cost_limit_millicents bigint;
ALTER TABLE outbound_admission_leases
    ADD COLUMN IF NOT EXISTS ai_platform_tenant_id uuid;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint
                   WHERE conname = 'outbound_integrations_ai_customer_limits_chk' AND conrelid = 'outbound_integrations'::regclass) THEN
        ALTER TABLE outbound_integrations ADD CONSTRAINT outbound_integrations_ai_customer_limits_chk
            CHECK ((ai_customer_daily_token_limit IS NULL
                    OR (ai_provider IS NOT NULL AND ai_customer_daily_token_limit BETWEEN 1 AND 100000000000))
                   AND (ai_customer_daily_cost_limit_millicents IS NULL
                    OR (ai_provider IS NOT NULL AND ai_customer_daily_cost_limit_millicents BETWEEN 1 AND 1000000000000))) NOT VALID;
    END IF;
END$$;

-- One customer's own limits on one integration. A NULL column keeps the
-- integration's setting for that kind.
CREATE TABLE IF NOT EXISTS outbound_ai_customer_limits (
    integration_id               uuid NOT NULL REFERENCES outbound_integrations (id) ON DELETE CASCADE,
    platform_tenant_id           uuid NOT NULL REFERENCES platform_tenants (id) ON DELETE CASCADE,
    daily_token_limit            bigint,
    daily_cost_limit_millicents  bigint,
    created_at                   timestamptz NOT NULL DEFAULT now(),
    updated_at                   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (integration_id, platform_tenant_id),
    CONSTRAINT outbound_ai_customer_limits_values_chk
        CHECK ((daily_token_limit IS NOT NULL OR daily_cost_limit_millicents IS NOT NULL)
               AND (daily_token_limit IS NULL OR daily_token_limit BETWEEN 1 AND 100000000000)
               AND (daily_cost_limit_millicents IS NULL OR daily_cost_limit_millicents BETWEEN 1 AND 1000000000000))
);
CREATE INDEX IF NOT EXISTS outbound_ai_customer_limits_tenant_idx
    ON outbound_ai_customer_limits (platform_tenant_id);
COMMENT ON TABLE outbound_ai_customer_limits IS
    'Per-customer daily AI limits overriding the integration''s (ADR-20261212122309); written by apid.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS outbound_ai_customer_limits;
ALTER TABLE outbound_admission_leases
    DROP COLUMN IF EXISTS ai_platform_tenant_id;
ALTER TABLE outbound_integrations
    DROP CONSTRAINT IF EXISTS outbound_integrations_ai_customer_limits_chk,
    DROP COLUMN IF EXISTS ai_customer_daily_cost_limit_millicents,
    DROP COLUMN IF EXISTS ai_customer_daily_token_limit;
-- +goose StatementEnd

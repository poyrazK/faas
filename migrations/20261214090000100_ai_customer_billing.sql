-- filename: 20261214090000100_ai_customer_billing.sql
-- AI spend per customer (ADR-20261212122309), slice 6: a tenant rate card
-- can bill AI gateway cost on to the customer with a markup, and tenant
-- statements record which AI minutes they billed. Additive: the CHECK on
-- platform_tenant_rate_cards is added NOT VALID and validated by
-- 20261214090000200.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE platform_tenant_rate_cards
    ADD COLUMN IF NOT EXISTS ai_markup_basis_points integer;
-- Private, like coverage: the AI minutes (tokens and USD cost) each
-- revision billed, so a later revision bills only what arrived since.
ALTER TABLE platform_tenant_statements
    ADD COLUMN IF NOT EXISTS ai_coverage jsonb NOT NULL DEFAULT '[]'::jsonb;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint
                   WHERE conname = 'platform_tenant_rate_cards_ai_markup_chk' AND conrelid = 'platform_tenant_rate_cards'::regclass) THEN
        ALTER TABLE platform_tenant_rate_cards ADD CONSTRAINT platform_tenant_rate_cards_ai_markup_chk
            CHECK (ai_markup_basis_points IS NULL
                   OR (ai_markup_basis_points BETWEEN 0 AND 100000 AND currency = 'USD' AND unit = 'request')) NOT VALID;
    END IF;
END$$;
COMMENT ON COLUMN platform_tenant_rate_cards.ai_markup_basis_points IS
    'AI gateway cost billed to the tenant at cost x (10000 + this) / 10000; NULL bills no AI (ADR-20261212122309).';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_statements
    DROP COLUMN IF EXISTS ai_coverage;
ALTER TABLE platform_tenant_rate_cards
    DROP CONSTRAINT IF EXISTS platform_tenant_rate_cards_ai_markup_chk,
    DROP COLUMN IF EXISTS ai_markup_basis_points;
-- +goose StatementEnd

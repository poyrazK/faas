-- filename: 20261217091500100_platform_tenant_unbilled_compute.sql
-- Customer 360 amendment 1 (ADR-20261209093623): the execution time of a
-- tenant's unbilled requests, so its share of an app's cost counts them.
-- Billing never reads the column. Additive: the CHECK is added NOT VALID and
-- validated by 20261217091500200.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE platform_tenant_usage_minutes
    ADD COLUMN IF NOT EXISTS unbilled_compute_ms bigint NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint
                   WHERE conname = 'platform_tenant_usage_minutes_unbilled_compute_chk'
                     AND conrelid = 'platform_tenant_usage_minutes'::regclass) THEN
        ALTER TABLE platform_tenant_usage_minutes ADD CONSTRAINT platform_tenant_usage_minutes_unbilled_compute_chk
            CHECK (unbilled_compute_ms >= 0) NOT VALID;
    END IF;
END$$;
COMMENT ON COLUMN platform_tenant_usage_minutes.unbilled_compute_ms IS
    'Execution time of the minute''s unbilled requests, for Customer 360 cost shares only (ADR-20261209093623 amendment 1).';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_usage_minutes
    DROP COLUMN IF EXISTS unbilled_compute_ms;
-- +goose StatementEnd

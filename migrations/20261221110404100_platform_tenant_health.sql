-- filename: 20261221110404100_platform_tenant_health.sql
-- migration-compat: expand
-- ADR-20261220191127: a health score for each platform tenant.
-- platform_tenant_health holds the current score, band and reasons the
-- hourly pass computed, for the owner (every signal) and for the tenant's own
-- view (without negative margin), the UTC day each event kind last
-- published, so each publishes at most once per tenant per day, and the band
-- the last band event announced (published_band), so a change the daily
-- limit held back publishes the next day.
-- platform_tenant_health_days keeps one point per tenant per UTC day for the
-- drop rule and the trend (api.CustomerHealthHistoryDays).

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS platform_tenant_health (
    tenant_id uuid PRIMARY KEY REFERENCES platform_tenants(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    score integer NOT NULL CONSTRAINT platform_tenant_health_score_chk CHECK (score BETWEEN 0 AND 100),
    band text NOT NULL CONSTRAINT platform_tenant_health_band_chk CHECK (band IN ('healthy', 'at_risk', 'critical', 'unknown')),
    reasons jsonb NOT NULL DEFAULT '[]'::jsonb CONSTRAINT platform_tenant_health_reasons_chk CHECK (jsonb_typeof(reasons) = 'array'),
    tenant_score integer NOT NULL CONSTRAINT platform_tenant_health_tenant_score_chk CHECK (tenant_score BETWEEN 0 AND 100),
    tenant_band text NOT NULL CONSTRAINT platform_tenant_health_tenant_band_chk CHECK (tenant_band IN ('healthy', 'at_risk', 'critical', 'unknown')),
    tenant_reasons jsonb NOT NULL DEFAULT '[]'::jsonb CONSTRAINT platform_tenant_health_tenant_reasons_chk CHECK (jsonb_typeof(tenant_reasons) = 'array'),
    computed_at timestamptz NOT NULL,
    band_event_day date,
    drop_event_day date,
    published_band text CONSTRAINT platform_tenant_health_published_band_chk
        CHECK (published_band IN ('healthy', 'at_risk', 'critical'))
);
CREATE INDEX IF NOT EXISTS platform_tenant_health_account_score_idx
    ON platform_tenant_health (account_id, score, tenant_id);
CREATE INDEX IF NOT EXISTS platform_tenant_health_account_computed_idx
    ON platform_tenant_health (account_id, computed_at);

CREATE TABLE IF NOT EXISTS platform_tenant_health_days (
    tenant_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    day date NOT NULL,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    score integer NOT NULL CONSTRAINT platform_tenant_health_days_score_chk CHECK (score BETWEEN 0 AND 100),
    band text NOT NULL CONSTRAINT platform_tenant_health_days_band_chk CHECK (band IN ('healthy', 'at_risk', 'critical', 'unknown')),
    PRIMARY KEY (tenant_id, day)
);
CREATE INDEX IF NOT EXISTS platform_tenant_health_days_day_idx
    ON platform_tenant_health_days (day);

-- +goose Down
DROP TABLE IF EXISTS platform_tenant_health_days;
DROP TABLE IF EXISTS platform_tenant_health;

-- filename: 20261221110404200_customer_health_events.sql
-- Customer health score (ADR-20261220191127), slice 2: gregale.customers
-- platform events. apid's hourly pass publishes customer.health_band_changed
-- and customer.health_dropped through publish_platform_event in the
-- transaction that stores the score; like the other platform sources they
-- are kept only when a subscription or workflow receives them. The pass reads
-- an account's daily points at once, so they get an account index. Additive.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email', 'gregale.ai',
                            'gregale.analytics', 'gregale.secrets', 'gregale.customers') $$;

CREATE INDEX IF NOT EXISTS platform_tenant_health_days_account_day_idx
    ON platform_tenant_health_days (account_id, day);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP INDEX IF EXISTS platform_tenant_health_days_account_day_idx;
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email', 'gregale.ai',
                            'gregale.analytics', 'gregale.secrets') $$;
-- +goose StatementEnd

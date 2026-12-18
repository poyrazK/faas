-- filename: 20261218101224098_analytics_cohort_events.sql
-- Cohort membership changes on the event bus (ADR-20261218100941). A cohort
-- publishes gregale.analytics cohort.entered / cohort.left / cohort.changed
-- from its refresh transaction only when events is on (opt-in, default off).
-- gregale.analytics events are kept only when a subscription or workflow
-- receives them. Additive.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE analytics_cohorts ADD COLUMN IF NOT EXISTS events boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS members_computed boolean NOT NULL DEFAULT false;
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email', 'gregale.ai',
                            'gregale.analytics') $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email', 'gregale.ai') $$;
ALTER TABLE analytics_cohorts DROP COLUMN IF EXISTS members_computed, DROP COLUMN IF EXISTS events;
-- +goose StatementEnd

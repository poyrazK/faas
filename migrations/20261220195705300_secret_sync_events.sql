-- filename: 20261220195705300_secret_sync_events.sql
-- Secret sync runs on the event bus (ADR-20261218082208 §6). A run that
-- changes keys publishes gregale.secrets secret.sync.applied; a sync that
-- starts failing, changes error code or is disabled publishes
-- secret.sync.failed. Neither carries a value. gregale.secrets events are
-- kept only when a subscription or workflow receives them. Function only.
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
                            'gregale.analytics', 'gregale.secrets') $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email', 'gregale.ai',
                            'gregale.analytics') $$;
-- +goose StatementEnd

-- filename: 20261215131921400_ai_customer_limit_events.sql
-- AI spend per customer (ADR-20261212122309), slice 5: gregale.ai platform
-- events. outboundd inserts one row the first time a customer's UTC day
-- crosses OutboundAICustomerThresholdPercent of a limit, and the first time
-- a call of the customer is refused by one; the primary key makes each at
-- most once per integration, customer, day, limit kind and event. The
-- insert trigger publishes the event in the same transaction. Events are
-- kept only when a subscription or workflow receives them. Data is IDs and
-- small facts only. Additive.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email', 'gregale.ai') $$;

CREATE TABLE IF NOT EXISTS outbound_ai_customer_limit_events (
    integration_id      uuid NOT NULL REFERENCES outbound_integrations (id) ON DELETE CASCADE,
    platform_tenant_id  uuid NOT NULL,
    usage_date          date NOT NULL,
    limit_kind          text NOT NULL,
    event               text NOT NULL,
    percent             integer,
    created_at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (integration_id, platform_tenant_id, usage_date, limit_kind, event),
    CONSTRAINT outbound_ai_customer_limit_events_kind_chk CHECK (limit_kind IN ('tokens', 'cost')),
    CONSTRAINT outbound_ai_customer_limit_events_event_chk CHECK (
        (event = 'threshold' AND percent BETWEEN 0 AND 1000000) OR (event = 'reached' AND percent IS NULL))
);
CREATE INDEX IF NOT EXISTS outbound_ai_customer_limit_events_prune_idx
    ON outbound_ai_customer_limit_events (usage_date);
COMMENT ON TABLE outbound_ai_customer_limit_events IS
    'Once-a-day markers of gregale.ai customer limit events (ADR-20261212122309); written by outboundd.';

CREATE OR REPLACE FUNCTION publish_ai_customer_limit_event() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    account uuid;
BEGIN
    SELECT integration.account_id INTO account FROM outbound_integrations integration WHERE integration.id = NEW.integration_id;
    IF account IS NULL THEN
        RETURN NULL;
    END IF;
    PERFORM publish_platform_event(account, 'gregale.ai',
        CASE NEW.event WHEN 'threshold' THEN 'ai.customer_limit_threshold' ELSE 'ai.customer_limit_reached' END,
        jsonb_strip_nulls(jsonb_build_object('integration_id', NEW.integration_id, 'tenant_id', NEW.platform_tenant_id,
                                             'usage_date', NEW.usage_date, 'limit', NEW.limit_kind, 'percent', NEW.percent)),
        NULL, NULL);
    RETURN NULL;
END;
$$;

CREATE OR REPLACE TRIGGER outbound_ai_customer_limit_events_platform_events
AFTER INSERT ON outbound_ai_customer_limit_events
FOR EACH ROW EXECUTE FUNCTION publish_ai_customer_limit_event();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS outbound_ai_customer_limit_events;
DROP FUNCTION IF EXISTS publish_ai_customer_limit_event();
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email') $$;
-- +goose StatementEnd

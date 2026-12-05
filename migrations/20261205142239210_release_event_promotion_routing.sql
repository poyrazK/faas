-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_handler_check_hops
    ADD COLUMN IF NOT EXISTS routing_envelope jsonb CHECK (jsonb_typeof(routing_envelope) = 'object');

-- A write, rather than an advisory lock alone, detects a repeatable-read
-- promotion snapshot that predates a committed routing change.
CREATE TABLE IF NOT EXISTS release_event_routing_fences (
    account_id uuid PRIMARY KEY REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    revision bigint NOT NULL DEFAULT 1
);

CREATE OR REPLACE FUNCTION advance_release_event_routing_fence() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE affected uuid[];
BEGIN
    CASE TG_TABLE_NAME
    WHEN 'deployments' THEN
        IF (TG_OP = 'INSERT' OR OLD.traffic_percent <= 0 OR OLD.status <> 'live' OR OLD.scope NOT IN ('', 'default', 'production'))
           AND (TG_OP = 'DELETE' OR NEW.traffic_percent <= 0 OR NEW.status <> 'live' OR NEW.scope NOT IN ('', 'default', 'production'))
           AND NOT EXISTS (
               SELECT 1 FROM project_release_members m JOIN project_release_sets r ON r.id = m.release_id
               WHERE r.active AND r.environment_slug = 'production'
                 AND m.deployment_id IN (CASE WHEN TG_OP <> 'INSERT' THEN OLD.id END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.id END)
           ) THEN
            RETURN NULL;
        END IF;
        SELECT array_agg(DISTINCT account_id) INTO affected FROM apps
        WHERE EXISTS (SELECT 1 FROM event_subscriptions s WHERE s.app_id=apps.id AND s.enabled)
          AND id IN (CASE WHEN TG_OP <> 'INSERT' THEN OLD.app_id END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.app_id END);
    WHEN 'event_subscription_work_bindings' THEN
        SELECT array_agg(DISTINCT account_id) INTO affected FROM apps
        WHERE id IN (CASE WHEN TG_OP <> 'INSERT' THEN OLD.app_id END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.app_id END);
    WHEN 'project_release_members' THEN
        SELECT array_agg(DISTINCT account_id) INTO affected FROM project_release_sets
        WHERE active AND environment_slug = 'production'
          AND id IN (CASE WHEN TG_OP <> 'INSERT' THEN OLD.release_id END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.release_id END);
    WHEN 'project_release_sets' THEN
        IF (TG_OP = 'INSERT' OR NOT OLD.active OR OLD.environment_slug <> 'production')
           AND (TG_OP = 'DELETE' OR NOT NEW.active OR NEW.environment_slug <> 'production') THEN
            RETURN NULL;
        END IF;
        affected := ARRAY[CASE WHEN TG_OP <> 'INSERT' THEN OLD.account_id END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.account_id END];
    WHEN 'orgs' THEN
        SELECT array_agg(DISTINCT account_id) INTO affected FROM (
            SELECT account_id FROM org_memberships WHERE org_id = NEW.id
            UNION SELECT account_id FROM apps WHERE org_id = NEW.id
        ) AS owners;
    ELSE
        affected := ARRAY[CASE WHEN TG_OP <> 'INSERT' THEN OLD.account_id END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.account_id END];
    END CASE;
    INSERT INTO release_event_routing_fences (account_id)
        SELECT DISTINCT n.id FROM resource_namespaces n WHERE n.id = ANY(affected) ORDER BY n.id
    ON CONFLICT (account_id) DO UPDATE SET revision = release_event_routing_fences.revision + 1;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER release_event_routing_subscription_fence
    AFTER INSERT OR DELETE OR UPDATE OF account_id, app_id, enabled, source, type, filter, schema_versions, routing_retry_policy
    ON event_subscriptions FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();
CREATE OR REPLACE TRIGGER release_event_routing_work_fence
    AFTER INSERT OR DELETE OR UPDATE OF app_id, subscription_id
    ON event_subscription_work_bindings FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_routing_work_fence ON event_subscription_work_bindings;
DROP TRIGGER release_event_routing_subscription_fence ON event_subscriptions;
DROP FUNCTION advance_release_event_routing_fence();
DROP TABLE release_event_routing_fences;
ALTER TABLE release_event_handler_check_hops DROP COLUMN routing_envelope;
-- +goose StatementEnd

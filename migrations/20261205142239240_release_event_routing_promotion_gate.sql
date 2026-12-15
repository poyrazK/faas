-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE TRIGGER release_event_routing_project_fence
    AFTER INSERT OR DELETE OR UPDATE OF active, environment_slug, account_id, project_id ON project_release_sets
    FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();
CREATE OR REPLACE TRIGGER release_event_routing_project_member_fence
    AFTER INSERT OR UPDATE OR DELETE ON project_release_members
    FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();

CREATE OR REPLACE FUNCTION guard_release_event_promotion_routing() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status <> 'live' OR NEW.traffic_percent <= 0 OR NEW.scope NOT IN ('', 'default', 'prod', 'production')
       OR (OLD.status = 'live' AND NEW.traffic_percent <= OLD.traffic_percent
           AND NEW.app_id = OLD.app_id AND NEW.scope = OLD.scope) THEN
        RETURN NEW;
    END IF;
    IF EXISTS (SELECT 1 FROM release_event_handler_checks c WHERE c.deployment_id = NEW.id
        AND jsonb_typeof(c.policy->'subscriber') = 'object')
       AND NOT EXISTS (
          SELECT 1 FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.lifecycle_fences', true), ''), '[]')::jsonb) AS g(receipt)
          WHERE g.receipt->>'deployment_id' = NEW.id::text
            AND (g.receipt @> '{"event_routing_checked":true}' OR g.receipt @> '{"recovery":true}')
       ) THEN
        RAISE EXCEPTION 'release requires a current one-hop event routing proof'
            USING ERRCODE = '23514', CONSTRAINT = 'release_event_handler_check_required';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER release_event_promotion_routing_gate
    BEFORE UPDATE OF status, traffic_percent, app_id, scope ON deployments
    FOR EACH ROW EXECUTE FUNCTION guard_release_event_promotion_routing();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_promotion_routing_gate ON deployments;
DROP FUNCTION guard_release_event_promotion_routing();
DROP TRIGGER release_event_routing_project_member_fence ON project_release_members;
DROP TRIGGER release_event_routing_project_fence ON project_release_sets;
-- +goose StatementEnd

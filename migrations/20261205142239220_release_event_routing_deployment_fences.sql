-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE TRIGGER release_event_routing_deployment_fence
    AFTER INSERT OR DELETE OR UPDATE OF status, traffic_percent, app_id, scope, deleted_at, rollout_state, canary_total_steps,
        rootfs_key, rootfs_bytes, build_id, image_digest, runtime_base, handler, override_entrypoint,
        override_cmd, override_port, override_healthcheck, inferred_profile, api_hosting_receipt,
        full_rootfs_override, full_rootfs_allow_auto, sidecars ON deployments FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();
CREATE OR REPLACE TRIGGER release_event_routing_app_fence
    AFTER UPDATE OF account_id, org_id, status, slug, project_id, preview_of_slug ON apps
    FOR EACH ROW WHEN ((OLD.account_id, OLD.org_id, OLD.status, OLD.slug, OLD.project_id, OLD.preview_of_slug)
        IS DISTINCT FROM (NEW.account_id, NEW.org_id, NEW.status, NEW.slug, NEW.project_id, NEW.preview_of_slug))
    EXECUTE FUNCTION advance_release_event_routing_fence();
CREATE OR REPLACE TRIGGER release_event_routing_sandbox_fence
    AFTER INSERT OR DELETE ON scenario_test_action_policies
    FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_routing_sandbox_fence ON scenario_test_action_policies;
DROP TRIGGER release_event_routing_app_fence ON apps;
DROP TRIGGER release_event_routing_deployment_fence ON deployments;
-- +goose StatementEnd

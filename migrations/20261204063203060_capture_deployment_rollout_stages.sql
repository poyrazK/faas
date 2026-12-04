-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE CONSTRAINT TRIGGER deployment_rollout_stage_traffic
    AFTER INSERT OR UPDATE OF status, traffic_percent, scope, canary_step, canary_total_steps, rollout_state, deleted_at OR DELETE ON deployments
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION record_deployment_rollout_stage();

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER deployment_rollout_stage_traffic ON deployments;

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'deployments'::regclass AND tgname = 'deployment_rollout_stage_traffic') THEN
        CREATE CONSTRAINT TRIGGER deployment_rollout_stage_traffic
            AFTER INSERT OR UPDATE OF status, traffic_percent, scope, canary_step, canary_total_steps, rollout_state, deleted_at OR DELETE ON deployments
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION record_deployment_rollout_stage();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER deployment_rollout_stage_traffic ON deployments;

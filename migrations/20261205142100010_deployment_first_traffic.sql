-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS deployment_first_traffic (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    serving_before jsonb NOT NULL CHECK (jsonb_typeof(serving_before) = 'array')
);

-- Capture the committed routing set before the first weight change in each
-- lane. Cutovers may lower old siblings in separate statements before raising
-- the candidate. A transaction-local snapshot preserves their original weights.
CREATE OR REPLACE FUNCTION capture_deployment_traffic_baseline() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    lane text := CASE WHEN NEW.scope = 'default' THEN 'production' ELSE NEW.scope END;
    lane_key text := NEW.app_id::text || ':' || lane;
    baselines jsonb;
    serving_scope text := lane;
    previous jsonb;
    old_weight integer := 0;
    new_weight integer := CASE WHEN NEW.status = 'live' THEN NEW.traffic_percent ELSE 0 END;
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.status = 'live' THEN old_weight := OLD.traffic_percent; END IF;
    IF old_weight = new_weight THEN RETURN NEW; END IF;

    baselines := coalesce(nullif(current_setting('gregale.first_traffic_baselines', true), '')::jsonb, '{}'::jsonb);
    IF baselines ? lane_key THEN RETURN NEW; END IF;

    -- Graph membership can route a zero-weight deployment. The percentage
    -- snapshot cannot describe a lane currently routed by a release graph.
    IF EXISTS (SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id = r.id
                WHERE r.active AND r.environment_slug = lane AND m.app_id = NEW.app_id) THEN
        previous := 'null'::jsonb;
    ELSE
        IF lane = 'production' AND NOT EXISTS (
            SELECT 1 FROM deployments WHERE app_id = NEW.app_id AND scope = 'production'
             AND status = 'live' AND traffic_percent > 0
        ) THEN serving_scope := 'default'; END IF;
        SELECT coalesce(jsonb_agg(jsonb_build_object('deployment_id', id, 'revision', revision,
                   'scope', scope, 'traffic_percent', traffic_percent) ORDER BY traffic_percent DESC, id), '[]'::jsonb)
          INTO previous FROM deployments WHERE app_id = NEW.app_id AND scope = serving_scope
           AND status = 'live' AND traffic_percent > 0;
    END IF;
    PERFORM set_config('gregale.first_traffic_baselines', (baselines || jsonb_build_object(lane_key, previous))::text, true);
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER zz_capture_deployment_traffic_baseline
    BEFORE INSERT OR UPDATE OF status, traffic_percent ON deployments
    FOR EACH ROW EXECUTE FUNCTION capture_deployment_traffic_baseline();

DO $install$
BEGIN
    IF to_regprocedure('record_deployment_first_traffic()') IS NULL THEN
        CREATE FUNCTION record_deployment_first_traffic() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            lane text := CASE WHEN NEW.scope = 'default' THEN 'production' ELSE NEW.scope END;
            lane_key text := NEW.app_id::text || ':' || lane;
            previous jsonb := nullif(current_setting('gregale.first_traffic_baselines', true), '')::jsonb -> lane_key;
        BEGIN
            -- Restoring a deployment that served before the migration has no first
            -- traffic evidence. Existing receipts also survive every later activation.
            IF TG_OP = 'UPDATE' AND (OLD.serving_ended_at IS NOT NULL OR OLD.status IN ('superseded', 'parked')) THEN
                RETURN NULL;
            END IF;
            IF jsonb_typeof(previous) IS DISTINCT FROM 'array' THEN RETURN NULL; END IF;
            IF EXISTS (SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id = r.id
                        WHERE r.active AND r.environment_slug = lane AND m.app_id = NEW.app_id) THEN
                RETURN NULL;
            END IF;

            -- A provisional transition withdrawn in the same transaction never
            -- routed traffic. Named production also takes precedence over default.
            INSERT INTO deployment_first_traffic (deployment_id, serving_before)
            SELECT d.id, previous FROM deployments d
             WHERE d.id = NEW.id AND d.status = 'live' AND d.traffic_percent > 0
               AND (d.scope <> 'default' OR NOT EXISTS (
                   SELECT 1 FROM deployments named WHERE named.app_id = d.app_id AND named.scope = 'production'
                    AND named.status = 'live' AND named.traffic_percent > 0
               ))
            ON CONFLICT (deployment_id) DO NOTHING;
            RETURN NULL;
        END;
        $$;
    END IF;
END;
$install$;

DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'deployments'::regclass AND tgname = 'deployment_first_traffic_insert') THEN
        CREATE CONSTRAINT TRIGGER deployment_first_traffic_insert
            AFTER INSERT ON deployments DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            WHEN (NEW.status = 'live' AND NEW.traffic_percent > 0)
            EXECUTE FUNCTION record_deployment_first_traffic();
    END IF;
END;
$install$;

DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'deployments'::regclass AND tgname = 'deployment_first_traffic_update') THEN
        CREATE CONSTRAINT TRIGGER deployment_first_traffic_update
            AFTER UPDATE OF status, traffic_percent ON deployments DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            WHEN (NEW.status = 'live' AND NEW.traffic_percent > 0 AND (OLD.status <> 'live' OR OLD.traffic_percent = 0))
            EXECUTE FUNCTION record_deployment_first_traffic();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER deployment_first_traffic_update ON deployments;
DROP TRIGGER deployment_first_traffic_insert ON deployments;
DROP FUNCTION record_deployment_first_traffic();
DROP TRIGGER zz_capture_deployment_traffic_baseline ON deployments;
DROP FUNCTION capture_deployment_traffic_baseline();
DROP TABLE deployment_first_traffic;
-- +goose StatementEnd

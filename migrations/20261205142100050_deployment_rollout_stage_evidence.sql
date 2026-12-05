-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS deployment_rollout_stages (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    scope text NOT NULL CHECK (scope <> ''),
    baseline_id uuid NOT NULL,
    target_id uuid NOT NULL CHECK (target_id <> baseline_id),
    step integer NOT NULL CHECK (step > 0),
    target_percent integer NOT NULL CHECK (target_percent BETWEEN 1 AND 99),
    started_at timestamptz NOT NULL,
    ended_at timestamptz CHECK (ended_at >= started_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS deployment_rollout_stages_open_idx ON deployment_rollout_stages (app_id, scope) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS deployment_rollout_stages_pair_idx ON deployment_rollout_stages (app_id, baseline_id, target_id, started_at DESC, id DESC);

-- +goose StatementBegin
DO $install$
BEGIN
    IF to_regprocedure('refresh_deployment_rollout_stage(uuid,text,boolean)') IS NULL THEN
        CREATE FUNCTION refresh_deployment_rollout_stage(app uuid, lane text, allow_new boolean DEFAULT true) RETURNS void
            LANGUAGE plpgsql AS $$
        DECLARE
            serving_scope text := lane;
            current_stage deployment_rollout_stages%ROWTYPE;
            stable uuid;
            candidate uuid;
            candidate_step integer;
            candidate_percent integer;
            observed_at timestamptz;
        BEGIN
            IF NOT EXISTS (SELECT 1 FROM apps WHERE id = app) THEN RETURN; END IF;
            -- Serialize observations of a lane even when there is no open row yet.
            PERFORM pg_advisory_xact_lock(hashtextextended('gregale.rollout-stage:' || app::text || ':' || lane, 0));

            SELECT * INTO current_stage FROM deployment_rollout_stages
            WHERE app_id = app AND scope = lane AND ended_at IS NULL;
            IF current_stage.id IS NULL AND NOT allow_new THEN RETURN; END IF;

            -- Project release graph traffic is independent of these deployment weights.
            IF NOT EXISTS (
                SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id = r.id
                WHERE r.active AND r.environment_slug = lane AND m.app_id = app
            ) THEN
                IF lane = 'production' AND NOT EXISTS (
                    SELECT 1 FROM deployments WHERE app_id = app AND scope = 'production'
                      AND status = 'live' AND traffic_percent > 0 AND deleted_at IS NULL
                ) THEN serving_scope := 'default'; END IF;

                WITH serving AS (
                    SELECT id, traffic_percent, canary_step,
                           canary_total_steps > 0 AND canary_step >= 0 AND canary_step < canary_total_steps
                             AND coalesce(nullif(rollout_state, ''), 'pending') IN ('pending', 'rolling_out') AS is_canary
                    FROM deployments WHERE app_id = app
                      AND (scope = serving_scope OR (serving_scope = 'default' AND scope = ''))
                      AND status = 'live' AND traffic_percent > 0 AND deleted_at IS NULL
                )
                SELECT (min(id::text) FILTER (WHERE NOT is_canary))::uuid,
                       (min(id::text) FILTER (WHERE is_canary))::uuid,
                       min(canary_step) FILTER (WHERE is_canary) + 1,
                       min(traffic_percent) FILTER (WHERE is_canary)
                INTO stable, candidate, candidate_step, candidate_percent
                FROM serving HAVING count(*) = 2 AND count(*) FILTER (WHERE is_canary) = 1 AND sum(traffic_percent) = 100;
            END IF;

            IF current_stage.id IS NOT NULL AND
               (current_stage.baseline_id, current_stage.target_id, current_stage.step, current_stage.target_percent) =
               (stable, candidate, candidate_step, candidate_percent) THEN RETURN; END IF;
            IF current_stage.id IS NULL AND candidate IS NULL THEN RETURN; END IF;

            observed_at := clock_timestamp();
            IF current_stage.id IS NOT NULL THEN
                observed_at := greatest(observed_at, current_stage.started_at);
                UPDATE deployment_rollout_stages SET ended_at = observed_at WHERE id = current_stage.id;
            END IF;
            IF candidate IS NOT NULL THEN
                INSERT INTO deployment_rollout_stages (app_id, scope, baseline_id, target_id, step, target_percent, started_at)
                VALUES (app, lane, stable, candidate, candidate_step, candidate_percent, observed_at);
            END IF;
        END;
        $$;
    END IF;
END;
$install$;

CREATE OR REPLACE FUNCTION record_deployment_rollout_stage() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' AND OLD.status = 'live' AND OLD.traffic_percent > 0 THEN
        PERFORM refresh_deployment_rollout_stage(OLD.app_id, CASE WHEN OLD.scope IN ('', 'default') THEN 'production' ELSE OLD.scope END);
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.status = 'live' AND NEW.traffic_percent > 0 AND
       (TG_OP = 'INSERT' OR OLD.status <> 'live' OR OLD.traffic_percent <= 0 OR OLD.scope IS DISTINCT FROM NEW.scope OR OLD.app_id IS DISTINCT FROM NEW.app_id) THEN
        PERFORM refresh_deployment_rollout_stage(NEW.app_id, CASE WHEN NEW.scope IN ('', 'default') THEN 'production' ELSE NEW.scope END);
    END IF;
    RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION record_project_rollout_stage() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    member record;
BEGIN
    IF TG_TABLE_NAME = 'project_release_sets' THEN
        -- A graph takeover or release ends the prior weighted observation.
        FOR member IN SELECT app_id FROM project_release_members WHERE release_id = NEW.id ORDER BY app_id LOOP
            PERFORM refresh_deployment_rollout_stage(member.app_id, NEW.environment_slug, false);
        END LOOP;
    ELSE
        IF TG_OP <> 'INSERT' THEN
            FOR member IN SELECT environment_slug FROM project_release_sets WHERE id = OLD.release_id LOOP
                PERFORM refresh_deployment_rollout_stage(OLD.app_id, member.environment_slug, false);
            END LOOP;
        END IF;
        IF TG_OP <> 'DELETE' THEN
            FOR member IN SELECT environment_slug FROM project_release_sets WHERE id = NEW.release_id AND active LOOP
                PERFORM refresh_deployment_rollout_stage(NEW.app_id, member.environment_slug, false);
            END LOOP;
        END IF;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'project_release_sets'::regclass AND tgname = 'deployment_rollout_stage_graph') THEN
        CREATE CONSTRAINT TRIGGER deployment_rollout_stage_graph
            AFTER UPDATE OF active ON project_release_sets
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            WHEN (OLD.active IS DISTINCT FROM NEW.active)
            EXECUTE FUNCTION record_project_rollout_stage();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'project_release_members'::regclass AND tgname = 'deployment_rollout_stage_graph_members') THEN
        CREATE CONSTRAINT TRIGGER deployment_rollout_stage_graph_members
            AFTER INSERT OR UPDATE OF app_id, release_id OR DELETE ON project_release_members
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION record_project_rollout_stage();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER deployment_rollout_stage_graph_members ON project_release_members;
DROP TRIGGER deployment_rollout_stage_graph ON project_release_sets;
DROP FUNCTION record_project_rollout_stage();
DROP FUNCTION record_deployment_rollout_stage();
DROP FUNCTION refresh_deployment_rollout_stage(uuid, text, boolean);
DROP TABLE deployment_rollout_stages;

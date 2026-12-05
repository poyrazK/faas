-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE deployment_rollout_stages
    ADD COLUMN IF NOT EXISTS rollout_started_at timestamptz,
    ADD COLUMN IF NOT EXISTS baseline_full_started_at timestamptz;

CREATE TABLE IF NOT EXISTS deployment_full_traffic_intervals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    scope text NOT NULL CHECK (scope <> ''),
    deployment_id uuid NOT NULL,
    started_at timestamptz NOT NULL,
    ended_at timestamptz CHECK (ended_at >= started_at),
    last_stage_id uuid,
    baseline_id uuid CHECK (baseline_id <> deployment_id),
    rollout_started_at timestamptz CHECK (rollout_started_at <= started_at),
    baseline_full_started_at timestamptz CHECK (baseline_full_started_at <= rollout_started_at),
    CHECK ((last_stage_id IS NULL) = (baseline_id IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS deployment_full_traffic_open_idx
    ON deployment_full_traffic_intervals (app_id, scope) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS deployment_full_traffic_promotions_due_idx
    ON deployment_full_traffic_intervals (started_at, id) WHERE last_stage_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS deployment_full_traffic_promotions_history_idx
    ON deployment_full_traffic_intervals (app_id, deployment_id, started_at, id) WHERE last_stage_id IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refresh_deployment_rollout_stage(app uuid, lane text, allow_new boolean DEFAULT true) RETURNS void
    LANGUAGE plpgsql AS $$
DECLARE
    serving_scope text := lane;
    current_stage deployment_rollout_stages%ROWTYPE;
    current_full deployment_full_traffic_intervals%ROWTYPE;
    sole uuid;
    rollout_start timestamptz;
    baseline_full_start timestamptz;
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
    SELECT * INTO current_full FROM deployment_full_traffic_intervals
    WHERE app_id = app AND scope = lane AND ended_at IS NULL;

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
        SELECT (min(id::text) FILTER (WHERE NOT is_canary AND is_split))::uuid,
               (min(id::text) FILTER (WHERE is_canary AND is_split))::uuid,
               min(canary_step) FILTER (WHERE is_canary AND is_split) + 1,
               min(traffic_percent) FILTER (WHERE is_canary AND is_split),
               (min(id::text) FILTER (WHERE is_sole))::uuid
        INTO stable, candidate, candidate_step, candidate_percent, sole
        FROM (
            SELECT serving.*,
                   count(*) OVER () = 2 AND count(*) FILTER (WHERE is_canary) OVER () = 1
                     AND sum(traffic_percent) OVER () = 100 AS is_split,
                   count(*) OVER () = 1 AND traffic_percent = 100 AS is_sole
              FROM serving
        ) routed;
    END IF;
    IF current_stage.id IS NULL AND NOT allow_new THEN candidate := NULL; END IF;

    observed_at := greatest(clock_timestamp(), current_stage.started_at, current_full.started_at);
    IF current_full.deployment_id IS DISTINCT FROM sole THEN
        IF current_full.id IS NOT NULL THEN
            UPDATE deployment_full_traffic_intervals SET ended_at = observed_at WHERE id = current_full.id;
        END IF;
        IF sole IS NOT NULL THEN
            INSERT INTO deployment_full_traffic_intervals
                (app_id, scope, deployment_id, started_at, last_stage_id, baseline_id, rollout_started_at, baseline_full_started_at)
            VALUES (app, lane, sole, observed_at,
                    CASE WHEN allow_new AND sole = current_stage.target_id THEN current_stage.id END,
                    CASE WHEN allow_new AND sole = current_stage.target_id THEN current_stage.baseline_id END,
                    CASE WHEN allow_new AND sole = current_stage.target_id THEN current_stage.rollout_started_at END,
                    CASE WHEN allow_new AND sole = current_stage.target_id THEN current_stage.baseline_full_started_at END);
        END IF;
    END IF;

    IF current_stage.id IS NOT NULL AND
       (current_stage.baseline_id, current_stage.target_id, current_stage.step, current_stage.target_percent) =
       (stable, candidate, candidate_step, candidate_percent) THEN RETURN; END IF;
    IF current_stage.id IS NULL AND candidate IS NULL THEN RETURN; END IF;

    IF current_stage.id IS NOT NULL THEN
        UPDATE deployment_rollout_stages SET ended_at = observed_at WHERE id = current_stage.id;
    END IF;
    IF candidate IS NOT NULL THEN
        IF current_stage.baseline_id = stable AND current_stage.target_id = candidate THEN
            rollout_start := current_stage.rollout_started_at;
            baseline_full_start := current_stage.baseline_full_started_at;
        ELSE
            rollout_start := observed_at;
            IF current_full.deployment_id = stable THEN
                baseline_full_start := current_full.started_at;
            END IF;
        END IF;
        INSERT INTO deployment_rollout_stages
            (app_id, scope, baseline_id, target_id, step, target_percent, started_at, rollout_started_at, baseline_full_started_at)
        VALUES (app, lane, stable, candidate, candidate_step, candidate_percent, observed_at, rollout_start, baseline_full_start);
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refresh_deployment_rollout_stage(app uuid, lane text, allow_new boolean DEFAULT true) RETURNS void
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
-- +goose StatementEnd

DROP TABLE deployment_full_traffic_intervals;
ALTER TABLE deployment_rollout_stages DROP COLUMN baseline_full_started_at, DROP COLUMN rollout_started_at;

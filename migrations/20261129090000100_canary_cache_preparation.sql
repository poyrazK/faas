-- +goose Up
ALTER TABLE response_cache_deploy_plans
    ADD COLUMN canary_preparation_policy text NOT NULL DEFAULT '',
    ADD CONSTRAINT response_cache_canary_preparation_policy CHECK (canary_preparation_policy IN ('', 'hold', 'regular_refresh'));

CREATE TABLE canary_cache_preparations (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    step integer NOT NULL CHECK (step >= 0),
    plan_updated_at timestamptz NOT NULL,
    policy text NOT NULL CHECK (policy IN ('hold', 'regular_refresh')),
    state text NOT NULL CHECK (state IN ('queued', 'preparing', 'ready', 'failed', 'prepared', 'regular_refresh')),
    attempt_id uuid,
    lease_until timestamptz,
    stage_id uuid,
    fresh_until timestamptz,
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ready_at timestamptz,
    cutover_at timestamptz,
    detail text NOT NULL DEFAULT ''
);

CREATE INDEX canary_cache_preparations_due_idx ON canary_cache_preparations (requested_at, deployment_id)
    WHERE state IN ('queued', 'preparing');

-- +goose Down
DROP TABLE canary_cache_preparations;
ALTER TABLE response_cache_deploy_plans DROP COLUMN canary_preparation_policy;

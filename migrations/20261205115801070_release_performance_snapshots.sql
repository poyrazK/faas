-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_performance_snapshots (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'::uuid),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    baseline_deployment_id uuid NOT NULL,
    target_deployment_id uuid NOT NULL CHECK (target_deployment_id <> baseline_deployment_id),
    observed_at timestamptz NOT NULL,
    saved_at timestamptz NOT NULL DEFAULT now() CHECK (observed_at <= saved_at + interval '1 minute'),
    evidence jsonb NOT NULL CHECK (jsonb_typeof(evidence) = 'object' AND pg_column_size(evidence) <= 2097152)
);
CREATE INDEX IF NOT EXISTS release_performance_snapshots_history_idx ON release_performance_snapshots (app_id, target_deployment_id, saved_at DESC, id DESC);

-- +goose Down
DROP TABLE release_performance_snapshots;

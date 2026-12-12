-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS comparison_rollout_investigations (
    app_id uuid NOT NULL,
    attempt_id text NOT NULL,
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    collect_after timestamptz DEFAULT clock_timestamp(),
    completed_at timestamptz,
    evidence jsonb,
    PRIMARY KEY (app_id, attempt_id),
    FOREIGN KEY (app_id, attempt_id) REFERENCES comparison_rollout_transitions (app_id, attempt_id) ON DELETE CASCADE,
    CHECK ((collect_after IS NOT NULL AND completed_at IS NULL AND evidence IS NULL)
        OR (collect_after IS NULL AND completed_at IS NOT NULL AND evidence IS NOT NULL AND jsonb_typeof(evidence) = 'object'))
);

CREATE INDEX IF NOT EXISTS comparison_rollout_investigations_due
    ON comparison_rollout_investigations (collect_after, app_id, attempt_id)
    WHERE collect_after IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE comparison_rollout_investigations;

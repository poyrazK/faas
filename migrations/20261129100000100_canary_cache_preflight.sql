-- +goose Up
CREATE TABLE canary_cache_preflights (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    plan_updated_at timestamptz NOT NULL,
    attempt_id uuid NOT NULL,
    attempts integer NOT NULL DEFAULT 1 CHECK (attempts > 0),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease_until timestamptz,
    retry_at timestamptz,
    result jsonb
);

ALTER TABLE canary_cache_preparations ADD COLUMN first_held_at timestamptz;
UPDATE canary_cache_preparations SET first_held_at = held_at WHERE held_at IS NOT NULL;
CREATE INDEX canary_cache_preparations_requested_idx ON canary_cache_preparations (requested_at);

-- +goose Down
DROP INDEX canary_cache_preparations_requested_idx;
ALTER TABLE canary_cache_preparations DROP COLUMN first_held_at;
DROP TABLE canary_cache_preflights;

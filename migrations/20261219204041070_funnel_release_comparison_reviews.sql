-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS funnel_release_comparison_reviews (
    id uuid PRIMARY KEY,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    release_id uuid NOT NULL,
    report_name text NOT NULL CHECK (octet_length(report_name) BETWEEN 1 AND 128),
    created_at timestamptz NOT NULL,
    snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object')
);

CREATE INDEX IF NOT EXISTS funnel_release_comparison_reviews_env_created
    ON funnel_release_comparison_reviews (environment_id, created_at DESC, id DESC);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS funnel_release_comparison_reviews;

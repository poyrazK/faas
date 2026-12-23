-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS funnel_release_reviews (
    id uuid PRIMARY KEY,
    environment_id uuid NOT NULL,
    config_version bigint NOT NULL CHECK (config_version > 0),
    flag text NOT NULL CHECK (flag ~ '^[a-z][a-z0-9_-]{0,63}$'),
    report_name text NOT NULL CHECK (octet_length(report_name) BETWEEN 1 AND 128),
    created_at timestamptz NOT NULL,
    snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object'),
    FOREIGN KEY (environment_id, config_version)
        REFERENCES feature_flag_versions (environment_id, version) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS funnel_release_reviews_environment_created
    ON funnel_release_reviews (environment_id, created_at DESC, id DESC);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS funnel_release_reviews;

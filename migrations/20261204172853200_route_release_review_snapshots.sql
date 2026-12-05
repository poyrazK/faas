-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS route_release_review_snapshots (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    candidate_deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    scope text NOT NULL,
    environment_id uuid,
    evidence_sha256 text NOT NULL,
    saved_at timestamptz DEFAULT clock_timestamp() NOT NULL,
    evidence jsonb NOT NULL,
    PRIMARY KEY (app_id, evidence_sha256),
    CONSTRAINT route_release_review_snapshots_digest_check CHECK (evidence_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT route_release_review_snapshots_size_check CHECK (octet_length(evidence::text) <= 262144)
);

CREATE INDEX IF NOT EXISTS route_release_review_snapshots_history_idx
    ON route_release_review_snapshots (app_id, candidate_deployment_id, scope, environment_id, saved_at DESC, evidence_sha256 DESC);

-- +goose Down
DROP TABLE IF EXISTS route_release_review_snapshots;

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE deployment_rebuilds (
    id uuid PRIMARY KEY,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    review jsonb NOT NULL,
    expires_at timestamptz NOT NULL,
    started_at timestamptz,
    claim_id uuid,
    claim_until timestamptz,
    CONSTRAINT deployment_rebuilds_claim_check CHECK ((claim_id IS NULL) = (claim_until IS NULL))
);

CREATE INDEX deployment_rebuilds_deployment_id_idx ON deployment_rebuilds (deployment_id);

ALTER TABLE builds ADD CONSTRAINT builds_cache_status_rebuild_check
    CHECK (cache_status IS NULL OR cache_status IN ('hit', 'miss', 'invalidated', 'bypassed')) NOT VALID;
-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Keep cache evidence readable after rolling back the receipt API.
DROP TABLE deployment_rebuilds;

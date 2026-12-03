-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE deployment_release_postgres_evidence (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    bindings jsonb NOT NULL CHECK (jsonb_typeof(bindings) = 'object')
);

-- +goose Down
DROP TABLE deployment_release_postgres_evidence;

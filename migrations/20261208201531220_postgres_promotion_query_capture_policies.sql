-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_postgres_capture_policies (
    environment_id uuid PRIMARY KEY REFERENCES project_environments(id) ON DELETE CASCADE,
    binding_id uuid NOT NULL REFERENCES managed_postgres_bindings(id) ON DELETE CASCADE,
    org_id uuid NOT NULL,
    enabled_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX IF NOT EXISTS project_postgres_capture_policies_binding_idx
    ON project_postgres_capture_policies (binding_id);

-- +goose Down
DROP TABLE project_postgres_capture_policies;

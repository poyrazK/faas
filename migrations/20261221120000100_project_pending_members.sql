-- migration-compat: expand
-- ADR-20261219113705 slice 2. Apps added to a managed project (repository link
-- or active release set) wait here until a production release includes them;
-- release publication's full-membership check skips them until then.
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_pending_members (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    source text NOT NULL CHECK (source IN ('add_app', 'create')),
    added_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS project_pending_members_project_idx ON project_pending_members(project_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE project_pending_members;

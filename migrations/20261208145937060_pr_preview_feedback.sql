-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS pr_preview_feedback (
    id uuid PRIMARY KEY,
    root_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL,
    commit_sha text NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    path text NOT NULL CHECK (length(path) BETWEEN 1 AND 2048),
    note text NOT NULL CHECK (octet_length(note) BETWEEN 1 AND 1024),
    created_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
    resolved_at timestamptz,
    resolved_deployment_id uuid,
    resolved_commit_sha text CHECK (resolved_commit_sha ~ '^[0-9a-f]{40}$'),
    CHECK ((resolved_at IS NULL) = (resolved_deployment_id IS NULL)
       AND (resolved_at IS NULL) = (resolved_commit_sha IS NULL))
);

CREATE INDEX IF NOT EXISTS pr_preview_feedback_root_list
    ON pr_preview_feedback (root_app_id, (resolved_at IS NULL) DESC, created_at DESC, id DESC);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE pr_preview_feedback;

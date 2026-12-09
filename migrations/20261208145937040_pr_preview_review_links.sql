-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS pr_preview_review_links (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    path text NOT NULL CHECK (length(path) BETWEEN 1 AND 2048),
    token_digest text NOT NULL UNIQUE CHECK (length(token_digest) = 64),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE pr_preview_review_links;

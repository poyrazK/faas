-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS pr_preview_fix_tracks (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    failed_deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    failed_revision bigint NOT NULL,
    pr_number integer NOT NULL,
    fix_commit_sha text NOT NULL,
    fix_deployment_id uuid,
    PRIMARY KEY (app_id, failed_deployment_id, fix_commit_sha),
    CHECK (fix_commit_sha ~ '^[0-9a-f]{40}$')
);

CREATE INDEX IF NOT EXISTS pr_preview_fix_tracks_pending
    ON pr_preview_fix_tracks (app_id, pr_number, fix_commit_sha)
    WHERE fix_deployment_id IS NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE pr_preview_fix_tracks;

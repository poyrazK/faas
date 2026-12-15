-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS pr_preview_production_reviews (
    id uuid PRIMARY KEY,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid REFERENCES orgs(id) ON DELETE CASCADE,
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    repository text NOT NULL,
    pr_number integer NOT NULL CHECK (pr_number > 0),
    preview_app_id uuid NOT NULL,
    preview_slug text NOT NULL,
    preview_deployment_id uuid NOT NULL,
    preview_commit_sha text NOT NULL,
    preview_verified_at timestamptz,
    preview_browser_check_id uuid,
    production_branch text NOT NULL,
    binding_id text NOT NULL,
    merge_commit_sha text NOT NULL,
    candidate_deployment_id uuid,
    candidate_revision integer,
    UNIQUE (app_id, repository_id, pr_number),
    CHECK ((candidate_deployment_id IS NULL) = (candidate_revision IS NULL))
);

CREATE INDEX IF NOT EXISTS pr_preview_production_review_lookup
    ON pr_preview_production_reviews (app_id, pr_number, lower(repository));
CREATE INDEX IF NOT EXISTS pr_preview_production_review_waiting
    ON pr_preview_production_reviews (app_id, merge_commit_sha)
    WHERE candidate_deployment_id IS NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE pr_preview_production_reviews;

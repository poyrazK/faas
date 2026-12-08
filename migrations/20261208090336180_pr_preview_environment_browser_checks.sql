-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE github_deploy_policies ADD COLUMN IF NOT EXISTS preview_browser_spec text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS pr_preview_environment_browser_checks (
    id uuid PRIMARY KEY,
    root_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    commit_sha text NOT NULL,
    selection_sha text NOT NULL,
    trigger_deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    run_id text NOT NULL,
    run_attempt bigint NOT NULL CHECK (run_attempt > 0),
    outcome text NOT NULL CHECK (outcome IN ('running', 'passed', 'failed')),
    report jsonb NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (root_app_id, commit_sha, selection_sha, run_id, run_attempt)
);

CREATE INDEX IF NOT EXISTS pr_preview_environment_browser_selection
    ON pr_preview_environment_browser_checks (root_app_id, commit_sha, selection_sha, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS pr_preview_environment_browser_trigger ON pr_preview_environment_browser_checks (trigger_deployment_id);

CREATE TABLE IF NOT EXISTS pr_preview_environment_browser_grants (
    check_id uuid NOT NULL REFERENCES pr_preview_environment_browser_checks(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    token_digest text NOT NULL CHECK (length(token_digest) = 64),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (check_id, deployment_id)
);
CREATE INDEX IF NOT EXISTS pr_preview_environment_browser_grant_token
    ON pr_preview_environment_browser_grants (deployment_id, token_digest);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE pr_preview_environment_browser_grants;
DROP TABLE pr_preview_environment_browser_checks;
ALTER TABLE github_deploy_policies DROP COLUMN preview_browser_spec;

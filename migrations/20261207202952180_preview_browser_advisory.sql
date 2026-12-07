-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE github_deploy_policies
    ADD COLUMN IF NOT EXISTS preview_browser_advisory boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS preview_browser_workflow text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS preview_browser_generation text NOT NULL DEFAULT '';

ALTER TABLE pr_preview_environment_browser_checks
    ADD COLUMN IF NOT EXISTS policy_generation text NOT NULL DEFAULT '';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE pr_preview_environment_browser_checks DROP COLUMN policy_generation;
ALTER TABLE github_deploy_policies
    DROP COLUMN preview_browser_generation,
    DROP COLUMN preview_browser_workflow,
    DROP COLUMN preview_browser_advisory;

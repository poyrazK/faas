-- +goose Up
ALTER TABLE github_deploy_policies
    ADD COLUMN preview_browser_advisory boolean NOT NULL DEFAULT false,
    ADD COLUMN preview_browser_workflow text NOT NULL DEFAULT '',
    ADD COLUMN preview_browser_generation text NOT NULL DEFAULT '';

ALTER TABLE pr_preview_environment_browser_checks
    ADD COLUMN policy_generation text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE pr_preview_environment_browser_checks DROP COLUMN policy_generation;
ALTER TABLE github_deploy_policies
    DROP COLUMN preview_browser_generation,
    DROP COLUMN preview_browser_workflow,
    DROP COLUMN preview_browser_advisory;

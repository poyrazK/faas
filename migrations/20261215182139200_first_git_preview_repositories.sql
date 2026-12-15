-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS first_git_preview_repositories (
    account_id uuid NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    repo_full_name text NOT NULL,
    parent_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    base_branch text NOT NULL,
    source_root text NOT NULL,
    check_path text NOT NULL,
    PRIMARY KEY (account_id, installation_id, repository_id),
    FOREIGN KEY (account_id, installation_id) REFERENCES github_installations(account_id, installation_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS first_git_preview_repositories_repo_idx
    ON first_git_preview_repositories (lower(repo_full_name), installation_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS first_git_preview_repositories;

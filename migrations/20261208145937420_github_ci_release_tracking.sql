-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE apps ADD COLUMN IF NOT EXISTS github_ci_gate jsonb;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'apps'::regclass
                   AND conname = 'apps_github_ci_gate_chk') THEN
        ALTER TABLE apps ADD CONSTRAINT apps_github_ci_gate_chk
            CHECK (jsonb_typeof(github_ci_gate) = 'object') NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE github_deploy_policies ADD COLUMN IF NOT EXISTS ci_gate jsonb;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_deploy_policies'::regclass
                   AND conname = 'github_deploy_policies_ci_gate_chk') THEN
        ALTER TABLE github_deploy_policies ADD CONSTRAINT github_deploy_policies_ci_gate_chk
            CHECK (jsonb_typeof(ci_gate) = 'object') NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

CREATE TABLE IF NOT EXISTS github_ci_release_handoffs (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    repository_id bigint NOT NULL,
    ci_run_id bigint NOT NULL,
    ci_attempt bigint NOT NULL,
    deploy_run_id bigint NOT NULL,
    deploy_attempt bigint NOT NULL,
    branch text NOT NULL,
    commit_sha text NOT NULL,
    CONSTRAINT github_ci_release_handoffs_pkey
        PRIMARY KEY (app_id, repository_id, ci_run_id, ci_attempt, deploy_run_id, deploy_attempt),
    CONSTRAINT github_ci_release_handoffs_ids_chk
        CHECK (repository_id > 0 AND ci_run_id > 0 AND ci_attempt > 0 AND deploy_run_id > 0 AND deploy_attempt > 0),
    CONSTRAINT github_ci_release_handoffs_branch_chk CHECK (octet_length(branch) BETWEEN 1 AND 255),
    CONSTRAINT github_ci_release_handoffs_sha_chk CHECK (commit_sha ~ '^[0-9a-f]{40}$')
);

-- +goose Down
SELECT 1;

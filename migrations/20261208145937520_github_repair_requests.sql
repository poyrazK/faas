-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_deliveries'::regclass AND conname = 'github_webhook_deliveries_repair_event_types_chk') THEN
        ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_repair_event_types_chk CHECK (
            event_type IN ('push', 'pull_request', 'installation', 'installation_repositories', 'repository', 'issues', 'installation_target', 'preview_configuration_retry', 'issue_comment')
        ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_repair_event_types_chk;
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT IF EXISTS github_webhook_deliveries_preview_event_types_chk;

CREATE TABLE IF NOT EXISTS github_repair_requests (
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    pr_number integer NOT NULL CHECK (pr_number > 0),
    comment_id bigint NOT NULL CHECK (comment_id > 0),
    repository text NOT NULL,
    author_id bigint NOT NULL CHECK (author_id > 0),
    author_login text NOT NULL,
    app_id uuid,
    attempt_id text,
    plan jsonb,
    last_notice text,
    created_at timestamptz NOT NULL DEFAULT now(),
    next_attempt_at timestamptz DEFAULT now(),
    lease_until timestamptz,
    PRIMARY KEY (installation_id, repository_id, comment_id),
    FOREIGN KEY (app_id, attempt_id) REFERENCES deployment_promotion_receipts(app_id, attempt_id) ON DELETE CASCADE,
    CHECK ((app_id IS NULL AND attempt_id IS NULL AND plan IS NULL) OR
           (app_id IS NOT NULL AND attempt_id IS NOT NULL AND plan IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS github_repair_requests_selected_pr
    ON github_repair_requests (installation_id, repository_id, pr_number)
    WHERE app_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS github_repair_requests_due
    ON github_repair_requests (next_attempt_at)
    WHERE next_attempt_at IS NOT NULL;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP TABLE IF EXISTS github_repair_requests;
DELETE FROM github_webhook_deliveries WHERE event_type = 'issue_comment';
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_deliveries'::regclass AND conname = 'github_webhook_deliveries_preview_event_types_chk') THEN
        ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_preview_event_types_chk CHECK (
            event_type IN ('push', 'pull_request', 'installation', 'installation_repositories', 'repository', 'issues', 'installation_target', 'preview_configuration_retry')
        ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_preview_event_types_chk;
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT IF EXISTS github_webhook_deliveries_repair_event_types_chk;
RESET lock_timeout;

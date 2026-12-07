-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT github_webhook_deliveries_event_type_chk;
ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_event_type_chk CHECK (
    event_type IN ('push','pull_request','installation','installation_repositories','repository','issues',
                   'installation_target','preview_configuration_retry','issue_comment')
) NOT VALID;
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_event_type_chk;

CREATE TABLE github_repair_requests (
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
CREATE UNIQUE INDEX github_repair_requests_selected_pr
    ON github_repair_requests (installation_id, repository_id, pr_number)
    WHERE app_id IS NOT NULL;
CREATE INDEX github_repair_requests_due
    ON github_repair_requests (next_attempt_at)
    WHERE next_attempt_at IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE github_repair_requests;
DELETE FROM github_webhook_deliveries WHERE event_type = 'issue_comment';
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT github_webhook_deliveries_event_type_chk;
ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_event_type_chk CHECK (
    event_type IN ('push','pull_request','installation','installation_repositories','repository','issues',
                   'installation_target','preview_configuration_retry')
) NOT VALID;
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_event_type_chk;

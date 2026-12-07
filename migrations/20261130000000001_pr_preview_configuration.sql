-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE pr_preview_sets ADD COLUMN IF NOT EXISTS configuration_preflight jsonb;
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT IF EXISTS github_webhook_deliveries_event_type_chk;
ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_event_type_chk CHECK (
  event_type IN ('push', 'pull_request', 'installation', 'installation_repositories',
                 'repository', 'issues', 'installation_target', 'preview_configuration_retry')
) NOT VALID;
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_event_type_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM github_webhook_deliveries WHERE event_type = 'preview_configuration_retry';
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT IF EXISTS github_webhook_deliveries_event_type_chk;
ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_event_type_chk CHECK (
  event_type IN ('push', 'pull_request', 'installation', 'installation_repositories',
                 'repository', 'issues', 'installation_target')
) NOT VALID;
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_event_type_chk;
ALTER TABLE pr_preview_sets DROP COLUMN IF EXISTS configuration_preflight;

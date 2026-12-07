-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE pr_preview_sets ADD COLUMN IF NOT EXISTS configuration_preflight jsonb;
-- +goose StatementBegin
DO $$ BEGIN
    -- A later migration permits issue comments. Replaying this migration
    -- must not put the narrower constraint back on the table.
    IF EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = 'github_webhook_deliveries'::regclass
                 AND conname = 'github_webhook_deliveries_repair_event_types_chk') THEN
        RETURN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_deliveries'::regclass AND conname = 'github_webhook_deliveries_preview_event_types_chk') THEN
        ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_preview_event_types_chk CHECK (
            event_type IN ('push', 'pull_request', 'installation', 'installation_repositories', 'repository', 'issues', 'installation_target', 'preview_configuration_retry')
        ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = 'github_webhook_deliveries'::regclass
                 AND conname = 'github_webhook_deliveries_preview_event_types_chk') THEN
        ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_preview_event_types_chk;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT IF EXISTS github_webhook_deliveries_event_type_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DELETE FROM github_webhook_deliveries WHERE event_type = 'preview_configuration_retry';
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_deliveries'::regclass AND conname = 'github_webhook_deliveries_event_type_chk') THEN
        ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_event_type_chk CHECK (
            event_type IN ('push', 'pull_request', 'installation', 'installation_repositories', 'repository', 'issues', 'installation_target')
        ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE github_webhook_deliveries VALIDATE CONSTRAINT github_webhook_deliveries_event_type_chk;
ALTER TABLE github_webhook_deliveries DROP CONSTRAINT IF EXISTS github_webhook_deliveries_preview_event_types_chk;
ALTER TABLE pr_preview_sets DROP COLUMN IF EXISTS configuration_preflight;
RESET lock_timeout;

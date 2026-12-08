-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE github_webhook_deliveries ADD COLUMN IF NOT EXISTS push_ref text;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_deliveries'::regclass
                   AND conname = 'github_webhook_deliveries_push_ref_chk') THEN
        ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_push_ref_chk
            CHECK (push_ref IS NULL OR (event_type = 'push' AND octet_length(push_ref) <= 266)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;

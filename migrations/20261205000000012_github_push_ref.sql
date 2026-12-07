-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE github_webhook_deliveries ADD COLUMN push_ref text;
ALTER TABLE github_webhook_deliveries ADD CONSTRAINT github_webhook_deliveries_push_ref_chk
    CHECK (push_ref IS NULL OR (event_type = 'push' AND octet_length(push_ref) <= 266)) NOT VALID;

-- +goose Down
SELECT 1;

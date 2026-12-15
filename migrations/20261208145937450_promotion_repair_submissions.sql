-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts ADD COLUMN IF NOT EXISTS repair_submission jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts DROP COLUMN IF EXISTS repair_submission;

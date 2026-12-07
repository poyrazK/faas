-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts ADD COLUMN serving_verification jsonb;

-- +goose Down
ALTER TABLE deployment_promotion_receipts DROP COLUMN serving_verification;

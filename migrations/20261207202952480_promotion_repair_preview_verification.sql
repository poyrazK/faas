-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts
    ADD COLUMN IF NOT EXISTS repair_preview_verify_after timestamptz,
    ADD COLUMN IF NOT EXISTS repair_preview_verified_deployment_id uuid;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts
    DROP COLUMN repair_preview_verify_after,
    DROP COLUMN repair_preview_verified_deployment_id;

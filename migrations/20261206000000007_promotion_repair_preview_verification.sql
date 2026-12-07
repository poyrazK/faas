-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts
    ADD COLUMN repair_preview_verify_after timestamptz,
    ADD COLUMN repair_preview_verified_deployment_id uuid;
CREATE INDEX deployment_promotion_receipts_repair_preview_due
    ON deployment_promotion_receipts (repair_preview_verify_after, app_id, attempt_id)
    WHERE repair_preview_verify_after IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP INDEX deployment_promotion_receipts_repair_preview_due;
ALTER TABLE deployment_promotion_receipts
    DROP COLUMN repair_preview_verify_after,
    DROP COLUMN repair_preview_verified_deployment_id;

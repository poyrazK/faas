-- +goose Up
ALTER TABLE deployment_promotion_receipts
    ADD COLUMN production_check_path text,
    ADD COLUMN production_verify_after timestamptz;

CREATE INDEX deployment_promotion_receipts_production_due_idx
    ON deployment_promotion_receipts (production_verify_after, app_id, attempt_id)
    WHERE production_verify_after IS NOT NULL;

-- +goose Down
UPDATE deployment_promotion_receipts
SET serving_verification = serving_verification - 'production'
WHERE production_verify_after IS NOT NULL
  AND serving_verification->'production'->>'status' = 'pending';

DROP INDEX deployment_promotion_receipts_production_due_idx;
ALTER TABLE deployment_promotion_receipts
    DROP COLUMN production_verify_after,
    DROP COLUMN production_check_path;

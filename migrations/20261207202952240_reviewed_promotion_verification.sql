-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts
    ADD COLUMN IF NOT EXISTS production_check_path text,
    ADD COLUMN IF NOT EXISTS production_verify_after timestamptz;


-- +goose Down
SET LOCAL lock_timeout = '5s';
UPDATE deployment_promotion_receipts
SET serving_verification = serving_verification - 'production'
WHERE production_verify_after IS NOT NULL
  AND serving_verification->'production'->>'status' = 'pending';

ALTER TABLE deployment_promotion_receipts
    DROP COLUMN production_verify_after,
    DROP COLUMN production_check_path;

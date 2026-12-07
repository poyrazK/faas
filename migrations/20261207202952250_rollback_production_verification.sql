-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_rollback_operations ADD COLUMN IF NOT EXISTS production_verify_after timestamptz;


-- +goose Down
SET LOCAL lock_timeout = '5s';
UPDATE deployment_rollback_operations
SET receipt = jsonb_set(receipt, '{serving_verification,status}', '"unavailable"')
WHERE production_verify_after IS NOT NULL
  AND receipt->'serving_verification'->>'status' = 'pending';

ALTER TABLE deployment_rollback_operations DROP COLUMN production_verify_after;

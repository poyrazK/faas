-- +goose Up
ALTER TABLE deployment_rollback_operations ADD COLUMN production_verify_after timestamptz;

CREATE INDEX deployment_rollback_operations_production_due_idx
    ON deployment_rollback_operations (production_verify_after, id)
    WHERE production_verify_after IS NOT NULL;

-- +goose Down
UPDATE deployment_rollback_operations
SET receipt = jsonb_set(receipt, '{serving_verification,status}', '"unavailable"')
WHERE production_verify_after IS NOT NULL
  AND receipt->'serving_verification'->>'status' = 'pending';

DROP INDEX deployment_rollback_operations_production_due_idx;
ALTER TABLE deployment_rollback_operations DROP COLUMN production_verify_after;

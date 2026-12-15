-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_promotion_receipts
    ADD COLUMN IF NOT EXISTS incident_repair_check jsonb,
    ADD COLUMN IF NOT EXISTS incident_repair_verify_after timestamptz;


-- +goose Down
SET LOCAL lock_timeout = '5s';
UPDATE deployment_promotion_receipts
SET serving_verification = serving_verification #- ARRAY['repairs', lower(incident_repair_check->'target'->>'from_incident')]
WHERE incident_repair_verify_after IS NOT NULL
  AND serving_verification->'repairs'->lower(incident_repair_check->'target'->>'from_incident')->>'status' = 'pending';

ALTER TABLE deployment_promotion_receipts
    DROP COLUMN incident_repair_verify_after,
    DROP COLUMN incident_repair_check;

-- +goose Up
ALTER TABLE deployment_promotion_receipts
    ADD COLUMN incident_repair_check jsonb,
    ADD COLUMN incident_repair_verify_after timestamptz;

CREATE INDEX deployment_promotion_receipts_incident_repair_due_idx
    ON deployment_promotion_receipts (incident_repair_verify_after, app_id, attempt_id)
    WHERE incident_repair_verify_after IS NOT NULL;

-- +goose Down
UPDATE deployment_promotion_receipts
SET serving_verification = serving_verification #- ARRAY['repairs', lower(incident_repair_check->'target'->>'from_incident')]
WHERE incident_repair_verify_after IS NOT NULL
  AND serving_verification->'repairs'->lower(incident_repair_check->'target'->>'from_incident')->>'status' = 'pending';

DROP INDEX deployment_promotion_receipts_incident_repair_due_idx;
ALTER TABLE deployment_promotion_receipts
    DROP COLUMN incident_repair_verify_after,
    DROP COLUMN incident_repair_check;

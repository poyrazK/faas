-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_deploy_plans ADD COLUMN IF NOT EXISTS refill_after_wake boolean NOT NULL DEFAULT false;

-- Keep only the latest claim for each instance. A thaw can reuse an
-- instance ID with a new wake ID. Deleting the instance removes its claim.
CREATE TABLE IF NOT EXISTS response_cache_wake_refills (
    instance_id uuid PRIMARY KEY REFERENCES instances (id) ON DELETE CASCADE,
    wake_id uuid NOT NULL
);

-- +goose Down
DROP TABLE response_cache_wake_refills;
ALTER TABLE response_cache_deploy_plans DROP COLUMN refill_after_wake;

-- filename: 20261218075730100_delivery_admission_and_build_requeues.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- No deployment FK: a delivery holds the slot before the deployment exists.
-- Committing the deployment removes the claim in the same transaction.
CREATE TABLE IF NOT EXISTS github_delivery_admissions (
    deployment_id uuid PRIMARY KEY,
    build_id uuid UNIQUE NOT NULL,
    token uuid,
    account_id uuid,
    window_start timestamptz,
    touched_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE builds ADD COLUMN IF NOT EXISTS was_requeued boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE builds DROP COLUMN IF EXISTS was_requeued;
DROP TABLE IF EXISTS github_delivery_admissions;

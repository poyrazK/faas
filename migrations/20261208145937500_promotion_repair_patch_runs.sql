-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS promotion_repair_patch_runs (
    app_id uuid NOT NULL,
    attempt_id text NOT NULL,
    id text NOT NULL CHECK (id ~ '^[0-9a-f]{32}$'),
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','verified','failed')),
    plan jsonb NOT NULL,
    input jsonb,
    result jsonb,
    lease_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id,attempt_id,id),
    FOREIGN KEY (app_id,attempt_id) REFERENCES deployment_promotion_receipts(app_id,attempt_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS promotion_repair_patch_runs_due ON promotion_repair_patch_runs (created_at,id)
    WHERE status IN ('queued','running');

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE promotion_repair_patch_runs;

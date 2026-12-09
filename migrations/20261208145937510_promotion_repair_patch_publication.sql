-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE promotion_repair_patch_runs
    ADD COLUMN IF NOT EXISTS publication jsonb,
    ADD COLUMN IF NOT EXISTS publication_expires_at timestamptz;
CREATE INDEX IF NOT EXISTS promotion_repair_patch_publication_due
    ON promotion_repair_patch_runs (publication_expires_at)
    WHERE publication IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP INDEX promotion_repair_patch_publication_due;
ALTER TABLE promotion_repair_patch_runs
    DROP COLUMN publication,
    DROP COLUMN publication_expires_at;

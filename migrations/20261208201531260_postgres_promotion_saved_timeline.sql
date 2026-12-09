-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_postgres_promotion_captures ADD COLUMN IF NOT EXISTS saved_timeline jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_postgres_promotion_captures DROP COLUMN saved_timeline;

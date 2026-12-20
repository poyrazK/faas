-- filename: 20261217093213150_database_switch_release_review.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switch_recoveries ADD COLUMN IF NOT EXISTS release_review_hash text;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switch_recoveries DROP COLUMN release_review_hash;

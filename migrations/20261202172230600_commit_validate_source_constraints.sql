-- adr: 430
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources VALIDATE CONSTRAINT commit_sources_app_retained_fkey;
ALTER TABLE commit_sources VALIDATE CONSTRAINT commit_sources_detached_paused;
ALTER TABLE commit_sources VALIDATE CONSTRAINT commit_sources_relay_status_v2_check;

-- +goose Down
SELECT 1;

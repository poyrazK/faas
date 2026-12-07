-- adr: 430
-- migration-compat: contract
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources DROP CONSTRAINT IF EXISTS commit_sources_app_id_fkey,
 DROP CONSTRAINT IF EXISTS commit_sources_relay_status_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources ADD CONSTRAINT commit_sources_app_id_fkey
 FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE CASCADE NOT VALID;
ALTER TABLE commit_sources ADD CONSTRAINT commit_sources_relay_status_check CHECK (relay_status IN (
 'unconfigured','healthy','credential_unavailable','database_unavailable',
 'schema_unqualified','source_binding_unqualified','replay_pending','retention_unqualified',
 'cleanup_pending','blocked_scan_pending','blocked_status_pending','handoff_pending',
 'status_unavailable','blocked_events'
)) NOT VALID;

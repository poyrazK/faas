-- adr: 430
-- +goose Up
CREATE TABLE IF NOT EXISTS commit_receipt_limit_overrides (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_limit integer NOT NULL CHECK (receipt_limit BETWEEN 10001 AND 50000)
);

ALTER TABLE commit_sources DROP CONSTRAINT commit_sources_relay_status_check,
 ADD CONSTRAINT commit_sources_relay_status_check CHECK (relay_status IN (
  'unconfigured','healthy','credential_unavailable','database_unavailable',
  'schema_unqualified','source_binding_unqualified','replay_pending','retention_unqualified',
  'cleanup_pending','blocked_scan_pending','blocked_status_pending','handoff_pending',
  'status_unavailable','blocked_events','receipt_capacity'
 ));

-- +goose Down
UPDATE commit_sources SET relay_status='handoff_pending' WHERE relay_status='receipt_capacity';
ALTER TABLE commit_sources DROP CONSTRAINT commit_sources_relay_status_check,
 ADD CONSTRAINT commit_sources_relay_status_check CHECK (relay_status IN (
  'unconfigured','healthy','credential_unavailable','database_unavailable',
  'schema_unqualified','source_binding_unqualified','replay_pending','retention_unqualified',
  'cleanup_pending','blocked_scan_pending','blocked_status_pending','handoff_pending',
  'status_unavailable','blocked_events'
 ));
DROP TABLE commit_receipt_limit_overrides;

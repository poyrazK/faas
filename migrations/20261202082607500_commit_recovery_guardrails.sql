-- adr: 20261112140000
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS commit_changes_receipt_limit_overrides (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_limit bigint NOT NULL CHECK (receipt_limit BETWEEN 1000000 AND 5000000),
 payload_bytes_limit bigint NOT NULL CHECK (payload_bytes_limit BETWEEN 1073741824 AND 10737418240)
);

-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='commit_sources'::regclass
  AND conname='commit_sources_relay_status_v2_check') THEN
  ALTER TABLE commit_sources ADD CONSTRAINT commit_sources_relay_status_v2_check CHECK (relay_status IN (
    'unconfigured','healthy','credential_unavailable','database_unavailable','capability_paused',
    'schema_unqualified','source_binding_unqualified','replay_pending','retention_unqualified',
    'cleanup_pending','blocked_scan_pending','blocked_status_pending','handoff_pending',
    'status_unavailable','blocked_events','receipt_capacity','realtime_polling_upgrade_required'
   )) NOT VALID;
 END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE commit_sources DROP CONSTRAINT commit_sources_relay_status_v2_check;
DROP TABLE commit_changes_receipt_limit_overrides;

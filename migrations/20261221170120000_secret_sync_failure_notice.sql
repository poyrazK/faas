-- filename: 20261221170120000_secret_sync_failure_notice.sql
-- The owner of a secret sync gets one email when it is disabled or has been
-- failing for 24 hours (ADR-20261218082208 §6). failure_notified_at claims
-- that email for the current failure, so a second apid or the next pass
-- never sends it twice; a run that succeeds clears it.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE secret_syncs ADD COLUMN IF NOT EXISTS failure_notified_at timestamptz;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE secret_syncs DROP COLUMN IF EXISTS failure_notified_at;
-- +goose StatementEnd

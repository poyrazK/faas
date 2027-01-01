-- filename: 20261228004452100_sandbox_fork_volumes.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock the table briefly; they are added without rewriting it.
SET LOCAL lock_timeout = '5s';

-- ADR-20261227150000 §4: a fork of a session that writes named volumes writes
-- private copies of them, which end with it. No foreign keys: a private
-- volume outlives its session until agentd has deleted its stored versions,
-- and the volume it was forked from may be deleted first.
ALTER TABLE sandbox_named_volumes ADD COLUMN IF NOT EXISTS private_session_id uuid;
ALTER TABLE sandbox_named_volumes ADD COLUMN IF NOT EXISTS fork_of_volume_id uuid;
COMMENT ON COLUMN sandbox_named_volumes.private_session_id IS
    'ADR-20261227150000: the fork this volume is a private copy for. It is not listed or counted, and is deleted once that session has ended.';
COMMENT ON COLUMN sandbox_named_volumes.fork_of_volume_id IS
    'ADR-20261227150000: the volume the forked session writes, which this one is a copy of.';

-- +goose Down
ALTER TABLE sandbox_named_volumes DROP COLUMN IF EXISTS fork_of_volume_id;
ALTER TABLE sandbox_named_volumes DROP COLUMN IF EXISTS private_session_id;

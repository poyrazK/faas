-- filename: 20261211104742400_runtime_snapshot_node_scope.sql
-- migration-compat: expand
--
-- ADR-171 amendment 2: a Run template's objects live in the private native
-- tree of the compute node that captured it, so a catalog row names that
-- node. Each node captures and restores only its own templates. Empty keeps
-- the original fleet-wide scope (a single local-backend node); existing rows
-- keep it. The node also appears in catalog_key, so the unique key is unchanged.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE runtime_snapshots ADD COLUMN IF NOT EXISTS node_id text NOT NULL DEFAULT '';
COMMENT ON COLUMN runtime_snapshots.node_id IS
    'Compute node whose private native tree holds the template (ADR-171 amendment 2); empty = fleet-wide scope of a single local-backend node.';
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'runtime_snapshots'::regclass AND conname = 'runtime_snapshots_node_id_check') THEN
    ALTER TABLE runtime_snapshots ADD CONSTRAINT runtime_snapshots_node_id_check
    CHECK (node_id ~ '^[A-Za-z0-9._-]{0,64}$' AND node_id NOT IN ('.', '..')) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE runtime_snapshots DROP CONSTRAINT IF EXISTS runtime_snapshots_node_id_check;
ALTER TABLE runtime_snapshots DROP COLUMN IF EXISTS node_id;

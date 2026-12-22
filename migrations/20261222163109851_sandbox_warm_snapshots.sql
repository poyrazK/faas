-- filename: 20261222163109851_sandbox_warm_snapshots.sql
-- migration-compat: expand
-- ADR-20261128180407 amendment 3: the warm sandbox snapshots schedd holds,
-- one row per slot (a node, drives, machine shape and network mode), so a
-- schedd that restarts keeps those its nodes can still restore. schedd is
-- the only writer. A row is a hint, never truth (ADR-005): schedd has the
-- node check the snapshot before it uses the row, and a missing row costs a
-- cold boot. account_id is set for a template's snapshot only.

-- +goose Up
-- +goose StatementBegin
-- The foreign keys lock compute_nodes and accounts briefly.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_warm_snapshots (
    node_id             uuid NOT NULL REFERENCES compute_nodes(id) ON DELETE CASCADE,
    capture_id          text NOT NULL CHECK (capture_id ~ '^[0-9a-f]{32}$'),
    account_id          uuid REFERENCES accounts(id) ON DELETE CASCADE,
    base_key            text NOT NULL CHECK (base_key <> ''),
    drive_id            text NOT NULL CHECK (drive_id <> ''),
    drive_key           text NOT NULL CHECK (drive_key <> ''),
    vcpu                integer NOT NULL CHECK (vcpu > 0),
    ram_mb              integer NOT NULL CHECK (ram_mb > 0),
    cpu_millicores      integer NOT NULL CHECK (cpu_millicores > 0),
    network             text NOT NULL CHECK (network IN ('none', 'registries', 'web')),
    browser             boolean NOT NULL,
    storage_key         text NOT NULL CHECK (storage_key <> ''),
    vmstate_storage_key text NOT NULL CHECK (vmstate_storage_key <> ''),
    fc_version          text NOT NULL CHECK (fc_version <> ''),
    mem_bytes           bigint NOT NULL CHECK (mem_bytes > 0),
    captured_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, capture_id)
);
COMMENT ON TABLE sandbox_warm_snapshots IS
    'ADR-20261128180407 amendment 3 warm sandbox snapshot slots, written by schedd and checked with the node before use.';
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS sandbox_warm_snapshots_account_idx ON sandbox_warm_snapshots (account_id) WHERE account_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS sandbox_warm_snapshots;

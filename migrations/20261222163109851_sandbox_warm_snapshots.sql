-- filename: 20261222163109851_sandbox_warm_snapshots.sql
-- migration-compat: expand
-- ADR-20261128180407 amendment 3: the warm sandbox snapshots schedd holds, so
-- a schedd that restarts keeps those its nodes can still restore. A row is
-- one capture, with object keys of its own. It is 'capturing' before vmmd
-- writes an object, 'ready' once a session may restore it, and 'deleting'
-- until its objects are gone. A slot (a node, drives, machine shape and
-- network mode) has one live row, which is also the claim to capture it.
-- node_id and account_id are not foreign keys: a row must outlive both, or
-- nothing would know the objects left to delete. schedd is the only writer.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_warm_snapshots (
    capture_id          text PRIMARY KEY CHECK (capture_id ~ '^[0-9a-f]{32}$'),
    slot_id             text NOT NULL CHECK (slot_id ~ '^[0-9a-f]{32}$'),
    state               text NOT NULL CHECK (state IN ('capturing', 'ready', 'deleting')),
    node_id             uuid NOT NULL,
    account_id          uuid,
    base_key            text NOT NULL CHECK (base_key <> ''),
    drive_id            text NOT NULL CHECK (drive_id <> ''),
    drive_key           text NOT NULL CHECK (drive_key <> ''),
    vcpu                integer NOT NULL CHECK (vcpu > 0),
    ram_mb              integer NOT NULL CHECK (ram_mb > 0),
    cpu_millicores      integer NOT NULL CHECK (cpu_millicores > 0),
    network             text NOT NULL CHECK (network IN ('none', 'registries', 'web')),
    browser             boolean NOT NULL,
    cpu_platform        text NOT NULL,
    storage_key         text NOT NULL CHECK (storage_key <> ''),
    vmstate_storage_key text NOT NULL CHECK (vmstate_storage_key <> ''),
    fc_version          text NOT NULL DEFAULT '',
    mem_bytes           bigint NOT NULL DEFAULT 0 CHECK (mem_bytes >= 0),
    changed_at          timestamptz NOT NULL DEFAULT now(),
    last_used_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (state <> 'ready' OR (fc_version <> '' AND mem_bytes > 0))
);
COMMENT ON TABLE sandbox_warm_snapshots IS
    'ADR-20261128180407 amendment 3 warm sandbox snapshots, written by schedd and checked with the node before use.';
-- +goose StatementEnd
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_warm_snapshots_live_slot ON sandbox_warm_snapshots (slot_id)
    WHERE state IN ('capturing', 'ready');

-- +goose Down
DROP TABLE IF EXISTS sandbox_warm_snapshots;

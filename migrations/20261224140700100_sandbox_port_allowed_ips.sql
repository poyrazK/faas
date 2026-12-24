-- filename: 20261224140700100_sandbox_port_allowed_ips.sql
-- migration-compat: expand
-- ADR-20261224140700: the client addresses an exposed sandbox port answers.
-- An older binary never names the column, so it keeps a port's list when it
-- exposes the port again.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE sandbox_ports ADD COLUMN IF NOT EXISTS allowed_ips text[] NOT NULL DEFAULT '{}'::text[];

COMMENT ON COLUMN sandbox_ports.allowed_ips IS
    'ADR-20261224140700: addresses and CIDR ranges that may reach this port over its preview or public TCP port; empty is no restriction.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_ports DROP COLUMN IF EXISTS allowed_ips;

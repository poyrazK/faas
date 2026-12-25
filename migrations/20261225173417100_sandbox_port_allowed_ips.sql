-- filename: 20261225173417100_sandbox_port_allowed_ips.sql
-- migration-compat: expand
-- ADR-20261224140700: the client addresses an exposed sandbox port answers.
-- An older binary never names the column, so it keeps a port's list when it
-- exposes the port again.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE sandbox_ports ADD COLUMN IF NOT EXISTS allowed_ips text[] NOT NULL DEFAULT '{}'::text[];

COMMENT ON COLUMN sandbox_ports.allowed_ips IS
    'ADR-20261224140700: addresses and CIDR ranges that may reach this port over its preview or public TCP port; empty is no restriction.';

-- The account's own list, checked on every port besides the port's. No row
-- is no restriction. Its foreign key locks accounts briefly.
CREATE TABLE IF NOT EXISTS sandbox_preview_policies (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    allowed_ips text[] NOT NULL DEFAULT '{}'::text[],
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE sandbox_preview_policies IS
    'ADR-20261224140700 account default IP allowlist of sandbox ports, written by apid and enforced by the gateways.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_preview_policies;
ALTER TABLE sandbox_ports DROP COLUMN IF EXISTS allowed_ips;

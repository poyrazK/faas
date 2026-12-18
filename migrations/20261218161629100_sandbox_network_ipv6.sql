-- filename: 20261218161629100_sandbox_network_ipv6.sql
-- migration-compat: expand

-- +goose Up
-- A new column on sandbox_sessions with a constant default, added without
-- rewriting rows.
SET LOCAL lock_timeout = '5s';
-- ADR-20261213134629 §7: whether the session's running VM has IPv6 egress,
-- recorded by agentd at boot alongside network_live_update and holding only
-- under network_live_lease like it.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_ipv6 boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN sandbox_sessions.network_ipv6 IS
    'ADR-20261213134629 whether the running VM has IPv6 egress, recorded by agentd at boot; holds only under network_live_lease.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_ipv6;

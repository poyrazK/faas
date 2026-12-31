-- filename: 20261230085523100_sandbox_traffic.sql
-- migration-compat: expand
-- ADR-20261228185458: what a sandbox session sent where, by minute, and each
-- connection or lookup it was refused. agentd writes both and deletes them
-- at expires_at, the plan's retention from the time of the traffic.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_traffic (
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    minute timestamptz NOT NULL,
    host text NOT NULL CHECK (char_length(host) <= 253),
    port integer NOT NULL CHECK (port BETWEEN 0 AND 65535),
    protocol text NOT NULL CHECK (protocol IN ('tcp', 'udp')),
    result text NOT NULL CHECK (result IN ('allowed', 'failed', 'refused')),
    connections bigint NOT NULL CHECK (connections >= 0),
    bytes_up bigint NOT NULL CHECK (bytes_up >= 0),
    bytes_down bigint NOT NULL CHECK (bytes_down >= 0),
    addresses text[] NOT NULL DEFAULT '{}' CHECK (cardinality(addresses) <= 64),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (sandbox_id, minute, host, port, protocol, result)
);
CREATE INDEX IF NOT EXISTS sandbox_traffic_expires_idx ON sandbox_traffic (expires_at);

CREATE TABLE IF NOT EXISTS sandbox_traffic_refusals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    refused_at timestamptz NOT NULL,
    host text NOT NULL CHECK (char_length(host) <= 253),
    port integer NOT NULL CHECK (port BETWEEN 0 AND 65535),
    protocol text NOT NULL DEFAULT '' CHECK (protocol IN ('', 'tcp', 'udp')),
    reason text NOT NULL CHECK (reason IN ('policy', 'budget', 'platform', 'no_hostname', 'connection_limit', 'request_rule')),
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS sandbox_traffic_refusals_sandbox_idx ON sandbox_traffic_refusals (sandbox_id, id);
CREATE INDEX IF NOT EXISTS sandbox_traffic_refusals_expires_idx ON sandbox_traffic_refusals (expires_at);

COMMENT ON TABLE sandbox_traffic IS 'Sandbox sessions'' connections and bytes by minute, host and port, written by agentd from vmmd''s traffic frames. A refused row with an empty host counts refusals past the kept ones.';
COMMENT ON TABLE sandbox_traffic_refusals IS 'Connections and lookups sandbox sessions were refused, one row each, written by agentd.';

-- §6: rules a session only reports. Its enforced policy stays in egress_allow
-- and egress_deny.
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS egress_report_allow text[],
    ADD COLUMN IF NOT EXISTS egress_report_deny text[];

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS egress_report_allow,
    DROP COLUMN IF EXISTS egress_report_deny;
DROP TABLE IF EXISTS sandbox_traffic_refusals;
DROP TABLE IF EXISTS sandbox_traffic;

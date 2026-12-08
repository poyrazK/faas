-- filename: 20261208213000100_compute_nodes_forward_target.sql
-- migration-compat: expand
-- Connection-survival ADR §1 (P2 slice 6): a compute node's forwardd overlay
-- target, tcp://<overlay address>:<port>. vmmd's registration writes it from
-- its own configuration, so one node turns forwardd on, and off, by itself;
-- NULL means callers keep forwarding through the node's vmmd. Gateways,
-- tcpd, udpd and schedd's smoke test read it in a later slice. The previous
-- release neither reads nor writes the column, and its vmmd's registration
-- leaves it alone.
--
-- compute_nodes is small and every row is NULL, so the CHECK validates in
-- the same transaction without a long scan.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE compute_nodes ADD COLUMN IF NOT EXISTS forward_target_url text;
ALTER TABLE compute_nodes DROP CONSTRAINT IF EXISTS compute_nodes_forward_target_url_chk;
ALTER TABLE compute_nodes ADD CONSTRAINT compute_nodes_forward_target_url_chk
    CHECK (forward_target_url IS NULL OR forward_target_url ~ '^tcp://[^/[:space:]]+:[0-9]{1,5}$');
COMMENT ON COLUMN compute_nodes.forward_target_url IS
    'forwardd''s overlay target on this node (tcp://host:port), written by vmmd''s registration; NULL forwards through vmmd (connection-survival ADR §1).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE compute_nodes DROP COLUMN IF EXISTS forward_target_url;

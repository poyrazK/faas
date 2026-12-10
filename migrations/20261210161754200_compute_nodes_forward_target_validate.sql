-- filename: 20261210161754200_compute_nodes_forward_target_validate.sql
-- migration-compat: expand
-- Connection-survival ADR §1 (P2 slice 6): validate the forward_target_url
-- CHECK that 20261210161754100 added NOT VALID. VALIDATE CONSTRAINT takes a
-- lock that does not block writes.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE compute_nodes VALIDATE CONSTRAINT compute_nodes_forward_target_url_chk;

-- +goose Down
SELECT 1;

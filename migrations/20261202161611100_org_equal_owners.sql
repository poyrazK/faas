-- filename: 20261202161611100_org_equal_owners.sql
-- migration-compat: contract
-- ADR-20261201201442: an organization may have several equal owners, so the
-- one-active-owner partial unique index goes. It is a contract change only in
-- name: release N-1 never makes a second owner (invitations and role changes
-- cannot grant owner, and a transfer demotes the old owner first), so dropping
-- it changes nothing until the new apid adds owners behind
-- org_multiple_owners. The store keeps the last owner by locking the
-- organization and counting owners. A full release applies it.
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS org_memberships_one_owner_idx;
RESET lock_timeout;
-- +goose Down
SELECT 1;

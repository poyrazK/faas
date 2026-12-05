-- filename: 20261205155609150_validate_managed_valkey_cache_grant_scope.sql
-- migration-compat: expand
-- Validates the cache binding scope CHECK that 20261205155609100 added NOT
-- VALID (ADR-20261116192126 amendment 5). Every row has the default scope.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE managed_valkey_cache_grants VALIDATE CONSTRAINT managed_valkey_cache_grants_scope_chk;

-- +goose Down
SELECT 1;

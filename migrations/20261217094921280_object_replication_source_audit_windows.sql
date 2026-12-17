-- filename: 20261217094921280_object_replication_source_audit_windows.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_source_audits ADD COLUMN IF NOT EXISTS continued boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_source_audits DROP COLUMN IF EXISTS continued;

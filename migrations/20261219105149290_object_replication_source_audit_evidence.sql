-- filename: 20261219105149290_object_replication_source_audit_evidence.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_source_audits ADD COLUMN IF NOT EXISTS start_after_key text;
ALTER TABLE object_replication_source_audits ADD COLUMN IF NOT EXISTS interrupted boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_source_audits DROP COLUMN IF EXISTS interrupted;
ALTER TABLE object_replication_source_audits DROP COLUMN IF EXISTS start_after_key;

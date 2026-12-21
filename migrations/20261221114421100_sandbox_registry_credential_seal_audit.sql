-- migration-compat: expand
-- ADR-20261207161113 §12: every project registry password secretd seals for
-- a Docker sandbox session's egress broker is recorded by secretd, with who
-- asked, before the sealed value leaves it. Only secretd appends; nobody
-- updates or deletes.
-- +goose Up
CREATE TABLE IF NOT EXISTS sandbox_registry_credential_seal_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 account_id uuid NOT NULL,
 project_id uuid NOT NULL,
 registry text NOT NULL CHECK (length(registry) BETWEEN 1 AND 255),
 credential_set uuid NOT NULL,
 created_by text NOT NULL CHECK (created_by ~ '^(key|account):[0-9A-Za-z_-]{1,64}$'),
 sealed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sandbox_registry_credential_seal_audit_account_idx ON sandbox_registry_credential_seal_audit(account_id, sealed_at);
REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON sandbox_registry_credential_seal_audit FROM PUBLIC;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON sandbox_registry_credential_seal_audit FROM faas_runtime;
 END IF;
 IF EXISTS(SELECT 1 FROM pg_roles WHERE rolname='faas_secretd') THEN
  GRANT SELECT, INSERT ON sandbox_registry_credential_seal_audit TO faas_secretd;
  GRANT USAGE ON SEQUENCE sandbox_registry_credential_seal_audit_id_seq TO faas_secretd;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
DROP TABLE IF EXISTS sandbox_registry_credential_seal_audit;

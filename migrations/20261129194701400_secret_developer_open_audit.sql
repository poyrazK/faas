-- migration-compat: expand
-- ADR-20261128195037 §3: every `gregale env exec` open of an app's sealed
-- values is recorded by secretd, with the person, before the values leave it.
-- Only secretd appends; nobody updates or deletes. apid counts a person's
-- rows for the 30-per-hour limit.
-- +goose Up
CREATE TABLE IF NOT EXISTS secret_developer_open_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 account_id uuid NOT NULL,
 app_id uuid NOT NULL,
 scope text NOT NULL CHECK (scope ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$'),
 user_id uuid NOT NULL,
 entries integer NOT NULL CHECK (entries >= 0),
 opened_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS secret_developer_open_audit_user_idx ON secret_developer_open_audit(user_id, opened_at);
REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON secret_developer_open_audit FROM PUBLIC;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON secret_developer_open_audit FROM faas_runtime;
 END IF;
 IF EXISTS(SELECT 1 FROM pg_roles WHERE rolname='faas_secretd') THEN
  GRANT SELECT, INSERT ON secret_developer_open_audit TO faas_secretd;
  GRANT USAGE ON SEQUENCE secret_developer_open_audit_id_seq TO faas_secretd;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
DROP TABLE IF EXISTS secret_developer_open_audit;

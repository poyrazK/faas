-- filename: 20261129120000100_sandbox_secrets_source.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261129120000: a session's secrets, sealed to the runtime seal
-- domain as one envelope with their names beside it, and the GitHub
-- repository it starts from (the installation fixed at admission, the
-- commit once agentd fetched it).
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS secrets_sealed bytea,
    ADD COLUMN IF NOT EXISTS secret_names text[],
    ADD COLUMN IF NOT EXISTS source_repository text,
    ADD COLUMN IF NOT EXISTS source_ref text,
    ADD COLUMN IF NOT EXISTS source_installation_id bigint,
    ADD COLUMN IF NOT EXISTS source_commit text;
ALTER TABLE sandbox_sessions
    ADD CONSTRAINT sandbox_sessions_secrets_chk CHECK (
        (secrets_sealed IS NULL) = (secret_names IS NULL)
        AND (secrets_sealed IS NULL OR octet_length(secrets_sealed) BETWEEN 1 AND 65536)
        AND (secret_names IS NULL OR cardinality(secret_names) BETWEEN 1 AND 32)
    ) NOT VALID;
ALTER TABLE sandbox_sessions
    ADD CONSTRAINT sandbox_sessions_source_chk CHECK (
        (source_repository IS NULL) = (source_installation_id IS NULL)
        AND (source_repository IS NULL OR char_length(source_repository) BETWEEN 3 AND 140)
        AND (source_ref IS NULL OR (source_repository IS NOT NULL AND char_length(source_ref) BETWEEN 1 AND 255))
        AND (source_installation_id IS NULL OR source_installation_id > 0)
        AND (source_commit IS NULL OR (source_repository IS NOT NULL AND source_commit ~ '^[0-9a-f]{40}$'))
    ) NOT VALID;
-- The fetched source archives agentd keeps per account, so a later session
-- of the same commit skips GitHub; its sweep deletes the unused ones.
CREATE TABLE IF NOT EXISTS sandbox_sources (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    repository text NOT NULL CHECK (char_length(repository) BETWEEN 3 AND 140),
    commit_sha text NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    storage_key text NOT NULL CHECK (char_length(storage_key) BETWEEN 1 AND 512),
    bytes bigint NOT NULL CHECK (bytes > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, installation_id, repository, commit_sha)
);
CREATE INDEX IF NOT EXISTS sandbox_sources_last_used_idx ON sandbox_sources (last_used_at);
-- Every open of a session's secrets secretd performed (ADR-20261110210000
-- §3), written before any plaintext leaves. No foreign keys: the record
-- outlives the session and the node.
CREATE TABLE IF NOT EXISTS sandbox_secret_open_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id uuid NOT NULL,
    sandbox_session_id uuid NOT NULL,
    entries integer NOT NULL CHECK (entries >= 0),
    opened_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sandbox_secret_open_audit_session_idx ON sandbox_secret_open_audit (sandbox_session_id, opened_at);
CREATE INDEX IF NOT EXISTS sandbox_secret_open_audit_node_idx ON sandbox_secret_open_audit (node_id, opened_at);
-- Default privileges give faas_runtime DML on new tables; compute must not
-- erase the record. runtime-roles.sql repeats this and grants faas_secretd.
DO $migration$
BEGIN
    IF to_regrole('faas_runtime') IS NOT NULL THEN
        REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON sandbox_secret_open_audit FROM faas_runtime;
    END IF;
END;
$migration$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_secret_open_audit;
DROP TABLE IF EXISTS sandbox_sources;
ALTER TABLE sandbox_sessions
    DROP CONSTRAINT IF EXISTS sandbox_sessions_source_chk,
    DROP CONSTRAINT IF EXISTS sandbox_sessions_secrets_chk;
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS source_commit,
    DROP COLUMN IF EXISTS source_installation_id,
    DROP COLUMN IF EXISTS source_ref,
    DROP COLUMN IF EXISTS source_repository,
    DROP COLUMN IF EXISTS secret_names,
    DROP COLUMN IF EXISTS secrets_sealed;
-- +goose StatementEnd

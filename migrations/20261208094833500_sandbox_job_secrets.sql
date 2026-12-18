-- filename: 20261208094833500_sandbox_job_secrets.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS sandbox_job_secrets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    key text NOT NULL CHECK (key ~ '^[A-Za-z][A-Za-z0-9_]{0,127}$'),
    ciphertext bytea NOT NULL CHECK (octet_length(ciphertext) BETWEEN 1 AND 8192),
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    UNIQUE (environment_id, key)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE sandbox_job_secrets;

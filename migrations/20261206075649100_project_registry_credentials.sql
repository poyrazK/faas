-- filename: 20261206075649100_project_registry_credentials.sql

-- ADR-20261205140000: a project holds private-registry credentials its apps
-- pull with when they have none of their own for the host, so a Compose
-- project's private images pull on the deploy that creates their apps. Same
-- shape and checks as app_registry_credentials (ADR-062); apid is the only
-- writer, the password is sealed under the registry_creds namespace.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_registry_credentials (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid        NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    project_id         uuid        NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    registry           text        NOT NULL,
    username           text        NOT NULL,
    password_encrypted bytea       NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    last_used_at       timestamptz,
    CONSTRAINT project_registry_credentials_registry_chk
        CHECK (length(registry) > 0 AND length(registry) <= 253),
    CONSTRAINT project_registry_credentials_username_chk
        CHECK (length(username) > 0 AND length(username) <= 256),
    CONSTRAINT project_registry_credentials_password_chk
        CHECK (length(password_encrypted) > 0),
    CONSTRAINT project_registry_credentials_project_registry_uq
        UNIQUE (project_id, registry)
);

CREATE INDEX IF NOT EXISTS project_registry_credentials_account_idx
    ON project_registry_credentials (account_id);

-- +goose Down
DROP TABLE IF EXISTS project_registry_credentials;

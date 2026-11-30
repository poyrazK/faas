-- filename: 20261130013518200_secret_version_history.sql
-- migration-compat: expand
-- ADR-20261128195037 §2: keep the sealed value a set, rotation, unset or
-- restore replaces, so `env rollback` and `env rotate --undo` can restore a
-- secret. A trigger copies the outgoing ciphertext (never plaintext) on every
-- write path; re-seals that keep the value (same value_hash, new kid) and
-- platform-managed credentials (managed Postgres / object storage rows) are
-- not versioned. The last 10 versions per key are kept; apid's sweeper drops
-- rows older than 30 days. A delete cascading from an account or app removal
-- records nothing.
-- Each statement commits on its own (lock-fanout).
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS app_secret_versions (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id  uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    app_id      uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    scope       text NOT NULL CHECK (scope ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$'),
    key         text NOT NULL CHECK (key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128),
    ciphertext  bytea NOT NULL CHECK (octet_length(ciphertext) > 0),
    kid         text,
    value_hash  text CHECK (value_hash IS NULL OR length(value_hash) <= 16),
    secret_class text NOT NULL CHECK (secret_class IN ('persistent', 'ephemeral')),
    -- set: replaced by a new value; delete: the key was removed.
    replaced_by text NOT NULL CHECK (replaced_by IN ('set', 'delete')),
    replaced_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
-- +goose StatementEnd

CREATE INDEX IF NOT EXISTS app_secret_versions_key_idx
    ON app_secret_versions (app_id, scope, key, id DESC);

CREATE INDEX IF NOT EXISTS app_secret_versions_replaced_at_idx
    ON app_secret_versions (replaced_at);

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS project_environment_secret_versions (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id       uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    project_id       uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_slug text NOT NULL CHECK (environment_slug ~ '^[a-z0-9](?:[a-z0-9-]{0,31}[a-z0-9])?$'),
    key              text NOT NULL CHECK (key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128),
    ciphertext       bytea NOT NULL CHECK (octet_length(ciphertext) > 0),
    kid              text NOT NULL,
    value_hash       text NOT NULL CHECK (length(value_hash) BETWEEN 1 AND 16),
    replaced_by      text NOT NULL CHECK (replaced_by IN ('set', 'delete')),
    replaced_at      timestamptz NOT NULL DEFAULT clock_timestamp()
);
-- +goose StatementEnd

CREATE INDEX IF NOT EXISTS project_environment_secret_versions_key_idx
    ON project_environment_secret_versions (project_id, environment_slug, key, id DESC);

CREATE INDEX IF NOT EXISTS project_environment_secret_versions_replaced_at_idx
    ON project_environment_secret_versions (replaced_at);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_app_secret_version() RETURNS trigger
    LANGUAGE plpgsql AS $fn$
BEGIN
    IF OLD.managed_postgres_binding_id IS NOT NULL OR OLD.managed_object_storage_credential_id IS NOT NULL THEN
        RETURN NULL;
    END IF;
    -- A cascade from an account or app removal: nothing to keep.
    IF NOT EXISTS (SELECT 1 FROM resource_namespaces WHERE id = OLD.account_id)
       OR NOT EXISTS (SELECT 1 FROM apps WHERE id = OLD.app_id) THEN
        RETURN NULL;
    END IF;
    INSERT INTO app_secret_versions (account_id, app_id, scope, key, ciphertext, kid, value_hash, secret_class, replaced_by)
    VALUES (OLD.account_id, OLD.app_id, OLD.scope, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash, OLD.secret_class,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END);
    DELETE FROM app_secret_versions v
     WHERE v.app_id = OLD.app_id AND v.scope = OLD.scope AND v.key = OLD.key
       AND v.id NOT IN (SELECT id FROM app_secret_versions
                         WHERE app_id = OLD.app_id AND scope = OLD.scope AND key = OLD.key
                         ORDER BY id DESC LIMIT 10);
    RETURN NULL;
END
$fn$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_project_environment_secret_version() RETURNS trigger
    LANGUAGE plpgsql AS $fn$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM resource_namespaces WHERE id = OLD.account_id)
       OR NOT EXISTS (SELECT 1 FROM projects WHERE id = OLD.project_id) THEN
        RETURN NULL;
    END IF;
    INSERT INTO project_environment_secret_versions (account_id, project_id, environment_slug, key, ciphertext, kid, value_hash, replaced_by)
    VALUES (OLD.account_id, OLD.project_id, OLD.environment_slug, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END);
    DELETE FROM project_environment_secret_versions v
     WHERE v.project_id = OLD.project_id AND v.environment_slug = OLD.environment_slug AND v.key = OLD.key
       AND v.id NOT IN (SELECT id FROM project_environment_secret_versions
                         WHERE project_id = OLD.project_id AND environment_slug = OLD.environment_slug AND key = OLD.key
                         ORDER BY id DESC LIMIT 10);
    RETURN NULL;
END
$fn$;
-- +goose StatementEnd

-- +goose StatementBegin
-- A re-seal rewrites kid and ciphertext of the same value: not a version.
CREATE OR REPLACE TRIGGER app_secret_version_on_update
    AFTER UPDATE OF ciphertext ON app_secrets FOR EACH ROW
    WHEN (OLD.ciphertext IS DISTINCT FROM NEW.ciphertext
          AND (OLD.value_hash IS DISTINCT FROM NEW.value_hash
               OR (OLD.value_hash IS NULL AND OLD.kid IS NOT DISTINCT FROM NEW.kid)))
    EXECUTE FUNCTION record_app_secret_version();
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE TRIGGER app_secret_version_on_delete
    AFTER DELETE ON app_secrets FOR EACH ROW
    EXECUTE FUNCTION record_app_secret_version();
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE TRIGGER project_environment_secret_version_on_update
    AFTER UPDATE OF ciphertext ON project_environment_secrets FOR EACH ROW
    WHEN (OLD.ciphertext IS DISTINCT FROM NEW.ciphertext AND OLD.value_hash IS DISTINCT FROM NEW.value_hash)
    EXECUTE FUNCTION record_project_environment_secret_version();
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE TRIGGER project_environment_secret_version_on_delete
    AFTER DELETE ON project_environment_secrets FOR EACH ROW
    EXECUTE FUNCTION record_project_environment_secret_version();
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';

DROP TRIGGER IF EXISTS app_secret_version_on_update ON app_secrets;

DROP TRIGGER IF EXISTS app_secret_version_on_delete ON app_secrets;

DROP TRIGGER IF EXISTS project_environment_secret_version_on_update ON project_environment_secrets;

DROP TRIGGER IF EXISTS project_environment_secret_version_on_delete ON project_environment_secrets;

DROP FUNCTION IF EXISTS record_app_secret_version();

DROP FUNCTION IF EXISTS record_project_environment_secret_version();

DROP TABLE IF EXISTS app_secret_versions;

DROP TABLE IF EXISTS project_environment_secret_versions;

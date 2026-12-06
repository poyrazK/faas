-- filename: 20261206141437600_secret_version_value_changed_at.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §1: a value keeps its age when it comes back. Each
-- retained version remembers when its value was first set, and a value that
-- returns from history (env rotate --undo, secret-group rotate --undo, a
-- config rollback, re-entering an old value) takes that time instead of now.
-- A writer that copies a value (a branch, a route split, a clone) may carry
-- the source's time on update as well as on insert.
ALTER TABLE app_secret_versions ADD COLUMN IF NOT EXISTS value_changed_at timestamptz;
ALTER TABLE secret_group_value_versions ADD COLUMN IF NOT EXISTS value_changed_at timestamptz;
ALTER TABLE project_environment_secret_versions ADD COLUMN IF NOT EXISTS value_changed_at timestamptz;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION secret_value_changed_at() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    prior timestamptz;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        -- A writer that sets the time carries the value's age (a copy).
        IF NEW.value_changed_at IS NOT NULL AND NEW.value_changed_at IS DISTINCT FROM OLD.value_changed_at THEN
            RETURN NEW;
        END IF;
        -- Same value (or a reseal under a new key id): same time.
        IF NOT ((OLD.value_hash IS NOT NULL AND NEW.value_hash IS NOT NULL AND OLD.value_hash <> NEW.value_hash)
            OR ((OLD.value_hash IS NULL OR NEW.value_hash IS NULL)
                AND OLD.ciphertext IS DISTINCT FROM NEW.ciphertext
                AND OLD.kid IS NOT DISTINCT FROM NEW.kid)) THEN
            NEW.value_changed_at := OLD.value_changed_at;
            RETURN NEW;
        END IF;
    ELSIF NEW.value_changed_at IS NOT NULL THEN
        RETURN NEW;
    END IF;
    -- A new value, unless the key held it before.
    IF TG_TABLE_NAME = 'app_secrets' THEN
        SELECT v.value_changed_at INTO prior FROM app_secret_versions v
         WHERE v.app_id = NEW.app_id AND v.scope = NEW.scope AND v.key = NEW.key AND v.value_changed_at IS NOT NULL
           AND CASE WHEN NEW.value_hash IS NOT NULL AND v.value_hash IS NOT NULL THEN v.value_hash = NEW.value_hash
                    ELSE v.ciphertext = NEW.ciphertext END
         ORDER BY v.id DESC LIMIT 1;
    ELSIF TG_TABLE_NAME = 'secret_group_values' THEN
        SELECT v.value_changed_at INTO prior FROM secret_group_value_versions v
         WHERE v.group_id = NEW.group_id AND v.key = NEW.key AND v.value_changed_at IS NOT NULL
           AND v.value_hash = NEW.value_hash
         ORDER BY v.id DESC LIMIT 1;
    ELSIF TG_TABLE_NAME = 'project_environment_secrets' THEN
        SELECT v.value_changed_at INTO prior FROM project_environment_secret_versions v
         WHERE v.project_id = NEW.project_id AND v.environment_slug = NEW.environment_slug AND v.key = NEW.key
           AND v.value_changed_at IS NOT NULL AND v.value_hash = NEW.value_hash
         ORDER BY v.id DESC LIMIT 1;
    END IF;
    NEW.value_changed_at := coalesce(prior, now());
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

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
    INSERT INTO app_secret_versions (account_id, app_id, scope, key, ciphertext, kid, value_hash, secret_class, replaced_by, value_changed_at)
    VALUES (OLD.account_id, OLD.app_id, OLD.scope, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash, OLD.secret_class,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END, coalesce(OLD.value_changed_at, OLD.updated_at));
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
    INSERT INTO project_environment_secret_versions (account_id, project_id, environment_slug, key, ciphertext, kid, value_hash, replaced_by, value_changed_at)
    VALUES (OLD.account_id, OLD.project_id, OLD.environment_slug, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END, coalesce(OLD.value_changed_at, OLD.updated_at));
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
CREATE OR REPLACE FUNCTION record_secret_group_value_version() RETURNS trigger
    LANGUAGE plpgsql AS $fn$
BEGIN
    -- A cascade from the group's or owner's removal: nothing to keep.
    IF NOT EXISTS (SELECT 1 FROM secret_groups WHERE id = OLD.group_id) THEN
        RETURN NULL;
    END IF;
    INSERT INTO secret_group_value_versions (group_id, account_id, key, ciphertext, kid, value_hash, secret_version, replaced_by, value_changed_at)
    VALUES (OLD.group_id, OLD.account_id, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash, OLD.secret_version,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END, coalesce(OLD.value_changed_at, OLD.updated_at));
    DELETE FROM secret_group_value_versions v
     WHERE v.group_id = OLD.group_id AND v.key = OLD.key
       AND v.id NOT IN (SELECT id FROM secret_group_value_versions
                         WHERE group_id = OLD.group_id AND key = OLD.key
                         ORDER BY id DESC LIMIT 10);
    RETURN NULL;
END
$fn$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION secret_value_changed_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.value_changed_at := coalesce(NEW.value_changed_at, now());
    ELSIF (OLD.value_hash IS NOT NULL AND NEW.value_hash IS NOT NULL AND OLD.value_hash <> NEW.value_hash)
       OR ((OLD.value_hash IS NULL OR NEW.value_hash IS NULL)
           AND OLD.ciphertext IS DISTINCT FROM NEW.ciphertext
           AND OLD.kid IS NOT DISTINCT FROM NEW.kid) THEN
        NEW.value_changed_at := now();
    ELSE
        NEW.value_changed_at := OLD.value_changed_at;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_app_secret_version() RETURNS trigger
    LANGUAGE plpgsql AS $fn$
BEGIN
    IF OLD.managed_postgres_binding_id IS NOT NULL OR OLD.managed_object_storage_credential_id IS NOT NULL THEN
        RETURN NULL;
    END IF;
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
CREATE OR REPLACE FUNCTION record_secret_group_value_version() RETURNS trigger
    LANGUAGE plpgsql AS $fn$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM secret_groups WHERE id = OLD.group_id) THEN
        RETURN NULL;
    END IF;
    INSERT INTO secret_group_value_versions (group_id, account_id, key, ciphertext, kid, value_hash, secret_version, replaced_by)
    VALUES (OLD.group_id, OLD.account_id, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash, OLD.secret_version,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END);
    DELETE FROM secret_group_value_versions v
     WHERE v.group_id = OLD.group_id AND v.key = OLD.key
       AND v.id NOT IN (SELECT id FROM secret_group_value_versions
                         WHERE group_id = OLD.group_id AND key = OLD.key
                         ORDER BY id DESC LIMIT 10);
    RETURN NULL;
END
$fn$;
-- +goose StatementEnd

ALTER TABLE app_secret_versions DROP COLUMN IF EXISTS value_changed_at;
ALTER TABLE secret_group_value_versions DROP COLUMN IF EXISTS value_changed_at;
ALTER TABLE project_environment_secret_versions DROP COLUMN IF EXISTS value_changed_at;

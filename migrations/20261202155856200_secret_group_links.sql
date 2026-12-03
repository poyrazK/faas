-- filename: 20261202155856200_secret_group_links.sql

-- ADR-20261130214124 §3, §5: a secret group reaches apps through links. A link
-- targets a project environment (every service of it inherits the group's
-- keys) or one app and deployment scope. Links stay inside the group's
-- namespace; apid only links a personal group into personal resources and an
-- organization's group into that organization's resources.
--
-- Every change that alters what a linked app receives stamps a runtime
-- configuration change for that app and scope and marks its snapshots stale,
-- as project environment secrets do (ADR-1139): a link or unlink, and a group
-- value insert, delete or value change. A master-key reseal changes only the
-- envelope, so it moves the runtime generation (ADR-1741) and nothing else.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS secret_group_links (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id uuid NOT NULL REFERENCES secret_groups(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    target_kind text NOT NULL,
    project_id uuid REFERENCES projects(id) ON DELETE CASCADE,
    environment_slug text,
    app_id uuid REFERENCES apps(id) ON DELETE CASCADE,
    scope text,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT secret_group_links_target_kind CHECK (target_kind IN ('environment', 'app')),
    CONSTRAINT secret_group_links_target_shape CHECK (
        (target_kind = 'environment' AND project_id IS NOT NULL AND environment_slug IS NOT NULL
            AND app_id IS NULL AND scope IS NULL)
        OR (target_kind = 'app' AND app_id IS NOT NULL AND scope IS NOT NULL
            AND project_id IS NULL AND environment_slug IS NULL)),
    CONSTRAINT secret_group_links_environment_slug_shape CHECK (environment_slug IS NULL OR environment_slug ~ '^[a-z0-9](?:[a-z0-9-]{0,31}[a-z0-9])?$'),
    CONSTRAINT secret_group_links_scope_shape CHECK (scope IS NULL OR scope ~ '^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$')
);

CREATE UNIQUE INDEX IF NOT EXISTS secret_group_links_environment_unique
    ON secret_group_links (group_id, project_id, environment_slug) WHERE target_kind = 'environment';
CREATE UNIQUE INDEX IF NOT EXISTS secret_group_links_app_unique
    ON secret_group_links (group_id, app_id, scope) WHERE target_kind = 'app';
CREATE INDEX IF NOT EXISTS secret_group_links_environment_idx
    ON secret_group_links (project_id, environment_slug) WHERE target_kind = 'environment';
CREATE INDEX IF NOT EXISTS secret_group_links_app_idx
    ON secret_group_links (app_id, scope) WHERE target_kind = 'app';
CREATE INDEX IF NOT EXISTS secret_group_links_account_idx ON secret_group_links (account_id);

-- +goose StatementBegin
-- Stamps what one link reaches. An environment link mirrors
-- project_environment_secret_runtime_change; an app link stamps its own scope.
CREATE OR REPLACE FUNCTION secret_group_link_stamp(l secret_group_links, changed timestamptz)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF l.target_kind = 'app' THEN
        -- Purging an app cascades to its links: there is nothing left to
        -- stamp, and the change row would reference the removed app.
        IF NOT EXISTS (SELECT 1 FROM apps WHERE id = l.app_id AND status <> 'deleted') THEN
            RETURN;
        END IF;
        -- An app link's 'default' scope is the app's production lane, which
        -- its deployments name 'default' or 'production'.
        INSERT INTO app_runtime_config_scope_changes (app_id, scope, changed_at)
        SELECT l.app_id, s.scope, changed
          FROM unnest(CASE WHEN l.scope = 'default' THEN ARRAY['default', 'production'] ELSE ARRAY[l.scope] END) AS s(scope)
        ON CONFLICT (app_id, scope) DO UPDATE
            SET changed_at = greatest(app_runtime_config_scope_changes.changed_at, excluded.changed_at);
        UPDATE snapshots SET stale = true
          FROM deployments d
         WHERE snapshots.deployment_id = d.id AND d.app_id = l.app_id
           AND CASE WHEN coalesce(nullif(d.scope, ''), 'default') = 'production' THEN 'default'
                    ELSE coalesce(nullif(d.scope, ''), 'default') END = l.scope
           AND NOT snapshots.stale AND snapshots.created_at <= changed;
        RETURN;
    END IF;
    -- The environment's inherited secret set changed: qualification evidence
    -- taken against the old set no longer holds (ADR-20261104202808557).
    UPDATE project_environments SET shared_secret_generation = shared_secret_generation + 1
     WHERE project_id = l.project_id AND slug = l.environment_slug;
    WITH member AS (
        SELECT a.id FROM apps a
         WHERE a.project_id = l.project_id AND a.account_id = l.account_id AND a.status <> 'deleted'
    ), stamped AS (
        INSERT INTO app_runtime_config_scope_changes (app_id, scope, changed_at)
        SELECT member.id, l.environment_slug, changed FROM member
        ON CONFLICT (app_id, scope) DO UPDATE
            SET changed_at = greatest(app_runtime_config_scope_changes.changed_at, excluded.changed_at)
        RETURNING app_id, scope, changed_at
    )
    UPDATE snapshots SET stale = true
      FROM deployments d, stamped
     WHERE snapshots.deployment_id = d.id AND d.app_id = stamped.app_id
       AND coalesce(nullif(d.scope, ''), 'default') = stamped.scope
       AND NOT snapshots.stale AND snapshots.created_at <= stamped.changed_at;
    IF l.environment_slug = 'production' THEN
        INSERT INTO app_runtime_config_scope_changes (app_id, scope, changed_at)
        SELECT a.id, 'default:project-config', changed FROM apps a
         WHERE a.project_id = l.project_id AND a.account_id = l.account_id AND a.status <> 'deleted'
        ON CONFLICT (app_id, scope) DO UPDATE
            SET changed_at = greatest(app_runtime_config_scope_changes.changed_at, excluded.changed_at);
        UPDATE snapshots SET stale = true
          FROM deployments d, apps a
         WHERE snapshots.deployment_id = d.id AND d.app_id = a.id
           AND a.project_id = l.project_id AND a.account_id = l.account_id AND a.status <> 'deleted'
           AND coalesce(nullif(d.scope, ''), 'default') = 'default'
           AND NOT snapshots.stale AND snapshots.created_at <= changed;
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION secret_group_link_runtime_change()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM secret_group_link_stamp(OLD, clock_timestamp());
    ELSE
        PERFORM secret_group_link_stamp(NEW, clock_timestamp());
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_group_link_runtime_change
    AFTER INSERT OR DELETE ON secret_group_links
    FOR EACH ROW EXECUTE FUNCTION secret_group_link_runtime_change();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION secret_group_value_runtime_change()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    l secret_group_links;
    changed timestamptz := clock_timestamp();
    target uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        target := OLD.group_id;
    ELSE
        target := NEW.group_id;
    END IF;
    FOR l IN SELECT * FROM secret_group_links WHERE group_id = target ORDER BY id LOOP
        PERFORM secret_group_link_stamp(l, changed);
    END LOOP;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_group_value_runtime_change
    AFTER INSERT OR DELETE ON secret_group_values
    FOR EACH ROW EXECUTE FUNCTION secret_group_value_runtime_change();

-- A reseal changes only kid and ciphertext, which does not change what a
-- guest receives.
CREATE OR REPLACE TRIGGER secret_group_value_change
    AFTER UPDATE ON secret_group_values
    FOR EACH ROW
    WHEN (OLD.secret_version IS DISTINCT FROM NEW.secret_version OR OLD.value_hash IS DISTINCT FROM NEW.value_hash)
    EXECUTE FUNCTION secret_group_value_runtime_change();

-- +goose StatementBegin
-- ADR-1741: schedd caches each app's runtime values until its generation
-- moves; a reseal of a linked group value must drop the cached envelope.
CREATE OR REPLACE FUNCTION app_runtime_generation_on_secret_group_values()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE member uuid;
BEGIN
    FOR member IN
        SELECT DISTINCT a.id FROM secret_group_links l
          JOIN apps a ON (l.target_kind = 'app' AND a.id = l.app_id)
                      OR (l.target_kind = 'environment' AND a.project_id = l.project_id AND a.account_id = l.account_id)
         WHERE l.group_id = NEW.group_id
         ORDER BY a.id
    LOOP
        PERFORM app_runtime_generation_bump(member);
    END LOOP;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER app_runtime_generation_secret_group_values
    AFTER UPDATE ON secret_group_values
    FOR EACH ROW WHEN (OLD.ciphertext IS DISTINCT FROM NEW.ciphertext OR OLD.kid IS DISTINCT FROM NEW.kid)
    EXECUTE FUNCTION app_runtime_generation_on_secret_group_values();

-- +goose Down
DROP TRIGGER IF EXISTS app_runtime_generation_secret_group_values ON secret_group_values;
DROP FUNCTION IF EXISTS app_runtime_generation_on_secret_group_values();
DROP TRIGGER IF EXISTS secret_group_value_change ON secret_group_values;
DROP TRIGGER IF EXISTS secret_group_value_runtime_change ON secret_group_values;
DROP FUNCTION IF EXISTS secret_group_value_runtime_change();
DROP TABLE IF EXISTS secret_group_links;
DROP FUNCTION IF EXISTS secret_group_link_runtime_change();
DROP FUNCTION IF EXISTS secret_group_link_stamp(secret_group_links, timestamptz);

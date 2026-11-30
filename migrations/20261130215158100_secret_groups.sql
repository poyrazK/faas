-- filename: 20261130215158100_secret_groups.sql

-- ADR-20261130214124: secret groups shared across projects and apps. A group
-- belongs to one resource namespace (account_id): a personal account, or an
-- organization that owns its resources, the same owner as the apps and
-- projects it can be linked into; its name is unique per owner. Values are
-- single-key age envelopes sealed to the fleet recipient, as project
-- environment secrets are (ADR-1139), with the same write guard, retired-key
-- check and version rule. The reseal worker and key
-- retirement cover them as kind 'group'. Links, and so delivery and the
-- runtime-change trigger, arrive in a later migration.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS secret_groups (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    name text NOT NULL,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT secret_groups_name_shape CHECK (name ~ '^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$'),
    CONSTRAINT secret_groups_account_name_unique UNIQUE (account_id, name)
);

CREATE TABLE IF NOT EXISTS secret_group_values (
    group_id uuid NOT NULL REFERENCES secret_groups(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    key text NOT NULL,
    ciphertext bytea NOT NULL,
    kid text NOT NULL,
    value_hash text NOT NULL,
    secret_version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (group_id, key),
    CONSTRAINT secret_group_values_key_shape CHECK (key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128),
    CONSTRAINT secret_group_values_ciphertext_present CHECK (octet_length(ciphertext) > 0),
    CONSTRAINT secret_group_values_kid_shape CHECK (kid ~ '^age1[a-z0-9]+$' AND length(kid) <= 128),
    CONSTRAINT secret_group_values_value_hash_shape CHECK (length(value_hash) BETWEEN 1 AND 16),
    CONSTRAINT secret_group_values_secret_version_positive CHECK (secret_version >= 1)
);

CREATE INDEX IF NOT EXISTS secret_group_values_account_idx ON secret_group_values (account_id);

-- +goose StatementBegin
-- The lock, fence and retired-key check of guard_project_environment_secret_write;
-- identity columns never change (the namespace must match the group's), and a
-- value change outside a reseal advances the version.
CREATE OR REPLACE FUNCTION guard_secret_group_value_write()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock_shared(hashtextextended('release-secret-key-retirement', 0));
    PERFORM generation FROM release_secret_key_retirement_fence WHERE singleton FOR SHARE;
    IF EXISTS (SELECT 1 FROM release_secret_key_retirements r WHERE r.kid = NEW.kid) THEN
        RAISE EXCEPTION 'encrypted release input uses a retired or unlabelled key'
            USING ERRCODE = '23514', CONSTRAINT = 'release_secret_key_retired';
    END IF;
    IF TG_OP = 'INSERT' AND NOT EXISTS (
        SELECT 1 FROM secret_groups g WHERE g.id = NEW.group_id AND g.account_id = NEW.account_id) THEN
        RAISE EXCEPTION 'a secret group value must use its group''s namespace'
            USING ERRCODE = '23514', CONSTRAINT = 'secret_group_values_namespace';
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF (NEW.group_id, NEW.account_id, NEW.key) IS DISTINCT FROM (OLD.group_id, OLD.account_id, OLD.key) THEN
            RAISE EXCEPTION 'secret group value identity is immutable'
                USING ERRCODE = '23514', CONSTRAINT = 'secret_group_values_identity_immutable';
        END IF;
        IF NEW.secret_version = OLD.secret_version
           AND (NEW.value_hash IS DISTINCT FROM OLD.value_hash
                OR (NEW.ciphertext IS DISTINCT FROM OLD.ciphertext
                    AND current_setting('faas.release_secret_rekey', true) IS DISTINCT FROM 'on')) THEN
            RAISE EXCEPTION 'a secret group value change must advance its version'
                USING ERRCODE = '23514', CONSTRAINT = 'secret_group_values_version_advances';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_group_value_write_guard
    BEFORE INSERT OR UPDATE ON secret_group_values
    FOR EACH ROW EXECUTE FUNCTION guard_secret_group_value_write();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION release_secret_group_document(s secret_group_values)
RETURNS jsonb LANGUAGE sql STABLE AS $$
    SELECT jsonb_build_array(jsonb_build_object('key', (s).key, 'kid', (s).kid,
        'ciphertext', encode((s).ciphertext, 'base64'), 'value_hash', (s).value_hash,
        'secret_version', (s).secret_version, 'created_at', (s).created_at, 'updated_at', (s).updated_at))
$$;
-- +goose StatementEnd

CREATE OR REPLACE VIEW release_secret_rekey_documents AS
 SELECT 'app'::text AS kind,
    (((((((s.account_id)::text || '/'::text) || (s.app_id)::text) || '/'::text) || s.scope) || '/'::text) || s.key) AS id,
    release_secret_app_document(s.*) AS payload
   FROM app_secrets s
UNION ALL
 SELECT 'bundle'::text AS kind,
    (((project_release_secret_bundles.account_id)::text || '/'::text) || project_release_secret_bundles.request_id) AS id,
    project_release_secret_bundles.values_json AS payload
   FROM project_release_secret_bundles
UNION ALL
 SELECT 'capture'::text AS kind,
    (((project_release_config_intents.account_id)::text || '/'::text) || project_release_config_intents.attempt_id) AS id,
    project_release_config_intents.payload
   FROM project_release_config_intents
UNION ALL
 SELECT 'deployment'::text AS kind,
    (deployment_release_secret_snapshots.deployment_id)::text AS id,
    deployment_release_secret_snapshots.values_json AS payload
   FROM deployment_release_secret_snapshots
UNION ALL
 SELECT 'promotion'::text AS kind,
    (project_environment_promotion_release_config.promotion_id)::text AS id,
    project_environment_promotion_release_config.payload
   FROM project_environment_promotion_release_config
  WHERE (project_environment_promotion_release_config.payload ? 'secrets'::text)
UNION ALL
 SELECT 'project'::text AS kind,
    (((((((p.account_id)::text || '/'::text) || (p.project_id)::text) || '/'::text) || p.environment_slug) || '/'::text) || p.key) AS id,
    release_secret_project_document(p.*) AS payload
   FROM project_environment_secrets p
UNION ALL
 SELECT 'group'::text AS kind,
    (((((g.account_id)::text || '/'::text) || (g.group_id)::text) || '/'::text) || g.key) AS id,
    release_secret_group_document(g.*) AS payload
   FROM secret_group_values g;

-- +goose Down
CREATE OR REPLACE VIEW release_secret_rekey_documents AS
 SELECT 'app'::text AS kind,
    (((((((s.account_id)::text || '/'::text) || (s.app_id)::text) || '/'::text) || s.scope) || '/'::text) || s.key) AS id,
    release_secret_app_document(s.*) AS payload
   FROM app_secrets s
UNION ALL
 SELECT 'bundle'::text AS kind,
    (((project_release_secret_bundles.account_id)::text || '/'::text) || project_release_secret_bundles.request_id) AS id,
    project_release_secret_bundles.values_json AS payload
   FROM project_release_secret_bundles
UNION ALL
 SELECT 'capture'::text AS kind,
    (((project_release_config_intents.account_id)::text || '/'::text) || project_release_config_intents.attempt_id) AS id,
    project_release_config_intents.payload
   FROM project_release_config_intents
UNION ALL
 SELECT 'deployment'::text AS kind,
    (deployment_release_secret_snapshots.deployment_id)::text AS id,
    deployment_release_secret_snapshots.values_json AS payload
   FROM deployment_release_secret_snapshots
UNION ALL
 SELECT 'promotion'::text AS kind,
    (project_environment_promotion_release_config.promotion_id)::text AS id,
    project_environment_promotion_release_config.payload
   FROM project_environment_promotion_release_config
  WHERE (project_environment_promotion_release_config.payload ? 'secrets'::text)
UNION ALL
 SELECT 'project'::text AS kind,
    (((((((p.account_id)::text || '/'::text) || (p.project_id)::text) || '/'::text) || p.environment_slug) || '/'::text) || p.key) AS id,
    release_secret_project_document(p.*) AS payload
   FROM project_environment_secrets p;
DROP FUNCTION IF EXISTS release_secret_group_document(secret_group_values);
DROP TABLE IF EXISTS secret_group_values;
DROP TABLE IF EXISTS secret_groups;
DROP FUNCTION IF EXISTS guard_secret_group_value_write();

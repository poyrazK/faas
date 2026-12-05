-- filename: 20261205155723736_secret_rotation_policies.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §2: "rotate this key every N days", on an app secret,
-- a secret-group value or a project environment secret, or as the owner's
-- default for every sealed key without its own policy.
CREATE TABLE IF NOT EXISTS secret_rotation_policies (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    target_kind text NOT NULL,
    target_id uuid,
    scope text NOT NULL DEFAULT '',
    key text NOT NULL DEFAULT '',
    every_days integer NOT NULL,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT secret_rotation_policies_kind CHECK (target_kind IN ('default', 'app', 'group', 'project_environment')),
    CONSTRAINT secret_rotation_policies_every_days CHECK (every_days BETWEEN 1 AND 3650),
    CONSTRAINT secret_rotation_policies_target_shape CHECK (
        (target_kind = 'default' AND target_id IS NULL AND scope = '' AND key = '')
        OR (target_kind = 'group' AND target_id IS NOT NULL AND scope = ''
            AND key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128)
        OR (target_kind = 'app' AND target_id IS NOT NULL
            AND scope ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$'
            AND key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128)
        OR (target_kind = 'project_environment' AND target_id IS NOT NULL
            AND scope ~ '^[a-z0-9](?:[a-z0-9-]{0,31}[a-z0-9])?$'
            AND key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128))
);

CREATE UNIQUE INDEX IF NOT EXISTS secret_rotation_policies_target
    ON secret_rotation_policies (account_id, target_kind, coalesce(target_id, '00000000-0000-0000-0000-000000000000'::uuid), scope, key);

COMMENT ON TABLE secret_rotation_policies IS
    'ADR-20261205144951: rotate-every policies for sealed keys; apid is the only writer.';

-- +goose StatementBegin
-- A deleted app, group or project takes its policies with it.
CREATE OR REPLACE FUNCTION delete_secret_rotation_policies_of_target() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM secret_rotation_policies
    WHERE target_kind = TG_ARGV[0] AND target_id = OLD.id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_rotation_policies_app_deleted
    AFTER DELETE ON apps FOR EACH ROW EXECUTE FUNCTION delete_secret_rotation_policies_of_target('app');
CREATE OR REPLACE TRIGGER secret_rotation_policies_group_deleted
    AFTER DELETE ON secret_groups FOR EACH ROW EXECUTE FUNCTION delete_secret_rotation_policies_of_target('group');
CREATE OR REPLACE TRIGGER secret_rotation_policies_project_deleted
    AFTER DELETE ON projects FOR EACH ROW EXECUTE FUNCTION delete_secret_rotation_policies_of_target('project_environment');

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS secret_rotation_policies_app_deleted ON apps;
DROP TRIGGER IF EXISTS secret_rotation_policies_group_deleted ON secret_groups;
DROP TRIGGER IF EXISTS secret_rotation_policies_project_deleted ON projects;
DROP FUNCTION IF EXISTS delete_secret_rotation_policies_of_target();
DROP TABLE IF EXISTS secret_rotation_policies;

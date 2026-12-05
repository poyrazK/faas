-- filename: 20261205142100240_secret_group_release_presence.sql

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environments ADD COLUMN IF NOT EXISTS secret_group_presence_changed_at timestamptz;
ALTER TABLE app_runtime_config_scope_changes ADD COLUMN IF NOT EXISTS secret_group_presence_changed_at timestamptz;
ALTER TABLE project_environment_secret_history_state ADD COLUMN IF NOT EXISTS group_presence_recording_started_at timestamptz;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stamp_secret_group_release_presence(link secret_group_links, at timestamptz)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF link.target_kind = 'environment' THEN
        UPDATE project_environments
        SET secret_group_presence_changed_at = greatest(secret_group_presence_changed_at, at)
        WHERE project_id = link.project_id AND slug = link.environment_slug;
    ELSE
        INSERT INTO app_runtime_config_scope_changes (app_id, scope, changed_at, secret_group_presence_changed_at)
        SELECT id, CASE WHEN link.scope = 'production' THEN 'default' ELSE link.scope END, at, at
        FROM apps WHERE id = link.app_id AND status <> 'deleted'
        ON CONFLICT (app_id, scope) DO UPDATE SET secret_group_presence_changed_at =
            greatest(app_runtime_config_scope_changes.secret_group_presence_changed_at, excluded.secret_group_presence_changed_at);
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION record_secret_group_release_presence()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    link secret_group_links;
    at timestamptz := clock_timestamp();
    before_group uuid;
    after_group uuid;
BEGIN
    IF TG_TABLE_NAME = 'secret_group_links' THEN
        IF TG_OP <> 'INSERT' THEN
            PERFORM stamp_secret_group_release_presence(OLD, at);
        END IF;
        IF TG_OP <> 'DELETE' THEN
            PERFORM stamp_secret_group_release_presence(NEW, at);
        END IF;
    ELSE
        IF TG_OP <> 'INSERT' THEN before_group := OLD.group_id; END IF;
        IF TG_OP <> 'DELETE' THEN after_group := NEW.group_id; END IF;
        FOR link IN SELECT * FROM secret_group_links WHERE group_id IN (before_group, after_group) ORDER BY id LOOP
            PERFORM stamp_secret_group_release_presence(link, at);
        END LOOP;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP FUNCTION record_secret_group_release_presence();
DROP FUNCTION stamp_secret_group_release_presence(secret_group_links, timestamptz);
ALTER TABLE project_environment_secret_history_state DROP COLUMN group_presence_recording_started_at;
ALTER TABLE app_runtime_config_scope_changes DROP COLUMN secret_group_presence_changed_at;
ALTER TABLE project_environments DROP COLUMN secret_group_presence_changed_at;

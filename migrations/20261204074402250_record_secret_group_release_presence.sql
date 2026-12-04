-- filename: 20261204074402250_record_secret_group_release_presence.sql

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE TRIGGER secret_group_link_release_presence
    AFTER INSERT OR DELETE OR UPDATE OF account_id, group_id, target_kind, project_id, environment_slug, app_id, scope
    ON secret_group_links FOR EACH ROW EXECUTE FUNCTION record_secret_group_release_presence();

CREATE OR REPLACE TRIGGER secret_group_value_release_presence
    AFTER INSERT OR DELETE OR UPDATE OF account_id, group_id, key
    ON secret_group_values FOR EACH ROW EXECUTE FUNCTION record_secret_group_release_presence();

-- Both trigger locks fence off writes until recording starts.
UPDATE project_environment_secret_history_state SET group_presence_recording_started_at = clock_timestamp()
WHERE singleton AND group_presence_recording_started_at IS NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER secret_group_value_release_presence ON secret_group_values;
DROP TRIGGER secret_group_link_release_presence ON secret_group_links;
UPDATE project_environment_secret_history_state SET group_presence_recording_started_at = NULL WHERE singleton;

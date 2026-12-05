-- filename: 20261205115801260_record_release_secret_intent_presence.sql

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environment_secret_history_state ADD COLUMN IF NOT EXISTS secret_intent_recording_started_at timestamptz;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_release_secret_intent_presence() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target record;
BEGIN
    IF TG_OP = 'DELETE' THEN target := OLD; ELSE target := NEW; END IF;
    -- Intent identity is immutable. The reserved scope suffix keeps this
    -- history independent of the ordinary runtime change boundary.
    INSERT INTO app_runtime_config_scope_changes (app_id, scope, changed_at)
    SELECT id, target.scope || ':secret-intent', clock_timestamp()
    FROM apps WHERE id = target.app_id AND status <> 'deleted'
    ON CONFLICT (app_id, scope) DO UPDATE
        SET changed_at = greatest(app_runtime_config_scope_changes.changed_at, excluded.changed_at);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER release_secret_reference_presence AFTER INSERT OR UPDATE OR DELETE
    ON app_environment_secret_refs FOR EACH ROW EXECUTE FUNCTION record_release_secret_intent_presence();
CREATE OR REPLACE TRIGGER release_secret_suppression_presence AFTER INSERT OR UPDATE OR DELETE
    ON app_environment_secret_ref_suppressions FOR EACH ROW EXECUTE FUNCTION record_release_secret_intent_presence();

-- Both trigger locks fence off writes until recording starts.
UPDATE project_environment_secret_history_state SET secret_intent_recording_started_at = clock_timestamp()
WHERE singleton AND secret_intent_recording_started_at IS NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_secret_suppression_presence ON app_environment_secret_ref_suppressions;
DROP TRIGGER release_secret_reference_presence ON app_environment_secret_refs;
DROP FUNCTION record_release_secret_intent_presence();
ALTER TABLE project_environment_secret_history_state DROP COLUMN secret_intent_recording_started_at;

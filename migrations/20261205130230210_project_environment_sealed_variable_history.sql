-- filename: 20261205130230210_project_environment_sealed_variable_history.sql

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_environment_secret_history_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    recording_started_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS project_environment_secret_changes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    key text NOT NULL,
    operation text NOT NULL CHECK (operation IN ('added', 'rotated', 'removed')),
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX IF NOT EXISTS project_environment_secret_changes_history_idx
    ON project_environment_secret_changes (environment_id, recorded_at DESC, id DESC);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_project_environment_secret_change()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    secret record;
    change_operation text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        secret := OLD;
        change_operation := 'removed';
    ELSE
        secret := NEW;
        IF TG_OP = 'INSERT' THEN
            change_operation := 'added';
        ELSE
            IF OLD.value_hash IS NOT DISTINCT FROM NEW.value_hash THEN
                RETURN NULL;
            END IF;
            change_operation := 'rotated';
        END IF;
    END IF;

    -- An environment's own deletion already cascades its history. The
    -- secret cleanup that follows cannot start a new history for that slug.
    INSERT INTO project_environment_secret_changes (environment_id, key, operation)
    SELECT e.id, secret.key, change_operation
    FROM project_environments e
    WHERE e.account_id = secret.account_id AND e.project_id = secret.project_id
      AND e.slug = secret.environment_slug;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER project_environment_secret_change_history
    AFTER INSERT OR UPDATE OF value_hash OR DELETE ON project_environment_secrets
    FOR EACH ROW EXECUTE FUNCTION record_project_environment_secret_change();

-- The trigger lock excludes writes until coverage and recording both start.
INSERT INTO project_environment_secret_history_state (recording_started_at)
VALUES (clock_timestamp())
ON CONFLICT (singleton) DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS project_environment_secret_change_history ON project_environment_secrets;
DROP FUNCTION IF EXISTS record_project_environment_secret_change();
DROP TABLE IF EXISTS project_environment_secret_changes;
DROP TABLE IF EXISTS project_environment_secret_history_state;

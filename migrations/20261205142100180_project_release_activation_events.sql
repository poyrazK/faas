-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_release_activation_events (
    activation_id uuid PRIMARY KEY,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    release_id uuid NOT NULL,
    previous_release_id uuid,
    rollback_source_release_id uuid,
    recorded_at timestamptz NOT NULL,
    before_members jsonb NOT NULL,
    after_members jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS project_release_activation_events_history_idx
    ON project_release_activation_events (environment_id, recorded_at DESC, activation_id DESC);

CREATE TABLE IF NOT EXISTS project_release_end_events (
    release_id uuid NOT NULL,
    ended_at timestamptz NOT NULL,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    PRIMARY KEY (release_id, ended_at)
);
CREATE INDEX IF NOT EXISTS project_release_end_events_environment_idx ON project_release_end_events (environment_id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finalize_project_release_activation_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- A staged graph can be switched back before its transaction commits.
    IF NOT EXISTS (SELECT 1 FROM project_release_sets r WHERE r.id = NEW.release_id AND r.active) THEN
        DELETE FROM project_release_activation_events WHERE activation_id = NEW.activation_id;
    END IF;
    RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION record_project_release_end_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM project_release_sets r WHERE r.id = OLD.id AND r.active) THEN
        INSERT INTO project_release_end_events (release_id, ended_at, environment_id)
        SELECT OLD.id, clock_timestamp(), e.id
        FROM project_environments e
        WHERE e.account_id = OLD.account_id AND e.project_id = OLD.project_id AND e.slug = OLD.environment_slug
        ON CONFLICT DO NOTHING;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'project_release_activation_events'::regclass AND tgname = 'finalize_project_release_activation_event') THEN
        CREATE CONSTRAINT TRIGGER finalize_project_release_activation_event
            AFTER INSERT ON project_release_activation_events DEFERRABLE INITIALLY DEFERRED
            FOR EACH ROW EXECUTE FUNCTION finalize_project_release_activation_event();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'project_release_sets'::regclass AND tgname = 'record_project_release_end_event') THEN
        CREATE CONSTRAINT TRIGGER record_project_release_end_event
            AFTER UPDATE OF active ON project_release_sets DEFERRABLE INITIALLY DEFERRED
            FOR EACH ROW WHEN (OLD.active AND NOT NEW.active)
            EXECUTE FUNCTION record_project_release_end_event();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER record_project_release_end_event ON project_release_sets;
DROP FUNCTION record_project_release_end_event();
DROP TABLE project_release_end_events;
DROP TRIGGER finalize_project_release_activation_event ON project_release_activation_events;
DROP FUNCTION finalize_project_release_activation_event();
DROP TABLE project_release_activation_events;

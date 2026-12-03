-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE project_release_activation_events (
    activation_id uuid PRIMARY KEY,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    release_id uuid NOT NULL,
    previous_release_id uuid,
    rollback_source_release_id uuid,
    recorded_at timestamptz NOT NULL,
    before_members jsonb NOT NULL,
    after_members jsonb NOT NULL
);
CREATE INDEX project_release_activation_events_history_idx
    ON project_release_activation_events (environment_id, recorded_at DESC, activation_id DESC);

-- +goose StatementBegin
CREATE FUNCTION finalize_project_release_activation_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- A staged graph can be switched back before its transaction commits.
    IF NOT EXISTS (SELECT 1 FROM project_release_sets r WHERE r.id = NEW.release_id AND r.active) THEN
        DELETE FROM project_release_activation_events WHERE activation_id = NEW.activation_id;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER finalize_project_release_activation_event
    AFTER INSERT ON project_release_activation_events DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION finalize_project_release_activation_event();

-- +goose Down
DROP TRIGGER finalize_project_release_activation_event ON project_release_activation_events;
DROP FUNCTION finalize_project_release_activation_event();
DROP TABLE project_release_activation_events;

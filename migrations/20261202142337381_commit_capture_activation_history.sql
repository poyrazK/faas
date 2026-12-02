-- adr: 20261112140000
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources ADD COLUMN IF NOT EXISTS changes_operator_paused boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS commit_changes_activated_captures (
 source_id uuid NOT NULL REFERENCES commit_sources(id) ON DELETE CASCADE,
 capture_id uuid NOT NULL,
 PRIMARY KEY (source_id,capture_id)
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION commit_changes_record_activation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO commit_changes_activated_captures(source_id,capture_id)
 VALUES (NEW.id,NEW.changes_capture_id) ON CONFLICT DO NOTHING;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS commit_changes_record_activation ON commit_sources;
CREATE TRIGGER commit_changes_record_activation AFTER INSERT OR UPDATE OF changes_capture_id ON commit_sources
 FOR EACH ROW WHEN (NEW.changes_capture_id IS NOT NULL) EXECUTE FUNCTION commit_changes_record_activation();

INSERT INTO commit_changes_activated_captures(source_id,capture_id)
 SELECT id,changes_capture_id FROM commit_sources WHERE changes_capture_id IS NOT NULL
 ON CONFLICT DO NOTHING;

-- +goose Down
DROP TRIGGER IF EXISTS commit_changes_record_activation ON commit_sources;
DROP FUNCTION IF EXISTS commit_changes_record_activation();
DROP TABLE IF EXISTS commit_changes_activated_captures;
ALTER TABLE commit_sources DROP COLUMN IF EXISTS changes_operator_paused;

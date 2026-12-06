-- migration-compat: expand
-- Validate separately from FK installation, then allow writer lanes.
-- +goose Up
SET LOCAL lock_timeout='5s';
ALTER TABLE single_writer_release_runtime
 VALIDATE CONSTRAINT single_writer_release_runtime_source_id_fkey,
 VALIDATE CONSTRAINT single_writer_release_runtime_target_id_fkey;
ALTER TABLE single_writer_release_runtime DROP CONSTRAINT IF EXISTS single_writer_release_schema_pending;

-- +goose Down
SET LOCAL lock_timeout='5s';
LOCK TABLE single_writer_release_runtime IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM single_writer_release_runtime) THEN
  RAISE EXCEPTION 'single-writer release lanes require deliberate decommission before downgrade';
 END IF;
END $$;
-- +goose StatementEnd
-- Keep admissions closed between the committed Down steps as well.
ALTER TABLE single_writer_release_runtime
 ADD CONSTRAINT single_writer_release_schema_pending CHECK (false) NOT VALID;

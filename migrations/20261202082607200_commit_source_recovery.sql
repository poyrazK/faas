-- adr: 430
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources ALTER COLUMN app_id DROP NOT NULL;

-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='commit_sources'::regclass
   AND conname='commit_sources_app_retained_fkey') THEN
  ALTER TABLE commit_sources ADD CONSTRAINT commit_sources_app_retained_fkey
   FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE SET NULL NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='commit_sources'::regclass
   AND conname='commit_sources_detached_paused') THEN
  ALTER TABLE commit_sources ADD CONSTRAINT commit_sources_detached_paused CHECK
   (app_id IS NOT NULL OR (NOT enabled AND sealed_connection IS NULL AND relay_poll_token IS NULL)) NOT VALID;
 END IF;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION commit_pause_detached_source() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.enabled := false;
 NEW.sealed_connection := NULL;
 NEW.credential_revision := OLD.credential_revision + 1;
 NEW.relay_poll_token := NULL;
 NEW.relay_status := 'unconfigured';
 NEW.last_checked_at := NULL;
 NEW.pending_events := NULL;
 NEW.blocked_events := NULL;
 NEW.oldest_pending_at := NULL;
 NEW.cleanup_eligible_events := NULL;
 NEW.cleanup_observed_at := NULL;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER commit_pause_detached_source BEFORE UPDATE OF app_id ON commit_sources
 FOR EACH ROW WHEN (OLD.app_id IS NOT NULL AND NEW.app_id IS NULL) EXECUTE FUNCTION commit_pause_detached_source();

-- +goose Down
DROP TRIGGER commit_pause_detached_source ON commit_sources;
DROP FUNCTION commit_pause_detached_source();
ALTER TABLE commit_sources
 DROP CONSTRAINT commit_sources_detached_paused,
 ALTER COLUMN app_id SET NOT NULL,
 DROP CONSTRAINT commit_sources_app_retained_fkey;

-- filename: 20261205203354100_sandbox_session_device.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- ADR-20261205144118 §1: the device a browser session's pages render as.
-- NULL is unset (1280x800 desktop Chrome), as on rows older binaries
-- wrote. device is the preset's name, for display; the viewport columns are
-- all set or all NULL; the CHECKs bound what reaches the guest's start
-- command.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS device text;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS viewport_width integer;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS viewport_height integer;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS viewport_scale double precision;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS viewport_mobile boolean;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS user_agent text;
-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_device_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_device_check
   CHECK (device IS NULL OR device ~ '^[a-z0-9][a-z0-9-]{0,31}$') NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_viewport_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_viewport_check
   CHECK ((viewport_width IS NULL AND viewport_height IS NULL AND viewport_scale IS NULL AND viewport_mobile IS NULL)
     OR (viewport_width IS NOT NULL AND viewport_height IS NOT NULL AND viewport_scale IS NOT NULL AND viewport_mobile IS NOT NULL
       AND viewport_width BETWEEN 240 AND 3840 AND viewport_height BETWEEN 240 AND 2160 AND viewport_scale BETWEEN 1 AND 4)) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_user_agent_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_user_agent_check
   CHECK (user_agent IS NULL OR (char_length(user_agent) BETWEEN 1 AND 512 AND user_agent ~ '^[ -~]+$')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_device_check;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_viewport_check;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_user_agent_check;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_user_agent_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_viewport_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_device_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS user_agent;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS viewport_mobile;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS viewport_scale;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS viewport_height;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS viewport_width;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS device;

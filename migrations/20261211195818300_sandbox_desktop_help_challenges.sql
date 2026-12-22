-- filename: 20261211195818300_sandbox_desktop_help_challenges.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261124075005 amendment 27 §1: a desktop's help request asks a person
-- through the browser CAPTCHA pipeline (ADR-20261202083459 §3). kind tells
-- meterd which message to send; reason is the request's reason word, NULL
-- for a CAPTCHA. Rows older binaries write keep kind captcha. The
-- CHECKs are added NOT VALID (new rows are checked at once) and validated by
-- the next migration.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_browser_challenges ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'captcha';
ALTER TABLE sandbox_browser_challenges ADD COLUMN IF NOT EXISTS reason text;
-- +goose StatementBegin
DO $challenges$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_challenges'::regclass AND conname = 'sandbox_browser_challenges_kind_check') THEN
    ALTER TABLE sandbox_browser_challenges ADD CONSTRAINT sandbox_browser_challenges_kind_check
      CHECK (kind IN ('captcha', 'desktop_help')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_challenges'::regclass AND conname = 'sandbox_browser_challenges_reason_check') THEN
    ALTER TABLE sandbox_browser_challenges ADD CONSTRAINT sandbox_browser_challenges_reason_check
      CHECK ((kind = 'captcha') = (reason IS NULL)
             AND (reason IS NULL OR reason IN ('sign_in', 'verification_code', 'captcha', 'confirmation', 'other'))) NOT VALID;
  END IF;
END
$challenges$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM sandbox_browser_challenges WHERE kind <> 'captcha';
ALTER TABLE sandbox_browser_challenges DROP CONSTRAINT IF EXISTS sandbox_browser_challenges_reason_check;
ALTER TABLE sandbox_browser_challenges DROP CONSTRAINT IF EXISTS sandbox_browser_challenges_kind_check;
ALTER TABLE sandbox_browser_challenges DROP COLUMN IF EXISTS reason;
ALTER TABLE sandbox_browser_challenges DROP COLUMN IF EXISTS kind;

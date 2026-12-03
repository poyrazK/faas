-- filename: 20261203145753100_sandbox_desktop_profiles.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261124075005 amendment 10: desktop profiles are rows of
-- sandbox_browser_profiles with kind desktop. A constant default adds the
-- column without rewriting the table, and older binaries, which never name
-- the kind, keep inserting browser profiles. The CHECK is validated by
-- 20261203145753200_sandbox_desktop_profiles_validate.
ALTER TABLE sandbox_browser_profiles ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'browser';
DO $profiles$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_profiles'::regclass
                 AND conname = 'sandbox_browser_profiles_kind_check') THEN
    ALTER TABLE sandbox_browser_profiles ADD CONSTRAINT sandbox_browser_profiles_kind_check
      CHECK (kind IN ('browser', 'desktop')) NOT VALID;
  END IF;
END
$profiles$;
COMMENT ON COLUMN sandbox_browser_profiles.kind IS
    'ADR-20261124075005 amendment 10: browser (a browser session''s Chromium profile) or desktop (a desktop session''s home); apid sets it at insert.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Desktop profiles cannot be told from browser ones without the column, so
-- their rows go; their archives stay under the account's profile prefix in
-- storage until an operator deletes them.
DELETE FROM sandbox_browser_profiles WHERE kind = 'desktop';
ALTER TABLE sandbox_browser_profiles DROP CONSTRAINT IF EXISTS sandbox_browser_profiles_kind_check;
ALTER TABLE sandbox_browser_profiles DROP COLUMN IF EXISTS kind;
-- +goose StatementEnd

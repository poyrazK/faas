-- filename: 20261129213334100_sandbox_browser_profiles.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly, and the new columns sandbox_sessions.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261128180713 §2: named, account-scoped browser profiles. apid
-- creates a profile the first time a session names it and records which
-- session holds it; agentd reserves each save (a pending row in
-- sandbox_browser_profile_saves), and once vmmd has written the sealed
-- archive makes it the profile's current generation and keeps the previous
-- one as an old row its sweep deletes. A profile apid was asked to delete,
-- or one unused past the plan's idle days, is deleted by the sweep once no
-- live session holds it. New tables and nullable columns, so older binaries
-- keep working while this lands.
CREATE TABLE IF NOT EXISTS sandbox_browser_profiles (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name                text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,62}$'),
    generation          integer NOT NULL DEFAULT 0 CHECK (generation >= 0),
    storage_key         text CHECK (storage_key IS NULL OR char_length(storage_key) BETWEEN 1 AND 512),
    sealed_key          bytea CHECK (sealed_key IS NULL OR octet_length(sealed_key) BETWEEN 1 AND 4096),
    bytes               bigint NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    sha256              text CHECK (sha256 IS NULL OR sha256 ~ '^[0-9a-f]{64}$'),
    writer_session_id   uuid,
    delete_requested_at timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    last_used_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT sandbox_browser_profiles_name_key UNIQUE (account_id, name),
    CONSTRAINT sandbox_browser_profiles_saved_check CHECK (
        (generation = 0) = (storage_key IS NULL) AND (storage_key IS NULL) = (sealed_key IS NULL)
        AND (storage_key IS NULL) = (sha256 IS NULL))
);
CREATE INDEX IF NOT EXISTS sandbox_browser_profiles_used_idx ON sandbox_browser_profiles (last_used_at);
CREATE INDEX IF NOT EXISTS sandbox_browser_profiles_delete_idx ON sandbox_browser_profiles (delete_requested_at)
    WHERE delete_requested_at IS NOT NULL;
COMMENT ON TABLE sandbox_browser_profiles IS
    'ADR-20261128180713 §2 browser profiles; apid inserts rows, sets writer_session_id and delete_requested_at; agentd records saves and deletes rows.';

CREATE TABLE IF NOT EXISTS sandbox_browser_profile_saves (
    id             uuid PRIMARY KEY,
    profile_id     uuid NOT NULL,
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sandbox_id     uuid NOT NULL,
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'old')),
    storage_key    text NOT NULL UNIQUE CHECK (char_length(storage_key) BETWEEN 1 AND 512),
    reserved_bytes bigint NOT NULL CHECK (reserved_bytes > 0),
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sandbox_browser_profile_saves_account_idx ON sandbox_browser_profile_saves (account_id);
CREATE INDEX IF NOT EXISTS sandbox_browser_profile_saves_sweep_idx ON sandbox_browser_profile_saves (state, created_at);
COMMENT ON TABLE sandbox_browser_profile_saves IS
    'ADR-20261128180713 §2 browser profile saves agentd reserved (pending) or replaced (old); agentd inserts and deletes rows.';

-- The profile a browser session holds and how. No foreign key: a session
-- outlives nothing it names, and the sweep never deletes a profile a live
-- session holds.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_profile_id uuid;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_profile_mode text;
-- Validated by 20261129213334600_sandbox_browser_profiles_validate.
-- Guarded so a replay over an already-applied schema succeeds.
DO $profiles$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass
                 AND conname = 'sandbox_sessions_browser_profile_mode_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_browser_profile_mode_check
      CHECK (browser_profile_mode IS NULL OR browser_profile_mode IN ('read_write', 'read_only')) NOT VALID;
  END IF;
END
$profiles$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_browser_profile_mode_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_profile_mode;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_profile_id;
DROP TABLE IF EXISTS sandbox_browser_profile_saves;
DROP TABLE IF EXISTS sandbox_browser_profiles;
-- +goose StatementEnd

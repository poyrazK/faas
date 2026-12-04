-- filename: 20261203195815100_sandbox_browser_org_profiles_caps.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- ADR-20261203195815 §4: a session's own action cap, at most the plan's
-- SandboxBrowserActionsMax. NULL is the plan's, as on rows older binaries
-- wrote.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS max_actions integer;
-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_max_actions_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_max_actions_check
   CHECK (max_actions IS NULL OR max_actions > 0) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_max_actions_check;

-- ADR-20261203195815 §1: a browser profile belongs to a personal account or
-- to an organization's resource namespace, as secret groups do. Every
-- account and organization owns a namespace, so the new keys validate.
-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_browser_profiles'::regclass AND conname='sandbox_browser_profiles_namespace_fk') THEN
  ALTER TABLE sandbox_browser_profiles ADD CONSTRAINT sandbox_browser_profiles_namespace_fk
   FOREIGN KEY (account_id) REFERENCES resource_namespaces(id) ON DELETE CASCADE NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_browser_profile_saves'::regclass AND conname='sandbox_browser_profile_saves_namespace_fk') THEN
  ALTER TABLE sandbox_browser_profile_saves ADD CONSTRAINT sandbox_browser_profile_saves_namespace_fk
   FOREIGN KEY (account_id) REFERENCES resource_namespaces(id) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_browser_profiles VALIDATE CONSTRAINT sandbox_browser_profiles_namespace_fk;
ALTER TABLE sandbox_browser_profile_saves VALIDATE CONSTRAINT sandbox_browser_profile_saves_namespace_fk;
ALTER TABLE sandbox_browser_profiles DROP CONSTRAINT IF EXISTS sandbox_browser_profiles_account_id_fkey;
ALTER TABLE sandbox_browser_profile_saves DROP CONSTRAINT IF EXISTS sandbox_browser_profile_saves_account_id_fkey;

-- A namespace outlives its account or organization. Deleting either asks
-- for its profiles to be deleted, so agentd's sweep removes their archives
-- and rows once no session holds them (the old cascade left the archives).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION request_sandbox_browser_profiles_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE sandbox_browser_profiles SET delete_requested_at=now(), updated_at=now()
  WHERE account_id=OLD.id AND delete_requested_at IS NULL;
 RETURN OLD;
END $$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER accounts_request_sandbox_browser_profiles_delete AFTER DELETE ON accounts
 FOR EACH ROW EXECUTE FUNCTION request_sandbox_browser_profiles_delete();
CREATE OR REPLACE TRIGGER orgs_request_sandbox_browser_profiles_delete AFTER DELETE ON orgs
 FOR EACH ROW EXECUTE FUNCTION request_sandbox_browser_profiles_delete();

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS orgs_request_sandbox_browser_profiles_delete ON orgs;
DROP TRIGGER IF EXISTS accounts_request_sandbox_browser_profiles_delete ON accounts;
DROP FUNCTION IF EXISTS request_sandbox_browser_profiles_delete();
ALTER TABLE sandbox_browser_profile_saves DROP CONSTRAINT IF EXISTS sandbox_browser_profile_saves_namespace_fk;
ALTER TABLE sandbox_browser_profiles DROP CONSTRAINT IF EXISTS sandbox_browser_profiles_namespace_fk;
DELETE FROM sandbox_browser_profile_saves sv WHERE NOT EXISTS (SELECT 1 FROM accounts a WHERE a.id = sv.account_id);
UPDATE sandbox_sessions SET browser_profile_id = NULL, browser_profile_mode = NULL
 WHERE browser_profile_id IN (SELECT p.id FROM sandbox_browser_profiles p WHERE NOT EXISTS (SELECT 1 FROM accounts a WHERE a.id = p.account_id));
DELETE FROM sandbox_browser_profiles p WHERE NOT EXISTS (SELECT 1 FROM accounts a WHERE a.id = p.account_id);
ALTER TABLE sandbox_browser_profiles ADD CONSTRAINT sandbox_browser_profiles_account_id_fkey
  FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE NOT VALID;
ALTER TABLE sandbox_browser_profiles VALIDATE CONSTRAINT sandbox_browser_profiles_account_id_fkey;
ALTER TABLE sandbox_browser_profile_saves ADD CONSTRAINT sandbox_browser_profile_saves_account_id_fkey
  FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE NOT VALID;
ALTER TABLE sandbox_browser_profile_saves VALIDATE CONSTRAINT sandbox_browser_profile_saves_account_id_fkey;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_max_actions_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS max_actions;

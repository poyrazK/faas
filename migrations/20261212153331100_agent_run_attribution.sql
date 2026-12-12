-- migration-compat: expand
-- ADR-20261211105719 amendment 2: activity names the keyless CI run that made
-- each request. agent_run holds the run's identity from the verified GitHub
-- OIDC claims, once per run token; agent_activity.run_token_id points a row at
-- the token its request came through. Reads join the two.
--
-- Both columns are new, nullable and without a default, so adding them only
-- takes the lock briefly. The CHECK is added NOT VALID (every existing row is
-- NULL), guarded so a replay finds it in place, and validated by the next
-- migration. The previous release writes neither column and never reads them.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens ADD COLUMN IF NOT EXISTS agent_run jsonb;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'oidc_exchanged_tokens_agent_run_check'
          AND conrelid = 'oidc_exchanged_tokens'::regclass
    ) THEN
        ALTER TABLE oidc_exchanged_tokens ADD CONSTRAINT oidc_exchanged_tokens_agent_run_check
            CHECK (agent_run IS NULL OR (jsonb_typeof(agent_run) = 'object' AND octet_length(agent_run::text) <= 4096)) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
COMMENT ON COLUMN oidc_exchanged_tokens.agent_run IS
    'ADR-20261211105719 amendment 2: the GitHub Actions run a keyless CI run token was exchanged for (repository, workflow_ref, ref, sha, run_id, run_attempt). NULL for every other token.';
ALTER TABLE agent_activity ADD COLUMN IF NOT EXISTS run_token_id uuid;
COMMENT ON COLUMN agent_activity.run_token_id IS
    'ADR-20261211105719 amendment 2: the keyless CI run token (oidc_exchanged_tokens.id) the request came through. NULL for a request made with the key itself.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_activity DROP COLUMN IF EXISTS run_token_id;
ALTER TABLE oidc_exchanged_tokens DROP CONSTRAINT IF EXISTS oidc_exchanged_tokens_agent_run_check;
ALTER TABLE oidc_exchanged_tokens DROP COLUMN IF EXISTS agent_run;

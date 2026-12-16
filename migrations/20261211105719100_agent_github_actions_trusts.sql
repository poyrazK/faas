-- migration-compat: expand
-- ADR-20261211105719: keyless CI agents. A GitHub Actions trust lets one
-- repository's workflow on one branch exchange its OIDC token for an hour's
-- token that acts as the agent key the trust belongs to. The exchanged token
-- row names that key (agent_key_id); deleting the key deletes its trust and
-- every token exchanged for it.
--
-- New table, and a new nullable column whose foreign key is NOT VALID, so
-- adding it locks oidc_exchanged_tokens and api_keys briefly without a scan.
-- 20261211105719200 validates it and indexes the column concurrently. The
-- previous release never reads either.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_github_actions_trusts (
 key_id uuid PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 repository text NOT NULL CHECK (repository ~ '^[A-Za-z0-9-]{1,39}/[A-Za-z0-9_.-]{1,100}$'),
 repository_id bigint NOT NULL CHECK (repository_id > 0),
 repository_owner_id bigint NOT NULL CHECK (repository_owner_id > 0),
 workflow_path text NOT NULL CHECK (workflow_path ~ '^\.github/workflows/[A-Za-z0-9_.-]{1,100}\.ya?ml$'),
 ref text NOT NULL CHECK (ref ~ '^refs/heads/[^[:space:][:cntrl:]]{1,255}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_github_actions_trusts_account ON agent_github_actions_trusts (account_id);
COMMENT ON TABLE agent_github_actions_trusts IS
    'ADR-20261211105719: the GitHub Actions workflow (repository IDs, workflow file, branch) whose OIDC token may be exchanged for a run token acting as key_id.';

ALTER TABLE oidc_exchanged_tokens ADD COLUMN IF NOT EXISTS agent_key_id uuid;
-- +goose StatementBegin
DO $agent_key$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'oidc_exchanged_tokens'::regclass AND conname = 'oidc_exchanged_tokens_agent_key_id_fkey') THEN
    ALTER TABLE oidc_exchanged_tokens ADD CONSTRAINT oidc_exchanged_tokens_agent_key_id_fkey
      FOREIGN KEY (agent_key_id) REFERENCES api_keys(id) ON DELETE CASCADE NOT VALID;
  END IF;
END
$agent_key$;
-- +goose StatementEnd
COMMENT ON COLUMN oidc_exchanged_tokens.agent_key_id IS
    'ADR-20261211105719: the agent key a keyless CI run token acts as; NULL for deploy, preview and log bearers.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens DROP COLUMN IF EXISTS agent_key_id;
DROP TABLE IF EXISTS agent_github_actions_trusts;

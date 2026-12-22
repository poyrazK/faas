-- migration-compat: expand
-- ADR-20261211105719 amendment 1: a keyless CI run may ask for fewer scopes
-- than its agent connection has. agent_scopes holds what the run asked for;
-- a request made with the token gets the agent key's scopes that are also in
-- it. NULL is a run token that asked for none, and every row that is not a run
-- token's: it acts with all of the key's scopes.
--
-- A new nullable column with no default: adding it only takes the lock
-- briefly. The previous release writes NULL (all of the key's scopes) and
-- never reads it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens ADD COLUMN IF NOT EXISTS agent_scopes text[];
COMMENT ON COLUMN oidc_exchanged_tokens.agent_scopes IS
    'ADR-20261211105719 amendment 1: the scopes a keyless CI run token was narrowed to; requests get the agent key''s scopes also listed here. NULL: all of the key''s scopes.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens DROP COLUMN IF EXISTS agent_scopes;

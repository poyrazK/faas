-- migration-compat: expand
-- ADR-20261211105719 amendment 2: validate the agent_run CHECK the previous
-- migration added NOT VALID. Validation takes only a SHARE UPDATE EXCLUSIVE
-- lock, so reads and writes go on while it scans.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE oidc_exchanged_tokens VALIDATE CONSTRAINT oidc_exchanged_tokens_agent_run_check;

-- +goose Down
SELECT 1;

-- filename: 20261225200000100_agent_context_proposal_pull_requests.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 12: the pull request opened with a
-- proposal's changes; number 0 is none. apid writes it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_proposals
    ADD COLUMN IF NOT EXISTS pull_request_number bigint NOT NULL DEFAULT 0 CHECK (pull_request_number >= 0),
    ADD COLUMN IF NOT EXISTS pull_request_url text NOT NULL DEFAULT '' CHECK (octet_length(pull_request_url) <= 512);

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_proposals
    DROP COLUMN IF EXISTS pull_request_url,
    DROP COLUMN IF EXISTS pull_request_number;

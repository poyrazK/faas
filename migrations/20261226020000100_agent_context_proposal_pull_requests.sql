-- filename: 20261226020000100_agent_context_proposal_pull_requests.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 12: the pull request opened with a
-- proposal's changes; number 0 is none. apid writes it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_proposals
    ADD COLUMN IF NOT EXISTS pull_request_number bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS pull_request_url text NOT NULL DEFAULT '';
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_context_proposals'::regclass AND conname = 'agent_context_proposals_pull_request_number_check') THEN
    ALTER TABLE agent_context_proposals ADD CONSTRAINT agent_context_proposals_pull_request_number_check CHECK (pull_request_number >= 0) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_context_proposals'::regclass AND conname = 'agent_context_proposals_pull_request_url_check') THEN
    ALTER TABLE agent_context_proposals ADD CONSTRAINT agent_context_proposals_pull_request_url_check CHECK (octet_length(pull_request_url) <= 512) NOT VALID;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_proposals
    DROP COLUMN IF EXISTS pull_request_url,
    DROP COLUMN IF EXISTS pull_request_number;

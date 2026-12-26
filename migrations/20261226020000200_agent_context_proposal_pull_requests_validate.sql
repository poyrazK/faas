-- filename: 20261226020000200_agent_context_proposal_pull_requests_validate.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 12: validates the CHECKs that
-- 20261226020000100 added, without blocking writes.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_proposals VALIDATE CONSTRAINT agent_context_proposals_pull_request_number_check;
ALTER TABLE agent_context_proposals VALIDATE CONSTRAINT agent_context_proposals_pull_request_url_check;

-- +goose Down
SELECT 1;

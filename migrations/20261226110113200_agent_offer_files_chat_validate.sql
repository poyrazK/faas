-- filename: 20261226110113200_agent_offer_files_chat_validate.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 9: validates the checks of 20261226110113100.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_offer_revisions VALIDATE CONSTRAINT agent_offer_revisions_files_check;
ALTER TABLE agent_offers VALIDATE CONSTRAINT agent_offers_managed_version_check;
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_offer_check;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;

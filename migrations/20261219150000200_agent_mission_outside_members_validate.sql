-- filename: 20261219150000200_agent_mission_outside_members_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3b: validates agent_handoffs_share_topics_check
-- under a lock that does not block writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_share_topics_check;

-- +goose Down
SELECT 1;

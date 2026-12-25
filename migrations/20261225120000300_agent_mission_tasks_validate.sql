-- filename: 20261225120000300_agent_mission_tasks_validate.sql
-- migration-compat: expand
-- ADR-20261225073835 slice 1: validates agent_missions_root_check and adds
-- the organization's mission list index without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_missions VALIDATE CONSTRAINT agent_missions_root_check;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_missions_org_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_missions_org_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_missions_org_idx ON agent_missions (org_id, created_at DESC, id DESC) WHERE org_id IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_missions_org_idx;

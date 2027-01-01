-- filename: 20270101132251100_agent_checkout_branch.sql
-- migration-compat: expand
-- ADR-20261231160000 §1: a run may name a branch. agentd stores the branch's
-- head as checkout_commit when the run starts. The next two migrations put
-- agent_runs_checkout_revision_chk in the place of the older check, which
-- wants a commit from the beginning.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS checkout_branch text;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_checkout_revision_chk') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_checkout_revision_chk CHECK (
            (checkout_repository IS NULL) = (checkout_installation_id IS NULL)
            AND (checkout_repository IS NULL) = (checkout_commit IS NULL AND checkout_branch IS NULL)) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_checkout_revision_chk;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS checkout_branch;

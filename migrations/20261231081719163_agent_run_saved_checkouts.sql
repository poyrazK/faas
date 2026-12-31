-- filename: 20261231081719163_agent_run_saved_checkouts.sql
-- migration-compat: expand
-- ADR-20261224211500 amendment 3: a run that started from a commit saves only
-- what changed since. checkout_* name the commit's archive those changes start
-- from. A checkpoint names it at step 0. A workspace's image begins with it, and
-- its first checkout_bytes bytes are that archive. NULL: everything was saved.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_checkpoints
    ADD COLUMN IF NOT EXISTS checkout_sha256 text,
    ADD COLUMN IF NOT EXISTS checkout_bytes bigint;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_checkpoints'::regclass AND conname = 'agent_run_checkpoints_checkout_check') THEN
        ALTER TABLE agent_run_checkpoints ADD CONSTRAINT agent_run_checkpoints_checkout_check CHECK (
            (checkout_sha256 IS NULL AND checkout_bytes IS NULL) OR (checkout_sha256 IS NOT NULL AND checkout_bytes IS NOT NULL
                AND checkout_sha256 ~ '^[0-9a-f]{64}$' AND checkout_bytes > 0 AND step = 0)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_run_workspaces
    ADD COLUMN IF NOT EXISTS checkout_sha256 text,
    ADD COLUMN IF NOT EXISTS checkout_bytes bigint;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_workspaces'::regclass AND conname = 'agent_run_workspaces_checkout_check') THEN
        ALTER TABLE agent_run_workspaces ADD CONSTRAINT agent_run_workspaces_checkout_check CHECK (
            (checkout_sha256 IS NULL AND checkout_bytes IS NULL) OR (checkout_sha256 IS NOT NULL AND checkout_bytes IS NOT NULL
                AND checkout_sha256 ~ '^[0-9a-f]{64}$' AND checkout_bytes > 0 AND size_bytes IS NOT NULL AND checkout_bytes < size_bytes)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_workspaces DROP COLUMN IF EXISTS checkout_bytes, DROP COLUMN IF EXISTS checkout_sha256;
ALTER TABLE agent_run_checkpoints DROP COLUMN IF EXISTS checkout_bytes, DROP COLUMN IF EXISTS checkout_sha256;

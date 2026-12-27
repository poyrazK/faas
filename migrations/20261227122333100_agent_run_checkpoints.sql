-- filename: 20261227122333100_agent_run_checkpoints.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock their tables briefly; they are added without
-- rewriting them.
SET LOCAL lock_timeout = '5s';

-- ADR-20261224211500: a version opts its runs into keeping their workspace
-- before each model call as well, so a run can go back to one. Off by
-- default.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS checkpoints boolean NOT NULL DEFAULT false;
ALTER TABLE agent_run_continuations ADD COLUMN IF NOT EXISTS from_step integer;
ALTER TABLE agent_run_workspaces ADD COLUMN IF NOT EXISTS checkpoints_stopped text;
-- Checked for new rows from here; the next migration validates the old ones.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_continuations'::regclass AND conname = 'agent_run_continuations_from_step_check') THEN
        ALTER TABLE agent_run_continuations ADD CONSTRAINT agent_run_continuations_from_step_check
            CHECK (from_step >= 0) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_workspaces'::regclass AND conname = 'agent_run_workspaces_checkpoints_stopped_check') THEN
        ALTER TABLE agent_run_workspaces ADD CONSTRAINT agent_run_workspaces_checkpoints_stopped_check
            CHECK (char_length(checkpoints_stopped) BETWEEN 1 AND 64) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
COMMENT ON COLUMN agent_run_continuations.from_step IS
    'ADR-20261224211500: the checkpoint the run starts from; NULL starts from the end of from_run_id.';
COMMENT ON COLUMN agent_run_workspaces.checkpoints_stopped IS
    'ADR-20261224211500: why the run kept no further checkpoints before it ended.';

-- No foreign keys, like agent_run_workspaces: a row names objects in the
-- artifact store and must outlive its run and account until agentd has
-- deleted them. Every row expires within api.AgentRunWorkspaceRetentionDays.
CREATE TABLE IF NOT EXISTS agent_run_checkpoints (
    run_id       uuid NOT NULL,
    attempt      integer NOT NULL CHECK (attempt > 0),
    step         integer NOT NULL CHECK (step >= 0),
    account_id   uuid NOT NULL,
    status       text NOT NULL CHECK (status IN ('saving', 'kept')),
    storage_key  text NOT NULL CHECK (char_length(storage_key) BETWEEN 1 AND 512),
    sha256       text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes   bigint NOT NULL CHECK (size_bytes > 0),
    has_session  boolean NOT NULL DEFAULT false,
    image_key    text CHECK (char_length(image_key) BETWEEN 1 AND 512),
    image_sha256 text CHECK (image_sha256 ~ '^[0-9a-f]{64}$'),
    image_bytes  bigint CHECK (image_bytes > 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    PRIMARY KEY (run_id, attempt, step),
    CONSTRAINT agent_run_checkpoints_image_check CHECK (
        (image_sha256 IS NULL) = (image_bytes IS NULL) AND (image_sha256 IS NULL OR image_key IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_run_checkpoints_expires_idx ON agent_run_checkpoints (expires_at);
CREATE INDEX IF NOT EXISTS agent_run_checkpoints_account_idx ON agent_run_checkpoints (account_id, created_at) WHERE step = 0;
COMMENT ON TABLE agent_run_checkpoints IS
    'ADR-20261224211500: a run''s workspace before each of its model calls, for each of its attempts. Step 0 is all of it before the harness started; each later step is what changed since the one before. image_* is the input image that takes a run back to this step, made when first asked for.';

-- +goose Down
DROP TABLE IF EXISTS agent_run_checkpoints;
ALTER TABLE agent_run_workspaces DROP COLUMN IF EXISTS checkpoints_stopped;
ALTER TABLE agent_run_continuations DROP COLUMN IF EXISTS from_step;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS checkpoints;

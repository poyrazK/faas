-- filename: 20270101222301100_agent_setups.sql
-- migration-compat: expand
-- ADR-20261231150500 step 2: what an agent's setup command made, saved as an
-- image that the runs of a commit with the same lockfiles mount.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS setup jsonb;
COMMENT ON COLUMN agent_versions.setup IS
    'ADR-20261231150500: the command and lockfiles of the setup the version''s runs need; null: none.';

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_setups (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id       uuid NOT NULL,
    key              text NOT NULL,
    scope            text NOT NULL,
    state            text NOT NULL DEFAULT 'building',
    spec             jsonb NOT NULL,
    storage_key      text,
    bytes            bigint,
    changed_files    jsonb NOT NULL DEFAULT '[]'::jsonb,
    error_code       text,
    exit_code        integer,
    log_tail         text NOT NULL DEFAULT '',
    attempts         integer NOT NULL DEFAULT 0,
    lease_owner      text,
    lease_expires_at timestamptz,
    requested_at     timestamptz NOT NULL DEFAULT now(),
    finished_at      timestamptz,
    last_used_at     timestamptz NOT NULL DEFAULT now(),
    retired          boolean NOT NULL DEFAULT false,
    CONSTRAINT agent_setups_key_check CHECK (key ~ '^[0-9a-f]{64}$'),
    CONSTRAINT agent_setups_scope_check CHECK (octet_length(scope) BETWEEN 1 AND 256),
    CONSTRAINT agent_setups_state_check CHECK (state IN ('building', 'ready', 'failed', 'deleted')),
    CONSTRAINT agent_setups_retired_check CHECK (retired OR state <> 'deleted'),
    CONSTRAINT agent_setups_ready_check CHECK (state <> 'ready' OR (storage_key IS NOT NULL AND bytes > 0)),
    CONSTRAINT agent_setups_failed_check CHECK (state <> 'failed' OR error_code IS NOT NULL),
    CONSTRAINT agent_setups_finished_check CHECK ((state = 'building') = (finished_at IS NULL)),
    CONSTRAINT agent_setups_log_check CHECK (octet_length(log_tail) <= 4096)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_setups_current_idx ON agent_setups (account_id, key) WHERE NOT retired;
CREATE INDEX IF NOT EXISTS agent_setups_building_idx ON agent_setups (requested_at) WHERE state = 'building';
COMMENT ON TABLE agent_setups IS
    'ADR-20261231150500 §4-§6: saved setups of hosted agents. agentd asks for one, builderd builds it, and scope says whose runs may use it. A key has one row that is not retired; a build that failed keeps its own for the runs it ended. account_id has no foreign key: the sweep of a deleted account''s rows deletes their images.';

CREATE TABLE IF NOT EXISTS agent_run_setups (
    run_id      uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    setup_id    uuid REFERENCES agent_setups (id) ON DELETE SET NULL,
    waited      boolean NOT NULL DEFAULT false,
    told_end    boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_setups_setup_idx ON agent_run_setups (setup_id);
COMMENT ON TABLE agent_run_setups IS
    'ADR-20261231150500 §5: the setup a run waits for or has. setup_id is null once the setup was deleted.';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_setups, agent_run_setups TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_run_setups;
DROP TABLE IF EXISTS agent_setups;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS setup;

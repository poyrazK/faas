-- filename: 20261228200232100_agent_mission_files.sql
-- migration-compat: expand
-- ADR-20261225073835 slice 4: files on a mission's tasks. The bytes are in the
-- agent artifact store; a row names them. mission_id becomes NULL when the
-- mission is deleted, and the row stays until the sweep removed its bytes.
-- A task's output_files are the names it needs before it can be completed.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_mission_files (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    -- The mission's account, which the storage key names. No foreign key: a
    -- row must outlive the account until its bytes are gone.
    account_id uuid NOT NULL,
    mission_id uuid REFERENCES agent_missions(id) ON DELETE SET NULL,
    number integer NOT NULL CHECK (number BETWEEN 1 AND 4096),
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 128),
    bytes bigint NOT NULL CHECK (bytes BETWEEN 1 AND 8388608),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    author_id uuid NOT NULL,
    author text NOT NULL,
    author_kind text NOT NULL CHECK (author_kind IN ('person', 'profile', 'key', 'app', 'agent')),
    created_at timestamptz NOT NULL,
    -- When the bytes were stored; the file is on the task from then on.
    ready_at timestamptz,
    removed_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_files_name_key ON agent_mission_files (mission_id, number, name) WHERE ready_at IS NOT NULL AND removed_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_mission_files_mission_idx ON agent_mission_files (mission_id);
CREATE INDEX IF NOT EXISTS agent_mission_files_account_idx ON agent_mission_files (account_id) WHERE removed_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_mission_files_sweep_idx ON agent_mission_files (created_at) WHERE mission_id IS NULL OR removed_at IS NOT NULL OR ready_at IS NULL;

ALTER TABLE agent_mission_tasks
    ADD COLUMN IF NOT EXISTS output_files text[] NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_mission_tasks DROP COLUMN IF EXISTS output_files;
DROP TABLE IF EXISTS agent_mission_files;
-- +goose StatementEnd

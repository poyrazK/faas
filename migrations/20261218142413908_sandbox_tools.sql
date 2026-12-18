-- migration-compat: expand
-- ADR-20261218142233: a sandbox session published as a versioned tool. A
-- version's publish pipeline (apid worker, leased steps) checkpoints the
-- source session, boots its disk only into a clean session, checkpoints that
-- as the version's ready checkpoint and runs the examples from it.
-- Checkpoints a version owns carry tool_version_id: the account's own
-- checkpoint list, count and starts skip them. A disk-only session from a
-- checkpoint cold boots the capture's drive1 without its memory.
--
-- The previous release never reads the new tables and never writes the new
-- columns; it lists and counts every checkpoint, which only overcounts the
-- account's checkpoints while a pipeline runs during a rolling release.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_tools (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_-]{0,62}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tools_name ON sandbox_tools (account_id, name) WHERE deleted_at IS NULL;
CREATE TABLE IF NOT EXISTS sandbox_tool_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 tool_id uuid NOT NULL REFERENCES sandbox_tools(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 n integer NOT NULL CHECK (n > 0),
 -- publishing: the pipeline runs (step says where); ready: calls may use
 -- it; failed: it never became ready (error_code says why).
 state text NOT NULL DEFAULT 'publishing' CHECK (state IN ('publishing','ready','failed')),
 step text NOT NULL DEFAULT 'source_checkpoint'
   CHECK (step IN ('source_checkpoint','clean_boot','ready_checkpoint','examples','cleanup','done')),
 source_session_id uuid NOT NULL,
 command text[] NOT NULL CHECK (cardinality(command) BETWEEN 1 AND 64),
 description text NOT NULL CHECK (char_length(description) BETWEEN 1 AND 4096),
 input_schema jsonb NOT NULL,
 output_schema jsonb,
 examples jsonb NOT NULL,
 timeout_sec integer NOT NULL CHECK (timeout_sec > 0),
 -- The pipeline's durable progress: the sessions and checkpoints it made,
 -- the example it is on, each example's outcome.
 progress jsonb NOT NULL DEFAULT '{}',
 error_code text CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 64),
 error_message text CHECK (error_message IS NULL OR char_length(error_message) <= 4096),
 lease_token text,
 lease_until timestamptz,
 next_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 ready_at timestamptz,
 deleted_at timestamptz,
 CHECK (state <> 'failed' OR error_code IS NOT NULL),
 CHECK (state <> 'ready' OR ready_at IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tool_versions_n ON sandbox_tool_versions (tool_id, n);
CREATE INDEX IF NOT EXISTS sandbox_tool_versions_work ON sandbox_tool_versions (next_at)
 WHERE step <> 'done';
ALTER TABLE sandbox_checkpoints ADD COLUMN IF NOT EXISTS tool_version_id uuid;
-- migration-lint: allow index-build sandbox_checkpoints: checkpoints are dark (FAAS_SANDBOX_CHECKPOINTS off), so the table holds no rows on production
CREATE INDEX IF NOT EXISTS sandbox_checkpoints_tool_version ON sandbox_checkpoints (tool_version_id)
 WHERE tool_version_id IS NOT NULL;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS checkpoint_disk_only boolean NOT NULL DEFAULT false;
COMMENT ON TABLE sandbox_tools IS
    'ADR-20261218142233 §1: an account-owned tool name whose versions are frozen sandbox sessions.';
COMMENT ON TABLE sandbox_tool_versions IS
    'ADR-20261218142233 §1, §4: one immutable tool version and its publish pipeline.';
COMMENT ON COLUMN sandbox_checkpoints.tool_version_id IS
    'ADR-20261218142233 §4: the tool version that owns this checkpoint; NULL for the account''s own.';
COMMENT ON COLUMN sandbox_sessions.checkpoint_disk_only IS
    'ADR-20261218142233 §5: this session from a checkpoint boots its captured disk without its memory.';

-- +goose Down
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS checkpoint_disk_only;
DROP INDEX IF EXISTS sandbox_checkpoints_tool_version;
ALTER TABLE sandbox_checkpoints DROP COLUMN IF EXISTS tool_version_id;
DROP TABLE IF EXISTS sandbox_tool_versions;
DROP TABLE IF EXISTS sandbox_tools;

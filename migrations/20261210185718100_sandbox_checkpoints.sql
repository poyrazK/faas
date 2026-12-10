-- migration-compat: expand
-- ADR-20261209094558 §1: reusable sandbox checkpoints. A checkpoint keeps a
-- live capture of a running session (sandbox_session_captures purpose
-- 'checkpoint') and the workspace volume backup taken with it; every session
-- started from it restores that capture as a fork restores its source's. apid
-- sets sandbox_sessions.checkpoint_requested_at; agentd asks vmmd for the
-- capture, records it on the checkpoint and clears it. A checkpoint lives
-- until it is deleted (deleted_at), which frees its name.
--
-- The previous release never reads the new table, never writes the new
-- columns and never writes purpose 'checkpoint', so the wider purpose CHECK
-- accepts everything it writes.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_checkpoints (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
 source_session_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
 capture_id uuid,
 -- saving: the capture is asked for or uploading; ready: sessions start
 -- from it; failed: it was never taken (outcome_code says why).
 state text NOT NULL DEFAULT 'saving' CHECK (state IN ('saving','ready','failed')),
 outcome_code text CHECK (outcome_code IS NULL OR char_length(outcome_code) BETWEEN 1 AND 64),
 outcome_message text CHECK (outcome_message IS NULL OR char_length(outcome_message) <= 1024),
 labels jsonb NOT NULL DEFAULT '{}',
 -- The source's shape, as the checkpoint was taken (the view and the
 -- create checks read it; a session copies the source row itself).
 kind text NOT NULL CHECK (kind IN ('ephemeral','persistent')),
 preset text NOT NULL CHECK (char_length(preset) BETWEEN 1 AND 64),
 ram_mb integer NOT NULL CHECK (ram_mb > 0),
 vcpu smallint,
 network_mode text NOT NULL CHECK (network_mode IN ('none','registries','web')),
 volume_gb integer,
 browser boolean NOT NULL DEFAULT false,
 docker boolean NOT NULL DEFAULT false,
 image_ref text,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 ready_at timestamptz,
 deleted_at timestamptz,
 CHECK (state <> 'failed' OR outcome_code IS NOT NULL),
 CHECK (state <> 'ready' OR (capture_id IS NOT NULL AND ready_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_checkpoints_name ON sandbox_checkpoints (account_id, name) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS sandbox_checkpoints_source ON sandbox_checkpoints (source_session_id) WHERE state = 'saving';
CREATE INDEX IF NOT EXISTS sandbox_checkpoints_capture ON sandbox_checkpoints (capture_id) WHERE capture_id IS NOT NULL;
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS checkpoint_requested_at timestamptz,
    ADD COLUMN IF NOT EXISTS checkpoint_id uuid;
-- An ended session whose backup a live checkpoint holds keeps its row and
-- that backup; the sweep deletes its node copy once and records it here.
ALTER TABLE sandbox_volumes ADD COLUMN IF NOT EXISTS node_copy_deleted_at timestamptz;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_purpose_v2_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_purpose_v2_check
            CHECK (purpose IN ('pause', 'fork', 'checkpoint')) NOT VALID;
    END IF;
    -- A session from a checkpoint may be ephemeral with its source's volume,
    -- as a fork may (§1.4).
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_volume_gb_v3_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_volume_gb_v3_check
            CHECK (volume_gb IS NULL OR ((kind = 'persistent' OR forked_from IS NOT NULL OR checkpoint_id IS NOT NULL)
                AND volume_gb BETWEEN 1 AND 1024)) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
COMMENT ON TABLE sandbox_checkpoints IS
    'ADR-20261209094558 §1: a running session captured (memory and disk) for many sessions to start from, until deleted.';
COMMENT ON COLUMN sandbox_sessions.checkpoint_requested_at IS
    'ADR-20261209094558 §1.3: apid asked agentd for a checkpoint capture of this running session.';
COMMENT ON COLUMN sandbox_sessions.checkpoint_id IS
    'ADR-20261209094558 §1.4: the checkpoint this session started from.';

-- +goose Down
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_purpose_v2_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_volume_gb_v3_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS checkpoint_id, DROP COLUMN IF EXISTS checkpoint_requested_at;
ALTER TABLE sandbox_volumes DROP COLUMN IF EXISTS node_copy_deleted_at;
DROP TABLE IF EXISTS sandbox_checkpoints;

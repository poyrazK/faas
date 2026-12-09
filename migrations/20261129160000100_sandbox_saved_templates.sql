-- filename: 20261129160000100_sandbox_saved_templates.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261129160000: a template saved from a running session. Such a
-- template has no build app: it keeps the source session's machine shape and
-- a live capture of it (sandbox_session_captures purpose 'template'), which
-- every session started from the template restores, as a fork restores its
-- source's. apid sets sandbox_sessions.template_save_requested_at; agentd
-- asks vmmd for the capture, records it on the template and clears it.
--
-- The previous release never writes the new columns, never inserts a
-- template without an app and never writes purpose 'template', so every new
-- CHECK accepts what it writes. Built templates keep state 'ready' through a
-- constant default, which does not rewrite the table.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_templates
    ALTER COLUMN app_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS source_session_id uuid,
    ADD COLUMN IF NOT EXISTS capture_id uuid,
    ADD COLUMN IF NOT EXISTS state text NOT NULL DEFAULT 'ready',
    ADD COLUMN IF NOT EXISTS outcome_code text,
    ADD COLUMN IF NOT EXISTS outcome_message text,
    ADD COLUMN IF NOT EXISTS preset text,
    ADD COLUMN IF NOT EXISTS ram_mb integer,
    ADD COLUMN IF NOT EXISTS vcpu integer,
    ADD COLUMN IF NOT EXISTS network_mode text,
    ADD COLUMN IF NOT EXISTS idle_timeout_sec integer,
    ADD COLUMN IF NOT EXISTS image_ref text,
    ADD COLUMN IF NOT EXISTS image_job_id uuid,
    ADD COLUMN IF NOT EXISTS base_template_id uuid,
    ADD COLUMN IF NOT EXISTS browser boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS egress_allow text[],
    ADD COLUMN IF NOT EXISTS egress_deny text[];
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS template_save_requested_at timestamptz,
    ADD COLUMN IF NOT EXISTS saved_template_id uuid;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_templates_source_check' AND conrelid = 'sandbox_templates'::regclass) THEN
        -- A built template has an app; a saved one has a source session and
        -- its shape instead.
        ALTER TABLE sandbox_templates ADD CONSTRAINT sandbox_templates_source_check CHECK (
            (app_id IS NOT NULL AND source_session_id IS NULL AND capture_id IS NULL)
            OR (app_id IS NULL AND source_session_id IS NOT NULL AND preset IS NOT NULL AND ram_mb IS NOT NULL
                AND network_mode IS NOT NULL AND idle_timeout_sec IS NOT NULL)
        ) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_templates_state_check' AND conrelid = 'sandbox_templates'::regclass) THEN
        -- saving: the capture is asked for or uploading; ready: sessions
        -- start from it; failed: it was never taken (outcome_code says why).
        ALTER TABLE sandbox_templates ADD CONSTRAINT sandbox_templates_state_check CHECK (
            state IN ('saving', 'ready', 'failed')
            AND (state <> 'failed' OR outcome_code IS NOT NULL)
            AND (state <> 'ready' OR app_id IS NOT NULL OR capture_id IS NOT NULL)
            AND (outcome_code IS NULL OR char_length(outcome_code) BETWEEN 1 AND 64)
            AND (outcome_message IS NULL OR char_length(outcome_message) <= 1024)
        ) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_purpose_v2_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_purpose_v2_check
            CHECK (purpose IN ('pause', 'fork', 'template')) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_templates.source_session_id IS
    'ADR-20261129160000: the session a saved template was captured from; NULL for a built template.';
COMMENT ON COLUMN sandbox_templates.capture_id IS
    'ADR-20261129160000: the live capture (purpose template) sessions started from a saved template restore.';
COMMENT ON COLUMN sandbox_sessions.template_save_requested_at IS
    'ADR-20261129160000: apid asked agentd for a template capture of this running session.';

-- +goose Down
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS saved_template_id, DROP COLUMN IF EXISTS template_save_requested_at;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_purpose_v2_check;
ALTER TABLE sandbox_templates DROP CONSTRAINT IF EXISTS sandbox_templates_state_check;
ALTER TABLE sandbox_templates DROP CONSTRAINT IF EXISTS sandbox_templates_source_check;
DELETE FROM sandbox_templates WHERE app_id IS NULL;
ALTER TABLE sandbox_templates
    DROP COLUMN IF EXISTS egress_deny, DROP COLUMN IF EXISTS egress_allow, DROP COLUMN IF EXISTS browser,
    DROP COLUMN IF EXISTS base_template_id, DROP COLUMN IF EXISTS image_job_id, DROP COLUMN IF EXISTS image_ref,
    DROP COLUMN IF EXISTS idle_timeout_sec, DROP COLUMN IF EXISTS network_mode, DROP COLUMN IF EXISTS vcpu,
    DROP COLUMN IF EXISTS ram_mb, DROP COLUMN IF EXISTS preset, DROP COLUMN IF EXISTS outcome_message,
    DROP COLUMN IF EXISTS outcome_code, DROP COLUMN IF EXISTS state, DROP COLUMN IF EXISTS capture_id,
    DROP COLUMN IF EXISTS source_session_id;
ALTER TABLE sandbox_templates ALTER COLUMN app_id SET NOT NULL;

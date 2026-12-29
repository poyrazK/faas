-- filename: 20261229094248100_sandbox_volume_uploads.sql
-- migration-compat: expand
-- ADR-20261228053000: rolling a named volume back, and files uploaded to one
-- without a session. The next migration validates the check.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- One file on its way into a volume. apid records it and stores its bytes;
-- agentd has a node write a volume's pending ones into one new version.
CREATE TABLE IF NOT EXISTS sandbox_volume_uploads (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 path text NOT NULL CHECK (path ~ '^/' AND octet_length(path) BETWEEN 2 AND 1024),
 mode integer NOT NULL CHECK (mode BETWEEN 0 AND 511),
 size_bytes bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
 sha256 text NOT NULL DEFAULT '',
 -- receiving: apid is storing the bytes. pending: a session may not write
 -- the volume until they are in a version. applied and failed are final.
 state text NOT NULL DEFAULT 'receiving' CHECK (state IN ('receiving', 'pending', 'applied', 'failed')),
 -- seq is the order they were received in: a later one of the same path wins.
 seq bigint GENERATED ALWAYS AS IDENTITY,
 attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 -- claimed_until: a node may be writing it. retry_at: it waits after a try.
 claimed_until timestamptz,
 retry_at timestamptz,
 version_id uuid,
 -- tried_version_ids are the versions it was claimed for: one a node stored
 -- and nobody recorded is deleted with the upload.
 tried_version_ids uuid[] NOT NULL DEFAULT '{}',
 error text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK (state <> 'pending' OR sha256 ~ '^[0-9a-f]{64}$'),
 CHECK ((state = 'applied') = (version_id IS NOT NULL)),
 CHECK ((state = 'failed') = (error <> ''))
);
CREATE INDEX IF NOT EXISTS sandbox_volume_uploads_pending ON sandbox_volume_uploads (volume_id, seq) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS sandbox_volume_uploads_sweep ON sandbox_volume_uploads (updated_at) WHERE state <> 'pending';
CREATE INDEX IF NOT EXISTS sandbox_volume_uploads_account ON sandbox_volume_uploads (account_id);
COMMENT ON TABLE sandbox_volume_uploads IS
    'ADR-20261228053000 §3: a file uploaded to a named sandbox volume, until agentd has it written into a version.';

-- A writer ended without storing its last writes: only its node's copy of the
-- volume has them, and the next writer there keeps them.
ALTER TABLE sandbox_named_volumes ADD COLUMN IF NOT EXISTS unsaved_writes boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_named_volume_versions'::regclass AND conname = 'sandbox_named_volume_versions_reason_v2_chk') THEN
        ALTER TABLE sandbox_named_volume_versions ADD CONSTRAINT sandbox_named_volume_versions_reason_v2_chk
            CHECK (reason IN ('periodic', 'pause', 'end', 'requested', 'copy', 'rollback', 'upload')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_named_volume_versions DROP CONSTRAINT IF EXISTS sandbox_named_volume_versions_reason_v2_chk;
ALTER TABLE sandbox_named_volumes DROP COLUMN IF EXISTS unsaved_writes;
DROP TABLE IF EXISTS sandbox_volume_uploads;

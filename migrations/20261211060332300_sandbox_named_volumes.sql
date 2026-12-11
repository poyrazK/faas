-- migration-compat: expand
-- ADR-20261209094558 §2: named sandbox volumes. A named volume is an
-- account's ext4 volume that exists apart from any session, backed up in the
-- same chunk store as a workspace volume. A version is one stored backup of
-- it. At most one session attaches it read-write (writer_session_id, the
-- writer lease apid takes in the create's transaction); any number attach a
-- version read-only.
--
-- New tables only: the previous release never reads them.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_named_volumes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
 size_gb integer NOT NULL CHECK (size_gb BETWEEN 1 AND 1024),
 -- node_id holds the newest copy: the last writer's node. NULL until the
 -- first writer prepares the volume.
 node_id text CHECK (node_id IS NULL OR node_id <> ''),
 -- writer_session_id is the writer lease: the session that attached the
 -- volume read-write, until its final backup is stored.
 writer_session_id uuid REFERENCES sandbox_sessions(id) ON DELETE SET NULL,
 -- version_requested_at: apid asked the writer for a version now
 -- (POST /v1/sandbox-volumes/{id}/versions); the requested version clears it.
 version_requested_at timestamptz,
 latest_version_id uuid,
 -- copy_from_version_id: created from another volume's version
 -- (POST /v1/sandbox-volumes {from_version}); agentd copies that version's
 -- manifest as this volume's first version and clears it. No session
 -- attaches the volume until then.
 copy_from_version_id uuid,
 labels jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_named_volumes_name ON sandbox_named_volumes (account_id, name) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_named_volumes_writer ON sandbox_named_volumes (writer_session_id) WHERE writer_session_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS sandbox_named_volume_versions (
 id uuid PRIMARY KEY,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 -- The writer session that took it.
 session_id uuid,
 node_id text NOT NULL CHECK (node_id <> ''),
 reason text NOT NULL CHECK (reason IN ('periodic', 'pause', 'end', 'requested', 'copy')),
 state text NOT NULL CHECK (state IN ('uploading', 'stored', 'deleted')),
 size_bytes bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
 data_chunks integer NOT NULL DEFAULT 0 CHECK (data_chunks >= 0),
 uploaded_bytes bigint NOT NULL DEFAULT 0 CHECK (uploaded_bytes >= 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 stored_at timestamptz,
 deleted_at timestamptz,
 CHECK ((state = 'deleted') = (deleted_at IS NOT NULL)),
 CHECK (state <> 'stored' OR stored_at IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS sandbox_named_volume_versions_volume ON sandbox_named_volume_versions (volume_id, created_at DESC) WHERE state <> 'deleted';

CREATE TABLE IF NOT EXISTS sandbox_session_volume_attachments (
 session_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 mode text NOT NULL CHECK (mode IN ('rw', 'ro')),
 -- A read-only attachment's version, fixed at create; NULL is the empty
 -- volume (no version yet). A writer attaches the newest copy.
 version_id uuid REFERENCES sandbox_named_volume_versions(id),
 mount_path text NOT NULL CHECK (char_length(mount_path) BETWEEN 2 AND 255 AND mount_path ~ '^/'),
 -- Its drive's place among the session's attachments, as guest-init's
 -- drive table lists them.
 position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
 -- Since when a writer's pause stored no version of it: only the node that
 -- holds the writer's copy resumes the session, as its capture's memory
 -- expects that copy; past SandboxPinnedResumeWaitSec the resume drops the
 -- capture and boots from the newest version (ADR-20261209094558 §2.5).
 pause_version_missing_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (session_id, volume_id),
 UNIQUE (session_id, position),
 UNIQUE (session_id, mount_path),
 CHECK (mode = 'ro' OR version_id IS NULL)
);
CREATE INDEX IF NOT EXISTS sandbox_session_volume_attachments_volume ON sandbox_session_volume_attachments (volume_id);
CREATE INDEX IF NOT EXISTS sandbox_session_volume_attachments_version ON sandbox_session_volume_attachments (version_id) WHERE version_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS sandbox_checkpoint_volumes (
 checkpoint_id uuid NOT NULL REFERENCES sandbox_checkpoints(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 -- The read-only version its source attached: a session the checkpoint
 -- starts mounts the same one, as the capture's memory expects.
 version_id uuid NOT NULL REFERENCES sandbox_named_volume_versions(id),
 mount_path text NOT NULL CHECK (char_length(mount_path) BETWEEN 2 AND 255 AND mount_path ~ '^/'),
 position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (checkpoint_id, volume_id),
 UNIQUE (checkpoint_id, position)
);
CREATE INDEX IF NOT EXISTS sandbox_checkpoint_volumes_volume ON sandbox_checkpoint_volumes (volume_id);
CREATE INDEX IF NOT EXISTS sandbox_checkpoint_volumes_version ON sandbox_checkpoint_volumes (version_id);

-- ADR-20261209094558 §1.6: an ended session whose backup a live checkpoint
-- holds keeps its row and that backup; the sweep deletes its node copy once
-- and records it here.
ALTER TABLE sandbox_volumes ADD COLUMN IF NOT EXISTS node_copy_deleted_at timestamptz;

COMMENT ON TABLE sandbox_named_volumes IS
    'ADR-20261209094558 §2: an account''s sandbox volume apart from any session; one writer, many read-only versions.';
COMMENT ON TABLE sandbox_named_volume_versions IS
    'ADR-20261209094558 §2.4: a stored backup manifest of a named volume, immutable and point-in-time.';
COMMENT ON TABLE sandbox_session_volume_attachments IS
    'ADR-20261209094558 §2.3: the named volumes a session attached at create, read-write or a version read-only.';
COMMENT ON TABLE sandbox_checkpoint_volumes IS
    'ADR-20261209094558 §2.5: the read-only named volume versions a checkpoint''s sessions attach.';

-- +goose Down
ALTER TABLE sandbox_volumes DROP COLUMN IF EXISTS node_copy_deleted_at;
DROP TABLE IF EXISTS sandbox_checkpoint_volumes;
DROP TABLE IF EXISTS sandbox_session_volume_attachments;
DROP TABLE IF EXISTS sandbox_named_volume_versions;
DROP TABLE IF EXISTS sandbox_named_volumes;

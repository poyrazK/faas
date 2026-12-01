-- filename: 20261201164451100_sandbox_browser_recordings.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock accounts briefly, and the new column sandbox_sessions.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261201081510 §4: a browser session started with record: true has
-- one recording. agentd creates its row when it first starts the session,
-- reserves each segment vmmd uploads (a pending row in
-- sandbox_browser_recording_segments) and marks it stored once written,
-- and ends the recording with the session; the row then expires after the
-- plan's retention days and the sweep deletes it and its segments. apid
-- may ask for an earlier delete. New tables and a nullable column, so
-- older binaries keep working while this lands.
CREATE TABLE IF NOT EXISTS sandbox_browser_recordings (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sandbox_id          uuid NOT NULL,
    state               text NOT NULL DEFAULT 'recording' CHECK (state IN ('recording', 'finished')),
    max_bytes           bigint NOT NULL CHECK (max_bytes >= 0),
    bytes               bigint NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    frames              integer NOT NULL DEFAULT 0 CHECK (frames >= 0),
    duration_ms         bigint NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    truncated           boolean NOT NULL DEFAULT false,
    retention_days      integer NOT NULL CHECK (retention_days BETWEEN 1 AND 3650),
    started_at          timestamptz NOT NULL DEFAULT now(),
    ended_at            timestamptz,
    expires_at          timestamptz,
    delete_requested_at timestamptz,
    CONSTRAINT sandbox_browser_recordings_sandbox_key UNIQUE (sandbox_id),
    CONSTRAINT sandbox_browser_recordings_ended_check CHECK (
        (state = 'finished') = (ended_at IS NOT NULL) AND (ended_at IS NULL) = (expires_at IS NULL))
);
CREATE INDEX IF NOT EXISTS sandbox_browser_recordings_account_idx ON sandbox_browser_recordings (account_id, started_at DESC);
CREATE INDEX IF NOT EXISTS sandbox_browser_recordings_expires_idx ON sandbox_browser_recordings (expires_at)
    WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS sandbox_browser_recordings_delete_idx ON sandbox_browser_recordings (delete_requested_at)
    WHERE delete_requested_at IS NOT NULL;
COMMENT ON TABLE sandbox_browser_recordings IS
    'ADR-20261201081510 browser session recordings; agentd inserts, updates and deletes rows; apid sets delete_requested_at.';

CREATE TABLE IF NOT EXISTS sandbox_browser_recording_segments (
    recording_id   uuid NOT NULL REFERENCES sandbox_browser_recordings(id) ON DELETE CASCADE,
    n              integer NOT NULL CHECK (n BETWEEN 1 AND 999999),
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'stored')),
    storage_key    text NOT NULL UNIQUE CHECK (char_length(storage_key) BETWEEN 1 AND 512),
    reserved_bytes bigint NOT NULL CHECK (reserved_bytes > 0),
    bytes          bigint NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    sha256         text CHECK (sha256 IS NULL OR sha256 ~ '^[0-9a-f]{64}$'),
    start_ms       bigint NOT NULL CHECK (start_ms >= 0),
    end_ms         bigint NOT NULL CHECK (end_ms >= start_ms),
    frames         integer NOT NULL CHECK (frames >= 0),
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (recording_id, n),
    CONSTRAINT sandbox_browser_recording_segments_stored_check CHECK ((state = 'stored') = (sha256 IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS sandbox_browser_recording_segments_account_idx ON sandbox_browser_recording_segments (account_id);
CREATE INDEX IF NOT EXISTS sandbox_browser_recording_segments_sweep_idx ON sandbox_browser_recording_segments (state, created_at);
COMMENT ON TABLE sandbox_browser_recording_segments IS
    'ADR-20261201081510 recording segments agentd reserved (pending) and vmmd stored (stored); agentd inserts, updates and deletes rows.';

-- Whether a browser session records (ADR-20261201081510 §2); apid sets it
-- at create.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS record boolean NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS record;
DROP TABLE IF EXISTS sandbox_browser_recording_segments;
DROP TABLE IF EXISTS sandbox_browser_recordings;
-- +goose StatementEnd

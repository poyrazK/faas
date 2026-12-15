-- migration-compat: expand
-- ADR-20261209094558 amendment 1: a writer's resume that waited
-- SandboxPinnedResumeWaitSec for the node holding its only copy is refused
-- until the owner accepts the newest stored version. A new nullable column:
-- the previous release never reads it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- When the owner accepted booting a writer from the newest stored version,
-- without the pause's capture, for the copy only the pause's node held.
ALTER TABLE sandbox_session_volume_attachments ADD COLUMN IF NOT EXISTS older_version_accepted_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_session_volume_attachments DROP COLUMN IF EXISTS older_version_accepted_at;

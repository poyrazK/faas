-- filename: 20261231120532100_app_volumes.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock the tables they name briefly.
SET LOCAL lock_timeout = '5s';

-- ADR-20261228093500 §1: the named volumes an app attaches read-only. This is
-- what the customer asked for; deployment_volume_attachments is what each
-- deployment got.
CREATE TABLE IF NOT EXISTS app_volume_attachments (
 app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 -- NULL takes the newest stored version at each deploy.
 version_id uuid,
 mount_path text NOT NULL CHECK (char_length(mount_path) BETWEEN 2 AND 255 AND mount_path ~ '^/'),
 position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (app_id, volume_id),
 UNIQUE (app_id, mount_path)
);
CREATE INDEX IF NOT EXISTS app_volume_attachments_volume ON app_volume_attachments (volume_id);
COMMENT ON TABLE app_volume_attachments IS 'ADR-20261228093500 §1: named volumes an app attaches read-only.';

-- +goose Down
DROP TABLE IF EXISTS app_volume_attachments;

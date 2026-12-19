-- filename: 20261219105149040_object_replication_backfill.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS object_replication_backfills (
    policy_id uuid PRIMARY KEY REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    key_marker text NOT NULL DEFAULT '',
    version_marker text NOT NULL DEFAULT '',
    pages bigint NOT NULL DEFAULT 0 CHECK (pages >= 0),
    versions_scanned bigint NOT NULL DEFAULT 0 CHECK (versions_scanned >= 0),
    current_null_skipped bigint NOT NULL DEFAULT 0 CHECK (current_null_skipped >= 0),
    current_delete_markers_skipped bigint NOT NULL DEFAULT 0 CHECK (current_delete_markers_skipped >= 0),
    completed_at timestamptz,
    CHECK (key_marker <> '' OR version_marker = ''),
    CHECK (completed_at IS NULL OR (key_marker = '' AND version_marker = ''))
);

CREATE TABLE IF NOT EXISTS object_replication_backfill_boundaries (
    policy_id uuid NOT NULL REFERENCES object_replication_backfills(policy_id) ON DELETE CASCADE,
    key_marker text NOT NULL CHECK (octet_length(key_marker) BETWEEN 1 AND 1024),
    version_marker text NOT NULL CHECK (octet_length(version_marker) <= 36),
    PRIMARY KEY (policy_id, key_marker, version_marker)
);

CREATE TABLE IF NOT EXISTS object_replication_backfill_items (
    policy_id uuid NOT NULL REFERENCES object_replication_backfills(policy_id) ON DELETE CASCADE,
    source_version_id uuid NOT NULL,
    PRIMARY KEY (policy_id, source_version_id),
    FOREIGN KEY (policy_id, source_version_id)
        REFERENCES object_replication_work(policy_id, source_version_id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_backfills) THEN
        RAISE EXCEPTION 'cannot discard replication backfill progress';
    END IF;
END $$;
DROP TABLE object_replication_backfill_items;
DROP TABLE object_replication_backfill_boundaries;
DROP TABLE object_replication_backfills;
-- +goose StatementEnd

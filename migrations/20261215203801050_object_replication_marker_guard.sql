-- filename: 20261215203801050_object_replication_marker_guard.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_deletions ADD COLUMN IF NOT EXISTS expected_current_version_id text NOT NULL DEFAULT '';
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_deletions'::regclass
        AND conname='object_deletion_expected_current') THEN
        ALTER TABLE object_deletions ADD CONSTRAINT object_deletion_expected_current CHECK (
            expected_current_version_id='' OR (selector='' AND provider_status='Enabled' AND lifecycle_scan_id IS NULL AND
            expected_current_version_id ~ '^(absent|[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$')
        ) NOT VALID;
    END IF;
END $$;

CREATE OR REPLACE FUNCTION freeze_object_deletion_expected_current() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='The expected current deletion version is immutable';
END $$;
DROP TRIGGER IF EXISTS object_deletion_expected_current_immutable ON object_deletions;
CREATE TRIGGER object_deletion_expected_current_immutable BEFORE UPDATE OF expected_current_version_id ON object_deletions
    FOR EACH ROW WHEN (OLD.expected_current_version_id IS DISTINCT FROM NEW.expected_current_version_id)
    EXECUTE FUNCTION freeze_object_deletion_expected_current();

-- The original event is published before the journal state changes. Capture
-- marker work on the completed receipt in the same transaction.
CREATE OR REPLACE FUNCTION capture_object_replication_delete_marker() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    plan_id uuid;
BEGIN
    IF NEW.version_id !~ '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$' THEN
        RETURN NEW;
    END IF;
    SELECT p.id INTO plan_id FROM object_replication_policies p
    JOIN object_buckets b ON b.id=p.source_bucket_id AND b.account_id=p.account_id AND b.app_id=p.app_id
        AND b.backend_fingerprint=p.source_fingerprint
    WHERE p.source_bucket_id=NEW.bucket_id AND p.replicate_delete_markers
        AND starts_with(NEW.object_key,p.prefix)
    FOR KEY SHARE OF p;
    IF FOUND THEN
        INSERT INTO object_replication_work (policy_id,event_id,object_key,source_version_id,size_bytes)
        VALUES (plan_id,'delete:'||NEW.id::text,NEW.object_key,NEW.version_id::uuid,0)
        ON CONFLICT (policy_id,source_version_id) DO NOTHING;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS object_replication_capture_marker ON object_deletions;
CREATE TRIGGER object_replication_capture_marker AFTER UPDATE OF state ON object_deletions
    FOR EACH ROW WHEN (OLD.state='dispatched' AND NEW.state='completed' AND NEW.delete_marker
        AND NEW.selector='' AND NEW.provider_status='Enabled' AND NEW.lifecycle_scan_id IS NULL)
    EXECUTE FUNCTION capture_object_replication_delete_marker();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_deletions WHERE expected_current_version_id<>'')
        OR EXISTS (SELECT 1 FROM object_replication_policies WHERE replicate_delete_markers) THEN
        RAISE EXCEPTION 'cannot discard the guarded deletion path while it is in use';
    END IF;
END $$;
DROP TRIGGER object_replication_capture_marker ON object_deletions;
DROP FUNCTION capture_object_replication_delete_marker();
DROP TRIGGER object_deletion_expected_current_immutable ON object_deletions;
DROP FUNCTION freeze_object_deletion_expected_current();
ALTER TABLE object_deletions DROP CONSTRAINT object_deletion_expected_current;
ALTER TABLE object_deletions DROP COLUMN expected_current_version_id;
-- +goose StatementEnd

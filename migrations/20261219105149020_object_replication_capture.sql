-- filename: 20261219105149020_object_replication_capture.sql
-- migration-compat: expand
-- Install capture in a separate transaction from the policy foreign keys.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- The platform stores published events in its outbox, including events with
-- no subscribers. Capture a separate work record before the mutation commits.
CREATE OR REPLACE FUNCTION capture_object_replication_work() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    d jsonb := NEW.event_data;
    guid constant text := '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';
    source_bucket uuid;
    receipt uuid;
    work_version uuid;
    plan object_replication_policies%ROWTYPE;
    key text := d->>'key';
    tag text := d->>'etag';
    bytes_text text := d->>'size_bytes';
    bytes bigint;
BEGIN
    IF coalesce(d->>'bucket_id', '') !~ guid OR coalesce(d->>'receipt_id', '') !~ guid
        OR coalesce(d->>'version_id', '') !~ guid OR coalesce(octet_length(key), 0) NOT BETWEEN 1 AND 1024
        OR coalesce(octet_length(tag), 0) NOT BETWEEN 3 AND 256
        OR coalesce(bytes_text, '') !~ '^[0-9]{1,15}$' THEN
        RETURN NEW;
    END IF;
    source_bucket := (d->>'bucket_id')::uuid;
    -- Keep the policy alive until work is captured. A paused policy
    -- continues capturing, so its queue covers the entire pause.
    SELECT p.* INTO plan FROM object_replication_policies p
    WHERE p.source_bucket_id = source_bucket AND p.account_id = NEW.account_id
        AND p.app_id::text = d->>'app_id' AND starts_with(key, p.prefix)
    FOR KEY SHARE;
    IF NOT FOUND THEN
        RETURN NEW;
    END IF;
    receipt := (d->>'receipt_id')::uuid;
    work_version := (d->>'version_id')::uuid;
    bytes := bytes_text::bigint;
    -- Only the committed upload or multipart receipt can authorize replication.
    IF (NEW.event_id = 'write:' || receipt::text AND EXISTS (
        SELECT 1 FROM object_upload_completions r
        WHERE r.id = receipt AND r.bucket_id = source_bucket AND r.account_id = plan.account_id
          AND r.app_id = plan.app_id AND r.status = 'completed' AND r.write_phase = 'settled'
          AND r.object_key = key AND r.version_id = work_version::text AND r.etag = tag AND r.bytes = bytes_text::bigint
    )) OR (NEW.event_id = 'multipart:' || receipt::text AND EXISTS (
        SELECT 1 FROM object_storage_multipart_uploads r
        WHERE r.id = receipt AND r.bucket_id = source_bucket AND r.account_id = plan.account_id
          AND r.app_id = plan.app_id AND r.state = 'completed'
          AND r.object_key = key AND r.completion_version_id = work_version::text
          AND r.completion_etag = tag AND r.size_bytes = bytes_text::bigint
    )) THEN
        INSERT INTO object_replication_work
            (policy_id, event_id, object_key, source_version_id, source_etag, size_bytes)
        VALUES (plan.id, NEW.event_id, key, work_version, tag, bytes)
        ON CONFLICT (policy_id, source_version_id) DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS object_replication_capture ON event_fanout_outbox;
CREATE TRIGGER object_replication_capture AFTER INSERT ON event_fanout_outbox
    FOR EACH ROW WHEN (NEW.source = 'gregale.storage' AND NEW.event_type = 'object.created')
    EXECUTE FUNCTION capture_object_replication_work();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_policies) THEN
        RAISE EXCEPTION 'cannot discard configured replication policies or their work';
    END IF;
END $$;
DROP TRIGGER object_replication_capture ON event_fanout_outbox;
DROP FUNCTION capture_object_replication_work();
-- +goose StatementEnd

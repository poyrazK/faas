-- migration-compat: expand
-- A first owned-node completion keeps its durable selection and key fence
-- while its charge remains reversible until the dispatch outcome is known.
-- +goose Up
SET LOCAL lock_timeout='5s';

ALTER TABLE object_storage_write_admissions
 ADD COLUMN IF NOT EXISTS multipart_hold_lease text DEFAULT '' NOT NULL,
 ADD COLUMN IF NOT EXISTS multipart_hold_bytes bigint DEFAULT 0 NOT NULL,
 ADD COLUMN IF NOT EXISTS multipart_hold_keys bigint DEFAULT 0 NOT NULL;

-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (
  SELECT 1 FROM pg_constraint
  WHERE conrelid='object_storage_write_admissions'::regclass AND conname='object_write_multipart_hold_check'
 ) THEN
  ALTER TABLE object_storage_write_admissions
   ADD CONSTRAINT object_write_multipart_hold_check CHECK (
    multipart_hold_bytes>=0 AND multipart_hold_keys IN (0,1) AND
    ((multipart_hold_lease='' AND multipart_hold_bytes=0 AND multipart_hold_keys=0)
     OR (length(multipart_hold_lease) BETWEEN 1 AND 128 AND kind='multipart' AND state='pending'))
   ) NOT VALID;
 END IF;
END $$;

CREATE OR REPLACE FUNCTION object_multipart_can_release_completion(upload_id uuid, token text) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
 SELECT EXISTS (
  SELECT 1 FROM object_storage_multipart_uploads m
  JOIN object_storage_write_admissions w ON w.multipart_upload_id=m.id
  WHERE m.id=upload_id AND m.lease_token=token AND m.lease_until>now() AND m.attempt_count=1
   AND m.state IN ('completing','completing_conditional') AND m.part_count=0 AND NOT m.fixed_admission
   AND NOT m.completion_dispatched AND NOT m.completion_versions_observed
   AND m.completion_etag='' AND m.completion_version_id='' AND m.completion_error_code='' AND m.completion_recovery_cursor=''
   AND w.bucket_id=m.bucket_id AND w.state='pending' AND w.multipart_hold_lease=m.lease_token
 );
$$;

CREATE OR REPLACE FUNCTION object_multipart_materializing_grant(bucket uuid, hash text, write_id uuid, size_bytes bigint) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
 SELECT EXISTS (
  SELECT 1 FROM object_storage_write_admissions w
  JOIN object_storage_multipart_uploads m ON m.id=w.multipart_upload_id AND m.bucket_id=w.bucket_id
  JOIN object_storage_bucket_usage b ON b.bucket_id=w.bucket_id
  LEFT JOIN object_storage_key_grants g ON g.bucket_id=w.bucket_id AND g.key_hash=w.key_hash
  WHERE w.id=write_id AND w.bucket_id=bucket AND w.key_hash=hash AND w.state='pending'
   AND w.multipart_hold_lease<>'' AND NOT w.native_version AND b.inventory_scope<>'all_versions'
   AND m.state IN ('completing','completing_conditional') AND m.lease_until>now() AND NOT m.completion_dispatched
   AND m.part_count=0 AND NOT m.fixed_admission AND m.size_bytes>0
   AND $4 IN (m.size_bytes, greatest(m.size_bytes,g.max_bytes))
 );
$$;

CREATE OR REPLACE FUNCTION fence_object_multipart_completion_conditions() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.state<>'active' AND (NEW.completion_if_match IS DISTINCT FROM OLD.completion_if_match
        OR NEW.completion_if_none_match IS DISTINCT FROM OLD.completion_if_none_match)
        AND NOT (NEW.state='active' AND NEW.lease_token IS NULL AND object_multipart_can_release_completion(OLD.id,OLD.lease_token)
         AND NEW.completion_if_match='' AND NEW.completion_if_none_match='') THEN
        RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart completion conditions are immutable';
    END IF;
    IF OLD.completion_error_code<>'' AND NEW.completion_error_code IS DISTINCT FROM OLD.completion_error_code THEN
        RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart completion failure is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION object_multipart_checksum_guard() RETURNS trigger
    LANGUAGE plpgsql
    AS $_$
DECLARE
  a text; t text; v text; p jsonb; n integer; item jsonb; i integer;
BEGIN
  IF jsonb_typeof(NEW.checksum_snapshot) <> 'object'
     OR octet_length(NEW.checksum_snapshot::text) > 2097152
     OR NEW.checksum_snapshot - ARRAY['algorithm','type','value','parts'] <> '{}' THEN
    RAISE EXCEPTION 'invalid multipart checksum snapshot' USING ERRCODE='23514';
  END IF;
  IF TG_OP='UPDATE' THEN
    IF (OLD.checksum_snapshot->>'algorithm',OLD.checksum_snapshot->>'type') IS DISTINCT FROM
       (NEW.checksum_snapshot->>'algorithm',NEW.checksum_snapshot->>'type')
       OR OLD.checksum_verified AND NOT NEW.checksum_verified
       OR OLD.state IN ('completing','completing_conditional','completed','aborting','aborted')
          AND OLD.checksum_snapshot <> NEW.checksum_snapshot
          AND NOT (NEW.state='active' AND NEW.lease_token IS NULL AND object_multipart_can_release_completion(OLD.id,OLD.lease_token)
           AND NEW.checksum_snapshot=OLD.checksum_snapshot - ARRAY['value','parts']) THEN
      RAISE EXCEPTION 'immutable multipart checksum intent' USING ERRCODE='23514';
    END IF;
  END IF;
  IF NEW.checksum_snapshot='{}' THEN
    IF NEW.checksum_verified THEN
      RAISE EXCEPTION 'checksum verification requires an intent' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
  END IF;
  a := NEW.checksum_snapshot->>'algorithm';
  t := NEW.checksum_snapshot->>'type';
  v := coalesce(NEW.checksum_snapshot->>'value','');
  p := coalesce(NEW.checksum_snapshot->'parts','[]');
  IF a IS NULL OR t IS NULL OR NOT (
     a IN ('CRC32','CRC32C') AND t IN ('COMPOSITE','FULL_OBJECT') OR
     a='CRC64NVME' AND t='FULL_OBJECT' OR
     a IN ('SHA1','SHA256') AND t='COMPOSITE') OR jsonb_typeof(p)<>'array' THEN
    RAISE EXCEPTION 'invalid multipart checksum policy' USING ERRCODE='23514';
  END IF;
  n := jsonb_array_length(p);
  IF NEW.state IN ('initiating','active') OR TG_OP='INSERT' THEN
    IF n<>0 OR v<>'' OR NEW.checksum_verified THEN
      RAISE EXCEPTION 'initial multipart checksum has no completion proof' USING ERRCODE='23514';
    END IF;
  ELSIF NEW.state IN ('completing','completing_conditional','completed') THEN
    IF n<1 OR n>10000 OR n<>jsonb_array_length(NEW.completion_parts)
       OR v='' OR length(v)>128 THEN
      RAISE EXCEPTION 'multipart checksum completion requires selected parts' USING ERRCODE='23514';
    END IF;
    FOR item, i IN SELECT value, ordinality::integer FROM jsonb_array_elements(p) WITH ORDINALITY LOOP
      IF jsonb_typeof(item)<>'object' OR item - ARRAY['number','size','value']<>'{}'
         OR (item->>'number')::integer IS DISTINCT FROM i
         OR (NEW.completion_parts->(i-1)->>'part_number')::integer IS DISTINCT FROM i
         OR (item->>'size')::bigint IS NULL OR (item->>'size')::bigint NOT BETWEEN 1 AND 5368709120
         OR item->>'value' IS NULL OR length(item->>'value')>88
         OR item->>'value' !~ '^[A-Za-z0-9+/]+={0,2}$' THEN
        RAISE EXCEPTION 'invalid selected multipart checksum part' USING ERRCODE='23514';
      END IF;
    END LOOP;
  END IF;
  IF NEW.state='completed' AND NOT NEW.checksum_verified OR
     NEW.checksum_verified AND NEW.state<>'completed' THEN
    RAISE EXCEPTION 'multipart checksum result must be verified before settlement' USING ERRCODE='23514';
  END IF;
  RETURN NEW;
END;
$_$;

CREATE OR REPLACE FUNCTION protect_object_multipart_result() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF NEW.completion_etag<>'' OR NEW.completion_version_id<>'' OR NEW.completion_recovery_cursor<>'' OR NEW.completion_dispatched OR NEW.completion_versions_observed THEN
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart result requires a dispatched completion';
  END IF;
  RETURN NEW;
 END IF;
 IF OLD.state IN ('completing','completing_conditional') AND NEW.state='active'
  AND NOT (NEW.lease_token IS NULL AND object_multipart_can_release_completion(OLD.id,OLD.lease_token)
   AND NEW.lease_until IS NULL AND NEW.size_bytes=0 AND NEW.completion_parts='[]') THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart completion requires its unstarted reservation to reopen';
 END IF;
 IF OLD.completion_dispatched AND NOT NEW.completion_dispatched THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart dispatch cannot be forgotten';
 END IF;
 IF NOT OLD.completion_dispatched AND NEW.completion_dispatched
  AND NOT (OLD.state IN ('completing','completing_conditional') AND NEW.state=OLD.state) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart dispatch requires a completing intent';
 END IF;
 IF (NEW.completion_etag IS DISTINCT FROM OLD.completion_etag OR NEW.completion_version_id IS DISTINCT FROM OLD.completion_version_id)
  AND NOT (OLD.state IN ('completing','completing_conditional') AND NEW.state='completed' AND OLD.completion_dispatched) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart result is immutable';
 END IF;
 IF NEW.completion_version_id<>'' AND NOT EXISTS(SELECT 1 FROM object_version_references v WHERE v.bucket_id=NEW.bucket_id AND v.object_key=NEW.object_key
  AND ((NEW.completion_version_id='null' AND v.native_version_id='null') OR (v.id::text=NEW.completion_version_id AND v.native_version_id<>'null'))) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart version must belong to its bucket and key';
 END IF;
 NEW.completion_versions_observed:=OLD.completion_versions_observed OR NEW.completion_versions_observed;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION fence_object_lock_admission() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE bid uuid;
BEGIN
 IF TG_TABLE_NAME='object_buckets' THEN
  IF NEW.state<>'deleting' OR OLD.state='deleting' THEN RETURN NEW; END IF;
  bid:=NEW.id;
 ELSE
  IF TG_TABLE_NAME='object_upload_completions' THEN
   IF NEW.status='rejected' THEN RETURN NEW; END IF;
  END IF;
  bid:=NEW.bucket_id;
  PERFORM 1 FROM object_buckets WHERE id=bid FOR SHARE;
 END IF;
 IF TG_TABLE_NAME='object_storage_write_admissions' THEN
  -- An already accepted variable-size session can acquire its completion
  -- admission while the preceding native default is still in effect.
  IF NEW.kind='multipart' AND EXISTS(SELECT 1 FROM object_storage_multipart_uploads m
   WHERE m.id=NEW.multipart_upload_id AND m.bucket_id=bid AND m.state NOT IN ('completed','aborted')) THEN RETURN NEW; END IF;
 END IF;
 IF EXISTS(SELECT 1 FROM object_bucket_object_lock WHERE bucket_id=bid AND state<>'ready') THEN
  IF TG_TABLE_NAME='object_storage_key_grants' THEN
   IF object_multipart_materializing_grant(bid,NEW.key_hash,NEW.last_write_id,NEW.max_bytes) THEN RETURN NEW; END IF;
  END IF;
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_lock_admission_fenced',MESSAGE='Unresolved Object Lock configuration fences new writes and bucket deletion';
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION fence_object_native_version_admission() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE mode text; bid uuid;
BEGIN
 bid:=NEW.bucket_id;
 IF EXISTS(SELECT 1 FROM object_bucket_versioning WHERE bucket_id=bid AND state<>'ready') OR EXISTS(SELECT 1 FROM object_storage_capacity_reconciliations WHERE bucket_id=bid AND state IN ('waiting','scanning')) THEN
  IF TG_TABLE_NAME='object_storage_key_grants' THEN
   IF object_multipart_materializing_grant(bid,NEW.key_hash,NEW.last_write_id,NEW.max_bytes) THEN RETURN NEW; END IF;
  END IF;
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Capacity inventory fences new writes';
 END IF;
 SELECT inventory_scope INTO mode FROM object_storage_bucket_usage WHERE bucket_id=bid;
 IF mode='all_versions' THEN
  IF TG_TABLE_NAME='object_storage_key_grants' THEN
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Retained versions require per-attempt admission';
  ELSIF NOT NEW.native_version THEN
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Retained versions require per-attempt admission';
  END IF;
 ELSE
  IF TG_TABLE_NAME='object_storage_write_admissions' THEN
   IF NEW.native_version THEN RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Version inventory is required before version admission'; END IF;
  END IF;
  IF (EXISTS(SELECT 1 FROM object_upload_completions WHERE bucket_id=bid AND recovery_versions_observed) OR EXISTS(SELECT 1 FROM object_version_references WHERE bucket_id=bid AND versions_observed) OR EXISTS(SELECT 1 FROM object_storage_multipart_uploads WHERE bucket_id=bid AND completion_versions_observed) OR EXISTS(SELECT 1 FROM object_bucket_versioning WHERE bucket_id=bid AND versions_required)) THEN
   IF TG_TABLE_NAME='object_storage_key_grants' THEN
    IF object_multipart_materializing_grant(bid,NEW.key_hash,NEW.last_write_id,NEW.max_bytes) THEN RETURN NEW; END IF;
   END IF;
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Version inventory is required before new writes';
  END IF;
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION fence_object_capacity_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE bid uuid; materializing boolean:=false;
BEGIN
 IF TG_TABLE_NAME='object_buckets' THEN
  IF NEW.state<>'deleting' OR OLD.state='deleting' THEN RETURN NEW; END IF;
  bid:=NEW.id;
 ELSE bid:=NEW.bucket_id;
 END IF;
 IF EXISTS(SELECT 1 FROM object_bucket_versioning WHERE bucket_id=bid AND state<>'ready') OR EXISTS (SELECT 1 FROM object_storage_capacity_reconciliations WHERE bucket_id=bid AND state IN ('waiting','scanning')) THEN
  IF TG_TABLE_NAME='object_storage_key_grants' THEN
   materializing:=object_multipart_materializing_grant(bid,NEW.key_hash,NEW.last_write_id,NEW.max_bytes);
  END IF;
  IF NOT materializing THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_capacity_write_fenced',MESSAGE='Object capacity reconciliation fences new writes';
  END IF;
 END IF;
 IF TG_TABLE_NAME='object_storage_key_grants' THEN
  IF NEW.last_write_id IS NULL OR (TG_OP='UPDATE' AND NEW.last_write_id IS NOT DISTINCT FROM OLD.last_write_id) THEN
   NEW.reclaimable:=false; NEW.last_write_id:=NULL;
  ELSE
   IF NOT EXISTS (SELECT 1 FROM object_storage_write_admissions WHERE id=NEW.last_write_id AND bucket_id=bid AND key_hash=NEW.key_hash AND state='pending') THEN
    RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Object grant lacks matching write admission';
   END IF;
   IF TG_OP='UPDATE' THEN NEW.reclaimable:=OLD.reclaimable AND NEW.reclaimable; END IF;
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout='5s';
LOCK TABLE object_storage_write_admissions IN ACCESS EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
 IF EXISTS(SELECT 1 FROM object_storage_write_admissions WHERE multipart_hold_lease<>'') THEN
  RAISE EXCEPTION 'settle owned multipart completion holds before rollback';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION fence_object_multipart_completion_conditions() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.state<>'active' AND (NEW.completion_if_match IS DISTINCT FROM OLD.completion_if_match
        OR NEW.completion_if_none_match IS DISTINCT FROM OLD.completion_if_none_match) THEN
        RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart completion conditions are immutable';
    END IF;
    IF OLD.completion_error_code<>'' AND NEW.completion_error_code IS DISTINCT FROM OLD.completion_error_code THEN
        RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart completion failure is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION object_multipart_checksum_guard() RETURNS trigger
    LANGUAGE plpgsql
    AS $_$
DECLARE
  a text; t text; v text; p jsonb; n integer; item jsonb; i integer;
BEGIN
  IF jsonb_typeof(NEW.checksum_snapshot) <> 'object'
     OR octet_length(NEW.checksum_snapshot::text) > 2097152
     OR NEW.checksum_snapshot - ARRAY['algorithm','type','value','parts'] <> '{}' THEN
    RAISE EXCEPTION 'invalid multipart checksum snapshot' USING ERRCODE='23514';
  END IF;
  IF TG_OP='UPDATE' THEN
    IF (OLD.checksum_snapshot->>'algorithm',OLD.checksum_snapshot->>'type') IS DISTINCT FROM
       (NEW.checksum_snapshot->>'algorithm',NEW.checksum_snapshot->>'type')
       OR OLD.checksum_verified AND NOT NEW.checksum_verified
       OR OLD.state IN ('completing','completing_conditional','completed','aborting','aborted')
          AND OLD.checksum_snapshot <> NEW.checksum_snapshot THEN
      RAISE EXCEPTION 'immutable multipart checksum intent' USING ERRCODE='23514';
    END IF;
  END IF;
  IF NEW.checksum_snapshot='{}' THEN
    IF NEW.checksum_verified THEN
      RAISE EXCEPTION 'checksum verification requires an intent' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
  END IF;
  a := NEW.checksum_snapshot->>'algorithm';
  t := NEW.checksum_snapshot->>'type';
  v := coalesce(NEW.checksum_snapshot->>'value','');
  p := coalesce(NEW.checksum_snapshot->'parts','[]');
  IF a IS NULL OR t IS NULL OR NOT (
     a IN ('CRC32','CRC32C') AND t IN ('COMPOSITE','FULL_OBJECT') OR
     a='CRC64NVME' AND t='FULL_OBJECT' OR
     a IN ('SHA1','SHA256') AND t='COMPOSITE') OR jsonb_typeof(p)<>'array' THEN
    RAISE EXCEPTION 'invalid multipart checksum policy' USING ERRCODE='23514';
  END IF;
  n := jsonb_array_length(p);
  IF NEW.state IN ('initiating','active') OR TG_OP='INSERT' THEN
    IF n<>0 OR v<>'' OR NEW.checksum_verified THEN
      RAISE EXCEPTION 'initial multipart checksum has no completion proof' USING ERRCODE='23514';
    END IF;
  ELSIF NEW.state IN ('completing','completing_conditional','completed') THEN
    IF n<1 OR n>10000 OR n<>jsonb_array_length(NEW.completion_parts)
       OR v='' OR length(v)>128 THEN
      RAISE EXCEPTION 'multipart checksum completion requires selected parts' USING ERRCODE='23514';
    END IF;
    FOR item, i IN SELECT value, ordinality::integer FROM jsonb_array_elements(p) WITH ORDINALITY LOOP
      IF jsonb_typeof(item)<>'object' OR item - ARRAY['number','size','value']<>'{}'
         OR (item->>'number')::integer IS DISTINCT FROM i
         OR (NEW.completion_parts->(i-1)->>'part_number')::integer IS DISTINCT FROM i
         OR (item->>'size')::bigint IS NULL OR (item->>'size')::bigint NOT BETWEEN 1 AND 5368709120
         OR item->>'value' IS NULL OR length(item->>'value')>88
         OR item->>'value' !~ '^[A-Za-z0-9+/]+={0,2}$' THEN
        RAISE EXCEPTION 'invalid selected multipart checksum part' USING ERRCODE='23514';
      END IF;
    END LOOP;
  END IF;
  IF NEW.state='completed' AND NOT NEW.checksum_verified OR
     NEW.checksum_verified AND NEW.state<>'completed' THEN
    RAISE EXCEPTION 'multipart checksum result must be verified before settlement' USING ERRCODE='23514';
  END IF;
  RETURN NEW;
END;
$_$;

CREATE OR REPLACE FUNCTION protect_object_multipart_result() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF NEW.completion_etag<>'' OR NEW.completion_version_id<>'' OR NEW.completion_recovery_cursor<>'' OR NEW.completion_dispatched OR NEW.completion_versions_observed THEN
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart result requires a dispatched completion';
  END IF;
  RETURN NEW;
 END IF;
 IF OLD.completion_dispatched AND NOT NEW.completion_dispatched THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart dispatch cannot be forgotten';
 END IF;
 IF NOT OLD.completion_dispatched AND NEW.completion_dispatched
  AND NOT (OLD.state IN ('completing','completing_conditional') AND NEW.state=OLD.state) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart dispatch requires a completing intent';
 END IF;
 IF (NEW.completion_etag IS DISTINCT FROM OLD.completion_etag OR NEW.completion_version_id IS DISTINCT FROM OLD.completion_version_id)
  AND NOT (OLD.state IN ('completing','completing_conditional') AND NEW.state='completed' AND OLD.completion_dispatched) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart result is immutable';
 END IF;
 IF NEW.completion_version_id<>'' AND NOT EXISTS(SELECT 1 FROM object_version_references v WHERE v.bucket_id=NEW.bucket_id AND v.object_key=NEW.object_key
  AND ((NEW.completion_version_id='null' AND v.native_version_id='null') OR (v.id::text=NEW.completion_version_id AND v.native_version_id<>'null'))) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Multipart version must belong to its bucket and key';
 END IF;
 NEW.completion_versions_observed:=OLD.completion_versions_observed OR NEW.completion_versions_observed;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION fence_object_lock_admission() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE bid uuid;
BEGIN
 IF TG_TABLE_NAME='object_buckets' THEN
  IF NEW.state<>'deleting' OR OLD.state='deleting' THEN RETURN NEW; END IF;
  bid:=NEW.id;
 ELSE
  IF TG_TABLE_NAME='object_upload_completions' THEN
   IF NEW.status='rejected' THEN RETURN NEW; END IF;
  END IF;
  bid:=NEW.bucket_id;
  PERFORM 1 FROM object_buckets WHERE id=bid FOR SHARE;
 END IF;
 IF TG_TABLE_NAME='object_storage_write_admissions' THEN
  -- An already accepted variable-size session can acquire its completion
  -- admission while the preceding native default is still in effect.
  IF NEW.kind='multipart' AND EXISTS(SELECT 1 FROM object_storage_multipart_uploads m
   WHERE m.id=NEW.multipart_upload_id AND m.bucket_id=bid AND m.state NOT IN ('completed','aborted')) THEN RETURN NEW; END IF;
 END IF;
 IF EXISTS(SELECT 1 FROM object_bucket_object_lock WHERE bucket_id=bid AND state<>'ready') THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_lock_admission_fenced',MESSAGE='Unresolved Object Lock configuration fences new writes and bucket deletion';
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION fence_object_native_version_admission() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE mode text; bid uuid;
BEGIN
 bid:=NEW.bucket_id;
 IF EXISTS(SELECT 1 FROM object_bucket_versioning WHERE bucket_id=bid AND state<>'ready') OR EXISTS(SELECT 1 FROM object_storage_capacity_reconciliations WHERE bucket_id=bid AND state IN ('waiting','scanning')) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Capacity inventory fences new writes';
 END IF;
 SELECT inventory_scope INTO mode FROM object_storage_bucket_usage WHERE bucket_id=bid;
 IF mode='all_versions' THEN
  IF TG_TABLE_NAME='object_storage_key_grants' THEN
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Retained versions require per-attempt admission';
  ELSIF NOT NEW.native_version THEN
   RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Retained versions require per-attempt admission';
  END IF;
 ELSE
  IF TG_TABLE_NAME='object_storage_write_admissions' THEN
   IF NEW.native_version THEN RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Version inventory is required before version admission'; END IF;
  END IF;
  IF (EXISTS(SELECT 1 FROM object_upload_completions WHERE bucket_id=bid AND recovery_versions_observed) OR EXISTS(SELECT 1 FROM object_version_references WHERE bucket_id=bid AND versions_observed) OR EXISTS(SELECT 1 FROM object_storage_multipart_uploads WHERE bucket_id=bid AND completion_versions_observed) OR EXISTS(SELECT 1 FROM object_bucket_versioning WHERE bucket_id=bid AND versions_required)) THEN
  RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Version inventory is required before new writes';
  END IF;
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION fence_object_capacity_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE bid uuid;
BEGIN
 IF TG_TABLE_NAME='object_buckets' THEN
  IF NEW.state<>'deleting' OR OLD.state='deleting' THEN RETURN NEW; END IF;
  bid:=NEW.id;
 ELSE bid:=NEW.bucket_id;
 END IF;
 IF EXISTS(SELECT 1 FROM object_bucket_versioning WHERE bucket_id=bid AND state<>'ready') OR EXISTS (SELECT 1 FROM object_storage_capacity_reconciliations WHERE bucket_id=bid AND state IN ('waiting','scanning')) THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_capacity_write_fenced',MESSAGE='Object capacity reconciliation fences new writes';
 END IF;
 IF TG_TABLE_NAME='object_storage_key_grants' THEN
  IF NEW.last_write_id IS NULL OR (TG_OP='UPDATE' AND NEW.last_write_id IS NOT DISTINCT FROM OLD.last_write_id) THEN
   NEW.reclaimable:=false; NEW.last_write_id:=NULL;
  ELSE
   IF NOT EXISTS (SELECT 1 FROM object_storage_write_admissions WHERE id=NEW.last_write_id AND bucket_id=bid AND key_hash=NEW.key_hash AND state='pending') THEN
    RAISE EXCEPTION USING ERRCODE='23514',MESSAGE='Object grant lacks matching write admission';
   END IF;
   IF TG_OP='UPDATE' THEN NEW.reclaimable:=OLD.reclaimable AND NEW.reclaimable; END IF;
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

DROP FUNCTION object_multipart_materializing_grant(uuid,text,uuid,bigint);
DROP FUNCTION object_multipart_can_release_completion(uuid,text);
ALTER TABLE object_storage_write_admissions DROP CONSTRAINT object_write_multipart_hold_check,
 DROP COLUMN multipart_hold_lease,DROP COLUMN multipart_hold_bytes,DROP COLUMN multipart_hold_keys;

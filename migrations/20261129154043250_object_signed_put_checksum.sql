-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_upload_completions
 ADD COLUMN IF NOT EXISTS checksum_sha256 text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS checksum_verified boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (
  SELECT 1 FROM pg_constraint
  WHERE conrelid = 'object_upload_completions'::regclass
   AND conname = 'object_signed_put_checksum_phase'
 ) THEN
  ALTER TABLE object_upload_completions ADD CONSTRAINT object_signed_put_checksum_phase CHECK (
   (checksum_sha256='' AND NOT checksum_verified) OR
   (origin='gateway' AND checksum_sha256 ~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$' AND
    ((status='completed')=checksum_verified) AND (NOT checksum_verified OR write_phase='settled'))
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE part_checksum jsonb := r #> '{multipart,checksum_sha256}';
BEGIN
 IF octet_length(r::text)>32768 THEN RETURN false; END IF;
 IF r ? 'checksum_sha256' THEN
  IF r->>'method' IS DISTINCT FROM 'PUT' OR r ? 'multipart' OR
   jsonb_typeof(r->'checksum_sha256') IS DISTINCT FROM 'string' OR (r->>'checksum_sha256') !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$' THEN RETURN false; END IF;
  r:=r-'checksum_sha256';
 END IF;
 IF part_checksum IS NOT NULL THEN
  IF jsonb_typeof(part_checksum) IS DISTINCT FROM 'string' OR (r #>> '{multipart,checksum_sha256}') !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$' THEN RETURN false; END IF;
  r:=r #- '{multipart,checksum_sha256}';
 END IF;
 IF NOT coalesce(valid_object_versioned_url_request(r-ARRAY['if_match','if_none_match']),false) THEN RETURN false; END IF;
 IF NOT (r ? 'if_match' OR r ? 'if_none_match') THEN RETURN true; END IF;
 IF r->>'method'<>'PUT' OR r ? 'multipart' OR r ? 'if_match' AND r ? 'if_none_match' THEN RETURN false; END IF;
 IF r ? 'if_match' AND (jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match') NOT BETWEEN 1 AND 256 OR (r->>'if_match') ~ '[\x01-\x1f\x7f]') THEN RETURN false; END IF;
 IF r ? 'if_none_match' AND (jsonb_typeof(r->'if_none_match') IS DISTINCT FROM 'string' OR r->>'if_none_match'<>'*') THEN RETURN false; END IF;
 RETURN true;
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;

CREATE OR REPLACE FUNCTION protect_bound_upload_journal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS(SELECT 1 FROM object_bucket_mutations WHERE upload_id=OLD.id) AND
  ((to_jsonb(NEW)-ARRAY['route_id','status','etag','error_code','write_phase','recovery_token','recovery_lease_until','recovery_retry_at','recovery_cursor','recovery_versions_observed','version_id','protection_verified','protection_dispatched','encryption_dispatched','encryption_verified','checksum_verified']) IS DISTINCT FROM
   (to_jsonb(OLD)-ARRAY['route_id','status','etag','error_code','write_phase','recovery_token','recovery_lease_until','recovery_retry_at','recovery_cursor','recovery_versions_observed','version_id','protection_verified','protection_dispatched','encryption_dispatched','encryption_verified','checksum_verified']) OR
   (NEW.route_id IS NOT NULL AND NEW.route_id IS DISTINCT FROM OLD.route_id)) THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_upload_bound_journal_immutable',MESSAGE='An original provider receipt cannot be reassigned to a different upload intent';
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION protect_signed_put_checksum() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF NEW.checksum_sha256<>'' AND (NEW.status<>'pending' OR NEW.write_phase<>'prepared' OR NOT EXISTS (
   SELECT 1 FROM object_storage_s3_credentials c
   WHERE c.id::text=NEW.subject_id AND c.url_receipt_id=NEW.id AND c.account_id=NEW.account_id AND c.bucket_id=NEW.bucket_id
    AND c.url_request->>'checksum_sha256'=NEW.checksum_sha256
  )) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_signed_put_checksum_immutable',MESSAGE='Signed PUT checksum requires its original URL authority';
  END IF;
 ELSIF NEW.checksum_sha256 IS DISTINCT FROM OLD.checksum_sha256 OR
  (NEW.checksum_verified IS DISTINCT FROM OLD.checksum_verified AND
   (OLD.checksum_verified OR OLD.write_phase<>'dispatched' OR NEW.write_phase<>'settled' OR NEW.status<>'completed')) THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_signed_put_checksum_immutable',MESSAGE='Signed PUT checksum proof can only be recorded while settling the original write';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS object_signed_put_checksum_guard ON object_upload_completions;
CREATE TRIGGER object_signed_put_checksum_guard BEFORE INSERT OR UPDATE ON object_upload_completions FOR EACH ROW EXECUTE FUNCTION protect_signed_put_checksum();

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_upload_completions WHERE checksum_sha256<>'') OR
    EXISTS(SELECT 1 FROM object_storage_s3_credentials WHERE url_request ? 'checksum_sha256') THEN
  RAISE EXCEPTION 'Cannot discard persisted signed PUT checksum proofs or authority';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE part_checksum jsonb := r #> '{multipart,checksum_sha256}';
BEGIN
 IF octet_length(r::text)>32768 THEN RETURN false; END IF;
 IF part_checksum IS NOT NULL THEN
  IF jsonb_typeof(part_checksum) IS DISTINCT FROM 'string' OR (r #>> '{multipart,checksum_sha256}') !~ '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$' THEN RETURN false; END IF;
  r:=r #- '{multipart,checksum_sha256}';
 END IF;
 IF NOT coalesce(valid_object_versioned_url_request(r-ARRAY['if_match','if_none_match']),false) THEN RETURN false; END IF;
 IF NOT (r ? 'if_match' OR r ? 'if_none_match') THEN RETURN true; END IF;
 IF r->>'method'<>'PUT' OR r ? 'multipart' OR r ? 'if_match' AND r ? 'if_none_match' THEN RETURN false; END IF;
 IF r ? 'if_match' AND (jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match') NOT BETWEEN 1 AND 256 OR (r->>'if_match') ~ '[\x01-\x1f\x7f]') THEN RETURN false; END IF;
 IF r ? 'if_none_match' AND (jsonb_typeof(r->'if_none_match') IS DISTINCT FROM 'string' OR r->>'if_none_match'<>'*') THEN RETURN false; END IF;
 RETURN true;
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;

CREATE OR REPLACE FUNCTION protect_bound_upload_journal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS(SELECT 1 FROM object_bucket_mutations WHERE upload_id=OLD.id) AND
  ((to_jsonb(NEW)-ARRAY['route_id','status','etag','error_code','write_phase','recovery_token','recovery_lease_until','recovery_retry_at','recovery_cursor','recovery_versions_observed','version_id','protection_verified','protection_dispatched','encryption_dispatched','encryption_verified']) IS DISTINCT FROM
   (to_jsonb(OLD)-ARRAY['route_id','status','etag','error_code','write_phase','recovery_token','recovery_lease_until','recovery_retry_at','recovery_cursor','recovery_versions_observed','version_id','protection_verified','protection_dispatched','encryption_dispatched','encryption_verified']) OR
   (NEW.route_id IS NOT NULL AND NEW.route_id IS DISTINCT FROM OLD.route_id)) THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_upload_bound_journal_immutable',MESSAGE='An original provider receipt cannot be reassigned to a different upload intent';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

DROP TRIGGER object_signed_put_checksum_guard ON object_upload_completions;
DROP FUNCTION protect_signed_put_checksum();
ALTER TABLE object_upload_completions DROP CONSTRAINT object_signed_put_checksum_phase,
 DROP COLUMN checksum_verified, DROP COLUMN checksum_sha256;

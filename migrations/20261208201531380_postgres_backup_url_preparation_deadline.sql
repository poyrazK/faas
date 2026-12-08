-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION protect_object_url_write() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE c object_storage_s3_credentials;
BEGIN
 IF TG_OP='UPDATE' THEN
  SELECT * INTO c FROM object_storage_s3_credentials WHERE id::text=OLD.subject_id AND url_request IS NOT NULL;
 ELSE
  SELECT * INTO c FROM object_storage_s3_credentials WHERE id::text=NEW.subject_id AND url_request IS NOT NULL;
 END IF;
 IF NOT FOUND THEN RETURN NEW; END IF;
 IF c.id::text<>NEW.subject_id OR c.url_receipt_id IS NULL OR c.url_receipt_id<>NEW.id OR c.account_id<>NEW.account_id OR c.bucket_id<>NEW.bucket_id OR NEW.origin<>'gateway' OR NEW.route_id IS NOT NULL OR
  NEW.object_key<>c.url_request->>'key' OR NEW.bytes<>(c.url_request->>'size_bytes')::bigint OR
  NEW.content_type<>coalesce(c.url_request->>'content_type','') OR
  coalesce(NEW.encryption_snapshot->'selection','{}')<>coalesce(c.url_request->'encryption','{}') THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL requires its bound write receipt';
 END IF;
 IF TG_OP='INSERT' THEN
  IF NEW.write_phase<>'prepared' OR NEW.status<>'pending' THEN RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL requires a prepared write'; END IF;
  -- Archive credentials outlive the signed start window so a request that
  -- has begun staging can still dispatch after that window has closed.
  NEW.recovery_retry_at:=CASE
   WHEN c.label='managed-postgres-backup' AND c.url_api_key_id IS NULL
    AND c.url_request->>'method'='PUT' AND c.url_request->>'key' LIKE 'postgres-backups/%.dump'
    AND NOT (c.url_request ? 'multipart') AND NOT (c.url_request ? 'job_artifact')
    AND c.url_expires_at>c.created_at+interval '65 minutes'
   THEN c.url_expires_at-interval '65 minutes' ELSE c.url_expires_at
  END;
 ELSE
  IF (NEW.id,NEW.account_id,NEW.app_id,NEW.bucket_id,NEW.subject_id,NEW.object_key,NEW.bytes,NEW.content_type,NEW.origin,NEW.encryption_snapshot) IS DISTINCT FROM
   (OLD.id,OLD.account_id,OLD.app_id,OLD.bucket_id,OLD.subject_id,OLD.object_key,OLD.bytes,OLD.content_type,OLD.origin,OLD.encryption_snapshot) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL write identity is immutable';
  END IF;
  IF (OLD.write_phase='dispatched' AND NEW.write_phase NOT IN ('dispatched','settled')) OR (OLD.write_phase='prepared' AND NEW.write_phase NOT IN ('prepared','dispatched','settled')) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL write phases cannot rewind';
  END IF;
  IF NEW.write_phase='dispatched' AND OLD.write_phase<>'dispatched' AND
   (OLD.write_phase<>'prepared' OR c.status<>'active' OR NOT object_url_issuer_live(c.account_id,c.bucket_id,c.url_api_key_id,c.permission,c.url_expires_at)) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL dispatch authority expired or revoked';
  END IF;
  IF OLD.write_phase='prepared' AND NEW.write_phase='prepared' AND NEW.recovery_retry_at IS DISTINCT FROM c.url_expires_at THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL preparation lasts until URL expiry';
  END IF;
  IF OLD.write_phase='settled' AND (NEW.write_phase,NEW.status,NEW.etag,NEW.error_code,NEW.version_id) IS DISTINCT FROM (OLD.write_phase,OLD.status,OLD.etag,OLD.error_code,OLD.version_id) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL terminal result is immutable';
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION protect_object_url_write() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE c object_storage_s3_credentials;
BEGIN
 IF TG_OP='UPDATE' THEN
  SELECT * INTO c FROM object_storage_s3_credentials WHERE id::text=OLD.subject_id AND url_request IS NOT NULL;
 ELSE
  SELECT * INTO c FROM object_storage_s3_credentials WHERE id::text=NEW.subject_id AND url_request IS NOT NULL;
 END IF;
 IF NOT FOUND THEN RETURN NEW; END IF;
 IF c.id::text<>NEW.subject_id OR c.url_receipt_id IS NULL OR c.url_receipt_id<>NEW.id OR c.account_id<>NEW.account_id OR c.bucket_id<>NEW.bucket_id OR NEW.origin<>'gateway' OR NEW.route_id IS NOT NULL OR
  NEW.object_key<>c.url_request->>'key' OR NEW.bytes<>(c.url_request->>'size_bytes')::bigint OR
  NEW.content_type<>coalesce(c.url_request->>'content_type','') OR
  coalesce(NEW.encryption_snapshot->'selection','{}')<>coalesce(c.url_request->'encryption','{}') THEN
  RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL requires its bound write receipt';
 END IF;
 IF TG_OP='INSERT' THEN
  IF NEW.write_phase<>'prepared' OR NEW.status<>'pending' THEN RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL requires a prepared write'; END IF;
  NEW.recovery_retry_at:=c.url_expires_at;
 ELSE
  IF (NEW.id,NEW.account_id,NEW.app_id,NEW.bucket_id,NEW.subject_id,NEW.object_key,NEW.bytes,NEW.content_type,NEW.origin,NEW.encryption_snapshot) IS DISTINCT FROM
   (OLD.id,OLD.account_id,OLD.app_id,OLD.bucket_id,OLD.subject_id,OLD.object_key,OLD.bytes,OLD.content_type,OLD.origin,OLD.encryption_snapshot) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL write identity is immutable';
  END IF;
  IF (OLD.write_phase='dispatched' AND NEW.write_phase NOT IN ('dispatched','settled')) OR (OLD.write_phase='prepared' AND NEW.write_phase NOT IN ('prepared','dispatched','settled')) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL write phases cannot rewind';
  END IF;
  IF NEW.write_phase='dispatched' AND OLD.write_phase<>'dispatched' AND
   (OLD.write_phase<>'prepared' OR c.status<>'active' OR NOT object_url_issuer_live(c.account_id,c.bucket_id,c.url_api_key_id,c.permission,c.url_expires_at)) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL dispatch authority expired or revoked';
  END IF;
  IF OLD.write_phase='prepared' AND NEW.write_phase='prepared' AND NEW.recovery_retry_at IS DISTINCT FROM c.url_expires_at THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL preparation lasts until URL expiry';
  END IF;
  IF OLD.write_phase='settled' AND (NEW.write_phase,NEW.status,NEW.etag,NEW.error_code,NEW.version_id) IS DISTINCT FROM (OLD.write_phase,OLD.status,OLD.etag,OLD.error_code,OLD.version_id) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_url_capability_fenced',MESSAGE='Signed URL terminal result is immutable';
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

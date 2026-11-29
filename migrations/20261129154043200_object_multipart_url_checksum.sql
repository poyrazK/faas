-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Expand the active validator in place. All pre-existing URL descriptors
-- retain their original validation without rewriting the credential table.
-- +goose StatementBegin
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
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_storage_s3_credentials WHERE url_request #> '{multipart,checksum_sha256}' IS NOT NULL) THEN
  RAISE EXCEPTION 'Cannot discard persisted multipart checksum authority';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
BEGIN
 IF NOT coalesce(valid_object_versioned_url_request(r-ARRAY['if_match','if_none_match']),false) OR octet_length(r::text)>32768 THEN RETURN false; END IF;
 IF NOT (r ? 'if_match' OR r ? 'if_none_match') THEN RETURN true; END IF;
 IF r->>'method'<>'PUT' OR r ? 'multipart' OR r ? 'if_match' AND r ? 'if_none_match' THEN RETURN false; END IF;
 IF r ? 'if_match' AND (jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match') NOT BETWEEN 1 AND 256 OR (r->>'if_match') ~ '[\x01-\x1f\x7f]') THEN RETURN false; END IF;
 IF r ? 'if_none_match' AND (jsonb_typeof(r->'if_none_match') IS DISTINCT FROM 'string' OR r->>'if_none_match'<>'*') THEN RETURN false; END IF;
 RETURN true;
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

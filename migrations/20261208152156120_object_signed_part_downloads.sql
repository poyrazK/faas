-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- Keep Job proof validation independent of the part-download options.
CREATE OR REPLACE FUNCTION valid_object_job_artifact_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE job_artifact jsonb := r->'job_artifact';
BEGIN
 IF r->>'method' IS DISTINCT FROM 'GET' OR
   jsonb_typeof(job_artifact) IS DISTINCT FROM 'object' OR job_artifact-ARRAY['size_bytes','sha256']<>'{}'::jsonb OR
   jsonb_typeof(job_artifact->'size_bytes') IS DISTINCT FROM 'number' OR
   (job_artifact->>'size_bytes') COLLATE "C" !~ '^(0|[1-9][0-9]{0,7})$' OR
   (job_artifact->>'size_bytes')::bigint>67108864 OR
   jsonb_typeof(job_artifact->'sha256') IS DISTINCT FROM 'string' OR
   (job_artifact->>'sha256') COLLATE "C" !~ '^[0-9a-f]{64}$' THEN RETURN false; END IF;
 RETURN coalesce(valid_object_versioned_url_request(r-'job_artifact'),false);
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;

CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE part_checksum jsonb := r #> '{multipart,checksum_sha256}';
        resume jsonb;
        part jsonb;
        part_offset bigint;
        part_size bigint;
        object_size bigint;
BEGIN
 IF octet_length(r::text)>32768 THEN RETURN false; END IF;
 IF r ? 'job_artifact' THEN RETURN valid_object_job_artifact_url_request(r); END IF;
 IF r ? 'part_number' OR r ? 'download_part' THEN
  part:=r->'download_part';
  IF r->>'method' IS DISTINCT FROM 'GET' OR
   r ?| ARRAY['version_id','if_none_match','multipart','checksum_sha256','verify_multipart','resume_range'] OR
   (r ? 'checksum_mode' AND r->>'checksum_mode' IS DISTINCT FROM 'ENABLED') OR
   jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match')>256 OR
   (r->>'if_match') COLLATE "C" !~ '^"[!#-~]+"$' OR
   jsonb_typeof(r->'part_number') IS DISTINCT FROM 'number' OR (r->>'part_number') !~ '^[1-9][0-9]{0,4}$' OR
   (r->>'part_number')::integer>10000 OR
   jsonb_typeof(part) IS DISTINCT FROM 'object' OR part-ARRAY['offset','size_bytes','object_size_bytes','parts_count']<>'{}' OR
   jsonb_typeof(part->'offset') IS DISTINCT FROM 'number' OR (part->>'offset') !~ '^(0|[1-9][0-9]{0,12})$' OR
   jsonb_typeof(part->'size_bytes') IS DISTINCT FROM 'number' OR (part->>'size_bytes') !~ '^(0|[1-9][0-9]{0,9})$' OR
   jsonb_typeof(part->'object_size_bytes') IS DISTINCT FROM 'number' OR (part->>'object_size_bytes') !~ '^(0|[1-9][0-9]{0,12})$' OR
   jsonb_typeof(part->'parts_count') IS DISTINCT FROM 'number' OR (part->>'parts_count') !~ '^[1-9][0-9]{0,4}$' OR
   (part->>'parts_count')::integer>10000 THEN RETURN false; END IF;
  part_offset:=(part->>'offset')::bigint;
  part_size:=(part->>'size_bytes')::bigint;
  object_size:=(part->>'object_size_bytes')::bigint;
  IF part_size>5368709120 OR object_size>5497558138880 OR part_offset+part_size>object_size OR
   (part_size=0 AND (part_offset<>0 OR object_size<>0)) THEN RETURN false; END IF;
  RETURN coalesce(valid_object_versioned_url_request(r-ARRAY['part_number','download_part','if_match','checksum_mode']),false);
 END IF;
 IF r ? 'resume_range' THEN
  resume:=r->'resume_range';
  IF r->'verify_multipart' IS DISTINCT FROM 'true'::jsonb OR jsonb_typeof(resume) IS DISTINCT FROM 'object' OR
   resume-ARRAY['offset','size_bytes']<>'{}' OR jsonb_typeof(resume->'offset') IS DISTINCT FROM 'number' OR
   jsonb_typeof(resume->'size_bytes') IS DISTINCT FROM 'number' OR (resume->>'offset') !~ '^[1-9][0-9]*$' OR
   (resume->>'size_bytes') !~ '^[1-9][0-9]*$' OR (resume->>'offset')::bigint >= (resume->>'size_bytes')::bigint OR
   (resume->>'size_bytes')::bigint>5497558138880 THEN RETURN false; END IF;
  r:=r-'resume_range';
 END IF;
 IF r ? 'verify_multipart' AND (r->'verify_multipart' IS DISTINCT FROM 'true'::jsonb OR
  r->>'checksum_mode' IS DISTINCT FROM 'ENABLED') THEN RETURN false; END IF;
 r:=r-'verify_multipart';
 IF r ? 'checksum_mode' THEN
  IF r->>'method' IS DISTINCT FROM 'GET' OR r->>'checksum_mode' IS DISTINCT FROM 'ENABLED' OR
   r ? 'multipart' OR r ? 'checksum_sha256' OR r ? 'if_none_match' THEN RETURN false; END IF;
  IF r ? 'version_id' THEN
   IF r ? 'if_match' THEN RETURN false; END IF;
  ELSIF jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match')>256 OR
   (r->>'if_match') COLLATE "C" !~ '^"[!#-~]+"$' THEN RETURN false;
  END IF;
  RETURN coalesce(valid_object_versioned_url_request(r-ARRAY['checksum_mode','if_match']),false);
 END IF;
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
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_storage_s3_credentials WHERE url_request ?| ARRAY['part_number','download_part']) THEN
  RAISE EXCEPTION 'Cannot discard persisted signed part-download authority';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE part_checksum jsonb := r #> '{multipart,checksum_sha256}';
        resume jsonb;
        job_artifact jsonb;
BEGIN
 IF octet_length(r::text)>32768 THEN RETURN false; END IF;
 -- Job proofs are exact-key, whole-object reads, not client checksum or
 -- multipart capabilities. Retain the existing validation for the request.
 IF r ? 'job_artifact' THEN
  job_artifact:=r->'job_artifact';
  IF r->>'method' IS DISTINCT FROM 'GET' OR r ?| ARRAY['multipart','checksum_mode','verify_multipart','resume_range'] OR
   jsonb_typeof(job_artifact) IS DISTINCT FROM 'object' OR job_artifact-ARRAY['size_bytes','sha256']<>'{}'::jsonb OR
   jsonb_typeof(job_artifact->'size_bytes') IS DISTINCT FROM 'number' OR
   (job_artifact->>'size_bytes') COLLATE "C" !~ '^(0|[1-9][0-9]{0,7})$' OR
   (job_artifact->>'size_bytes')::bigint>67108864 OR
   jsonb_typeof(job_artifact->'sha256') IS DISTINCT FROM 'string' OR
   (job_artifact->>'sha256') COLLATE "C" !~ '^[0-9a-f]{64}$' THEN RETURN false; END IF;
  r:=r-'job_artifact';
 END IF;
 IF r ? 'resume_range' THEN
  resume:=r->'resume_range';
  IF r->'verify_multipart' IS DISTINCT FROM 'true'::jsonb OR jsonb_typeof(resume) IS DISTINCT FROM 'object' OR
   resume-ARRAY['offset','size_bytes']<>'{}' OR jsonb_typeof(resume->'offset') IS DISTINCT FROM 'number' OR
   jsonb_typeof(resume->'size_bytes') IS DISTINCT FROM 'number' OR (resume->>'offset') !~ '^[1-9][0-9]*$' OR
   (resume->>'size_bytes') !~ '^[1-9][0-9]*$' OR (resume->>'offset')::bigint >= (resume->>'size_bytes')::bigint OR
   (resume->>'size_bytes')::bigint>5497558138880 THEN RETURN false; END IF;
  r:=r-'resume_range';
 END IF;
 IF r ? 'verify_multipart' AND (r->'verify_multipart' IS DISTINCT FROM 'true'::jsonb OR
  r->>'checksum_mode' IS DISTINCT FROM 'ENABLED') THEN RETURN false; END IF;
 r:=r-'verify_multipart';
 IF r ? 'checksum_mode' THEN
  IF r->>'method' IS DISTINCT FROM 'GET' OR r->>'checksum_mode' IS DISTINCT FROM 'ENABLED' OR
   r ? 'multipart' OR r ? 'checksum_sha256' OR r ? 'if_none_match' THEN RETURN false; END IF;
  IF r ? 'version_id' THEN
   IF r ? 'if_match' THEN RETURN false; END IF;
  ELSIF jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match')>256 OR
   (r->>'if_match') COLLATE "C" !~ '^"[!#-~]+"$' THEN RETURN false;
  END IF;
  RETURN coalesce(valid_object_versioned_url_request(r-ARRAY['checksum_mode','if_match']),false);
 END IF;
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
DROP FUNCTION valid_object_job_artifact_url_request(jsonb);
-- +goose StatementEnd

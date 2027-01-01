-- filename: 20270101204959100_object_signed_conditional_reads.sql
-- migration-compat: expand
-- A signed GET may name the ETag it expects without asking for a checksum:
-- the API accepted that request and the grant's check then refused it
-- (prod hunt r165).

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE part_checksum jsonb := r #> '{multipart,checksum_sha256}';
        resume jsonb;
        part jsonb;
        part_resume jsonb := r->'part_resume_range';
        single_use boolean := r->'single_use_download' IS NOT DISTINCT FROM 'true'::jsonb;
        part_offset bigint;
        part_size bigint;
        object_size bigint;
BEGIN
 IF octet_length(r::text)>32768 THEN RETURN false; END IF;
 IF r ? 'job_artifact' THEN RETURN valid_object_job_artifact_url_request(r); END IF;
 IF r ? 'single_use_download' THEN
  IF r->'single_use_download' IS DISTINCT FROM 'true'::jsonb OR
   NOT (r ?& ARRAY['part_number','download_part']) OR
   coalesce(r #>> '{download_part,size_bytes}', '0') = '0' THEN RETURN false; END IF;
  r:=r-'single_use_download';
 END IF;
 IF r ? 'part_number' OR r ? 'download_part' OR part_resume IS NOT NULL THEN
  part:=r->'download_part';
  IF r->>'method' IS DISTINCT FROM 'GET' OR
   r ?| ARRAY['if_none_match','multipart','checksum_sha256','verify_multipart','resume_range'] OR
   (r ? 'checksum_mode' AND r->>'checksum_mode' IS DISTINCT FROM 'ENABLED') OR
   ((r ? 'version_id') AND (r ? 'if_match')) OR
   (NOT (r ? 'version_id') AND (
    jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match')>256 OR
    (r->>'if_match') COLLATE "C" !~ '^"[!#-~]+"$')) OR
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
  IF part_resume IS NOT NULL AND (
   NOT single_use OR r ? 'checksum_mode' OR (r->>'part_number')::integer > (part->>'parts_count')::integer OR
   jsonb_typeof(part_resume) IS DISTINCT FROM 'object' OR part_resume-ARRAY['start','end']<>'{}' OR
   jsonb_typeof(part_resume->'start') IS DISTINCT FROM 'number' OR (part_resume->>'start') !~ '^[1-9][0-9]{0,12}$' OR
   jsonb_typeof(part_resume->'end') IS DISTINCT FROM 'number' OR (part_resume->>'end') !~ '^[1-9][0-9]{0,12}$' OR
   (part_resume->>'start')::bigint <= part_offset OR (part_resume->>'start')::bigint > (part_resume->>'end')::bigint OR
   (part_resume->>'end')::bigint <> part_offset+part_size-1) THEN RETURN false; END IF;
  RETURN coalesce(valid_object_versioned_url_request(r-ARRAY['part_number','download_part','if_match','checksum_mode','part_resume_range']),false);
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
 IF r->>'method'='GET' THEN
  RETURN NOT (r ?| ARRAY['if_none_match','multipart','version_id']) AND
   jsonb_typeof(r->'if_match') IS NOT DISTINCT FROM 'string' AND octet_length(r->>'if_match')<=256 AND
   (r->>'if_match') COLLATE "C" ~ '^"[!#-~]+"$';
 END IF;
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
CREATE OR REPLACE FUNCTION valid_object_conditional_url_request(r jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE part_checksum jsonb := r #> '{multipart,checksum_sha256}';
        resume jsonb;
        part jsonb;
        part_resume jsonb := r->'part_resume_range';
        single_use boolean := r->'single_use_download' IS NOT DISTINCT FROM 'true'::jsonb;
        part_offset bigint;
        part_size bigint;
        object_size bigint;
BEGIN
 IF octet_length(r::text)>32768 THEN RETURN false; END IF;
 IF r ? 'job_artifact' THEN RETURN valid_object_job_artifact_url_request(r); END IF;
 IF r ? 'single_use_download' THEN
  IF r->'single_use_download' IS DISTINCT FROM 'true'::jsonb OR
   NOT (r ?& ARRAY['part_number','download_part']) OR
   coalesce(r #>> '{download_part,size_bytes}', '0') = '0' THEN RETURN false; END IF;
  r:=r-'single_use_download';
 END IF;
 IF r ? 'part_number' OR r ? 'download_part' OR part_resume IS NOT NULL THEN
  part:=r->'download_part';
  IF r->>'method' IS DISTINCT FROM 'GET' OR
   r ?| ARRAY['if_none_match','multipart','checksum_sha256','verify_multipart','resume_range'] OR
   (r ? 'checksum_mode' AND r->>'checksum_mode' IS DISTINCT FROM 'ENABLED') OR
   ((r ? 'version_id') AND (r ? 'if_match')) OR
   (NOT (r ? 'version_id') AND (
    jsonb_typeof(r->'if_match') IS DISTINCT FROM 'string' OR octet_length(r->>'if_match')>256 OR
    (r->>'if_match') COLLATE "C" !~ '^"[!#-~]+"$')) OR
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
  IF part_resume IS NOT NULL AND (
   NOT single_use OR r ? 'checksum_mode' OR (r->>'part_number')::integer > (part->>'parts_count')::integer OR
   jsonb_typeof(part_resume) IS DISTINCT FROM 'object' OR part_resume-ARRAY['start','end']<>'{}' OR
   jsonb_typeof(part_resume->'start') IS DISTINCT FROM 'number' OR (part_resume->>'start') !~ '^[1-9][0-9]{0,12}$' OR
   jsonb_typeof(part_resume->'end') IS DISTINCT FROM 'number' OR (part_resume->>'end') !~ '^[1-9][0-9]{0,12}$' OR
   (part_resume->>'start')::bigint <= part_offset OR (part_resume->>'start')::bigint > (part_resume->>'end')::bigint OR
   (part_resume->>'end')::bigint <> part_offset+part_size-1) THEN RETURN false; END IF;
  RETURN coalesce(valid_object_versioned_url_request(r-ARRAY['part_number','download_part','if_match','checksum_mode','part_resume_range']),false);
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

-- migration-compat: expand
-- Preserve listing and write evidence while admitting revision-pinned reads of
-- an approved restored object. Candidate graph canaries cannot qualify this
-- object requirement with their ordinary storage operation receipts.
-- Add and validate the wider check before retiring the previous one. Validation
-- scans existing receipts without blocking app task writes.
-- +goose NO TRANSACTION

-- +goose Up
-- +goose StatementBegin
DO $restore_check$
BEGIN
 SET LOCAL lock_timeout = '5s';
 IF NOT EXISTS (
  SELECT 1 FROM pg_constraint
  WHERE conrelid = 'app_tasks'::regclass AND conname = 'app_tasks_binding_verification_check_v2'
 ) THEN
ALTER TABLE app_tasks ADD CONSTRAINT app_tasks_binding_verification_check_v2 CHECK (CASE
    WHEN ((binding_verification ->> 'type'::text) = 'object_storage_restore'::text) THEN COALESCE(((jsonb_typeof(binding_verification) = 'object'::text)
        AND ((binding_verification ->> 'binding'::text) = command[2])
        AND ((binding_verification ->> 'binding'::text) ~ '^[A-Z][A-Z0-9_]{0,47}$'::text)
        AND ((binding_verification ->> 'revision'::text) ~ '^[a-f0-9]{64}$'::text)
        AND ((binding_verification ->> 'restored_object_fingerprint'::text) ~ '^[a-f0-9]{64}$'::text)
        AND ((binding_verification ->> 'restored_object_sha256'::text) = command[7])
        AND ((binding_verification ->> 'restored_object_sha256'::text) ~ '^[A-Za-z0-9+/]{43}=$'::text)
        AND (NOT (binding_verification ?| ARRAY['managed_service'::text, 'target_deployment_id'::text, 'outbound_probe'::text, 'object_storage_mode'::text]))
        AND (cardinality(command) = 7)
        AND (command[1] = '__gregale_object_storage_binding_probe_v1__'::text)
        AND (NOT command_shell) AND (kind = 'manual'::text)), false)
    ELSE (((binding_verification IS NULL) OR COALESCE(((jsonb_typeof(binding_verification) = 'object'::text) AND (binding_verification ?& ARRAY['type'::text, 'binding'::text, 'revision'::text]) AND ((binding_verification ->> 'type'::text) = ANY (ARRAY['service'::text, 'postgres'::text, 'object_storage'::text, 'outbound'::text])) AND ((NOT (binding_verification ? 'object_storage_mode'::text)) OR ((binding_verification ->> 'object_storage_mode'::text) = ''::text) OR (((binding_verification ->> 'type'::text) = 'object_storage'::text) AND ((binding_verification ->> 'object_storage_mode'::text) = ANY (ARRAY['write'::text, 'read_write'::text])) AND ((binding_verification ->> 'object_storage_mode'::text) = command[3]))) AND ((binding_verification ->> 'binding'::text) = command[2]) AND ((binding_verification ->> 'revision'::text) ~ '^[a-f0-9]{64}$'::text) AND (cardinality(command) =
CASE
    WHEN (((binding_verification ->> 'type'::text) = 'outbound'::text) OR ((binding_verification ->> 'object_storage_mode'::text) = ANY (ARRAY['write'::text, 'read_write'::text])) OR (COALESCE((binding_verification ->> 'target_deployment_id'::text), ''::text) <> ''::text)) THEN 3
    ELSE 2
END) AND (NOT command_shell) AND (kind = 'manual'::text) AND (command[1] =
CASE (binding_verification ->> 'type'::text)
    WHEN 'service'::text THEN
    CASE
        WHEN (COALESCE((binding_verification ->> 'target_deployment_id'::text), ''::text) <> ''::text) THEN '__gregale_service_binding_probe_v2__'::text
        ELSE '__gregale_service_binding_probe_v1__'::text
    END
    WHEN 'postgres'::text THEN '__gregale_postgres_binding_probe_v1__'::text
    WHEN 'object_storage'::text THEN
    CASE
        WHEN ((binding_verification ->> 'object_storage_mode'::text) = ANY (ARRAY['write'::text, 'read_write'::text])) THEN '__gregale_object_storage_binding_probe_v2__'::text
        ELSE '__gregale_object_storage_binding_probe_v1__'::text
    END
    ELSE '__gregale_outbound_binding_probe_v1__'::text
END)), false)) AND ((binding_verification IS NULL) OR (COALESCE((binding_verification ->> 'target_deployment_id'::text), ''::text) = ''::text) OR COALESCE((((binding_verification ->> 'type'::text) = 'service'::text) AND ((binding_verification ->> 'target_deployment_id'::text) ~ '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'::text) AND ((binding_verification ->> 'target_deployment_id'::text) = command[3])), false)))
END) NOT VALID;
 END IF;
END
$restore_check$;
-- +goose StatementEnd

ALTER TABLE app_tasks VALIDATE CONSTRAINT app_tasks_binding_verification_check_v2;

-- +goose StatementBegin
DO $$
BEGIN
 SET LOCAL lock_timeout = '5s';
 ALTER TABLE app_tasks DROP CONSTRAINT IF EXISTS app_tasks_binding_verification_check;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION valid_object_storage_release_requirements(requirements jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE AS $_$
DECLARE entry record; count integer:=0;
BEGIN
 IF requirements IS NULL OR jsonb_typeof(requirements)<>'object' THEN RETURN false; END IF;
 FOR entry IN SELECT key,value FROM jsonb_each(requirements) LOOP
  count:=count+1;
  IF count>32 OR entry.key !~ '^[A-Z][A-Z0-9_]{0,47}$'
   OR jsonb_typeof(entry.value)<>'string' OR (entry.value #>> '{}' NOT IN ('read','write','read_write')
   AND entry.value #>> '{}' !~ '^restored:[0-9a-f]{64}:[1-9][0-9]{0,11}$') THEN RETURN false; END IF;
 END LOOP;
 RETURN true;
END $_$;

CREATE OR REPLACE FUNCTION environment_object_storage_mode_covers(have text, need text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
 SELECT coalesce(need,'')='' OR (need IN ('read','write','read_write') AND (have=need OR have='read_write'));
$$;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $restore_rollback$
BEGIN
 SET LOCAL lock_timeout = '5s';
 LOCK TABLE app_binding_release_policies, app_tasks IN ACCESS EXCLUSIVE MODE;
 IF EXISTS(SELECT 1 FROM app_binding_release_policies p,
   LATERAL jsonb_each_text(p.object_storage_requirements) entry WHERE entry.value LIKE 'restored:%')
 OR EXISTS(SELECT 1 FROM app_tasks WHERE binding_verification->>'type'='object_storage_restore') THEN
  RAISE EXCEPTION 'clear restored-object requirements and retire their task receipts before rollback' USING ERRCODE='23514',CONSTRAINT='restored_object_release_rollback';
 END IF;

CREATE OR REPLACE FUNCTION valid_object_storage_release_requirements(requirements jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE AS $_$
DECLARE entry record; count integer:=0;
BEGIN
 IF requirements IS NULL OR jsonb_typeof(requirements)<>'object' THEN RETURN false; END IF;
 FOR entry IN SELECT key,value FROM jsonb_each(requirements) LOOP
  count:=count+1;
  IF count>32 OR entry.key !~ '^[A-Z][A-Z0-9_]{0,47}$'
   OR jsonb_typeof(entry.value)<>'string' OR entry.value #>> '{}' NOT IN ('read','write','read_write') THEN RETURN false; END IF;
 END LOOP;
 RETURN true;
END $_$;

CREATE OR REPLACE FUNCTION environment_object_storage_mode_covers(have text, need text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
 SELECT coalesce(need,'')='' OR have=need OR have='read_write';
$$;

ALTER TABLE app_tasks DROP CONSTRAINT IF EXISTS app_tasks_binding_verification_check;
ALTER TABLE app_tasks DROP CONSTRAINT IF EXISTS app_tasks_binding_verification_check_v2;
ALTER TABLE app_tasks ADD CONSTRAINT app_tasks_binding_verification_check CHECK ((((binding_verification IS NULL) OR COALESCE(((jsonb_typeof(binding_verification) = 'object'::text) AND (binding_verification ?& ARRAY['type'::text, 'binding'::text, 'revision'::text]) AND ((binding_verification ->> 'type'::text) = ANY (ARRAY['service'::text, 'postgres'::text, 'object_storage'::text, 'outbound'::text])) AND ((NOT (binding_verification ? 'object_storage_mode'::text)) OR ((binding_verification ->> 'object_storage_mode'::text) = ''::text) OR (((binding_verification ->> 'type'::text) = 'object_storage'::text) AND ((binding_verification ->> 'object_storage_mode'::text) = ANY (ARRAY['write'::text, 'read_write'::text])) AND ((binding_verification ->> 'object_storage_mode'::text) = command[3]))) AND ((binding_verification ->> 'binding'::text) = command[2]) AND ((binding_verification ->> 'revision'::text) ~ '^[a-f0-9]{64}$'::text) AND (cardinality(command) =
CASE
    WHEN (((binding_verification ->> 'type'::text) = 'outbound'::text) OR ((binding_verification ->> 'object_storage_mode'::text) = ANY (ARRAY['write'::text, 'read_write'::text])) OR (COALESCE((binding_verification ->> 'target_deployment_id'::text), ''::text) <> ''::text)) THEN 3
    ELSE 2
END) AND (NOT command_shell) AND (kind = 'manual'::text) AND (command[1] =
CASE (binding_verification ->> 'type'::text)
    WHEN 'service'::text THEN
    CASE
        WHEN (COALESCE((binding_verification ->> 'target_deployment_id'::text), ''::text) <> ''::text) THEN '__gregale_service_binding_probe_v2__'::text
        ELSE '__gregale_service_binding_probe_v1__'::text
    END
    WHEN 'postgres'::text THEN '__gregale_postgres_binding_probe_v1__'::text
    WHEN 'object_storage'::text THEN
    CASE
        WHEN ((binding_verification ->> 'object_storage_mode'::text) = ANY (ARRAY['write'::text, 'read_write'::text])) THEN '__gregale_object_storage_binding_probe_v2__'::text
        ELSE '__gregale_object_storage_binding_probe_v1__'::text
    END
    ELSE '__gregale_outbound_binding_probe_v1__'::text
END)), false)) AND ((binding_verification IS NULL) OR (COALESCE((binding_verification ->> 'target_deployment_id'::text), ''::text) = ''::text) OR COALESCE((((binding_verification ->> 'type'::text) = 'service'::text) AND ((binding_verification ->> 'target_deployment_id'::text) ~ '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'::text) AND ((binding_verification ->> 'target_deployment_id'::text) = command[3])), false)))) NOT VALID;
END
$restore_rollback$;
-- +goose StatementEnd

ALTER TABLE app_tasks VALIDATE CONSTRAINT app_tasks_binding_verification_check;

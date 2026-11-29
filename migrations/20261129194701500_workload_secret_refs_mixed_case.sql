-- migration-compat: expand
-- ADR-20261128195037 §1.1: Git-reviewed workload secret references take the
-- mixed-case key shape sealed secrets now accept (20261129194701100), so a
-- reviewed candidate that references a mixed-case secret validates.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION environment_workload_candidate_secret_refs_valid(input_value jsonb, target_app uuid, target_scope text, desired_refs jsonb) RETURNS boolean
    LANGUAGE plpgsql STABLE
    AS $_$
DECLARE frozen_refs jsonb; reviewed_refs jsonb;
BEGIN
 frozen_refs:=coalesce(input_value->'secret_refs','{}'::jsonb);
 reviewed_refs:=coalesce(desired_refs,'{}'::jsonb);
 IF jsonb_typeof(frozen_refs)<>'object' OR jsonb_typeof(reviewed_refs)<>'object' OR
    jsonb_typeof(coalesce(input_value->'variables','{}'::jsonb))<>'object' OR
    jsonb_typeof(coalesce(input_value->'service_bindings','{}'::jsonb))<>'object' THEN
  RETURN false;
 END IF;
 IF frozen_refs IS DISTINCT FROM reviewed_refs OR
    frozen_refs IS DISTINCT FROM environment_scoped_secret_refs(target_app,target_scope) THEN
  RETURN false;
 END IF;
 IF EXISTS(SELECT 1 FROM jsonb_each_text(frozen_refs) entry
   WHERE entry.key !~ '^[A-Za-z][A-Za-z0-9_]{0,127}$' OR entry.value !~ '^secret:[A-Za-z][A-Za-z0-9_]{0,127}$') OR
    EXISTS(SELECT 1 FROM jsonb_object_keys(frozen_refs) secret_key(key)
      JOIN jsonb_object_keys(coalesce(input_value->'variables','{}'::jsonb)) variable_key(key) USING(key)) OR
    EXISTS(SELECT 1 FROM jsonb_object_keys(frozen_refs) secret_key(key)
      JOIN jsonb_each(coalesce(input_value->'service_bindings','{}'::jsonb)) binding ON binding.value->>'env_key'=secret_key.key) THEN
  RETURN false;
 END IF;
 RETURN true;
END $_$;


-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION environment_workload_candidate_secret_refs_valid(input_value jsonb, target_app uuid, target_scope text, desired_refs jsonb) RETURNS boolean
    LANGUAGE plpgsql STABLE
    AS $_$
DECLARE frozen_refs jsonb; reviewed_refs jsonb;
BEGIN
 frozen_refs:=coalesce(input_value->'secret_refs','{}'::jsonb);
 reviewed_refs:=coalesce(desired_refs,'{}'::jsonb);
 IF jsonb_typeof(frozen_refs)<>'object' OR jsonb_typeof(reviewed_refs)<>'object' OR
    jsonb_typeof(coalesce(input_value->'variables','{}'::jsonb))<>'object' OR
    jsonb_typeof(coalesce(input_value->'service_bindings','{}'::jsonb))<>'object' THEN
  RETURN false;
 END IF;
 IF frozen_refs IS DISTINCT FROM reviewed_refs OR
    frozen_refs IS DISTINCT FROM environment_scoped_secret_refs(target_app,target_scope) THEN
  RETURN false;
 END IF;
 IF EXISTS(SELECT 1 FROM jsonb_each_text(frozen_refs) entry
   WHERE entry.key !~ '^[A-Z][A-Z0-9_]{0,127}$' OR entry.value !~ '^secret:[A-Z][A-Z0-9_]{0,127}$') OR
    EXISTS(SELECT 1 FROM jsonb_object_keys(frozen_refs) secret_key(key)
      JOIN jsonb_object_keys(coalesce(input_value->'variables','{}'::jsonb)) variable_key(key) USING(key)) OR
    EXISTS(SELECT 1 FROM jsonb_object_keys(frozen_refs) secret_key(key)
      JOIN jsonb_each(coalesce(input_value->'service_bindings','{}'::jsonb)) binding ON binding.value->>'env_key'=secret_key.key) THEN
  RETURN false;
 END IF;
 RETURN true;
END $_$;


-- +goose StatementEnd

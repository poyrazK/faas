-- filename: 20261223131437417_build_secret_runtime_freshness.sql
-- migration-compat: expand
-- A build-only secret is never delivered to a workload (ADR-20261209114649),
-- so a runtime receipt never lists it. The freshness check counted it as
-- missing, discarded every new snapshot of the app and its deploy never
-- finished. It now leaves build-only secrets out of what it expects, and reads
-- an environment reference that names one as a suppressed key: the wake leaves
-- that key unset. The previous release gets the same answer for every app
-- without a build-only secret.

-- +goose Up
-- +goose StatementBegin
DO $patch$
DECLARE
  definition text;
  old_managed constant text := $f$ WITH managed AS (SELECT environment_scoped_secret_refs(target_app,target_scope) AS refs),
 suppressed AS (SELECT environment_scoped_secret_suppressions(target_app,target_scope) AS keys),$f$;
  new_managed constant text := $f$ WITH intent AS (
  SELECT r.key,r.value,EXISTS (SELECT 1 FROM app_secrets s WHERE s.app_id=target_app AND s.scope=target_scope
   AND s.secret_class='build' AND r.value=to_jsonb('secret:'||s.key)) AS withheld
  FROM jsonb_each(environment_scoped_secret_refs(target_app,target_scope)) r
 ),
 managed AS (SELECT coalesce(jsonb_object_agg(i.key,i.value) FILTER (WHERE NOT i.withheld),'{}'::jsonb) AS refs FROM intent i),
 suppressed AS (SELECT environment_scoped_secret_suppressions(target_app,target_scope)
  ||coalesce(array_agg(i.key) FILTER (WHERE i.withheld),ARRAY[]::text[]) AS keys FROM intent i),$f$;
  old_eligible constant text := $f$  WHERE s.app_id=target_app AND s.scope=target_scope AND
   (s.managed_postgres_binding_id IS NULL$f$;
  new_eligible constant text := $f$  WHERE s.app_id=target_app AND s.scope=target_scope AND s.secret_class<>'build' AND
   (s.managed_postgres_binding_id IS NULL$f$;
BEGIN
  SET LOCAL lock_timeout = '5s';
  SELECT pg_get_functiondef('environment_runtime_inputs_fresh(uuid,text,timestamptz,jsonb,jsonb,boolean,jsonb,jsonb)'::regprocedure) INTO definition;
  IF position(new_managed IN definition)>0 AND position(new_eligible IN definition)>0 THEN
    RETURN;
  END IF;
  IF position(old_managed IN definition)=0 OR position(old_eligible IN definition)=0 THEN
    RAISE EXCEPTION 'unexpected secret selection in environment_runtime_inputs_fresh';
  END IF;
  EXECUTE replace(replace(definition,old_managed,new_managed),old_eligible,new_eligible);
END
$patch$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $patch$
DECLARE
  definition text;
  old_managed constant text := $f$ WITH intent AS (
  SELECT r.key,r.value,EXISTS (SELECT 1 FROM app_secrets s WHERE s.app_id=target_app AND s.scope=target_scope
   AND s.secret_class='build' AND r.value=to_jsonb('secret:'||s.key)) AS withheld
  FROM jsonb_each(environment_scoped_secret_refs(target_app,target_scope)) r
 ),
 managed AS (SELECT coalesce(jsonb_object_agg(i.key,i.value) FILTER (WHERE NOT i.withheld),'{}'::jsonb) AS refs FROM intent i),
 suppressed AS (SELECT environment_scoped_secret_suppressions(target_app,target_scope)
  ||coalesce(array_agg(i.key) FILTER (WHERE i.withheld),ARRAY[]::text[]) AS keys FROM intent i),$f$;
  new_managed constant text := $f$ WITH managed AS (SELECT environment_scoped_secret_refs(target_app,target_scope) AS refs),
 suppressed AS (SELECT environment_scoped_secret_suppressions(target_app,target_scope) AS keys),$f$;
  old_eligible constant text := $f$  WHERE s.app_id=target_app AND s.scope=target_scope AND s.secret_class<>'build' AND
   (s.managed_postgres_binding_id IS NULL$f$;
  new_eligible constant text := $f$  WHERE s.app_id=target_app AND s.scope=target_scope AND
   (s.managed_postgres_binding_id IS NULL$f$;
BEGIN
  SET LOCAL lock_timeout = '5s';
  SELECT pg_get_functiondef('environment_runtime_inputs_fresh(uuid,text,timestamptz,jsonb,jsonb,boolean,jsonb,jsonb)'::regprocedure) INTO definition;
  IF position(new_managed IN definition)>0 AND position(new_eligible IN definition)>0 THEN
    RETURN;
  END IF;
  IF position(old_managed IN definition)=0 OR position(old_eligible IN definition)=0 THEN
    RAISE EXCEPTION 'unexpected secret selection in environment_runtime_inputs_fresh';
  END IF;
  EXECUTE replace(replace(definition,old_managed,new_managed),old_eligible,new_eligible);
END
$patch$;
-- +goose StatementEnd

-- migration-compat: expand
-- Store reviewed restore inputs privately on the scoped policy. A receipt
-- remains a read receipt for credential permissions and has a distinct exact
-- requirement for graph activation.
-- +goose Up
SET LOCAL lock_timeout='5s';

ALTER TABLE app_binding_release_policies ADD COLUMN IF NOT EXISTS environment_object_storage_probes jsonb DEFAULT '{}'::jsonb NOT NULL;
ALTER TABLE environment_qualification_object_storage_receipts ADD COLUMN IF NOT EXISTS restored_object_requirement text DEFAULT ''::text NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION environment_restored_object_deadline(requirement text) RETURNS timestamp with time zone
    LANGUAGE sql IMMUTABLE
    AS $$
 SELECT CASE WHEN requirement ~ '^restored:[0-9a-f]{64}:[1-9][0-9]{0,11}$'
   THEN to_timestamp(split_part(requirement,':',3)::double precision) END;
$$;

CREATE OR REPLACE FUNCTION guard_environment_qualification_object_storage_receipt() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP<>'INSERT' THEN
  IF TG_OP='DELETE' AND pg_trigger_depth()>1 THEN RETURN OLD; END IF;
  RAISE EXCEPTION 'candidate object storage receipts are immutable' USING ERRCODE='23514';
 END IF;
 IF NOT EXISTS(SELECT 1 FROM environment_workload_qualification_requests q
  JOIN environment_workload_graphs g ON g.id=q.graph_id
  JOIN project_environments e ON e.id=g.environment_id
  JOIN object_storage_s3_credentials c ON c.id=NEW.credential_id AND c.managed_app_id=q.app_id AND c.managed_scope=e.slug
  WHERE q.id=NEW.request_id AND q.attempt=NEW.attempt AND q.binding_context IS NOT NULL AND q.lease_until>clock_timestamp()
   AND c.status='active' AND c.rotation_parent_id IS NULL AND c.managed_prefix=NEW.prefix AND c.permission=NEW.permission
   AND environment_object_storage_mode_covers(c.permission,NEW.mode)
   AND CASE WHEN NEW.restored_object_requirement='' THEN
     environment_restored_object_deadline(q.binding_context->'policy'->'object_storage_requirements'->>NEW.prefix) IS NULL
    ELSE NEW.mode='read' AND environment_restored_object_deadline(NEW.restored_object_requirement)>clock_timestamp()
     AND q.binding_context->'policy'->'object_storage_requirements'->>NEW.prefix=NEW.restored_object_requirement
     AND jsonb_typeof(q.binding_context->'environment_object_storage_probes'->NEW.prefix)='object'
     AND EXISTS(SELECT 1 FROM app_binding_release_policies p WHERE p.app_id=q.app_id AND p.scope=e.slug AND p.mode='enforce'
      AND p.revision::text=q.binding_context->'policy'->>'revision'
      AND p.object_storage_requirements=q.binding_context->'policy'->'object_storage_requirements')
    END
   AND NOT EXISTS(SELECT 1 FROM object_storage_s3_credentials stage WHERE stage.rotation_parent_id=c.id AND stage.status='active')
   AND environment_binding_object_storage_deliveries(c.id,q.app_id,e.slug)=NEW.deliveries) THEN
  RAISE EXCEPTION 'candidate object storage receipt requires the current qualification lease and credential delivery' USING ERRCODE='23514',CONSTRAINT='binding_release_changed';
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION environment_binding_object_storage_deadline(q environment_workload_qualification_requests, release_scope text, requirements jsonb, max_age_seconds bigint, restored_instance uuid) RETURNS timestamp with time zone
    LANGUAGE plpgsql STABLE
    AS $$
DECLARE c object_storage_s3_credentials%ROWTYPE; receipt environment_qualification_object_storage_receipts%ROWTYPE;
 captured jsonb; restored jsonb; current_deliveries jsonb; required text; restored_until timestamptz; until_at timestamptz:='infinity';
BEGIN
 SELECT inputs->'secret_versions' INTO captured FROM environment_qualification_snapshot_receipts WHERE instance_id=q.reserved_instance_id;
 SELECT runtime_inputs->'secret_versions' INTO restored FROM environment_qualification_restore_receipts
  WHERE request_id=q.id AND attempt=q.attempt AND instance_id=restored_instance;
 IF EXISTS(SELECT 1 FROM jsonb_object_keys(coalesce(requirements,'{}'::jsonb)) k WHERE NOT EXISTS(SELECT 1 FROM object_storage_s3_credentials bound
  WHERE bound.managed_app_id=q.app_id AND bound.managed_scope=release_scope AND bound.managed_prefix=k AND bound.status='active' AND bound.rotation_parent_id IS NULL)) THEN RETURN NULL; END IF;
 FOR c IN SELECT * FROM object_storage_s3_credentials WHERE managed_app_id=q.app_id AND managed_scope=release_scope AND status='active' AND rotation_parent_id IS NULL ORDER BY id LOOP
  IF EXISTS(SELECT 1 FROM object_storage_s3_credentials stage WHERE stage.rotation_parent_id=c.id AND stage.status='active') THEN RETURN NULL; END IF;
  current_deliveries:=environment_binding_object_storage_deliveries(c.id,q.app_id,release_scope);
  SELECT * INTO receipt FROM environment_qualification_object_storage_receipts WHERE request_id=q.id AND attempt=q.attempt AND credential_id=c.id;
  required:=requirements->>c.managed_prefix;
  IF current_deliveries IS NULL OR receipt.request_id IS NULL OR receipt.recorded_at>clock_timestamp() OR
   receipt.prefix IS DISTINCT FROM c.managed_prefix OR receipt.permission IS DISTINCT FROM c.permission OR
   receipt.deliveries IS DISTINCT FROM current_deliveries OR NOT coalesce(captured,'{}'::jsonb) @> current_deliveries OR
   NOT coalesce(restored,'{}'::jsonb) @> current_deliveries THEN RETURN NULL; END IF;
  restored_until:=environment_restored_object_deadline(required);
  IF restored_until IS NOT NULL THEN
   IF receipt.restored_object_requirement IS DISTINCT FROM required OR receipt.mode<>'read' OR
    NOT environment_object_storage_mode_covers(c.permission,'read') OR restored_until<=clock_timestamp()
    THEN RETURN NULL; END IF;
   until_at:=least(until_at,restored_until);
  ELSIF receipt.restored_object_requirement<>'' OR NOT environment_object_storage_mode_covers(receipt.mode,required) OR
   NOT environment_object_storage_mode_covers(c.permission,required) THEN RETURN NULL;
  END IF;
  until_at:=least(until_at,receipt.recorded_at+max_age_seconds*interval '1 second');
 END LOOP;
 RETURN until_at;
END $$;
CREATE OR REPLACE FUNCTION capture_binding_release_policy() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='UPDATE' AND (NEW.app_id<>OLD.app_id OR NEW.scope<>OLD.scope OR NEW.revision<>OLD.revision+1) THEN
  RAISE EXCEPTION 'release policy revision changed' USING ERRCODE='23514',CONSTRAINT='binding_release_policy_revision';
 END IF;
 IF NEW.mode='off' AND btrim(NEW.reason)='' THEN
  RAISE EXCEPTION 'disabling enforcement requires a reason' USING ERRCODE='23514',CONSTRAINT='binding_release_policy_reason';
 END IF;
 PERFORM bump_binding_promotion_revision(NEW.app_id);
 INSERT INTO app_binding_release_policy_history(app_id,scope,revision,policy)
 VALUES(NEW.app_id,NEW.scope,NEW.revision,to_jsonb(NEW)-'environment_object_storage_probes');
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout='5s';

LOCK TABLE app_binding_release_policies, environment_qualification_object_storage_receipts IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
 IF EXISTS(SELECT 1 FROM app_binding_release_policies WHERE environment_object_storage_probes<>'{}'::jsonb)
 OR EXISTS(SELECT 1 FROM environment_qualification_object_storage_receipts WHERE restored_object_requirement<>'') THEN
  RAISE EXCEPTION 'environment restore approvals and qualification receipts must be retired before rollback';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION guard_environment_qualification_object_storage_receipt() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP<>'INSERT' THEN
  IF TG_OP='DELETE' AND pg_trigger_depth()>1 THEN RETURN OLD; END IF;
  RAISE EXCEPTION 'candidate object storage receipts are immutable' USING ERRCODE='23514';
 END IF;
 IF NOT EXISTS(SELECT 1 FROM environment_workload_qualification_requests q
  JOIN environment_workload_graphs g ON g.id=q.graph_id
  JOIN project_environments e ON e.id=g.environment_id
  JOIN object_storage_s3_credentials c ON c.id=NEW.credential_id AND c.managed_app_id=q.app_id AND c.managed_scope=e.slug
  WHERE q.id=NEW.request_id AND q.attempt=NEW.attempt AND q.binding_context IS NOT NULL AND q.lease_until>clock_timestamp()
   AND c.status='active' AND c.rotation_parent_id IS NULL AND c.managed_prefix=NEW.prefix AND c.permission=NEW.permission
   AND environment_object_storage_mode_covers(c.permission,NEW.mode)
   AND NOT EXISTS(SELECT 1 FROM object_storage_s3_credentials stage WHERE stage.rotation_parent_id=c.id AND stage.status='active')
   AND environment_binding_object_storage_deliveries(c.id,q.app_id,e.slug)=NEW.deliveries) THEN
  RAISE EXCEPTION 'candidate object storage receipt requires the current qualification lease and credential delivery' USING ERRCODE='23514',CONSTRAINT='binding_release_changed';
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION environment_binding_object_storage_deadline(q environment_workload_qualification_requests, release_scope text, requirements jsonb, max_age_seconds bigint, restored_instance uuid) RETURNS timestamp with time zone
    LANGUAGE plpgsql STABLE
    AS $$
DECLARE c object_storage_s3_credentials%ROWTYPE; receipt environment_qualification_object_storage_receipts%ROWTYPE;
 captured jsonb; restored jsonb; current_deliveries jsonb; required text; until_at timestamptz:='infinity';
BEGIN
 SELECT inputs->'secret_versions' INTO captured FROM environment_qualification_snapshot_receipts WHERE instance_id=q.reserved_instance_id;
 SELECT runtime_inputs->'secret_versions' INTO restored FROM environment_qualification_restore_receipts
  WHERE request_id=q.id AND attempt=q.attempt AND instance_id=restored_instance;
 IF EXISTS(SELECT 1 FROM jsonb_object_keys(coalesce(requirements,'{}'::jsonb)) k WHERE NOT EXISTS(SELECT 1 FROM object_storage_s3_credentials bound
  WHERE bound.managed_app_id=q.app_id AND bound.managed_scope=release_scope AND bound.managed_prefix=k AND bound.status='active' AND bound.rotation_parent_id IS NULL)) THEN RETURN NULL; END IF;
 FOR c IN SELECT * FROM object_storage_s3_credentials WHERE managed_app_id=q.app_id AND managed_scope=release_scope AND status='active' AND rotation_parent_id IS NULL ORDER BY id LOOP
  IF EXISTS(SELECT 1 FROM object_storage_s3_credentials stage WHERE stage.rotation_parent_id=c.id AND stage.status='active') THEN RETURN NULL; END IF;
  current_deliveries:=environment_binding_object_storage_deliveries(c.id,q.app_id,release_scope);
  SELECT * INTO receipt FROM environment_qualification_object_storage_receipts WHERE request_id=q.id AND attempt=q.attempt AND credential_id=c.id;
  required:=requirements->>c.managed_prefix;
  IF current_deliveries IS NULL OR receipt.request_id IS NULL OR receipt.recorded_at>clock_timestamp() OR
   receipt.prefix IS DISTINCT FROM c.managed_prefix OR receipt.permission IS DISTINCT FROM c.permission OR
   receipt.deliveries IS DISTINCT FROM current_deliveries OR NOT coalesce(captured,'{}'::jsonb) @> current_deliveries OR
   NOT coalesce(restored,'{}'::jsonb) @> current_deliveries OR NOT environment_object_storage_mode_covers(receipt.mode,required) OR
   NOT environment_object_storage_mode_covers(c.permission,required) THEN RETURN NULL; END IF;
  until_at:=least(until_at,receipt.recorded_at+max_age_seconds*interval '1 second');
 END LOOP;
 RETURN until_at;
END $$;
CREATE OR REPLACE FUNCTION capture_binding_release_policy() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='UPDATE' AND (NEW.app_id<>OLD.app_id OR NEW.scope<>OLD.scope OR NEW.revision<>OLD.revision+1) THEN
  RAISE EXCEPTION 'release policy revision changed' USING ERRCODE='23514',CONSTRAINT='binding_release_policy_revision';
 END IF;
 IF NEW.mode='off' AND btrim(NEW.reason)='' THEN
  RAISE EXCEPTION 'disabling enforcement requires a reason' USING ERRCODE='23514',CONSTRAINT='binding_release_policy_reason';
 END IF;
 PERFORM bump_binding_promotion_revision(NEW.app_id);
 INSERT INTO app_binding_release_policy_history(app_id,scope,revision,policy)
 VALUES(NEW.app_id,NEW.scope,NEW.revision,to_jsonb(NEW));
 RETURN NEW;
END $$;
-- +goose StatementEnd

DROP FUNCTION environment_restored_object_deadline(text);
ALTER TABLE app_binding_release_policies DROP COLUMN environment_object_storage_probes;
ALTER TABLE environment_qualification_object_storage_receipts DROP COLUMN restored_object_requirement;

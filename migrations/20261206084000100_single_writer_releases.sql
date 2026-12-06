-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout='5s';
CREATE TABLE single_writer_release_intents (
 id uuid PRIMARY KEY, app_id uuid NOT NULL, database_id uuid NOT NULL,
 phase text NOT NULL CHECK (phase IN ('reserved','fenced','retired','delivered','published')),
 receipt jsonb NOT NULL CHECK (jsonb_typeof(receipt)='object')
);
CREATE UNIQUE INDEX single_writer_release_active_app ON single_writer_release_intents(app_id) WHERE phase<>'published';
CREATE UNIQUE INDEX single_writer_release_active_database ON single_writer_release_intents(database_id) WHERE phase<>'published';

CREATE TABLE single_writer_release_runtime (
 app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE RESTRICT,
 intent_id uuid NOT NULL REFERENCES single_writer_release_intents(id) ON DELETE RESTRICT,
 database_id uuid NOT NULL UNIQUE REFERENCES managed_postgres_databases(id) ON DELETE RESTRICT,
 binding_id uuid NOT NULL REFERENCES managed_postgres_bindings(id) ON DELETE RESTRICT,
 source_id uuid NOT NULL REFERENCES deployments(id) ON DELETE RESTRICT,
 target_id uuid NOT NULL REFERENCES deployments(id) ON DELETE RESTRICT,
 phase text NOT NULL CHECK (phase IN ('fenced','delivered','published')),
 CHECK (source_id<>target_id)
);
-- These are admission backstops, not replacements for the ordinary
-- release traffic, permission and node ownership checks.
-- +goose StatementBegin
CREATE FUNCTION guard_single_writer_release_traffic() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE g single_writer_release_runtime%ROWTYPE;
        prepared boolean;
BEGIN
 IF TG_OP='UPDATE' THEN
  IF ROW(NEW.app_id,NEW.id,NEW.status,NEW.traffic_percent,NEW.deleted_at,NEW.rootfs_key,NEW.image_digest) IS NOT DISTINCT FROM
     ROW(OLD.app_id,OLD.id,OLD.status,OLD.traffic_percent,OLD.deleted_at,OLD.rootfs_key,OLD.image_digest) THEN RETURN NEW; END IF;
 END IF;
 PERFORM 1 FROM apps WHERE id=NEW.app_id FOR SHARE;
 SELECT * INTO g FROM single_writer_release_runtime WHERE app_id=NEW.app_id;
 IF NOT FOUND THEN RETURN NEW; END IF;
 IF NEW.id=g.target_id AND (NEW.status<>'live' OR NEW.deleted_at IS NOT NULL OR
    (TG_OP='UPDATE' AND ROW(NEW.rootfs_key,NEW.image_digest,NEW.app_id)
      IS DISTINCT FROM ROW(OLD.rootfs_key,OLD.image_digest,OLD.app_id))) THEN
  RAISE EXCEPTION 'single-writer target is pinned' USING ERRCODE='23514', CONSTRAINT='single_writer_release_traffic_guard';
 END IF;
 prepared:=COALESCE(current_setting('faas.single_writer_prepare_intent',true)=g.intent_id::text,false);
 IF TG_OP='UPDATE' AND g.phase IN ('fenced','delivered') AND NEW.id IN (g.source_id,g.target_id)
    AND ROW(NEW.status,NEW.traffic_percent,NEW.deleted_at) IS DISTINCT FROM ROW(OLD.status,OLD.traffic_percent,OLD.deleted_at)
    AND NOT prepared THEN
  RAISE EXCEPTION 'single-writer release traffic is fenced' USING ERRCODE='23514', CONSTRAINT='single_writer_release_traffic_guard';
 END IF;
 IF NEW.status<>'live' OR NEW.traffic_percent=0 OR NEW.deleted_at IS NOT NULL THEN RETURN NEW; END IF;
 IF NEW.traffic_percent<>100 OR NOT (
  (g.phase='fenced' AND NEW.id=g.source_id) OR
  (g.phase='fenced' AND NEW.id=g.target_id AND prepared) OR
  (g.phase IN ('delivered','published') AND NEW.id=g.target_id)
 ) THEN
  RAISE EXCEPTION 'single-writer release traffic is fenced' USING ERRCODE='23514', CONSTRAINT='single_writer_release_traffic_guard';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER single_writer_release_traffic_guard
BEFORE INSERT OR UPDATE OF status,traffic_percent,deleted_at,app_id,rootfs_key,image_digest ON deployments
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_release_traffic();

-- +goose StatementBegin
CREATE FUNCTION guard_single_writer_runtime_instance() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE g single_writer_release_runtime%ROWTYPE;
BEGIN
 IF TG_OP='UPDATE' THEN
  IF ROW(NEW.app_id,NEW.deployment_id,NEW.wake_id,NEW.node_id,NEW.state) IS NOT DISTINCT FROM
     ROW(OLD.app_id,OLD.deployment_id,OLD.wake_id,OLD.node_id,OLD.state) THEN RETURN NEW; END IF;
  IF NEW.state IN ('stopped','failed','stopping','evicted') THEN RETURN NEW; END IF;
 END IF;
 PERFORM 1 FROM apps WHERE id=NEW.app_id FOR SHARE;
 SELECT * INTO g FROM single_writer_release_runtime WHERE app_id=NEW.app_id;
 IF FOUND AND (g.phase<>'published' OR NEW.deployment_id IS DISTINCT FROM g.target_id) THEN
  RAISE EXCEPTION 'single-writer runtime is fenced' USING ERRCODE='23514', CONSTRAINT='managed_postgres_cutover_admission_fenced';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER single_writer_runtime_instance_guard
BEFORE INSERT OR UPDATE OF state,wake_id,node_id,app_id,deployment_id ON instances
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_runtime_instance();

-- Scope binding edits to a separate, deliberate decommission operation (not
-- available in this preview). Do not let normal rotation create a second login.
-- +goose StatementBegin
CREATE FUNCTION guard_single_writer_binding() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE db uuid;
BEGIN
 IF TG_OP='DELETE' THEN db:=OLD.database_id; ELSE db:=NEW.database_id; END IF;
 PERFORM 1 FROM managed_postgres_databases WHERE id=db FOR SHARE;
 IF EXISTS (SELECT 1 FROM single_writer_release_runtime WHERE database_id=db
  OR (TG_OP='UPDATE' AND database_id=OLD.database_id)) THEN
  RAISE EXCEPTION 'single-writer binding is pinned' USING ERRCODE='23514', CONSTRAINT='managed_postgres_cutover_conflict';
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END $$;
-- +goose StatementEnd
CREATE TRIGGER single_writer_binding_guard BEFORE INSERT OR UPDATE OR DELETE ON managed_postgres_bindings
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_binding();


-- +goose StatementBegin
CREATE FUNCTION guard_single_writer_database() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS(SELECT 1 FROM single_writer_release_runtime WHERE database_id=OLD.id) THEN
  IF TG_OP='DELETE' THEN
   RAISE EXCEPTION 'single-writer dataset is pinned' USING ERRCODE='23514', CONSTRAINT='managed_postgres_cutover_conflict';
  END IF;
  IF ROW(NEW.state,NEW.account_id,NEW.backend_id,NEW.backend_fingerprint,NEW.data_resource_id,NEW.provider_resource_id,
     NEW.desired_generation,NEW.availability,NEW.cutover_id) IS DISTINCT FROM
     ROW(OLD.state,OLD.account_id,OLD.backend_id,OLD.backend_fingerprint,OLD.data_resource_id,OLD.provider_resource_id,
     OLD.desired_generation,OLD.availability,OLD.cutover_id) THEN
   RAISE EXCEPTION 'single-writer dataset is pinned' USING ERRCODE='23514', CONSTRAINT='managed_postgres_cutover_conflict';
  END IF;
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END $$;
-- +goose StatementEnd
CREATE TRIGGER single_writer_database_guard BEFORE UPDATE OR DELETE ON managed_postgres_databases
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_database();

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM single_writer_release_runtime) THEN
  RAISE EXCEPTION 'single-writer release lanes require deliberate decommission before downgrade';
 END IF;
END $$;
-- +goose StatementEnd
DROP TRIGGER single_writer_database_guard ON managed_postgres_databases;
DROP FUNCTION guard_single_writer_database();
DROP TRIGGER single_writer_binding_guard ON managed_postgres_bindings;
DROP FUNCTION guard_single_writer_binding();
DROP TRIGGER single_writer_runtime_instance_guard ON instances;
DROP FUNCTION guard_single_writer_runtime_instance();
DROP TRIGGER single_writer_release_traffic_guard ON deployments;
DROP FUNCTION guard_single_writer_release_traffic();
DROP TABLE single_writer_release_runtime;
DROP TABLE single_writer_release_intents;

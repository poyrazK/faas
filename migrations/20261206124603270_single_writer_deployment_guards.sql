-- migration-compat: expand
-- Keep deployment and instance locks separate from app, dataset and binding locks.
-- +goose Up
SET LOCAL lock_timeout='5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='single_writer_release_runtime'::regclass
  AND conname='single_writer_release_runtime_source_id_fkey') THEN
  ALTER TABLE single_writer_release_runtime ADD CONSTRAINT single_writer_release_runtime_source_id_fkey
   FOREIGN KEY (source_id) REFERENCES deployments(id) ON DELETE RESTRICT NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='single_writer_release_runtime'::regclass
  AND conname='single_writer_release_runtime_target_id_fkey') THEN
  ALTER TABLE single_writer_release_runtime ADD CONSTRAINT single_writer_release_runtime_target_id_fkey
   FOREIGN KEY (target_id) REFERENCES deployments(id) ON DELETE RESTRICT NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- These are admission backstops, not replacements for the ordinary
-- release traffic, permission and node ownership checks.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_single_writer_release_traffic() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE OR REPLACE TRIGGER single_writer_release_traffic_guard
BEFORE INSERT OR UPDATE OF status,traffic_percent,deleted_at,app_id,rootfs_key,image_digest ON deployments
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_release_traffic();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_single_writer_runtime_instance() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE OR REPLACE TRIGGER single_writer_runtime_instance_guard
BEFORE INSERT OR UPDATE OF state,wake_id,node_id,app_id,deployment_id ON instances
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_runtime_instance();


-- +goose Down
SET LOCAL lock_timeout='5s';
LOCK TABLE single_writer_release_runtime IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM single_writer_release_runtime) THEN
  RAISE EXCEPTION 'single-writer release lanes require deliberate decommission before downgrade';
 END IF;
END $$;
-- +goose StatementEnd
DROP TRIGGER single_writer_runtime_instance_guard ON instances;
DROP FUNCTION guard_single_writer_runtime_instance();
DROP TRIGGER single_writer_release_traffic_guard ON deployments;
DROP FUNCTION guard_single_writer_release_traffic();
ALTER TABLE single_writer_release_runtime
 DROP CONSTRAINT single_writer_release_runtime_target_id_fkey,
 DROP CONSTRAINT single_writer_release_runtime_source_id_fkey;

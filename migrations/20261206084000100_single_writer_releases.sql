-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout='5s';
CREATE TABLE IF NOT EXISTS single_writer_release_intents (
 id uuid PRIMARY KEY, app_id uuid NOT NULL, database_id uuid NOT NULL,
 phase text NOT NULL CHECK (phase IN ('reserved','fenced','retired','delivered','published')),
 receipt jsonb NOT NULL CHECK (jsonb_typeof(receipt)='object')
);
CREATE UNIQUE INDEX IF NOT EXISTS single_writer_release_active_app ON single_writer_release_intents(app_id) WHERE phase<>'published';
CREATE UNIQUE INDEX IF NOT EXISTS single_writer_release_active_database ON single_writer_release_intents(database_id) WHERE phase<>'published';

CREATE TABLE IF NOT EXISTS single_writer_release_runtime (
 app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE RESTRICT,
 intent_id uuid NOT NULL REFERENCES single_writer_release_intents(id) ON DELETE RESTRICT,
 database_id uuid NOT NULL UNIQUE REFERENCES managed_postgres_databases(id) ON DELETE RESTRICT,
 binding_id uuid NOT NULL REFERENCES managed_postgres_bindings(id) ON DELETE RESTRICT,
 source_id uuid NOT NULL,
 target_id uuid NOT NULL,
 phase text NOT NULL CHECK (phase IN ('fenced','delivered','published')),
 -- Keep admissions closed until all foreign keys and triggers are in place.
 CONSTRAINT single_writer_release_schema_pending CHECK (false),
 CHECK (source_id<>target_id)
);

-- Scope binding edits to a separate, deliberate decommission operation (not
-- available in this preview). Do not let normal rotation create a second login.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_single_writer_binding() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE OR REPLACE TRIGGER single_writer_binding_guard BEFORE INSERT OR UPDATE OR DELETE ON managed_postgres_bindings
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_binding();


-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_single_writer_database() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE OR REPLACE TRIGGER single_writer_database_guard BEFORE UPDATE OR DELETE ON managed_postgres_databases
FOR EACH ROW EXECUTE FUNCTION guard_single_writer_database();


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
DROP TRIGGER single_writer_database_guard ON managed_postgres_databases;
DROP FUNCTION guard_single_writer_database();
DROP TRIGGER single_writer_binding_guard ON managed_postgres_bindings;
DROP FUNCTION guard_single_writer_binding();
DROP TABLE single_writer_release_runtime;
DROP TABLE single_writer_release_intents;

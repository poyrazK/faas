-- filename: 20270101204959200_secret_delivery_without_config_lock.sql
-- migration-compat: expand
-- A secret delivery receipt changes no value, so it takes no config lock.
-- Receipts are written under the apps row lock, and the config locks come
-- before that row everywhere else: the two orders deadlocked with a customer's
-- env or secret change (prod hunt r199, r209).

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION serialize_app_config_value_write() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
 target record;
 receipt_columns CONSTANT text[] := ARRAY['updated_at','delivered_version','delivery_status','last_delivery_attempt_at','last_delivered_at',
  'last_delivery_error_code','last_delivered_wake_id','last_delivered_instance_id','last_runtime_reload_version',
  'last_runtime_reload_revision','last_runtime_reload_projection','last_runtime_reload_signal',
  'last_runtime_reload_at','last_runtime_reload_error_code','last_runtime_reload_instance_id'];
BEGIN
 IF TG_TABLE_NAME='app_secrets' AND TG_OP='UPDATE' THEN
  IF to_jsonb(NEW)-receipt_columns = to_jsonb(OLD)-receipt_columns THEN RETURN NEW; END IF;
 END IF;
 FOR target IN
  SELECT DISTINCT app_id,scope FROM (
   SELECT CASE WHEN TG_OP='INSERT' THEN NULL ELSE OLD.app_id END app_id,
          CASE WHEN TG_OP='INSERT' THEN NULL ELSE OLD.scope END scope
   UNION ALL
   SELECT CASE WHEN TG_OP='DELETE' THEN NULL ELSE NEW.app_id END,
          CASE WHEN TG_OP='DELETE' THEN NULL ELSE NEW.scope END
  ) affected WHERE app_id IS NOT NULL ORDER BY app_id,scope
 LOOP
  PERFORM pg_advisory_xact_lock(hashtextextended('app_config:'||target.app_id::text||':'||target.scope,0));
  PERFORM pg_advisory_xact_lock(hashtextextended('app_config:'||target.app_id::text||':__env_quota__',0));
 END LOOP;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION serialize_app_config_value_write() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE target record;
BEGIN
 FOR target IN
  SELECT DISTINCT app_id,scope FROM (
   SELECT CASE WHEN TG_OP='INSERT' THEN NULL ELSE OLD.app_id END app_id,
          CASE WHEN TG_OP='INSERT' THEN NULL ELSE OLD.scope END scope
   UNION ALL
   SELECT CASE WHEN TG_OP='DELETE' THEN NULL ELSE NEW.app_id END,
          CASE WHEN TG_OP='DELETE' THEN NULL ELSE NEW.scope END
  ) affected WHERE app_id IS NOT NULL ORDER BY app_id,scope
 LOOP
  PERFORM pg_advisory_xact_lock(hashtextextended('app_config:'||target.app_id::text||':'||target.scope,0));
  PERFORM pg_advisory_xact_lock(hashtextextended('app_config:'||target.app_id::text||':__env_quota__',0));
 END LOOP;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

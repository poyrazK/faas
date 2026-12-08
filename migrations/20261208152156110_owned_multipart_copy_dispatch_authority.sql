-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout='5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_object_multipart_part_writer_source_authority() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE g object_storage_multipart_part_grants%ROWTYPE; a uuid;
BEGIN
 IF OLD.dispatched OR NOT NEW.dispatched THEN
  RETURN NEW;
 END IF;
 SELECT * INTO g FROM object_storage_multipart_part_grants
  WHERE upload_id=NEW.upload_id AND part_number=NEW.part_number AND transfer_token=NEW.transfer_token;
 IF g.source_bucket_id IS NOT NULL THEN
  SELECT account_id INTO a FROM object_storage_multipart_uploads WHERE id=NEW.upload_id;
  PERFORM assert_object_copy_source_authority(a,NEW.bucket_id,g.source_subject_id,
    g.source_bucket_id,g.source_key,g.source_copy_grant_id);
  IF COALESCE(NEW.copy_intent->>'owned_source_id','')<>'' AND NOT COALESCE(
   NEW.copy_intent->>'owned_source_generation' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$'
   AND NEW.copy_intent->>'owned_destination_generation' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$',false) THEN
   RAISE EXCEPTION USING ERRCODE='23514',CONSTRAINT='object_multipart_part_writer_conflict',
    MESSAGE='Owned cross-bucket part copies require both bucket generations';
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- The placement/transfer guard takes the account, bucket and upload locks
-- first. PostgreSQL orders triggers for the same event by name.
CREATE OR REPLACE TRIGGER object_multipart_part_writer_source_authority
 BEFORE UPDATE OF dispatched ON object_multipart_part_writers
 FOR EACH ROW EXECUTE FUNCTION guard_object_multipart_part_writer_source_authority();

-- +goose Down
DROP TRIGGER object_multipart_part_writer_source_authority ON object_multipart_part_writers;
DROP FUNCTION guard_object_multipart_part_writer_source_authority();

-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid=to_regclass('object_multipart_part_proof_idx') AND NOT indisvalid) THEN
  DROP INDEX object_multipart_part_proof_idx;
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS object_multipart_part_proof_idx
 ON object_multipart_part_writers (id)
 WHERE managed AND dispatched AND NOT settled
 AND ((copy_intent IS NULL AND put_intent @> '{"owned_node_proof":true}'::jsonb)
      OR COALESCE(copy_intent->>'owned_source_id','')<>'');

DROP INDEX CONCURRENTLY IF EXISTS object_multipart_part_resolution_idx;

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid=to_regclass('object_multipart_part_resolution_idx') AND NOT indisvalid) THEN
  DROP INDEX object_multipart_part_resolution_idx;
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS object_multipart_part_resolution_idx
 ON object_multipart_part_writers (id)
 WHERE managed AND dispatched AND NOT settled AND copy_intent IS NULL
 AND put_intent @> '{"owned_node_proof":true}'::jsonb;

DROP INDEX CONCURRENTLY IF EXISTS object_multipart_part_proof_idx;

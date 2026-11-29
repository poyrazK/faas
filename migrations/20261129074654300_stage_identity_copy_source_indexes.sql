-- filename: 20261129074654300_stage_identity_copy_source_indexes.sql
-- migration-compat: expand
-- ADR-20261104120000 amendment 2026-11-28: the revocation cascade finds a
-- consumer's or key's clone copies by source_consumer_id / source_key_id
-- (20261129074654200). Only copies carry them, so the indexes are partial.
-- Built concurrently so consumer and key writes never wait.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
 -- would keep; drop it so a rerun builds it again.
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'api_consumers_source_consumer_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX api_consumers_source_consumer_idx';
 END IF;
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'consumer_keys_source_key_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX consumer_keys_source_key_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS api_consumers_source_consumer_idx
  ON api_consumers (source_consumer_id) WHERE source_consumer_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS consumer_keys_source_key_idx
  ON consumer_keys (source_key_id) WHERE source_key_id IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DROP INDEX CONCURRENTLY IF EXISTS consumer_keys_source_key_idx;
DROP INDEX CONCURRENTLY IF EXISTS api_consumers_source_consumer_idx;

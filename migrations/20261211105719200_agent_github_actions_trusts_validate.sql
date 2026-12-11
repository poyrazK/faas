-- migration-compat: expand
-- ADR-20261211105719: validates the oidc_exchanged_tokens.agent_key_id foreign
-- key added NOT VALID by 20261211105719100, in its own transaction so the scan
-- never blocks writes, and indexes the column concurrently so deleting a key
-- finds its run tokens without a scan.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE oidc_exchanged_tokens VALIDATE CONSTRAINT oidc_exchanged_tokens_agent_key_id_fkey;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'oidc_exchanged_tokens_agent_key' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX oidc_exchanged_tokens_agent_key';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS oidc_exchanged_tokens_agent_key
    ON oidc_exchanged_tokens (agent_key_id) WHERE agent_key_id IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
-- A validated foreign key stays; 20261211105719100's down drops it with its column.
DROP INDEX CONCURRENTLY IF EXISTS oidc_exchanged_tokens_agent_key;

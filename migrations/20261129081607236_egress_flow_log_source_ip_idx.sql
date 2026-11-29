-- filename: 20261129081607236_egress_flow_log_source_ip_idx.sql
-- migration-compat: expand
-- "Who used static egress address X at time T" reads egress_flow_log by
-- source_ip and time. Only flows from pinned apps carry a source_ip, so the
-- index is partial. Built concurrently so vmmd's flow inserts never wait.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
 -- would keep; drop it so a rerun builds it again.
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'egress_flow_log_source_ip_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX egress_flow_log_source_ip_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS egress_flow_log_source_ip_idx
    ON egress_flow_log (source_ip, observed_at DESC)
    WHERE source_ip IS NOT NULL;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS egress_flow_log_source_ip_idx;
RESET lock_timeout;

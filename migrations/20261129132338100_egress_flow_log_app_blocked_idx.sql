-- filename: 20261129132338100_egress_flow_log_app_blocked_idx.sql
-- migration-compat: expand
-- GET /v1/apps/{slug}/egress/blocked (and every `gregale app network show`
-- and `doctor`) summarises one app's blocked egress rows in a window.
-- egress_flow_log_account_idx covers every allowed flow of the account too,
-- so the summary would walk them all; this partial index holds only blocked
-- rows, which the policy caps per instance. Built concurrently so the vmmd
-- flow-log writer never waits on the build.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
 -- would keep; drop it so a rerun builds it again.
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'egress_flow_log_app_blocked_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX egress_flow_log_app_blocked_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS egress_flow_log_app_blocked_idx
    ON egress_flow_log (account_id, app_id, observed_at DESC)
    WHERE blocked;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS egress_flow_log_app_blocked_idx;
RESET lock_timeout;

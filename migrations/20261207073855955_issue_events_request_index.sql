-- migration-compat: expand
-- +goose NO TRANSACTION
-- filename: 20261207073855955_issue_events_request_index.sql

-- Finds the exception an app reported for a request, so the gateway's HTTP
-- 5xx record for that request joins its issue instead of opening an HTTP
-- issue (IssueExceptionForRequest). Built concurrently so ingest never waits;
-- issue_events can be large, so the build is not bounded by the migrator's
-- statement timeout.

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'issue_events_app_request_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX issue_events_app_request_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS issue_events_app_request_idx
    ON issue_events (app_id, (payload->>'request_id'), received_at)
    WHERE (payload->>'request_id') <> ''
        AND COALESCE(payload->>'source_kind','exception') <> 'http';

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS issue_events_app_request_idx;
RESET lock_timeout;

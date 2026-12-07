-- migration-compat: expand
-- +goose NO TRANSACTION
-- filename: 20261207073855955_issue_events_request_index.sql

-- Finds the exception an app reported for a request, so the gateway's HTTP
-- 5xx record for that request joins its issue instead of opening an HTTP
-- issue (IssueExceptionForRequest).

-- +goose Up
SET lock_timeout = '5s';

CREATE INDEX CONCURRENTLY IF NOT EXISTS issue_events_app_request_idx
    ON issue_events (app_id, (payload->>'request_id'), received_at)
    WHERE (payload->>'request_id') <> ''
        AND COALESCE(payload->>'source_kind','exception') <> 'http';

-- +goose StatementBegin
DO $index$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_index
        WHERE indexrelid=to_regclass('issue_events_app_request_idx')
            AND indisvalid AND indisready) THEN
        RAISE EXCEPTION 'issue_events_app_request_idx is invalid: DROP INDEX IF EXISTS CONCURRENTLY issue_events_app_request_idx and retry the migration';
    END IF;
END
$index$;
-- +goose StatementEnd

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS issue_events_app_request_idx;
RESET lock_timeout;

-- filename: 20261211104742300_execution_output_retention.sql
-- migration-compat: expand
--
-- ADR-171 amendment 1: a finished run's result, stdout, stderr and inline
-- artifacts are kept for the plan's log archive window, then cleared by
-- meterd's sweep. output_expired_at marks a cleared run so an empty output
-- reads as "no longer retained" rather than "no output". The partial index
-- holds only finished runs not yet cleared, oldest first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
ALTER TABLE executions ADD COLUMN IF NOT EXISTS output_expired_at timestamptz;
COMMENT ON COLUMN executions.output_expired_at IS
    'When the retention sweep cleared this finished run''s result, stdout, stderr and inline artifacts (ADR-171 amendment 1); NULL while retained.';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'executions_output_retention_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX executions_output_retention_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS executions_output_retention_idx
    ON executions (finished_at, id)
    WHERE finished_at IS NOT NULL AND output_expired_at IS NULL;

-- The terminal-immutability guard admits exactly one change to a finished
-- run: the retention sweep's clear, which empties result, stdout, stderr and
-- inline artifacts and stamps output_expired_at once, leaving every other
-- column as it was.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enforce_execution_status_transition() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    kept executions;
BEGIN
    IF OLD.status IN ('succeeded', 'failed', 'timed_out', 'out_of_memory', 'cancelled') THEN
        IF OLD.output_expired_at IS NULL AND NEW.output_expired_at IS NOT NULL
           AND NEW.result IS NULL AND NEW.result_bytes = 0 AND NEW.stdout = '' AND NEW.stderr = ''
           AND octet_length(NEW.artifacts) = 0 THEN
            kept := OLD;
            kept.result := NULL;
            kept.result_bytes := 0;
            kept.stdout := '';
            kept.stderr := '';
            kept.artifacts := '\x'::bytea;
            kept.output_expired_at := NEW.output_expired_at;
            IF ROW(kept.*) IS NOT DISTINCT FROM ROW(NEW.*) THEN
                RETURN NEW;
            END IF;
        END IF;
        RAISE EXCEPTION 'terminal execution % is immutable', OLD.id USING ERRCODE = '23514';
    END IF;

    IF NEW.status = OLD.status THEN
        RETURN NEW;
    END IF;

    IF NOT (
        (OLD.status = 'queued' AND NEW.status IN ('restoring', 'timed_out', 'cancelled'))
        OR
        (OLD.status = 'restoring' AND NEW.status IN ('queued', 'running', 'failed',
                                                     'timed_out', 'out_of_memory', 'cancelled'))
        OR
        (OLD.status = 'running' AND NEW.status IN ('succeeded', 'failed',
                                                   'timed_out', 'out_of_memory', 'cancelled'))
    ) THEN
        RAISE EXCEPTION 'invalid execution % transition from % to %',
            OLD.id, OLD.status, NEW.status USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enforce_execution_status_transition() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.status IN ('succeeded', 'failed', 'timed_out', 'out_of_memory', 'cancelled') THEN
        RAISE EXCEPTION 'terminal execution % is immutable', OLD.id USING ERRCODE = '23514';
    END IF;

    IF NEW.status = OLD.status THEN
        RETURN NEW;
    END IF;

    IF NOT (
        (OLD.status = 'queued' AND NEW.status IN ('restoring', 'timed_out', 'cancelled'))
        OR
        (OLD.status = 'restoring' AND NEW.status IN ('queued', 'running', 'failed',
                                                     'timed_out', 'out_of_memory', 'cancelled'))
        OR
        (OLD.status = 'running' AND NEW.status IN ('succeeded', 'failed',
                                                   'timed_out', 'out_of_memory', 'cancelled'))
    ) THEN
        RAISE EXCEPTION 'invalid execution % transition from % to %',
            OLD.id, OLD.status, NEW.status USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END
$$;
-- +goose StatementEnd
DROP INDEX CONCURRENTLY IF EXISTS executions_output_retention_idx;
ALTER TABLE executions DROP COLUMN IF EXISTS output_expired_at;

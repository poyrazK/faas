-- filename: 20261204120000100_request_telemetry_latency_sum.sql
-- migration-compat: expand
-- The exact latency sum of the requests a raw row stands for. latency_ms on
-- a collapsed row is its bucket's upper bound, so route request time read
-- from it ran up to one bucket high per request (a 3 ms route read 10 ms).
-- NULL on rows from a gateway that sends no sum; readers then estimate from
-- the bucket. The check is added NOT VALID and validated in its own
-- statement, so no step blocks telemetry writes while it scans.

-- +goose NO TRANSACTION

-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    SET LOCAL lock_timeout = '5s';
    ALTER TABLE request_telemetry ADD COLUMN IF NOT EXISTS latency_sum_ms bigint;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conrelid = 'request_telemetry'::regclass
                     AND conname = 'request_telemetry_latency_sum_ms_check') THEN
        ALTER TABLE request_telemetry ADD CONSTRAINT request_telemetry_latency_sum_ms_check
            CHECK (latency_sum_ms >= 0) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE request_telemetry VALIDATE CONSTRAINT request_telemetry_latency_sum_ms_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    SET LOCAL lock_timeout = '5s';
    ALTER TABLE request_telemetry
        DROP CONSTRAINT IF EXISTS request_telemetry_latency_sum_ms_check,
        DROP COLUMN IF EXISTS latency_sum_ms;
END $$;
-- +goose StatementEnd

-- filename: 20261211104742100_execution_usage_billing.sql
-- migration-compat: expand
--
-- ADR-171 amendment 1: code runs bill like jobs and apps. Terminalization
-- writes one usage_minutes row per run (meter_kind 'execution', the run in
-- execution_id and instance_id) alongside the execution_usage_ledger row, so
-- the provider pusher, the financial evidence trigger and the month totals
-- see run usage the same way they see app and job minutes.
--
-- The wider checks are added NOT VALID under new names; the next migration
-- validates them and drops the narrow ones. Nothing writes 'execution' rows
-- until schedd's execution dispatch is turned on, after this release.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE execution_usage_ledger ADD COLUMN IF NOT EXISTS memory_mb integer;
COMMENT ON COLUMN execution_usage_ledger.memory_mb IS
    'Allocated memory of the run (executions.memory_mb); billing uses (memory_mb + 8) MB per running second. NULL on rows recorded before ADR-171 amendment 1.';

ALTER TABLE usage_minutes ADD COLUMN IF NOT EXISTS execution_id uuid;
COMMENT ON COLUMN usage_minutes.execution_id IS
    'executions.id for meter_kind=execution rows (ADR-171 amendment 1); NULL for app and job rows. The run may be purged after metering.';

-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_meter_kind_check_v2') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_meter_kind_check_v2
    CHECK (meter_kind IN ('app', 'job', 'execution')) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_app_or_job_chk_v2') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_app_or_job_chk_v2
    CHECK (
            (meter_kind = 'app' AND app_id IS NOT NULL AND job_id IS NULL AND execution_id IS NULL)
         OR (meter_kind = 'job' AND app_id IS NULL AND job_id IS NOT NULL AND execution_id IS NULL)
         OR (meter_kind = 'execution' AND app_id IS NULL AND job_id IS NULL AND execution_id IS NOT NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_job_execution_class_check_v2') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_job_execution_class_check_v2
    CHECK (
            (meter_kind = 'app' AND job_execution_class IS NULL AND job_run_id IS NULL)
         OR (meter_kind = 'job' AND job_execution_class IN ('standard', 'flexible'))
         OR (meter_kind = 'execution' AND job_execution_class IS NULL AND job_run_id IS NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_daily'::regclass AND conname = 'usage_daily_meter_kind_check_v2') THEN
    ALTER TABLE usage_daily ADD CONSTRAINT usage_daily_meter_kind_check_v2
    CHECK (meter_kind IN ('app', 'job', 'execution')) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_daily'::regclass AND conname = 'usage_daily_job_identity_check_v2') THEN
    ALTER TABLE usage_daily ADD CONSTRAINT usage_daily_job_identity_check_v2
    CHECK (
            (meter_kind IN ('app', 'execution') AND job_id IS NULL)
         OR (meter_kind = 'job' AND job_id IS NOT NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- Run minutes have no app or job: their month total is kept under the
-- account itself, one "code runs" subject per account and month.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION usage_month_totals_apply() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    v_from timestamptz;
BEGIN
    SELECT tracked_from INTO v_from FROM usage_month_totals_tracking;
    IF v_from IS NULL THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' THEN
        INSERT INTO usage_month_totals AS t (account_id, month, subject_id, minute_rows, mb_seconds, cpu_usec,
                                             requests, tx_bytes, net_tx_bytes, net_rx_bytes, cold_boot_count)
        SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', coalesce(r.app_id, r.job_id, r.account_id),
               count(*), sum(r.mb_seconds), sum(r.cpu_usec), sum(r.requests), sum(r.tx_bytes),
               sum(r.net_tx_bytes), sum(r.net_rx_bytes), sum(r.cold_boot_count)
          FROM usage_month_totals_new r
         WHERE r.minute >= v_from
         GROUP BY 1, 2, 3
         ORDER BY 1, 2, 3
        ON CONFLICT (account_id, month, subject_id) DO UPDATE SET
            minute_rows     = t.minute_rows     + EXCLUDED.minute_rows,
            mb_seconds      = t.mb_seconds      + EXCLUDED.mb_seconds,
            cpu_usec        = t.cpu_usec        + EXCLUDED.cpu_usec,
            requests        = t.requests        + EXCLUDED.requests,
            tx_bytes        = t.tx_bytes        + EXCLUDED.tx_bytes,
            net_tx_bytes    = t.net_tx_bytes    + EXCLUDED.net_tx_bytes,
            net_rx_bytes    = t.net_rx_bytes    + EXCLUDED.net_rx_bytes,
            cold_boot_count = t.cold_boot_count + EXCLUDED.cold_boot_count;
    ELSIF TG_OP = 'UPDATE' THEN
        INSERT INTO usage_month_totals AS t (account_id, month, subject_id, minute_rows, mb_seconds, cpu_usec,
                                             requests, tx_bytes, net_tx_bytes, net_rx_bytes, cold_boot_count)
        SELECT d.account_id, d.month, d.subject_id,
               sum(d.n), sum(d.mb_seconds), sum(d.cpu_usec), sum(d.requests), sum(d.tx_bytes),
               sum(d.net_tx_bytes), sum(d.net_rx_bytes), sum(d.cold_boot_count)
          FROM (
                SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS month,
                       coalesce(r.app_id, r.job_id, r.account_id) AS subject_id, 1 AS n, r.mb_seconds, r.cpu_usec,
                       r.requests::bigint AS requests, r.tx_bytes, r.net_tx_bytes, r.net_rx_bytes,
                       r.cold_boot_count::bigint AS cold_boot_count
                  FROM usage_month_totals_new r
                 WHERE r.minute >= v_from
                UNION ALL
                SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC',
                       coalesce(r.app_id, r.job_id, r.account_id), -1, -r.mb_seconds, -r.cpu_usec,
                       -r.requests::bigint, -r.tx_bytes, -r.net_tx_bytes, -r.net_rx_bytes,
                       -r.cold_boot_count::bigint
                  FROM usage_month_totals_old r
                 WHERE r.minute >= v_from
               ) d
         GROUP BY 1, 2, 3
        HAVING sum(d.n) <> 0 OR sum(d.mb_seconds) <> 0 OR sum(d.cpu_usec) <> 0 OR sum(d.requests) <> 0
            OR sum(d.tx_bytes) <> 0 OR sum(d.net_tx_bytes) <> 0 OR sum(d.net_rx_bytes) <> 0 OR sum(d.cold_boot_count) <> 0
         ORDER BY 1, 2, 3
        ON CONFLICT (account_id, month, subject_id) DO UPDATE SET
            minute_rows     = t.minute_rows     + EXCLUDED.minute_rows,
            mb_seconds      = t.mb_seconds      + EXCLUDED.mb_seconds,
            cpu_usec        = t.cpu_usec        + EXCLUDED.cpu_usec,
            requests        = t.requests        + EXCLUDED.requests,
            tx_bytes        = t.tx_bytes        + EXCLUDED.tx_bytes,
            net_tx_bytes    = t.net_tx_bytes    + EXCLUDED.net_tx_bytes,
            net_rx_bytes    = t.net_rx_bytes    + EXCLUDED.net_rx_bytes,
            cold_boot_count = t.cold_boot_count + EXCLUDED.cold_boot_count;
    ELSE
        INSERT INTO usage_month_totals AS t (account_id, month, subject_id, minute_rows, mb_seconds, cpu_usec,
                                             requests, tx_bytes, net_tx_bytes, net_rx_bytes, cold_boot_count)
        SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', coalesce(r.app_id, r.job_id, r.account_id),
               -count(*), -sum(r.mb_seconds), -sum(r.cpu_usec), -sum(r.requests), -sum(r.tx_bytes),
               -sum(r.net_tx_bytes), -sum(r.net_rx_bytes), -sum(r.cold_boot_count)
          FROM usage_month_totals_old r
         WHERE r.minute >= v_from
         GROUP BY 1, 2, 3
         ORDER BY 1, 2, 3
        ON CONFLICT (account_id, month, subject_id) DO UPDATE SET
            minute_rows     = t.minute_rows     + EXCLUDED.minute_rows,
            mb_seconds      = t.mb_seconds      + EXCLUDED.mb_seconds,
            cpu_usec        = t.cpu_usec        + EXCLUDED.cpu_usec,
            requests        = t.requests        + EXCLUDED.requests,
            tx_bytes        = t.tx_bytes        + EXCLUDED.tx_bytes,
            net_tx_bytes    = t.net_tx_bytes    + EXCLUDED.net_tx_bytes,
            net_rx_bytes    = t.net_rx_bytes    + EXCLUDED.net_rx_bytes,
            cold_boot_count = t.cold_boot_count + EXCLUDED.cold_boot_count;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_job_identity_check_v2;
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_meter_kind_check_v2;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_job_execution_class_check_v2;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_app_or_job_chk_v2;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_meter_kind_check_v2;
ALTER TABLE usage_minutes DROP COLUMN IF EXISTS execution_id;
ALTER TABLE execution_usage_ledger DROP COLUMN IF EXISTS memory_mb;

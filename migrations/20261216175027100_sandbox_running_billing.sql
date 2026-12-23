-- filename: 20261216175027100_sandbox_running_billing.sql
-- migration-compat: expand
--
-- ADR-20261214155209 amendment 1: running sandbox sessions bill through
-- usage_minutes like apps, jobs and code runs. apid's billing sweep writes
-- one row per session and minute (meter_kind 'sandbox', the session in
-- sandbox_id and instance_id) while sandbox_running_billing_mode is live.
--
-- The wider checks are added NOT VALID under new names; the next migration
-- validates them and drops the narrow ones. Nothing writes 'sandbox' rows
-- until the mode is live, after this release.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_minutes ADD COLUMN IF NOT EXISTS sandbox_id uuid;
COMMENT ON COLUMN usage_minutes.sandbox_id IS
    'sandbox_sessions.id for meter_kind=sandbox rows (ADR-20261214155209 amendment 1); NULL otherwise. The session may be purged after metering.';

-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_meter_kind_check_v3') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_meter_kind_check_v3
    CHECK (meter_kind IN ('app', 'job', 'execution', 'sandbox')) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_app_or_job_chk_v3') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_app_or_job_chk_v3
    CHECK (
            (meter_kind = 'app' AND app_id IS NOT NULL AND job_id IS NULL AND execution_id IS NULL AND sandbox_id IS NULL)
         OR (meter_kind = 'job' AND app_id IS NULL AND job_id IS NOT NULL AND execution_id IS NULL AND sandbox_id IS NULL)
         OR (meter_kind = 'execution' AND app_id IS NULL AND job_id IS NULL AND execution_id IS NOT NULL AND sandbox_id IS NULL)
         OR (meter_kind = 'sandbox' AND app_id IS NULL AND job_id IS NULL AND execution_id IS NULL AND sandbox_id IS NOT NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_job_execution_class_check_v3') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_job_execution_class_check_v3
    CHECK (
            (meter_kind = 'app' AND job_execution_class IS NULL AND job_run_id IS NULL)
         OR (meter_kind = 'job' AND job_execution_class IN ('standard', 'flexible'))
         OR (meter_kind IN ('execution', 'sandbox') AND job_execution_class IS NULL AND job_run_id IS NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_daily'::regclass AND conname = 'usage_daily_meter_kind_check_v3') THEN
    ALTER TABLE usage_daily ADD CONSTRAINT usage_daily_meter_kind_check_v3
    CHECK (meter_kind IN ('app', 'job', 'execution', 'sandbox')) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                 WHERE conrelid = 'usage_daily'::regclass AND conname = 'usage_daily_job_identity_check_v3') THEN
    ALTER TABLE usage_daily ADD CONSTRAINT usage_daily_job_identity_check_v3
    CHECK (
            (meter_kind IN ('app', 'execution', 'sandbox') AND job_id IS NULL)
         OR (meter_kind = 'job' AND job_id IS NOT NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- A session's minutes have no app or job: its month total is kept under the
-- session itself, like a code run's under its account.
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
        SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', coalesce(r.app_id, r.job_id, r.sandbox_id, r.account_id),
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
                       coalesce(r.app_id, r.job_id, r.sandbox_id, r.account_id) AS subject_id, 1 AS n, r.mb_seconds, r.cpu_usec,
                       r.requests::bigint AS requests, r.tx_bytes, r.net_tx_bytes, r.net_rx_bytes,
                       r.cold_boot_count::bigint AS cold_boot_count
                  FROM usage_month_totals_new r
                 WHERE r.minute >= v_from
                UNION ALL
                SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC',
                       coalesce(r.app_id, r.job_id, r.sandbox_id, r.account_id), -1, -r.mb_seconds, -r.cpu_usec,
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
        SELECT r.account_id, date_trunc('month', r.minute AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', coalesce(r.app_id, r.job_id, r.sandbox_id, r.account_id),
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
-- The month totals function goes back to its ADR-171 amendment 1 body
-- before the column it reads is dropped.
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
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_job_identity_check_v3;
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_meter_kind_check_v3;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_job_execution_class_check_v3;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_app_or_job_chk_v3;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_meter_kind_check_v3;
ALTER TABLE usage_minutes DROP COLUMN IF EXISTS sandbox_id;

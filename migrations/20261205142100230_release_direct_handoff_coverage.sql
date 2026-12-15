-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = '10min';

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('deployment_full_traffic_coverage_idx') AND NOT indisvalid) THEN
        DROP INDEX deployment_full_traffic_coverage_idx;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS deployment_full_traffic_coverage_idx
    ON deployment_full_traffic_intervals (app_id, scope, deployment_id, started_at DESC);

-- Keep the complete-minute windows aligned with debugcompare.AutomaticWindow.
CREATE OR REPLACE VIEW deployment_direct_handoff_coverage AS
WITH handoffs AS (
    SELECT d.app_id, d.id AS target_id, (f.serving_before #>> '{0,deployment_id}')::uuid AS baseline_id, f.recorded_at,
           CASE WHEN d.scope IN ('', 'default') THEN 'production' ELSE d.scope END AS scope,
           date_trunc('minute', f.recorded_at) AS baseline_until,
           date_trunc('minute', f.recorded_at) +
               CASE WHEN f.recorded_at = date_trunc('minute', f.recorded_at) THEN interval '0 minutes' ELSE interval '1 minute' END AS target_from
    FROM deployment_first_traffic f
    JOIN deployments d ON d.id = f.deployment_id
    WHERE f.entered_at_full_traffic
      AND jsonb_array_length(f.serving_before) = 1
      AND f.serving_before #>> '{0,traffic_percent}' = '100'
)
SELECT h.app_id, h.target_id, h.baseline_id, h.recorded_at,
       EXISTS (
           SELECT 1 FROM deployment_full_traffic_intervals b
           WHERE b.app_id = h.app_id AND b.scope = h.scope AND b.deployment_id = h.baseline_id
             AND b.started_at <= h.baseline_until - interval '30 minutes'
             AND (b.ended_at IS NULL OR b.ended_at >= h.baseline_until)
       ) AS baseline_covered,
       EXISTS (
           SELECT 1 FROM deployment_full_traffic_intervals t
           WHERE t.app_id = h.app_id AND t.scope = h.scope AND t.deployment_id = h.target_id
             AND t.started_at <= h.target_from
             AND (t.ended_at IS NULL OR t.ended_at >= h.target_from + interval '30 minutes')
       ) AS target_covered
FROM handoffs h;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
DROP VIEW IF EXISTS deployment_direct_handoff_coverage;
DROP INDEX CONCURRENTLY IF EXISTS deployment_full_traffic_coverage_idx;

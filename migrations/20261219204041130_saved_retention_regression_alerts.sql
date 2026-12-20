-- filename: 20261219204041130_saved_retention_regression_alerts.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- Keep retention states distinct so a worker that predates this comparison
-- cannot resolve a retention alert by treating it as a fixed threshold.
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_retention_alert_chk'
    ) THEN
        ALTER TABLE saved_insights
            ADD CONSTRAINT saved_insights_retention_alert_chk CHECK (
                key ~ '^[a-z][a-z0-9_-]{0,63}$'
                AND length(name) BETWEEN 1 AND 128
                AND kind IN ('events', 'funnel', 'retention')
                AND jsonb_typeof(query) = 'object'
                AND range_days BETWEEN 1 AND 400
                AND digest IN ('', 'daily', 'weekly')
                AND alert_comparison IN ('', 'gt', 'gte', 'lt', 'lte', 'previous_period_drop', 'retention_period_drop')
                AND alert_threshold = alert_threshold
                AND cardinality(channel_ids) <= 5
                AND CASE WHEN alert_comparison = 'retention_period_drop' THEN alert_state IN ('retention_ok', 'retention_firing') ELSE alert_state IN ('ok', 'firing') END
                AND length(last_error) <= 512
                AND length(created_by) BETWEEN 1 AND 256
                AND ((digest = '' AND alert_comparison = '') = (next_check_at IS NULL))) NOT VALID,
            ADD CONSTRAINT saved_insights_drop_rules_chk CHECK (
                CASE WHEN alert_comparison = 'previous_period_drop' THEN
                    kind = 'funnel' AND alert_min_entrants BETWEEN 1 AND 200000
                    AND alert_threshold > 0 AND alert_threshold <= 1
                WHEN alert_comparison = 'retention_period_drop' THEN
                    kind = 'retention' AND alert_min_entrants BETWEEN 1 AND 200000
                    AND alert_threshold > 0 AND alert_threshold <= 1 AND alert_segment_property = ''
                ELSE alert_min_entrants = 0 END) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd

ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_retention_alert_chk;
ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_drop_rules_chk;
ALTER TABLE saved_insights
    DROP CONSTRAINT IF EXISTS saved_insights_chk,
    DROP CONSTRAINT IF EXISTS saved_insights_funnel_alert_chk,
    DROP CONSTRAINT IF EXISTS saved_insights_regression_chk;

CREATE TABLE IF NOT EXISTS saved_retention_alert_history (
    saved_insight_id uuid NOT NULL REFERENCES saved_insights(id) ON DELETE CASCADE,
    id uuid NOT NULL,
    snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object'),
    PRIMARY KEY (saved_insight_id, id)
);

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP TABLE IF EXISTS saved_retention_alert_history;
UPDATE saved_insights
SET alert_comparison = '', alert_threshold = 0, alert_min_entrants = 0,
    alert_state = 'ok', last_value = NULL, last_error = '', last_run_at = NULL,
    next_check_at = CASE WHEN digest = '' THEN NULL ELSE COALESCE(next_digest_at, now()) END,
    channel_ids = CASE WHEN digest = '' THEN '{}'::uuid[] ELSE channel_ids END,
    updated_at = now()
WHERE alert_comparison = 'retention_period_drop';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_chk'
    ) THEN
        ALTER TABLE saved_insights
            ADD CONSTRAINT saved_insights_chk CHECK (
                key ~ '^[a-z][a-z0-9_-]{0,63}$'
                AND length(name) BETWEEN 1 AND 128
                AND kind IN ('events', 'funnel', 'retention')
                AND jsonb_typeof(query) = 'object'
                AND range_days BETWEEN 1 AND 400
                AND digest IN ('', 'daily', 'weekly')
                AND alert_comparison IN ('', 'gt', 'gte', 'lt', 'lte', 'previous_period_drop')
                AND alert_threshold = alert_threshold
                AND cardinality(channel_ids) <= 5
                AND alert_state IN ('ok', 'firing')
                AND length(last_error) <= 512
                AND length(created_by) BETWEEN 1 AND 256
                AND ((digest = '' AND alert_comparison = '') = (next_check_at IS NULL))) NOT VALID,
            ADD CONSTRAINT saved_insights_regression_chk CHECK (
                CASE WHEN alert_comparison = 'previous_period_drop' THEN
                    kind = 'funnel' AND alert_min_entrants BETWEEN 1 AND 200000
                    AND alert_threshold > 0 AND alert_threshold <= 1
                ELSE alert_min_entrants = 0 END) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd

ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_chk;
ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_regression_chk;
ALTER TABLE saved_insights DROP CONSTRAINT IF EXISTS saved_insights_retention_alert_chk, DROP CONSTRAINT IF EXISTS saved_insights_drop_rules_chk;
RESET lock_timeout;

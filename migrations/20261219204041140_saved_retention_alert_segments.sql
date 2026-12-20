-- filename: 20261219204041140_saved_retention_alert_segments.sql
-- migration-compat: contract
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- A previous worker copies the rule into the snapshot but doesn't calculate
-- segments. Reject that write so it cannot settle a breach without evidence.
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_retention_alert_history'::regclass AND conname = 'saved_retention_alert_segments_chk'
    ) THEN
        ALTER TABLE saved_retention_alert_history
            ADD CONSTRAINT saved_retention_alert_segments_chk CHECK (
                COALESCE(snapshot #>> '{alert,segment_property}', '') = ''
                OR COALESCE(
                    jsonb_typeof(snapshot -> 'segments') = 'object'
                    AND snapshot #>> '{segments,property}' = snapshot #>> '{alert,segment_property}',
                    false
                )
            ) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd

ALTER TABLE saved_retention_alert_history VALIDATE CONSTRAINT saved_retention_alert_segments_chk;

-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_expanded_chk'
    ) AND EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_chk'
          AND pg_get_constraintdef(oid) LIKE '%alert_segment_property%'
    ) THEN
        ALTER TABLE saved_insights
            ADD CONSTRAINT saved_insights_drop_rules_expanded_chk CHECK (
                CASE WHEN alert_comparison = 'previous_period_drop' THEN
                    kind = 'funnel' AND alert_min_entrants BETWEEN 1 AND 200000
                    AND alert_threshold > 0 AND alert_threshold <= 1
                WHEN alert_comparison = 'retention_period_drop' THEN
                    kind = 'retention' AND alert_min_entrants BETWEEN 1 AND 200000
                    AND alert_threshold > 0 AND alert_threshold <= 1
                ELSE alert_min_entrants = 0 END) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $migration$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_expanded_chk'
    ) THEN
        ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_drop_rules_expanded_chk;
    END IF;
END
$migration$;
-- +goose StatementEnd

-- Keep the original name for replay of the migration that introduced it.
-- +goose StatementBegin
DO $migration$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_expanded_chk'
    ) THEN
        ALTER TABLE saved_insights DROP CONSTRAINT IF EXISTS saved_insights_drop_rules_chk;
        ALTER TABLE saved_insights RENAME CONSTRAINT saved_insights_drop_rules_expanded_chk TO saved_insights_drop_rules_chk;
    END IF;
END
$migration$;
-- +goose StatementEnd

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_legacy_chk'
    ) AND EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_chk'
          AND pg_get_constraintdef(oid) NOT LIKE '%alert_segment_property%'
    ) THEN
        ALTER TABLE saved_insights
            ADD CONSTRAINT saved_insights_drop_rules_legacy_chk CHECK (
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

UPDATE saved_insights SET alert_segment_property = '', updated_at = now()
WHERE alert_comparison = 'retention_period_drop' AND alert_segment_property <> '';

-- +goose StatementBegin
DO $migration$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_legacy_chk'
    ) THEN
        ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_drop_rules_legacy_chk;
    END IF;
END
$migration$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $migration$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_drop_rules_legacy_chk'
    ) THEN
        ALTER TABLE saved_insights DROP CONSTRAINT IF EXISTS saved_insights_drop_rules_chk;
        ALTER TABLE saved_insights RENAME CONSTRAINT saved_insights_drop_rules_legacy_chk TO saved_insights_drop_rules_chk;
    END IF;
END
$migration$;
-- +goose StatementEnd

ALTER TABLE saved_retention_alert_history DROP CONSTRAINT IF EXISTS saved_retention_alert_segments_chk;

RESET lock_timeout;

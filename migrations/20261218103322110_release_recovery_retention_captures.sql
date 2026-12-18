-- filename: 20261217175905675_release_recovery_retention_captures.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_recovery_retention_captures (
    cohort_id uuid NOT NULL REFERENCES saved_account_cohorts(id) ON DELETE CASCADE,
    fix_activation_id uuid NOT NULL,
    segment_index integer NOT NULL CHECK (segment_index >= 0),
    follow_up_days integer NOT NULL CHECK (follow_up_days IN (1, 3, 7)),
    ready_at timestamptz NOT NULL,
    next_check_at timestamptz,
    lease_until timestamptz,
    unavailable_reason text,
    PRIMARY KEY (cohort_id, fix_activation_id, segment_index, follow_up_days),
    CHECK (lease_until IS NULL OR next_check_at IS NOT NULL),
    CHECK (unavailable_reason IS NULL OR next_check_at IS NULL)
);

CREATE INDEX IF NOT EXISTS release_recovery_retention_captures_due
    ON release_recovery_retention_captures (next_check_at, cohort_id, fix_activation_id, segment_index, follow_up_days)
    WHERE next_check_at IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS release_recovery_retention_captures;

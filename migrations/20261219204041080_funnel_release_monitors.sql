-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS funnel_release_monitors (
    environment_id uuid PRIMARY KEY REFERENCES project_environments(id) ON DELETE CASCADE,
    report_id uuid NOT NULL REFERENCES saved_insights(id) ON DELETE CASCADE,
    revision uuid NOT NULL,
    channel_id uuid NOT NULL,
    threshold double precision NOT NULL CHECK (threshold > 0 AND threshold <= 1),
    min_entrants integer NOT NULL CHECK (min_entrants BETWEEN 1 AND 200000),
    started_at timestamptz NOT NULL,
    next_check_at timestamptz NOT NULL,
    lease_until timestamptz
);

CREATE INDEX IF NOT EXISTS funnel_release_monitors_due ON funnel_release_monitors (next_check_at, environment_id);

CREATE TABLE IF NOT EXISTS funnel_release_monitor_checks (
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    activation_id uuid NOT NULL,
    monitor_revision uuid NOT NULL,
    checked_at timestamptz NOT NULL,
    review_id uuid REFERENCES funnel_release_comparison_reviews(id) ON DELETE SET NULL,
    notify boolean NOT NULL,
    dispatch_started_at timestamptz,
    PRIMARY KEY (environment_id, activation_id)
);

CREATE INDEX IF NOT EXISTS funnel_release_monitor_checks_to_send
    ON funnel_release_monitor_checks (checked_at, environment_id, activation_id)
    WHERE notify AND dispatch_started_at IS NULL AND review_id IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE funnel_release_monitor_checks;
DROP TABLE funnel_release_monitors;

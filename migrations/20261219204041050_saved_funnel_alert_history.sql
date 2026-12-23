-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS saved_funnel_alert_history (
    id uuid PRIMARY KEY,
    saved_insight_id uuid NOT NULL REFERENCES saved_insights(id) ON DELETE CASCADE,
    occurred_at timestamptz NOT NULL,
    transition text NOT NULL CHECK (transition IN ('fired', 'recovered')),
    drop_fraction double precision NOT NULL CHECK (drop_fraction BETWEEN -1 AND 1),
    snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object')
);

CREATE INDEX IF NOT EXISTS saved_funnel_alert_history_insight_occurred
    ON saved_funnel_alert_history (saved_insight_id, occurred_at DESC, id DESC);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS saved_funnel_alert_history;

-- filename: 20261219145501150_saved_retention_alert_missed_accounts.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS saved_retention_alert_missed_accounts (
    saved_insight_id uuid NOT NULL,
    alert_id uuid NOT NULL,
    segment_index integer NOT NULL CHECK (segment_index >= 0),
    customer_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    PRIMARY KEY (saved_insight_id, alert_id, segment_index, customer_id),
    CONSTRAINT saved_retention_missed_accounts_alert_fkey
        FOREIGN KEY (saved_insight_id, alert_id)
        REFERENCES saved_retention_alert_history(saved_insight_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS saved_retention_missed_accounts_customer_idx
    ON saved_retention_alert_missed_accounts (customer_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS saved_retention_alert_missed_accounts;

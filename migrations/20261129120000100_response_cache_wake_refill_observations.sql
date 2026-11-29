-- +goose Up
CREATE TABLE response_cache_wake_refill_observations (
    rule_id uuid NOT NULL REFERENCES edge_rules (id) ON DELETE CASCADE,
    wake_id uuid NOT NULL,
    outcome text NOT NULL CHECK (outcome IN ('demand', 'used')),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (rule_id, wake_id, outcome)
);
CREATE INDEX response_cache_wake_refill_observations_demand_idx
    ON response_cache_wake_refill_observations (rule_id, observed_at)
    WHERE outcome = 'demand';
CREATE INDEX response_cache_wake_refill_observations_age_idx
    ON response_cache_wake_refill_observations (observed_at);

-- +goose Down
DROP TABLE response_cache_wake_refill_observations;

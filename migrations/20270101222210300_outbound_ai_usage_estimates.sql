-- filename: 20270101222210300_outbound_ai_usage_estimates.sql
-- migration-compat: expand
-- ADR-20261231150000 amendment 3: why the gateway estimated AI calls, by day.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS outbound_ai_usage_estimates_daily (
    integration_id  uuid NOT NULL REFERENCES outbound_integrations(id) ON DELETE CASCADE,
    usage_date      date NOT NULL,
    caller          text NOT NULL CHECK (length(caller) BETWEEN 1 AND 64),
    model           text NOT NULL CHECK (length(model) BETWEEN 1 AND 128),
    reason          text NOT NULL CHECK (reason IN ('received_text', 'run_time', 'no_answer', 'reserved_maximum')),
    requests        bigint NOT NULL CHECK (requests >= 1),
    cost_millicents bigint NOT NULL CHECK (cost_millicents >= 0),
    PRIMARY KEY (integration_id, usage_date, caller, model, reason)
);
CREATE INDEX IF NOT EXISTS outbound_ai_usage_estimates_daily_usage_date_idx ON outbound_ai_usage_estimates_daily (usage_date);
COMMENT ON TABLE outbound_ai_usage_estimates_daily IS 'ADR-20261231150000 amendment 3: the part of outbound_ai_usage_daily whose usage the provider did not report, by how it was estimated; outboundd only.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS outbound_ai_usage_estimates_daily;

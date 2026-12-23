-- filename: 20261223212305300_ai_customer_limit_last_refused.sql
-- migration-compat: expand
-- ADR-20261223120000 §2: the once-a-day marker of a reached AI customer limit
-- also records the last refusal and whether the customer's plan set the limit
-- (else its own or the integration's). An outboundd without this leaves both
-- null: refused at created_at, limit of unknown origin.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_customer_limit_events
    ADD COLUMN IF NOT EXISTS last_refused_at timestamptz,
    ADD COLUMN IF NOT EXISTS from_plan boolean;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_customer_limit_events
    DROP COLUMN IF EXISTS last_refused_at,
    DROP COLUMN IF EXISTS from_plan;

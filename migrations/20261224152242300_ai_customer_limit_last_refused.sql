-- filename: 20261224152242300_ai_customer_limit_last_refused.sql
-- migration-compat: expand
-- ADR-20261223121500 §2: the once-a-day marker of a reached AI customer limit
-- also records the last refusal and the limit that refused it. An outboundd
-- without this leaves both null: refused at created_at, limit unknown.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_customer_limit_events
    ADD COLUMN IF NOT EXISTS last_refused_at timestamptz,
    ADD COLUMN IF NOT EXISTS limit_value bigint;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_customer_limit_events
    DROP COLUMN IF EXISTS last_refused_at,
    DROP COLUMN IF EXISTS limit_value;

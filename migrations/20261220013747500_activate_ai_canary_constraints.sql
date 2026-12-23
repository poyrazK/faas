-- migration-compat: expand
-- ADR-20261217151500.
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE outbound_ai_route_canaries DROP CONSTRAINT IF EXISTS outbound_ai_route_canaries_state_chk;
ALTER TABLE outbound_ai_prompt_canaries DROP CONSTRAINT IF EXISTS outbound_ai_prompt_canaries_state_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- Historical rollback reasons may include cost or flagged calls. Restrict new writes only.
ALTER TABLE outbound_ai_route_canaries
    ADD CONSTRAINT outbound_ai_route_canaries_state_chk CHECK (
        (state = 'active' AND reason IS NULL AND decided_at IS NULL)
        OR (state = 'rolled_back' AND reason IN ('error_rate', 'latency') AND decided_at IS NOT NULL)
    ) NOT VALID;
ALTER TABLE outbound_ai_prompt_canaries
    ADD CONSTRAINT outbound_ai_prompt_canaries_state_chk CHECK (
        (state = 'active' AND reason IS NULL AND decided_at IS NULL)
        OR (state = 'rolled_back' AND reason IN ('error_rate', 'latency') AND decided_at IS NOT NULL)
    ) NOT VALID;

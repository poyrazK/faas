-- migration-compat: expand
-- ADR-20261217151500.
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE outbound_ai_route_canaries VALIDATE CONSTRAINT outbound_ai_route_canaries_expanded_state_chk;
ALTER TABLE outbound_ai_prompt_canaries VALIDATE CONSTRAINT outbound_ai_prompt_canaries_expanded_state_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';

SELECT 1;

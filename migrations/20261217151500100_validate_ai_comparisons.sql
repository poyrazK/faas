-- +goose Up
ALTER TABLE outbound_ai_route_canaries VALIDATE CONSTRAINT outbound_ai_route_canaries_state_chk;
ALTER TABLE outbound_ai_prompt_canaries VALIDATE CONSTRAINT outbound_ai_prompt_canaries_state_chk;

-- +goose Down
SELECT 1;

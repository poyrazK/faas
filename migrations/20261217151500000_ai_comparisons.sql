-- +goose Up
-- ADR-20261217151500. All existing canaries keep NULL thresholds.
CREATE TABLE outbound_ai_comparisons (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    route_id uuid NOT NULL REFERENCES outbound_ai_routes(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    state text NOT NULL CHECK (state IN ('planning','ready','pending','running','done','failed')),
    request jsonb,
    result jsonb
);
CREATE INDEX outbound_ai_comparisons_route ON outbound_ai_comparisons(route_id,created_at);
CREATE INDEX outbound_ai_comparisons_queue ON outbound_ai_comparisons(state,created_at);

ALTER TABLE outbound_ai_route_target_minutes ADD COLUMN flagged_calls bigint NOT NULL DEFAULT 0;
ALTER TABLE outbound_ai_route_canaries
    ADD COLUMN max_cost_increase_percent integer,
    ADD COLUMN max_flagged_rate_increase integer,
    DROP CONSTRAINT outbound_ai_route_canaries_state_chk,
    ADD CONSTRAINT outbound_ai_route_canaries_state_chk CHECK ((state = 'active' AND reason IS NULL AND decided_at IS NULL) OR (state = 'rolled_back' AND reason IN ('error_rate','latency','cost_per_call','flagged_rate') AND decided_at IS NOT NULL)) NOT VALID;

ALTER TABLE outbound_ai_prompt_version_minutes ADD COLUMN flagged_calls bigint NOT NULL DEFAULT 0;
ALTER TABLE outbound_ai_prompt_canaries
    ADD COLUMN max_cost_increase_percent integer,
    ADD COLUMN max_flagged_rate_increase integer,
    DROP CONSTRAINT outbound_ai_prompt_canaries_state_chk,
    ADD CONSTRAINT outbound_ai_prompt_canaries_state_chk CHECK ((state = 'active' AND reason IS NULL AND decided_at IS NULL) OR (state = 'rolled_back' AND reason IN ('error_rate','latency','cost_per_call','flagged_rate') AND decided_at IS NOT NULL)) NOT VALID;

-- +goose Down
DROP TABLE outbound_ai_comparisons;
ALTER TABLE outbound_ai_route_target_minutes DROP COLUMN flagged_calls;
ALTER TABLE outbound_ai_route_canaries DROP COLUMN max_cost_increase_percent, DROP COLUMN max_flagged_rate_increase,
    DROP CONSTRAINT outbound_ai_route_canaries_state_chk,
    ADD CONSTRAINT outbound_ai_route_canaries_state_chk CHECK ((state = 'active' AND reason IS NULL AND decided_at IS NULL) OR (state = 'rolled_back' AND reason IN ('error_rate','latency') AND decided_at IS NOT NULL)) NOT VALID;
ALTER TABLE outbound_ai_prompt_version_minutes DROP COLUMN flagged_calls;
ALTER TABLE outbound_ai_prompt_canaries DROP COLUMN max_cost_increase_percent, DROP COLUMN max_flagged_rate_increase,
    DROP CONSTRAINT outbound_ai_prompt_canaries_state_chk,
    ADD CONSTRAINT outbound_ai_prompt_canaries_state_chk CHECK ((state = 'active' AND reason IS NULL AND decided_at IS NULL) OR (state = 'rolled_back' AND reason IN ('error_rate','latency') AND decided_at IS NOT NULL)) NOT VALID;

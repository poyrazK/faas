-- migration-compat: expand
-- ADR-20261217151500.
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Keep the original check in force while the wider one is validated.
ALTER TABLE outbound_ai_prompt_version_minutes ADD COLUMN IF NOT EXISTS flagged_calls bigint NOT NULL DEFAULT 0;
ALTER TABLE outbound_ai_prompt_canaries
    ADD COLUMN IF NOT EXISTS max_cost_increase_percent integer,
    ADD COLUMN IF NOT EXISTS max_flagged_rate_increase integer;

-- +goose StatementBegin
DO $canary$
BEGIN
    IF NOT EXISTS (
        SELECT FROM pg_constraint
        WHERE conrelid = 'outbound_ai_prompt_canaries'::regclass AND conname = 'outbound_ai_prompt_canaries_expanded_state_chk'
    ) THEN
        ALTER TABLE outbound_ai_prompt_canaries
            ADD CONSTRAINT outbound_ai_prompt_canaries_expanded_state_chk CHECK (
                (state = 'active' AND reason IS NULL AND decided_at IS NULL)
                OR (state = 'rolled_back' AND reason IN ('error_rate', 'latency', 'cost_per_call', 'flagged_rate') AND decided_at IS NOT NULL)
            ) NOT VALID;
    END IF;
END
$canary$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE outbound_ai_prompt_canaries
    DROP CONSTRAINT outbound_ai_prompt_canaries_expanded_state_chk,
    DROP COLUMN max_cost_increase_percent,
    DROP COLUMN max_flagged_rate_increase;
ALTER TABLE outbound_ai_prompt_version_minutes DROP COLUMN flagged_calls;

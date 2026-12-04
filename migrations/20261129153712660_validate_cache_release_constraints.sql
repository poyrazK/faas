-- filename: 20261129153712660_validate_cache_release_constraints.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE scheduled_releases
    VALIDATE CONSTRAINT scheduled_release_cache_policy,
    VALIDATE CONSTRAINT scheduled_release_cache_outcome,
    VALIDATE CONSTRAINT scheduled_cache_candidate_start_plan,
    VALIDATE CONSTRAINT scheduled_cache_candidate_start_state,
    VALIDATE CONSTRAINT scheduled_cache_cutover_delay_reason;

ALTER TABLE release_approval_events
    VALIDATE CONSTRAINT release_approval_events_cache_event_check,
    VALIDATE CONSTRAINT release_approval_events_cache_state_check;

-- +goose Down
-- Validation can remain in effect until the earlier migrations remove the constraints.
SELECT 1;

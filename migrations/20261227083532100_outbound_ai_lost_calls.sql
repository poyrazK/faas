-- filename: 20261227083532100_outbound_ai_lost_calls.sql
-- migration-compat: expand
-- ADR-20261223121730 amendment 2: a billable AI call's lease says how to
-- settle the call if its gateway host dies. A NULL lease (an older outboundd,
-- or a call that is not billed) is dropped at expiry as before.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_admission_leases ADD COLUMN IF NOT EXISTS ai_call jsonb;
COMMENT ON COLUMN outbound_admission_leases.ai_call IS 'ADR-20261223121730 amendment 2: the caller, model, estimated usage and canary call of a billable AI call. outboundd settles an expired lease that has it at its reservation.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_admission_leases DROP COLUMN IF EXISTS ai_call;

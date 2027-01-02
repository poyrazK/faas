-- filename: 20270102083304100_financial_budget_combined_meters.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20270101150000: budgets may select managed_postgres, models and
-- provider_models, and the pause_and_ask action. The wider check replaces
-- financial_budget_policies_spec_v2_check in three steps: added NOT VALID
-- here, validated by 20270102083304200, and the old check dropped by
-- 20270102083304300. apid refuses the meters until combined-budgets is on.
DO $combined_meters_replay$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='financial_budget_policies'::regclass AND conname='financial_budget_policies_spec_v3_check') THEN
ALTER TABLE financial_budget_policies ADD CONSTRAINT financial_budget_policies_spec_v3_check CHECK (
    jsonb_typeof(spec) = 'object'
    AND spec ?& ARRAY['name','scope','currency','meters','basis','limit_millicents','notify_millicents','mode','action','drain_seconds','resume_rule','enabled']
    AND jsonb_typeof(spec->'name') = 'string' AND length(spec->>'name') BETWEEN 1 AND 128
    AND jsonb_typeof(spec->'scope') = 'object' AND spec->'scope'->>'kind' IN ('account','project','environment','app','job')
    AND spec->>'currency' IN ('EUR', 'USD')
    AND jsonb_typeof(spec->'meters') = 'array' AND jsonb_array_length(spec->'meters') BETWEEN 1 AND 6
    AND spec->'meters' <@ '["compute","egress","managed_postgres","models","object_storage","provider_models"]'::jsonb
    AND spec->>'basis' IN ('net_usage','gross_usage')
    AND jsonb_typeof(spec->'limit_millicents') = 'number' AND (spec->>'limit_millicents')::bigint BETWEEN 0 AND 9007199254740991
    AND jsonb_typeof(spec->'notify_millicents') = 'array' AND jsonb_array_length(spec->'notify_millicents') <= 8
    AND spec->>'mode' IN ('monitored','strict')
    AND spec->>'action' IN ('notify','pause_and_ask','reject_traffic','suspend_background','stop_previews','suspend_workloads')
    AND jsonb_typeof(spec->'drain_seconds') = 'number' AND (spec->>'drain_seconds')::integer BETWEEN 0 AND 300
    AND spec->>'resume_rule' IN ('manual','next_period')
    AND jsonb_typeof(spec->'enabled') = 'boolean'
) NOT VALID;
 END IF;
END $combined_meters_replay$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE financial_budget_policies DROP CONSTRAINT IF EXISTS financial_budget_policies_spec_v3_check;
-- +goose StatementEnd

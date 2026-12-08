-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_approval_requests
    ADD COLUMN IF NOT EXISTS comparison_execution_status text,
    ADD COLUMN IF NOT EXISTS comparison_execution_lease_until timestamptz,
    ADD COLUMN IF NOT EXISTS comparison_execution_audit_id bigint,
    ADD COLUMN IF NOT EXISTS comparison_execution_code text;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_approval_requests'::regclass
                   AND conname = 'agent_approval_requests_comparison_execution_check') THEN
        ALTER TABLE agent_approval_requests ADD CONSTRAINT agent_approval_requests_comparison_execution_check CHECK (
                CASE WHEN comparison_execution_status IS NULL THEN
                    comparison_execution_lease_until IS NULL AND comparison_execution_audit_id IS NULL AND comparison_execution_code IS NULL
                ELSE comparison_advance IS NOT NULL AND status = 'consumed' AND decided_by IS NOT NULL
                    AND comparison_execution_status IN ('queued', 'applying', 'applied', 'stale', 'blocked')
                    AND ((comparison_execution_status = 'applying') = (comparison_execution_lease_until IS NOT NULL))
                    AND ((comparison_execution_status = 'applied') = (comparison_execution_audit_id IS NOT NULL))
                    AND ((comparison_execution_status IN ('stale', 'blocked')) = (comparison_execution_code IS NOT NULL))
                END
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd


-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_approval_requests
    DROP COLUMN comparison_execution_status, DROP COLUMN comparison_execution_lease_until,
    DROP COLUMN comparison_execution_audit_id, DROP COLUMN comparison_execution_code;

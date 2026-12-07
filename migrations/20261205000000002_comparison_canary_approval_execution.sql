-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_approval_requests
    ADD COLUMN comparison_execution_status text,
    ADD COLUMN comparison_execution_lease_until timestamptz,
    ADD COLUMN comparison_execution_audit_id bigint,
    ADD COLUMN comparison_execution_code text,
    ADD CONSTRAINT agent_approval_requests_comparison_execution_check CHECK (
        CASE WHEN comparison_execution_status IS NULL THEN
            comparison_execution_lease_until IS NULL AND comparison_execution_audit_id IS NULL AND comparison_execution_code IS NULL
        ELSE comparison_advance IS NOT NULL AND status = 'consumed' AND decided_by IS NOT NULL
            AND comparison_execution_status IN ('queued', 'applying', 'applied', 'stale', 'blocked')
            AND ((comparison_execution_status = 'applying') = (comparison_execution_lease_until IS NOT NULL))
            AND ((comparison_execution_status = 'applied') = (comparison_execution_audit_id IS NOT NULL))
            AND ((comparison_execution_status IN ('stale', 'blocked')) = (comparison_execution_code IS NOT NULL))
        END
    ) NOT VALID;

CREATE INDEX agent_approval_requests_comparison_execution_idx ON agent_approval_requests (decided_at, id)
    WHERE comparison_execution_status IN ('queued', 'applying');

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP INDEX agent_approval_requests_comparison_execution_idx;
ALTER TABLE agent_approval_requests
    DROP COLUMN comparison_execution_status, DROP COLUMN comparison_execution_lease_until,
    DROP COLUMN comparison_execution_audit_id, DROP COLUMN comparison_execution_code;

-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- These indexes are new in this release. Dropping an incomplete build before
-- retrying keeps interruption from leaving an invalid index in the schema.
DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_automatic_idx;
CREATE INDEX CONCURRENTLY deployment_promotion_receipts_automatic_idx ON deployment_promotion_receipts(automatic_verify_after, accepted_at)
    WHERE automatic AND serving_verification->'production' IS NULL;

DROP INDEX CONCURRENTLY IF EXISTS github_check_updates_production_workflow_run;
CREATE UNIQUE INDEX CONCURRENTLY github_check_updates_production_workflow_run
    ON github_check_updates (production_workflow_repository_id, production_workflow_run_id)
    WHERE production_workflow_run_id IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_incident_repair_due_idx;
CREATE INDEX CONCURRENTLY deployment_promotion_receipts_incident_repair_due_idx
    ON deployment_promotion_receipts (incident_repair_verify_after, app_id, attempt_id)
    WHERE incident_repair_verify_after IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_production_due_idx;
CREATE INDEX CONCURRENTLY deployment_promotion_receipts_production_due_idx
    ON deployment_promotion_receipts (production_verify_after, app_id, attempt_id)
    WHERE production_verify_after IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS deployment_rollback_operations_production_due_idx;
CREATE INDEX CONCURRENTLY deployment_rollback_operations_production_due_idx
    ON deployment_rollback_operations (production_verify_after, id)
    WHERE production_verify_after IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS agent_approval_requests_comparison_execution_idx;
CREATE INDEX CONCURRENTLY agent_approval_requests_comparison_execution_idx ON agent_approval_requests (decided_at, id)
    WHERE comparison_execution_status IN ('queued', 'applying');

DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_repair_preview_due;
CREATE INDEX CONCURRENTLY deployment_promotion_receipts_repair_preview_due
    ON deployment_promotion_receipts (repair_preview_verify_after, app_id, attempt_id)
    WHERE repair_preview_verify_after IS NOT NULL;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_repair_preview_due;
DROP INDEX CONCURRENTLY IF EXISTS agent_approval_requests_comparison_execution_idx;
DROP INDEX CONCURRENTLY IF EXISTS deployment_rollback_operations_production_due_idx;
DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_production_due_idx;
DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_incident_repair_due_idx;
DROP INDEX CONCURRENTLY IF EXISTS github_check_updates_production_workflow_run;
DROP INDEX CONCURRENTLY IF EXISTS deployment_promotion_receipts_automatic_idx;
RESET lock_timeout;

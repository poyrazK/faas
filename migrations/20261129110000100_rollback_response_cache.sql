-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'response_cache_publications'::regclass AND attname = 'rollback_operation_id' AND NOT attisdropped
    ) THEN
        ALTER TABLE response_cache_publications ADD COLUMN IF NOT EXISTS rollback_operation_id uuid;
        DROP INDEX response_cache_publication_deployment_idx;
        CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publication_deployment_idx
            ON response_cache_publications (app_id, target_deployment_id)
            WHERE target_deployment_id IS NOT NULL AND retry_of IS NULL AND rollback_operation_id IS NULL;
        CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publication_rollback_idx
            ON response_cache_publications (rollback_operation_id)
            WHERE rollback_operation_id IS NOT NULL AND retry_of IS NULL;

        -- A rollback cache job is discovered only after the exact target takes full
        -- production traffic. The rollback transaction owns traffic, never cache I/O.
        CREATE VIEW response_cache_rollback_targets AS
        SELECT t.app_id, t.deployment_id, t.updated_at, t.activated_at, operation.id AS rollback_operation_id
        FROM response_cache_deploy_targets t JOIN deployments d ON d.id = t.deployment_id
        JOIN LATERAL (
            SELECT r.id, r.requested_at FROM deployment_rollbacks r
            WHERE r.app_id = t.app_id AND r.target_deployment_id = t.deployment_id AND r.from_deployment_id IS NOT NULL
              AND r.status IN ('preparing', 'complete') AND r.requested_at <= t.activated_at
              AND (r.finished_at IS NULL OR r.finished_at = t.activated_at)
            UNION ALL
            SELECT r.id, (r.receipt->>'created_at')::timestamptz FROM deployment_rollback_operations r
            WHERE r.app_id = t.app_id AND r.target_deployment_id = t.deployment_id AND r.status IN ('routing', 'complete')
              AND (r.receipt->>'created_at')::timestamptz <= t.activated_at
              AND (r.status = 'routing' OR t.activated_at <= (r.receipt->>'completed_at')::timestamptz + interval '1 second')
            ORDER BY 2 DESC, id LIMIT 1
        ) operation ON true
        WHERE t.activated_at = d.rollout_completed_at AND t.activated_at > t.updated_at;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP VIEW response_cache_rollback_targets;
DROP INDEX response_cache_publication_rollback_idx;
DROP INDEX response_cache_publication_deployment_idx;
DELETE FROM response_cache_publications WHERE rollback_operation_id IS NOT NULL;
ALTER TABLE response_cache_publications DROP COLUMN rollback_operation_id;
CREATE UNIQUE INDEX response_cache_publication_deployment_idx
    ON response_cache_publications (app_id, target_deployment_id)
    WHERE target_deployment_id IS NOT NULL AND retry_of IS NULL;

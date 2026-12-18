-- +goose NO TRANSACTION
-- migration-compat: expand
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_index
               WHERE indexrelid = to_regclass('public.deployment_rollback_operations_promotion_idx')
                 AND NOT indisvalid) THEN
        DROP INDEX public.deployment_rollback_operations_promotion_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS deployment_rollback_operations_promotion_idx
    ON deployment_rollback_operations
       (app_id, current_deployment_id, target_deployment_id, (receipt->>'promotion_attempt_id'), updated_at DESC, id DESC)
    WHERE scope = 'default' AND receipt ? 'promotion_attempt_id';

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DROP INDEX CONCURRENTLY IF EXISTS deployment_rollback_operations_promotion_idx;

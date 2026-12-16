-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_rollback_protections ADD COLUMN IF NOT EXISTS undo_until timestamptz;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_rollback_protects_artifact(key text) RETURNS boolean
    LANGUAGE sql
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM project_rollback_deploy_protections
        WHERE (storage_keys @> ARRAY[key] OR
               (left(key, 5) = 'sigs/' AND right(key, 4) = '.sig'
                AND storage_keys @> ARRAY[substring(key from 6 for greatest(length(key) - 9, 0))]))
          AND expires_at > clock_timestamp()
    ) OR EXISTS (
        SELECT 1 FROM project_rollback_undo_artifact_holds
        WHERE storage_keys @> ARRAY[key]
          AND (expires_at IS NULL OR expires_at > clock_timestamp())
    ) OR EXISTS (
        SELECT 1 FROM app_rollback_protections
        WHERE storage_keys @> ARRAY[key]
          AND greatest(automatic_until, manual_until, undo_until) > clock_timestamp()
    );
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_rollback_protects_artifact(key text) RETURNS boolean
    LANGUAGE sql
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM project_rollback_deploy_protections
        WHERE (storage_keys @> ARRAY[key] OR
               (left(key, 5) = 'sigs/' AND right(key, 4) = '.sig'
                AND storage_keys @> ARRAY[substring(key from 6 for greatest(length(key) - 9, 0))]))
          AND expires_at > clock_timestamp()
    ) OR EXISTS (
        SELECT 1 FROM project_rollback_undo_artifact_holds
        WHERE storage_keys @> ARRAY[key]
          AND (expires_at IS NULL OR expires_at > clock_timestamp())
    ) OR EXISTS (
        SELECT 1 FROM app_rollback_protections
        WHERE storage_keys @> ARRAY[key]
          AND greatest(automatic_until, manual_until) > clock_timestamp()
    );
$$;
-- +goose StatementEnd
ALTER TABLE app_rollback_protections DROP COLUMN undo_until;

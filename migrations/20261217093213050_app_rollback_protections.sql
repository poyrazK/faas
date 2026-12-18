-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS app_rollback_protections (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    health text DEFAULT 'unknown' NOT NULL CHECK (health IN ('unknown','healthy','failed')),
    observed_at timestamptz,
    source text DEFAULT '' NOT NULL,
    automatic_until timestamptz,
    manual_until timestamptz,
    storage_keys text[] DEFAULT '{}' NOT NULL,
    layer_bytes bigint DEFAULT 0 NOT NULL
);
CREATE INDEX IF NOT EXISTS app_rollback_protections_recent ON app_rollback_protections (app_id, observed_at DESC);
CREATE INDEX IF NOT EXISTS app_rollback_protections_keys ON app_rollback_protections USING gin (storage_keys);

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
    );
$$;
-- +goose StatementEnd
DROP TABLE app_rollback_protections;

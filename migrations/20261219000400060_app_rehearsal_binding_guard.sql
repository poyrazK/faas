-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_api_sandbox_postgres_binding() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM apps
        WHERE id = NEW.app_id AND starts_with(preview_of_slug, 'api-sandbox:')
          AND NOT (
              NEW.database_id = NEW.app_id AND NEW.scope = 'default'
              AND CASE
                  WHEN manifest #> '{api_sandbox_replay,postgres_rehearsal}' IS NOT NULL THEN
                      NEW.access = 'read_only' AND visibility = 'internal' AND public_auth_mode = 'internal_only'
                      AND NEW.environment_key = COALESCE(manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,environment_key}', '')
                      AND EXISTS (
                          SELECT 1 FROM managed_postgres_databases d
                          WHERE d.id = NEW.database_id AND d.account_id = NEW.account_id
                            AND d.restore_source_database_id::text = manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,source_database_id}'
                      )
                  ELSE (NEW.environment_key = 'DATABASE_URL' AND NEW.access = 'read_write')
                       OR (NEW.environment_key = 'MIGRATION_DATABASE_URL' AND NEW.access = 'migration')
              END
          )
    ) OR EXISTS (
        SELECT 1 FROM apps
        WHERE id = NEW.database_id AND id <> NEW.app_id AND starts_with(preview_of_slug, 'api-sandbox:')
    ) THEN
        RAISE EXCEPTION 'API sandbox database bindings are dedicated to the sandbox'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'managed_postgres_sandbox_binding';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_api_sandbox_postgres_binding() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM apps
        WHERE id = NEW.app_id AND starts_with(preview_of_slug, 'api-sandbox:')
          AND NOT (
              NEW.database_id = NEW.app_id AND NEW.scope = 'default'
              AND ((NEW.environment_key = 'DATABASE_URL' AND NEW.access = 'read_write')
                  OR (NEW.environment_key = 'MIGRATION_DATABASE_URL' AND NEW.access = 'migration'))
          )
    ) OR EXISTS (
        SELECT 1 FROM apps
        WHERE id = NEW.database_id AND id <> NEW.app_id AND starts_with(preview_of_slug, 'api-sandbox:')
    ) THEN
        RAISE EXCEPTION 'API sandbox database bindings are dedicated to the sandbox'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'managed_postgres_sandbox_binding';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

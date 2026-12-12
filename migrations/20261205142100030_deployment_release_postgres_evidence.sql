-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS deployment_release_postgres_evidence (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    bindings jsonb NOT NULL CHECK (jsonb_typeof(bindings) = 'object')
);

CREATE TABLE IF NOT EXISTS migration_task_postgres_evidence (
    task_id uuid PRIMARY KEY REFERENCES app_tasks(id) ON DELETE CASCADE,
    bindings jsonb NOT NULL CHECK (jsonb_typeof(bindings) IN ('null', 'object'))
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mark_started_migration_task_postgres_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- A row with JSON null requires evidence. Only tasks started before
    -- this migration may lack a row, even during a rolling upgrade.
    INSERT INTO migration_task_postgres_evidence (task_id, bindings)
    VALUES (NEW.id, 'null'::jsonb)
    ON CONFLICT (task_id) DO NOTHING;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER mark_started_migration_task_postgres_evidence
    AFTER UPDATE OF started_at ON app_tasks
    FOR EACH ROW
    WHEN (OLD.started_at IS NULL AND NEW.started_at IS NOT NULL AND NEW.kind IN ('release', 'schema'))
    EXECUTE FUNCTION mark_started_migration_task_postgres_evidence();

-- +goose Down
DROP TRIGGER mark_started_migration_task_postgres_evidence ON app_tasks;
DROP FUNCTION mark_started_migration_task_postgres_evidence();
DROP TABLE migration_task_postgres_evidence;
DROP TABLE deployment_release_postgres_evidence;

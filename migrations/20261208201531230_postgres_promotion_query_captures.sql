-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_postgres_promotion_captures (
    promotion_id uuid PRIMARY KEY REFERENCES project_environment_promotions(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    binding_id uuid NOT NULL,
    app_id uuid NOT NULL,
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    org_id uuid NOT NULL,
    database_account_id uuid NOT NULL,
    provider_resource_id text NOT NULL,
    previous_release_id uuid NOT NULL,
    target_release_id uuid NOT NULL,
    ready_at timestamptz NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    lease_token uuid,
    captured_at timestamptz,
    result jsonb,
    CONSTRAINT project_postgres_promotion_capture_result_check CHECK (
        (captured_at IS NULL AND result IS NULL)
        OR (captured_at IS NOT NULL AND result IS NOT NULL AND jsonb_typeof(result) = 'object' AND lease_token IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS project_postgres_promotion_captures_due_idx
    ON project_postgres_promotion_captures (next_attempt_at, promotion_id) WHERE captured_at IS NULL;
CREATE INDEX IF NOT EXISTS project_postgres_promotion_captures_expiry_idx
    ON project_postgres_promotion_captures (expires_at);
CREATE INDEX IF NOT EXISTS project_postgres_promotion_captures_database_idx
    ON project_postgres_promotion_captures (database_id);
CREATE INDEX IF NOT EXISTS project_postgres_promotion_captures_environment_idx
    ON project_postgres_promotion_captures (environment_id);

-- +goose StatementBegin
DO $install$
BEGIN
    IF to_regprocedure('enqueue_project_postgres_promotion_capture()') IS NOT NULL THEN
        RETURN;
    END IF;

    CREATE FUNCTION enqueue_project_postgres_promotion_capture() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO project_postgres_promotion_captures (
        promotion_id, environment_id, binding_id, app_id, database_id, org_id,
        database_account_id, provider_resource_id, previous_release_id, target_release_id,
        ready_at, next_attempt_at, expires_at
    )
    SELECT NEW.id, e.id, b.id, b.app_id, d.id, d.org_id, d.account_id, d.provider_resource_id,
        NEW.previous_target_release_set_id, NEW.target_release_set_id,
        NEW.completed_at + interval '30 minutes', NEW.completed_at + interval '31 minutes',
        NEW.completed_at + interval '720 hours'
    FROM project_environments e
    JOIN project_postgres_capture_policies policy ON policy.environment_id = e.id
    JOIN managed_postgres_bindings b ON b.id = policy.binding_id AND b.scope = e.slug
    JOIN apps a ON a.id = b.app_id AND a.project_id = e.project_id
    JOIN managed_postgres_databases d ON d.id = b.database_id AND d.account_id = b.database_account_id AND d.org_id = policy.org_id
    WHERE e.project_id = NEW.project_id AND e.account_id = NEW.account_id AND e.slug = NEW.to_environment
      AND policy.enabled_at <= NEW.created_at
      AND b.deleted_at IS NULL AND d.deleted_at IS NULL AND d.provider_resource_id IS NOT NULL
    ON CONFLICT (promotion_id) DO NOTHING;
    RETURN NEW;
END;
$$;
END;
$install$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'project_environment_promotions'::regclass AND tgname = 'project_postgres_promotion_capture_verified'
    ) THEN
        CREATE TRIGGER project_postgres_promotion_capture_verified
            AFTER UPDATE OF status, verification_status ON project_environment_promotions
            FOR EACH ROW WHEN (
                NEW.status = 'succeeded' AND NEW.verification_status = 'verified'
                AND (OLD.status IS DISTINCT FROM NEW.status OR OLD.verification_status IS DISTINCT FROM NEW.verification_status)
                AND NEW.completed_at IS NOT NULL AND NEW.previous_target_release_set_id IS NOT NULL
                AND NEW.target_release_set_id IS NOT NULL AND NEW.previous_target_release_set_id <> NEW.target_release_set_id
            ) EXECUTE FUNCTION enqueue_project_postgres_promotion_capture();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER project_postgres_promotion_capture_verified ON project_environment_promotions;
DROP FUNCTION enqueue_project_postgres_promotion_capture();
DROP TABLE project_postgres_promotion_captures;

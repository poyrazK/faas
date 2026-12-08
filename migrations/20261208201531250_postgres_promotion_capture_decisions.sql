-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_postgres_promotion_capture_decisions (
    promotion_id uuid PRIMARY KEY REFERENCES project_environment_promotions(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    org_id uuid NOT NULL,
    code text NOT NULL CHECK (code IN (
        'capture_scheduled', 'capture_disabled', 'capture_enabled_after_promotion_started',
        'capture_target_unavailable', 'promotion_failed', 'verification_failed',
        'release_graph_unavailable', 'release_unchanged'
    )),
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    capture_expires_at timestamptz,
    CHECK ((code = 'capture_scheduled') = (capture_expires_at IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS project_postgres_promotion_capture_decisions_environment_idx
    ON project_postgres_promotion_capture_decisions (environment_id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_project_postgres_promotion_capture() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- The recorded result and the enqueue use the same eligibility snapshot.
    WITH selection AS MATERIALIZED (
        SELECT e.id AS environment_id, p.org_id, b.id AS binding_id, b.app_id, d.id AS database_id,
               d.account_id AS database_account_id, d.provider_resource_id,
               COALESCE(decision.capture_expires_at, existing.expires_at) AS existing_expiry,
               CASE
                   WHEN decision.capture_expires_at IS NOT NULL OR existing.promotion_id IS NOT NULL THEN 'capture_scheduled'
                   WHEN NEW.verification_status = 'failed' THEN 'verification_failed'
                   WHEN NEW.status = 'failed' THEN 'promotion_failed'
                   WHEN NEW.completed_at IS NULL OR NEW.previous_target_release_set_id IS NULL OR NEW.target_release_set_id IS NULL
                       THEN 'release_graph_unavailable'
                   WHEN NEW.previous_target_release_set_id = NEW.target_release_set_id THEN 'release_unchanged'
                   WHEN policy.binding_id IS NULL THEN 'capture_disabled'
                   WHEN policy.enabled_at > NEW.created_at THEN 'capture_enabled_after_promotion_started'
                   WHEN d.provider_resource_id IS NULL THEN 'capture_target_unavailable'
                   ELSE 'capture_scheduled'
               END AS decision_code
        FROM project_environments e
        JOIN projects p ON p.id = e.project_id
        LEFT JOIN project_postgres_capture_policies policy ON policy.environment_id = e.id AND policy.org_id = p.org_id
        LEFT JOIN managed_postgres_bindings b ON b.id = policy.binding_id AND b.scope = e.slug AND b.deleted_at IS NULL
        LEFT JOIN apps a ON a.id = b.app_id AND a.project_id = e.project_id
        LEFT JOIN managed_postgres_databases d ON a.id IS NOT NULL AND d.id = b.database_id
            AND d.account_id = b.database_account_id AND d.org_id = policy.org_id AND d.deleted_at IS NULL
        LEFT JOIN project_postgres_promotion_capture_decisions decision ON decision.promotion_id = NEW.id
            AND decision.environment_id = e.id AND decision.org_id = p.org_id
        LEFT JOIN project_postgres_promotion_captures existing ON existing.promotion_id = NEW.id
            AND existing.environment_id = e.id AND existing.org_id = p.org_id
        WHERE e.project_id = NEW.project_id AND e.account_id = NEW.account_id AND e.slug = NEW.to_environment
    ), enqueued AS (
        INSERT INTO project_postgres_promotion_captures (
            promotion_id, environment_id, binding_id, app_id, database_id, org_id,
            database_account_id, provider_resource_id, previous_release_id, target_release_id,
            ready_at, next_attempt_at, expires_at
        )
        SELECT NEW.id, environment_id, binding_id, app_id, database_id, org_id,
               database_account_id, provider_resource_id, NEW.previous_target_release_set_id, NEW.target_release_set_id,
               NEW.completed_at + interval '30 minutes', NEW.completed_at + interval '31 minutes',
               NEW.completed_at + interval '720 hours'
        FROM selection
        WHERE decision_code = 'capture_scheduled' AND existing_expiry IS NULL
        ON CONFLICT (promotion_id) DO NOTHING
        RETURNING expires_at
    )
    INSERT INTO project_postgres_promotion_capture_decisions AS current
        (promotion_id, environment_id, org_id, code, capture_expires_at)
    SELECT NEW.id, selection.environment_id, selection.org_id,
           CASE WHEN decision_code = 'capture_scheduled' AND COALESCE(enqueued.expires_at, existing_expiry) IS NULL
                THEN 'capture_target_unavailable' ELSE decision_code END,
           COALESCE(enqueued.expires_at, existing_expiry)
    FROM selection LEFT JOIN enqueued ON true
    ON CONFLICT (promotion_id) DO UPDATE
    SET code = EXCLUDED.code, recorded_at = EXCLUDED.recorded_at, capture_expires_at = EXCLUDED.capture_expires_at
    WHERE current.code <> 'capture_scheduled' AND current.environment_id = EXCLUDED.environment_id
        AND current.org_id = EXCLUDED.org_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER project_postgres_promotion_capture_verified
    AFTER UPDATE OF status, verification_status ON project_environment_promotions
    FOR EACH ROW WHEN (
        (OLD.status IS DISTINCT FROM NEW.status OR OLD.verification_status IS DISTINCT FROM NEW.verification_status)
        AND (NEW.status = 'failed' OR (NEW.status = 'succeeded' AND NEW.verification_status IN ('verified', 'failed')))
    ) EXECUTE FUNCTION enqueue_project_postgres_promotion_capture();

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_project_postgres_promotion_capture() RETURNS trigger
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
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER project_postgres_promotion_capture_verified
    AFTER UPDATE OF status, verification_status ON project_environment_promotions
    FOR EACH ROW WHEN (
        NEW.status = 'succeeded' AND NEW.verification_status = 'verified'
        AND (OLD.status IS DISTINCT FROM NEW.status OR OLD.verification_status IS DISTINCT FROM NEW.verification_status)
        AND NEW.completed_at IS NOT NULL AND NEW.previous_target_release_set_id IS NOT NULL
        AND NEW.target_release_set_id IS NOT NULL AND NEW.previous_target_release_set_id <> NEW.target_release_set_id
    ) EXECUTE FUNCTION enqueue_project_postgres_promotion_capture();

DROP TABLE project_postgres_promotion_capture_decisions;

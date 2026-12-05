-- filename: 20261205223514100_environment_changes.sql
-- migration-compat: expand
-- ADR-20261205155648: a change a developer makes in a protected project
-- environment waits here until an owner or admin decides it. A pending row
-- past expires_at is expired; readers compute that, nothing rewrites it.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS environment_changes (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    project_id uuid NOT NULL,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    kind text NOT NULL,
    app_id uuid REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid REFERENCES deployments(id) ON DELETE CASCADE,
    summary jsonb NOT NULL DEFAULT '{}'::jsonb,
    requested_by_account_id uuid,
    requested_by_principal text NOT NULL,
    state text NOT NULL DEFAULT 'pending',
    decided_by_account_id uuid,
    decided_by_principal text NOT NULL DEFAULT '',
    decision_comment text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz,
    CONSTRAINT environment_changes_kind_check CHECK (kind IN ('deploy')),
    CONSTRAINT environment_changes_state_check CHECK (state IN ('pending', 'approved', 'rejected', 'superseded')),
    CONSTRAINT environment_changes_decided_check CHECK ((state = 'pending') = (decided_at IS NULL)),
    CONSTRAINT environment_changes_deploy_check CHECK (kind <> 'deploy' OR (app_id IS NOT NULL AND deployment_id IS NOT NULL)),
    CONSTRAINT environment_changes_principal_check CHECK (length(requested_by_principal) BETWEEN 1 AND 200),
    CONSTRAINT environment_changes_comment_check CHECK (length(decision_comment) <= 1000),
    CONSTRAINT environment_changes_expiry_check CHECK (expires_at > created_at)
);

CREATE INDEX IF NOT EXISTS environment_changes_environment_idx
    ON environment_changes (environment_id, created_at DESC, id DESC);
-- One live change per staged release.
CREATE UNIQUE INDEX IF NOT EXISTS environment_changes_live_deployment_uniq
    ON environment_changes (deployment_id) WHERE state IN ('pending', 'approved');
CREATE INDEX IF NOT EXISTS environment_changes_pending_app_idx
    ON environment_changes (app_id, environment_id) WHERE state = 'pending';

-- +goose Down
DROP TABLE IF EXISTS environment_changes;

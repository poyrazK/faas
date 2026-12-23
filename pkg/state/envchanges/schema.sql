-- Offline projection of migration-owned objects for changes held in a
-- protected project environment (ADR-20261205155648).
CREATE TABLE environment_changes (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    project_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    kind text NOT NULL,
    app_id uuid,
    deployment_id uuid,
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
    expiry_notified_at timestamptz,
    rollback_deployment_id uuid,
    request_fingerprint text NOT NULL DEFAULT '',
    applied_at timestamptz
);

CREATE TABLE projects (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL
);

CREATE TABLE project_environments (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    project_id uuid NOT NULL,
    slug text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    change_ttl_seconds integer,
    change_notify_channel_ids uuid[] NOT NULL DEFAULT '{}'
);

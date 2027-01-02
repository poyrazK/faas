-- filename: 20270101150000100_preview_tests.sql
-- migration-compat: expand

-- ADR-20270101160000: an agent uses a pull request's preview like a customer
-- and reports what broke.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- How the previews of a production app are tested. enabled_at: previews
-- deployed before it are not tested by themselves.
CREATE TABLE IF NOT EXISTS app_preview_testers (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    integration_id uuid NOT NULL,
    model text NOT NULL,
    tasks text[] NOT NULL,
    automatic text NOT NULL,
    max_steps integer NOT NULL,
    -- Names of secret group values, never the values.
    logins jsonb NOT NULL DEFAULT '[]',
    updated_by text NOT NULL,
    enabled_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT app_preview_testers_automatic_check CHECK (automatic IN ('off', 'pull_request', 'push')),
    CONSTRAINT app_preview_testers_tasks_check CHECK (cardinality(tasks) BETWEEN 0 AND 10),
    CONSTRAINT app_preview_testers_max_steps_check CHECK (max_steps BETWEEN 1 AND 100),
    CONSTRAINT app_preview_testers_logins_check CHECK (jsonb_typeof(logins) = 'array'),
    CONSTRAINT app_preview_testers_text_check CHECK (length(model) BETWEEN 1 AND 200 AND length(updated_by) BETWEEN 1 AND 320)
);
CREATE INDEX IF NOT EXISTS app_preview_testers_account_idx ON app_preview_testers (account_id);
CREATE INDEX IF NOT EXISTS app_preview_testers_automatic_idx ON app_preview_testers (app_id) WHERE automatic <> 'off';

-- One test of one pull request's preview. app_id is the production app.
-- requested_by is empty for a test that started by itself. deployment_id is
-- the release tested; it is chosen again when the test starts.
CREATE TABLE IF NOT EXISTS preview_tests (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    pr_number integer NOT NULL,
    deployment_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    commit_sha text NOT NULL DEFAULT '',
    tasks text[] NOT NULL,
    requested_by text NOT NULL DEFAULT '',
    state text NOT NULL DEFAULT 'queued',
    detail text NOT NULL DEFAULT '',
    sandbox_id text NOT NULL DEFAULT '',
    run_id text NOT NULL DEFAULT '',
    report jsonb NOT NULL DEFAULT '{}',
    attempts bigint NOT NULL DEFAULT 0,
    next_attempt_at timestamp with time zone NOT NULL,
    comment_due boolean NOT NULL DEFAULT false,
    comment_url text NOT NULL DEFAULT '',
    created_at timestamp with time zone NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    CONSTRAINT preview_tests_pr_number_check CHECK (pr_number > 0),
    CONSTRAINT preview_tests_state_check CHECK (state IN ('queued', 'running', 'passed', 'problems', 'failed', 'cancelled')),
    CONSTRAINT preview_tests_finished_check CHECK ((state IN ('queued', 'running')) = (finished_at IS NULL)),
    CONSTRAINT preview_tests_report_check CHECK (jsonb_typeof(report) = 'object'),
    CONSTRAINT preview_tests_text_check CHECK (length(detail) <= 2000 AND length(requested_by) <= 320 AND length(comment_url) <= 1000)
);
-- One test of a pull request's preview at a time.
CREATE UNIQUE INDEX IF NOT EXISTS preview_tests_active_idx ON preview_tests (app_id, pr_number) WHERE state IN ('queued', 'running');
CREATE INDEX IF NOT EXISTS preview_tests_due_idx ON preview_tests (next_attempt_at) WHERE state IN ('queued', 'running') OR comment_due;
CREATE INDEX IF NOT EXISTS preview_tests_app_idx ON preview_tests (app_id, created_at DESC);
CREATE INDEX IF NOT EXISTS preview_tests_account_idx ON preview_tests (account_id);
CREATE INDEX IF NOT EXISTS preview_tests_deployment_idx ON preview_tests (deployment_id) WHERE deployment_id IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS preview_tests;
DROP TABLE IF EXISTS app_preview_testers;

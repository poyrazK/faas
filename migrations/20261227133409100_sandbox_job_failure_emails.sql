-- filename: 20261227133409100_sandbox_job_failure_emails.sql
-- migration-compat: expand
-- ADR-20261223224611 amendment 8: an email when a saved job starts to fail on a
-- push branch or on its schedule, and one when it passes again. A row is one
-- trigger's branch; apid is the only writer. subject and body keep the text of
-- the first attempt, because the mail service refuses a key it has seen with
-- other content. due_at is also the lease of an attempt.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers ADD COLUMN IF NOT EXISTS skip_failure_email boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS sandbox_job_branch_health (
    account_id uuid NOT NULL,
    name text NOT NULL,
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    event text NOT NULL CHECK (event IN ('push','schedule')),
    branch text NOT NULL CHECK (branch <> ''),
    head_sha text NOT NULL,
    state text NOT NULL CHECK (state IN ('failing','passing')),
    changed_at timestamptz NOT NULL DEFAULT now(),
    notice text NOT NULL CHECK (notice IN ('none','pending','sent','skipped','failed')),
    due_at timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    subject text NOT NULL DEFAULT '',
    body text NOT NULL DEFAULT '',
    failing_notice_at timestamptz,
    PRIMARY KEY (account_id, name, repository_id, event, branch),
    FOREIGN KEY (account_id, name) REFERENCES sandbox_job_pull_request_triggers(account_id, name) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS sandbox_job_branch_health_due_idx ON sandbox_job_branch_health (due_at) WHERE notice = 'pending';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_job_branch_health;
ALTER TABLE sandbox_job_pull_request_triggers DROP COLUMN IF EXISTS skip_failure_email;

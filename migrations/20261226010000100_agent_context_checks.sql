-- filename: 20261226010000100_agent_context_checks.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 11: checks on pull requests that change a
-- context package. The source holds the suite to run and its spending limit.
-- A check compares the package at the merge base with the one at the pull
-- request's commit, as versions 1 and 2 of a scratch package (check_of names
-- the real one), which is deleted when its suite has ended. apid writes the
-- checks; githubd writes only their delivery columns (from delivered_seq on).
-- suite_id and scratch_package_id outlive what they name.
-- migration-lint: allow index-build agent_context_packages: the feature is off and no release has its tables, so the table is empty

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_git_sources ADD COLUMN IF NOT EXISTS checks jsonb;
ALTER TABLE agent_context_packages ADD COLUMN IF NOT EXISTS check_of text;
CREATE INDEX IF NOT EXISTS agent_context_packages_check_idx ON agent_context_packages (created_at) WHERE check_of IS NOT NULL;
CREATE TABLE IF NOT EXISTS agent_context_checks (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package              text NOT NULL CHECK (package ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    installation_id      bigint NOT NULL CHECK (installation_id > 0),
    repository           text NOT NULL CHECK (repository ~ '^[^/[:space:]]+/[^/[:space:]]+$' AND octet_length(repository) <= 255),
    pr_number            integer NOT NULL CHECK (pr_number > 0),
    commit_sha           text NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    inputs_digest        text NOT NULL DEFAULT '' CHECK (inputs_digest ~ '^([0-9a-f]{64})?$'),
    scratch_package_id   uuid,
    suite_id             uuid,
    state                text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done')),
    conclusion           text NOT NULL DEFAULT '' CHECK (conclusion IN ('', 'success', 'failure', 'neutral', 'cancelled')),
    title                text NOT NULL CHECK (octet_length(title) BETWEEN 1 AND 255),
    summary              text NOT NULL CHECK (octet_length(summary) BETWEEN 1 AND 8192),
    result               jsonb CHECK (result IS NULL OR jsonb_typeof(result) = 'object'),
    max_cost_millicents  bigint NOT NULL DEFAULT 0 CHECK (max_cost_millicents >= 0),
    cost_millicents      bigint NOT NULL DEFAULT 0 CHECK (cost_millicents >= 0),
    created_at           timestamptz NOT NULL DEFAULT now(),
    finished_at          timestamptz,
    seq                  bigint NOT NULL DEFAULT 1 CHECK (seq >= 1),
    delivered_seq        bigint NOT NULL DEFAULT 0 CHECK (delivered_seq >= 0),
    check_run_id         bigint NOT NULL DEFAULT 0 CHECK (check_run_id >= 0),
    delivery_attempts    integer NOT NULL DEFAULT 0 CHECK (delivery_attempts >= 0),
    deliver_after        timestamptz NOT NULL DEFAULT now(),
    CHECK ((state = 'done') = (finished_at IS NOT NULL)),
    CHECK ((state = 'done') = (conclusion <> '')),
    CHECK ((suite_id IS NULL) = (scratch_package_id IS NULL)),
    CHECK (state = 'done' OR suite_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS agent_context_checks_package_idx ON agent_context_checks (account_id, package, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_context_checks_account_idx ON agent_context_checks (account_id, created_at) WHERE suite_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS agent_context_checks_running_idx ON agent_context_checks (account_id, package, pr_number) WHERE state = 'running';
CREATE INDEX IF NOT EXISTS agent_context_checks_deliver_idx ON agent_context_checks (deliver_after) WHERE delivered_seq < seq;
CREATE INDEX IF NOT EXISTS agent_context_checks_sweep_idx ON agent_context_checks (finished_at) WHERE finished_at IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_checks;
DELETE FROM agent_context_packages WHERE check_of IS NOT NULL;
ALTER TABLE agent_context_packages DROP COLUMN IF EXISTS check_of;
ALTER TABLE agent_context_git_sources DROP COLUMN IF EXISTS checks;
-- +goose StatementEnd

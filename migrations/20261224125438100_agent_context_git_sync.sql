-- filename: 20261224125438100_agent_context_git_sync.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 10: a context package that follows a branch.
-- apid writes the source. githubd requests a sync on a push (pr_number 0) or
-- a pull request; apid claims the request, reads the repository and stores a
-- version or comments on the pull request. seq counts requests, so one that
-- arrives while a sync runs is not lost.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_git_sources (
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name            text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    repository      text NOT NULL CHECK (repository ~ '^[^/[:space:]]+/[^/[:space:]]+$' AND octet_length(repository) <= 255),
    branch          text NOT NULL CHECK (branch <> '' AND octet_length(branch) <= 255),
    path            text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
    live            boolean NOT NULL DEFAULT false,
    synced_commit   text NOT NULL DEFAULT '' CHECK (synced_commit ~ '^([0-9a-f]{40})?$'),
    synced_kind     text NOT NULL DEFAULT '' CHECK (synced_kind IN ('', 'package', 'import')),
    synced_reads    text[] NOT NULL DEFAULT '{}',
    synced_version  integer CHECK (synced_version >= 1),
    synced_at       timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, name),
    CHECK ((synced_commit = '') = (synced_at IS NULL))
);
CREATE INDEX IF NOT EXISTS agent_context_git_sources_repository_idx ON agent_context_git_sources (installation_id, lower(repository));

CREATE TABLE IF NOT EXISTS agent_context_git_syncs (
    account_id   uuid NOT NULL,
    name         text NOT NULL,
    pr_number    integer NOT NULL DEFAULT 0 CHECK (pr_number >= 0),
    commit_sha   text NOT NULL DEFAULT '' CHECK (commit_sha ~ '^([0-9a-f]{40})?$'),
    seq          bigint NOT NULL DEFAULT 1 CHECK (seq >= 1),
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    owner        text NOT NULL DEFAULT '',
    lease_until  timestamptz,
    run_after    timestamptz NOT NULL DEFAULT now(),
    commented    boolean NOT NULL DEFAULT false,
    error_code   text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    error        text NOT NULL DEFAULT '' CHECK (octet_length(error) <= 1024),
    finished_at  timestamptz,
    PRIMARY KEY (account_id, name, pr_number),
    FOREIGN KEY (account_id, name) REFERENCES agent_context_git_sources (account_id, name) ON DELETE CASCADE,
    CHECK ((pr_number = 0) = (commit_sha = '')),
    CHECK ((state = 'running') = (lease_until IS NOT NULL)),
    CHECK ((state IN ('done', 'failed')) = (finished_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_context_git_syncs_open_idx ON agent_context_git_syncs (run_after) WHERE state IN ('pending', 'running');
CREATE INDEX IF NOT EXISTS agent_context_git_syncs_sweep_idx ON agent_context_git_syncs (finished_at) WHERE finished_at IS NOT NULL AND pr_number > 0;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_git_syncs;
DROP TABLE IF EXISTS agent_context_git_sources;

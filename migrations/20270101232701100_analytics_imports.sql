-- filename: 20270101232701100_analytics_imports.sql
-- ADR-20270101182500: imports of event history from another analytics tool.
-- analytics_imports is one import: its files' fingerprint makes a rerun
-- continue it, next_seq makes a repeated batch a no-op, and its range is
-- fixed when it starts. analytics_import_usage is the account's monthly
-- import allowance, kept apart from flag_event_usage so a running import
-- never waits for, or blocks, live events. Imported events carry their
-- import's id, so an import can be undone.
-- analytics_import_months is what an import took from each month, so its undo
-- gives every month its own events back. flag_event_names.imported marks a
-- name only an import added, which the undo frees again.
-- 20270101232701200 lets analytics_events hold them.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS analytics_imports (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    fingerprint text NOT NULL,
    settings text NOT NULL,
    name text NOT NULL,
    status text NOT NULL DEFAULT 'running',
    from_at timestamptz NOT NULL,
    until_at timestamptz NOT NULL,
    next_seq bigint NOT NULL DEFAULT 0,
    accepted bigint NOT NULL DEFAULT 0,
    dropped bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    CONSTRAINT analytics_imports_fingerprint_key UNIQUE (environment_id, fingerprint),
    CONSTRAINT analytics_imports_status_chk CHECK (status IN ('running', 'complete', 'deleting')),
    CONSTRAINT analytics_imports_chk CHECK (
        fingerprint ~ '^[0-9a-f]{64}$' AND settings ~ '^[0-9a-f]{64}$' AND length(name) BETWEEN 1 AND 128
        AND from_at < until_at AND next_seq >= 0 AND accepted >= 0 AND dropped >= 0)
);

CREATE TABLE IF NOT EXISTS analytics_import_usage (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    month date NOT NULL,
    accepted bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, month),
    CONSTRAINT analytics_import_usage_chk CHECK (accepted >= 0)
);

CREATE TABLE IF NOT EXISTS analytics_import_months (
    import_id uuid NOT NULL REFERENCES analytics_imports(id) ON DELETE CASCADE,
    month date NOT NULL,
    accepted bigint NOT NULL,
    PRIMARY KEY (import_id, month),
    CONSTRAINT analytics_import_months_chk CHECK (accepted >= 0)
);

ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS import_id uuid;
ALTER TABLE flag_event_names ADD COLUMN IF NOT EXISTS imported boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE flag_event_names DROP COLUMN IF EXISTS imported;
ALTER TABLE analytics_events DROP COLUMN IF EXISTS import_id;
DROP TABLE IF EXISTS analytics_import_months;
DROP TABLE IF EXISTS analytics_import_usage;
DROP TABLE IF EXISTS analytics_imports;

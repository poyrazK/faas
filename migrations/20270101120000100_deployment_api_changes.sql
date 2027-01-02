-- migration-compat: expand
-- How a deploy's OpenAPI document differs from the serving release's
-- (ADR-20270101120000). apid writes one row per checked source deploy.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Most releases do not change the document, so an app keeps one copy of each.
CREATE TABLE IF NOT EXISTS app_api_documents (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    sha256 bytea NOT NULL CHECK (octet_length(sha256) = 32),
    -- The document as JSON, gzip-compressed.
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 2200000),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, sha256)
);

CREATE TABLE IF NOT EXISTS deployment_api_changes (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    baseline_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    status text NOT NULL CHECK (status IN ('clear', 'breaking', 'incomplete', 'first_release', 'no_baseline', 'no_document', 'unavailable')),
    policy text NOT NULL CHECK (policy IN ('warn', 'block')),
    accepted boolean NOT NULL DEFAULT false,
    document_sha256 bytea,
    document_path text NOT NULL DEFAULT '' CHECK (octet_length(document_path) <= 4096),
    -- The changes: names and places in the document, never examples.
    findings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(findings) = 'object' AND pg_column_size(findings) <= 1048576),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (app_id, document_sha256) REFERENCES app_api_documents (app_id, sha256),
    CHECK (status <> 'breaking' OR findings ? 'changes')
);

CREATE INDEX IF NOT EXISTS deployment_api_changes_baseline_idx ON deployment_api_changes (baseline_id) WHERE baseline_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS deployment_api_changes_document_idx ON deployment_api_changes (app_id, document_sha256);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS deployment_api_changes;
DROP TABLE IF EXISTS app_api_documents;

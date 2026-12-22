-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS analytics_dashboards (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 128),
    report_keys text[] NOT NULL DEFAULT '{}' CHECK (cardinality(report_keys) <= 12),
    revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    UNIQUE (environment_id, name)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS analytics_dashboards;

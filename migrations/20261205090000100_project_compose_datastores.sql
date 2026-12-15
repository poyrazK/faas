-- filename: 20261205090000100_project_compose_datastores.sql

-- ADR-20261019120004 amendment 2: an atomic release may carry a Compose
-- project's datastores only when it neither adds nor removes one. apid
-- records the datastore services each non-atomic project deploy declared, so
-- an atomic release can compare against them. A project without a row has
-- not been recorded yet (it was last deployed before this table existed).
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_compose_datastores (
    project_id uuid PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    names text[] NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT project_compose_datastores_names_bound CHECK (cardinality(names) <= 256)
);

-- +goose Down
DROP TABLE IF EXISTS project_compose_datastores;

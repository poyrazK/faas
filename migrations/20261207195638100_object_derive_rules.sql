-- filename: 20261207195638100_object_derive_rules.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261207225454: a public bucket renders a missing object once through
-- its app. The edge reads these rules; apid writes them.
CREATE TABLE IF NOT EXISTS object_derive_rules (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    bucket_id uuid NOT NULL REFERENCES object_buckets(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
    pattern text NOT NULL CHECK (length(pattern) BETWEEN 1 AND 512),
    route text NOT NULL CHECK (length(route) BETWEEN 1 AND 512 AND left(route, 1) = '/'),
    source text NOT NULL DEFAULT '' CHECK (length(source) <= 512),
    allowed_values jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(allowed_values) = 'object'),
    max_bytes bigint NOT NULL CHECK (max_bytes > 0 AND max_bytes <= 33554432),
    managed_by text NOT NULL DEFAULT 'api' CHECK (managed_by IN ('api', 'manifest')),
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (bucket_id, name)
);
CREATE INDEX IF NOT EXISTS object_derive_rules_app_idx ON object_derive_rules(account_id, app_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS object_derive_rules;
-- +goose StatementEnd

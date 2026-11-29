-- filename: 20261129162328400_route_regression_evidence.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS route_regression_evidence (
    id uuid PRIMARY KEY,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    saved_at timestamptz NOT NULL,
    body jsonb NOT NULL CHECK (jsonb_typeof(body) = 'object' AND octet_length(body::text) <= 65536)
);
CREATE INDEX IF NOT EXISTS route_regression_evidence_app_saved ON route_regression_evidence (app_id, saved_at DESC, id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS route_regression_evidence;

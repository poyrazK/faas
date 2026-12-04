-- filename: 20261204171435100_response_cache_saved_checks.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS response_cache_saved_checks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    -- Keep the selected rule identifier after its deletion so a saved check
    -- can report that it needs to be updated.
    rule_id uuid NOT NULL,
    host text NOT NULL CHECK (octet_length(host) BETWEEN 1 AND 253),
    path text NOT NULL CHECK (octet_length(path) BETWEEN 1 AND 4096 AND left(path, 1) = '/'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    checked_at timestamptz,
    last_run jsonb CHECK (jsonb_typeof(last_run) = 'object'),
    CONSTRAINT response_cache_saved_checks_run_check CHECK ((checked_at IS NULL) = (last_run IS NULL))
);

CREATE INDEX IF NOT EXISTS response_cache_saved_checks_app_idx
    ON response_cache_saved_checks (app_id, created_at, id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE response_cache_saved_checks;

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_database_switch_verifications (
    switch_id uuid NOT NULL REFERENCES release_database_switches(id) ON DELETE CASCADE,
    slot text NOT NULL CHECK (slot IN ('latest_attempt', 'last_pass')),
    attempted_at timestamptz NOT NULL,
    attempt_id uuid NOT NULL,
    receipt jsonb NOT NULL,
    PRIMARY KEY (switch_id, slot)
);

-- +goose Down
DROP TABLE release_database_switch_verifications;

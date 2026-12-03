-- migration-compat: expand
-- +goose Up
CREATE TABLE IF NOT EXISTS response_cache_check_grants (
    digest bytea PRIMARY KEY CHECK (octet_length(digest) = 32),
    expires_at timestamptz NOT NULL DEFAULT (clock_timestamp() + interval '30 seconds')
);
CREATE INDEX IF NOT EXISTS response_cache_check_grants_expiry_idx ON response_cache_check_grants (expires_at);

-- +goose Down
DROP TABLE response_cache_check_grants;

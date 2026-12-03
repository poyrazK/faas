-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS canary_cache_preflights (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    plan_updated_at timestamptz NOT NULL,
    attempt_id uuid NOT NULL,
    attempts integer NOT NULL DEFAULT 1 CHECK (attempts > 0),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease_until timestamptz,
    retry_at timestamptz,
    result jsonb
);

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'canary_cache_preparations'::regclass AND attname = 'first_held_at' AND NOT attisdropped
    ) THEN
        ALTER TABLE canary_cache_preparations ADD COLUMN IF NOT EXISTS first_held_at timestamptz;
        UPDATE canary_cache_preparations SET first_held_at = held_at WHERE held_at IS NOT NULL;
        CREATE INDEX IF NOT EXISTS canary_cache_preparations_requested_idx ON canary_cache_preparations (requested_at);
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX canary_cache_preparations_requested_idx;
ALTER TABLE canary_cache_preparations DROP COLUMN first_held_at;
DROP TABLE canary_cache_preflights;

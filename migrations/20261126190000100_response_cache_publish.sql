-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE gateway_traffic_runtime_observations ADD COLUMN IF NOT EXISTS response_cache_publication_boot uuid;

CREATE TABLE IF NOT EXISTS response_cache_publications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    rule_id uuid NOT NULL,
    rule_updated_at timestamptz NOT NULL,
    host text NOT NULL CHECK (octet_length(host) BETWEEN 1 AND 253),
    request_path text NOT NULL CHECK (octet_length(request_path) BETWEEN 1 AND 1024),
    allow_wake boolean NOT NULL DEFAULT false,
    woke_app boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'waiting_for_app', 'refreshing', 'publishing', 'active', 'failed')),
    reason text NOT NULL DEFAULT '',
    baseline_revision bigint NOT NULL,
    revision bigint,
    payload bytea CHECK (octet_length(payload) <= 196608),
    fresh_until timestamptz,
    retain_until timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    confirmed_at timestamptz
);

CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publications_inflight_idx
    ON response_cache_publications (app_id, rule_id)
    WHERE state IN ('queued', 'waiting_for_app', 'refreshing');
CREATE INDEX IF NOT EXISTS response_cache_publications_recent_idx ON response_cache_publications (app_id, rule_id, created_at DESC);
CREATE INDEX IF NOT EXISTS response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
    WHERE state IN ('queued', 'waiting_for_app');
CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publications_revision_idx ON response_cache_publications (revision) WHERE revision IS NOT NULL;

-- +goose Down
ALTER TABLE gateway_traffic_runtime_observations DROP COLUMN response_cache_publication_boot;
DROP TABLE response_cache_publications;

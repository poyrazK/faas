-- +goose Up
ALTER TABLE gateway_traffic_policy_observations
    DROP CONSTRAINT gateway_traffic_policy_observations_policy_kind_check,
    ADD CONSTRAINT gateway_traffic_policy_observations_policy_kind_check
        CHECK (policy_kind IN ('control_plane', 'edge_rules', 'cors_presets', 'cache_purge', 'cache_publication'));

CREATE TABLE response_cache_check_grants (
    digest bytea PRIMARY KEY CHECK (octet_length(digest) = 32),
    expires_at timestamptz NOT NULL DEFAULT (clock_timestamp() + interval '30 seconds')
);
CREATE INDEX response_cache_check_grants_expiry_idx ON response_cache_check_grants (expires_at);

-- +goose Down
DROP TABLE response_cache_check_grants;
DELETE FROM gateway_traffic_policy_observations WHERE policy_kind = 'cache_publication';
ALTER TABLE gateway_traffic_policy_observations
    DROP CONSTRAINT gateway_traffic_policy_observations_policy_kind_check,
    ADD CONSTRAINT gateway_traffic_policy_observations_policy_kind_check
        CHECK (policy_kind IN ('control_plane', 'edge_rules', 'cors_presets', 'cache_purge'));

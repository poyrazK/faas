-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE gateway_traffic_runtime_observations ADD COLUMN IF NOT EXISTS response_cache_group_publication_boot uuid;

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'response_cache_publications'::regclass AND attname = 'additional_routes' AND NOT attisdropped
    ) THEN
        ALTER TABLE response_cache_publications
            ADD COLUMN additional_routes jsonb NOT NULL DEFAULT '[]'::jsonb
                CHECK (jsonb_typeof(additional_routes) = 'array' AND jsonb_array_length(additional_routes) <= 4),
            ADD COLUMN failed_path text NOT NULL DEFAULT '' CHECK (octet_length(failed_path) <= 1024),
            DROP CONSTRAINT response_cache_publications_payload_check,
            ADD CONSTRAINT response_cache_publications_payload_check CHECK (octet_length(payload) <= 991232),
            DROP CONSTRAINT response_cache_publications_state_check,
            ADD CONSTRAINT response_cache_publications_state_check CHECK (state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'refreshing', 'publishing', 'active', 'failed'));

        DROP INDEX response_cache_publications_ready_idx;
        CREATE INDEX response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
            WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app');
        DROP INDEX response_cache_publications_inflight_idx;
        CREATE UNIQUE INDEX response_cache_publications_inflight_idx ON response_cache_publications (app_id, rule_id)
            WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'refreshing');

        CREATE VIEW response_cache_publication_members AS
        SELECT p.id AS publication_id, p.rule_id, p.rule_updated_at, p.request_path
        FROM response_cache_publications p
        UNION ALL
        SELECT p.id, r.rule_id, r.rule_updated_at, r.path
        FROM response_cache_publications p CROSS JOIN LATERAL jsonb_to_recordset(p.additional_routes)
            AS r(rule_id uuid, rule_updated_at timestamptz, path text);

        -- A confirmed group can later be partially superseded. Recover only the
        -- members still current, while a new publication requires every member.
        CREATE VIEW response_cache_publication_current_members AS
        SELECT p.id AS publication_id, m.rule_id, m.request_path
        FROM response_cache_publications p
        JOIN response_cache_publication_members m ON m.publication_id = p.id
        JOIN edge_rules r ON r.id = m.rule_id AND r.app_id = p.app_id AND r.updated_at = m.rule_updated_at
        WHERE p.payload IS NOT NULL AND p.retain_until > now()
            AND r.enabled AND r.mode = 'enforce' AND r.kind = 'cache' AND (r.expires_at IS NULL OR r.expires_at > now())
            AND NOT EXISTS (
                SELECT 1 FROM response_cache_purge_change_log c
                LEFT JOIN response_cache_publications newer ON newer.revision = c.id
                WHERE c.app_id = p.app_id AND c.id > p.revision AND (
                    newer.id IS NULL OR (newer.host = p.host AND EXISTS (
                        SELECT 1 FROM response_cache_publication_members n
                        WHERE n.publication_id = newer.id AND n.request_path = m.request_path
                    ))
                )
            );
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP VIEW response_cache_publication_current_members;
DROP VIEW response_cache_publication_members;
-- Legacy gateways cannot replay group payloads. Keep the acknowledgement
-- marker in the existing ledger until the normal purge retention removes it.
UPDATE response_cache_publications SET payload = NULL,
    state = CASE WHEN state = 'active' THEN state ELSE 'failed' END, reason = 'policy_changed'
WHERE additional_routes <> '[]'::jsonb;
ALTER TABLE response_cache_publications
    DROP COLUMN additional_routes,
    DROP COLUMN failed_path,
    DROP CONSTRAINT response_cache_publications_payload_check,
    ADD CONSTRAINT response_cache_publications_payload_check CHECK (octet_length(payload) <= 196608),
    DROP CONSTRAINT response_cache_publications_state_check,
    ADD CONSTRAINT response_cache_publications_state_check CHECK (state IN ('queued', 'waiting_for_app', 'refreshing', 'publishing', 'active', 'failed'));
DROP INDEX response_cache_publications_ready_idx;
CREATE INDEX response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
    WHERE state IN ('queued', 'waiting_for_app');
DROP INDEX response_cache_publications_inflight_idx;
CREATE UNIQUE INDEX response_cache_publications_inflight_idx ON response_cache_publications (app_id, rule_id)
    WHERE state IN ('queued', 'waiting_for_app', 'refreshing');
ALTER TABLE gateway_traffic_runtime_observations DROP COLUMN response_cache_group_publication_boot;

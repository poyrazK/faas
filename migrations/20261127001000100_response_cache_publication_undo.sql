-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_publications
    ADD COLUMN IF NOT EXISTS undo_of uuid UNIQUE,
    ADD COLUMN IF NOT EXISTS restored_from uuid;

CREATE TABLE IF NOT EXISTS response_cache_publication_undo (
    publication_id uuid PRIMARY KEY REFERENCES response_cache_publications(id) ON DELETE CASCADE,
    source_id uuid NOT NULL REFERENCES response_cache_publications(id) ON DELETE CASCADE,
    payload bytea NOT NULL CHECK (octet_length(payload) <= 991232)
);

-- +goose StatementBegin
DO $$ BEGIN
    IF to_regclass('response_cache_publication_available_undo') IS NULL THEN
        CREATE VIEW response_cache_publication_available_undo AS
        SELECT p.id AS publication_id, s.id AS source_id, s.expected_release_id, s.published_at,
            LEAST(p.confirmed_at + interval '5 minutes', s.published_at + interval '15 minutes') AS expires_at
        FROM response_cache_publication_undo u
        JOIN response_cache_publications p ON p.id = u.publication_id
        JOIN response_cache_publications s ON s.id = u.source_id
        WHERE p.state = 'active' AND p.confirmed_at IS NOT NULL
            AND p.confirmed_at > now() - interval '5 minutes'
            AND s.published_at > now() - interval '15 minutes'
            AND NOT EXISTS (
                SELECT 1 FROM response_cache_publication_members m
                LEFT JOIN edge_rules r ON r.id = m.rule_id AND r.app_id = p.app_id
                WHERE m.publication_id = p.id AND (
                    r.id IS NULL OR r.updated_at <> m.rule_updated_at OR NOT r.enabled
                    OR r.mode <> 'enforce' OR r.kind <> 'cache' OR r.expires_at <= now()
                )
            )
            AND NOT EXISTS (
                SELECT 1 FROM response_cache_purge_change_log c
                LEFT JOIN response_cache_publications newer ON newer.revision = c.id
                WHERE c.app_id = p.app_id AND c.id > p.revision AND (
                    newer.id IS NULL OR (newer.host = p.host AND EXISTS (
                        SELECT 1 FROM response_cache_publication_members m
                        JOIN response_cache_publication_members n ON n.request_path = m.request_path
                        WHERE m.publication_id = p.id AND n.publication_id = newer.id
                    ))
                )
            );
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP VIEW response_cache_publication_available_undo;
DROP TABLE response_cache_publication_undo;
ALTER TABLE response_cache_publications DROP COLUMN undo_of, DROP COLUMN restored_from;

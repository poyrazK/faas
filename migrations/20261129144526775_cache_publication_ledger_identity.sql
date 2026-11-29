-- filename: 20261129144526775_cache_publication_ledger_identity.sql

-- +goose Up
ALTER TABLE response_cache_purge_change_log ADD COLUMN is_publication boolean NOT NULL DEFAULT false;

-- Keep the operation type after an expired rollback receipt is requeued and
-- its original revision is cleared.
UPDATE response_cache_purge_change_log c SET is_publication = true
FROM response_cache_publications p WHERE p.revision = c.id;

CREATE OR REPLACE VIEW response_cache_publication_current_members AS
SELECT p.id AS publication_id, m.rule_id, m.request_path
FROM response_cache_publications p
JOIN response_cache_publication_members m ON m.publication_id = p.id
JOIN edge_rules r ON r.id = m.rule_id AND r.app_id = p.app_id AND r.updated_at = m.rule_updated_at
LEFT JOIN response_cache_publications anchor ON anchor.id = p.undo_of
WHERE p.state IN ('publishing', 'active')
    AND (p.state = 'active' OR coalesce(p.target_deployment_id, anchor.target_deployment_id) IS NULL OR EXISTS (
        SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id
          AND t.deployment_id = coalesce(p.target_deployment_id, anchor.target_deployment_id)
          AND t.updated_at = coalesce(p.deploy_plan_updated_at, anchor.deploy_plan_updated_at)
    ))
    AND p.payload IS NOT NULL AND p.retain_until > now()
    AND r.enabled AND r.mode = 'enforce' AND r.kind = 'cache' AND (r.expires_at IS NULL OR r.expires_at > now())
    AND NOT EXISTS (
        SELECT 1 FROM response_cache_purge_change_log c
        LEFT JOIN response_cache_publications newer ON newer.revision = c.id
        WHERE c.app_id = p.app_id AND c.id > p.revision AND (
            (NOT c.is_publication AND newer.id IS NULL) OR (newer.host = p.host AND EXISTS (
                SELECT 1 FROM response_cache_publication_members n
                WHERE n.publication_id = newer.id AND n.request_path = m.request_path
            ))
        )
    );

CREATE OR REPLACE VIEW response_cache_publication_available_undo AS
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
            (NOT c.is_publication AND newer.id IS NULL) OR (newer.host = p.host AND EXISTS (
                SELECT 1 FROM response_cache_publication_members m
                JOIN response_cache_publication_members n ON n.request_path = m.request_path
                WHERE m.publication_id = p.id AND n.publication_id = newer.id
            ))
        )
    );

-- +goose Down
CREATE OR REPLACE VIEW response_cache_publication_current_members AS
SELECT p.id AS publication_id, m.rule_id, m.request_path
FROM response_cache_publications p
JOIN response_cache_publication_members m ON m.publication_id = p.id
JOIN edge_rules r ON r.id = m.rule_id AND r.app_id = p.app_id AND r.updated_at = m.rule_updated_at
LEFT JOIN response_cache_publications anchor ON anchor.id = p.undo_of
WHERE p.state IN ('publishing', 'active')
    AND (p.state = 'active' OR coalesce(p.target_deployment_id, anchor.target_deployment_id) IS NULL OR EXISTS (
        SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id
          AND t.deployment_id = coalesce(p.target_deployment_id, anchor.target_deployment_id)
          AND t.updated_at = coalesce(p.deploy_plan_updated_at, anchor.deploy_plan_updated_at)
    ))
    AND p.payload IS NOT NULL AND p.retain_until > now()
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

CREATE OR REPLACE VIEW response_cache_publication_available_undo AS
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

ALTER TABLE response_cache_purge_change_log DROP COLUMN is_publication;

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS response_cache_deploy_plans (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    host text NOT NULL CHECK (octet_length(host) BETWEEN 1 AND 253),
    routes jsonb NOT NULL CHECK (jsonb_typeof(routes) = 'array' AND jsonb_array_length(routes) BETWEEN 1 AND 5),
    allow_wake boolean NOT NULL,
    retain_previous boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'response_cache_publications'::regclass AND attname = 'target_deployment_id' AND NOT attisdropped
    ) THEN
        ALTER TABLE response_cache_publications
            ADD COLUMN IF NOT EXISTS target_deployment_id uuid,
            ADD COLUMN IF NOT EXISTS deploy_plan_updated_at timestamptz,
            ADD CONSTRAINT response_cache_publication_deploy_plan_check
                CHECK ((target_deployment_id IS NULL) = (deploy_plan_updated_at IS NULL)),
            DROP CONSTRAINT response_cache_publications_state_check,
            ADD CONSTRAINT response_cache_publications_state_check CHECK (state IN (
                'queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app',
                'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app',
                'refreshing', 'publishing', 'active', 'failed'
            ));

        CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publication_deployment_idx
            ON response_cache_publications (app_id, target_deployment_id) WHERE target_deployment_id IS NOT NULL;
        DROP INDEX response_cache_publications_ready_idx;
        CREATE INDEX IF NOT EXISTS response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
            WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app');
        DROP INDEX response_cache_publications_inflight_idx;
        CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publications_inflight_idx ON response_cache_publications (app_id, rule_id)
            WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app', 'refreshing');

        -- Match ResolveProductionDeployment: an active production release graph
        -- owns routing even if a newer direct deploy exists. Otherwise named
        -- production wins over legacy default only once it has positive traffic.
        CREATE VIEW response_cache_deploy_targets AS
        SELECT p.app_id, p.updated_at, d.id AS deployment_id,
               greatest(d.rollout_completed_at, d.promoted_at) AS activated_at
        FROM response_cache_deploy_plans p JOIN apps a ON a.id = p.app_id
        JOIN accounts ac ON ac.id = a.account_id
        LEFT JOIN project_release_sets rs ON rs.project_id = a.project_id AND rs.account_id = a.account_id
            AND rs.environment_slug = 'production' AND rs.active
        LEFT JOIN project_release_members rm ON rm.release_id = rs.id AND rm.app_id = a.id
        JOIN deployments d ON d.app_id = a.id AND d.status = 'live' AND d.deleted_at IS NULL
            AND d.traffic_percent = 100 AND d.rollout_state = 'complete'
        WHERE a.status <> 'deleted' AND a.visibility <> 'internal' AND ac.plan IN ('hobby', 'pro', 'scale')
          AND CASE WHEN rs.id IS NOT NULL THEN d.id = rm.deployment_id AND d.scope = 'production'
              ELSE coalesce(nullif(d.scope, ''), 'default') IN ('default', 'production')
                AND NOT EXISTS (
                    SELECT 1 FROM deployments n
                    WHERE n.app_id = a.id AND n.id <> d.id AND n.status = 'live' AND n.deleted_at IS NULL AND n.traffic_percent > 0
                      AND (coalesce(nullif(n.scope, ''), 'default') = coalesce(nullif(d.scope, ''), 'default')
                           OR (coalesce(nullif(d.scope, ''), 'default') = 'default' AND n.scope = 'production'))
                ) END;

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
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
CREATE OR REPLACE VIEW response_cache_publication_current_members AS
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

DROP VIEW response_cache_deploy_targets;
DROP TABLE response_cache_deploy_plans;
UPDATE response_cache_publications SET state = 'failed', reason = 'policy_changed', lease_until = NULL, payload = NULL
WHERE target_deployment_id IS NOT NULL AND state IN ('deploy_queued', 'deploy_waiting_for_app', 'refreshing', 'publishing');
DROP INDEX response_cache_publication_deployment_idx;
ALTER TABLE response_cache_publications DROP CONSTRAINT response_cache_publication_deploy_plan_check,
    DROP COLUMN target_deployment_id, DROP COLUMN deploy_plan_updated_at,
    DROP CONSTRAINT response_cache_publications_state_check,
    ADD CONSTRAINT response_cache_publications_state_check CHECK (state IN (
        'queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app',
        'verified_queued', 'verified_waiting_for_app', 'refreshing', 'publishing', 'active', 'failed'
    ));
DROP INDEX response_cache_publications_ready_idx;
CREATE INDEX response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
    WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app');
DROP INDEX response_cache_publications_inflight_idx;
CREATE UNIQUE INDEX response_cache_publications_inflight_idx ON response_cache_publications (app_id, rule_id)
    WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'refreshing');

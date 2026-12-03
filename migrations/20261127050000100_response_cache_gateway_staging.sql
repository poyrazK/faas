-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_preparations ADD COLUMN IF NOT EXISTS edge_stage_id uuid, ADD COLUMN IF NOT EXISTS edge_attempt_id uuid;
CREATE INDEX IF NOT EXISTS response_cache_preparation_edge_stage_idx
    ON response_cache_preparations (app_id, edge_stage_id) WHERE edge_stage_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS response_cache_preparation_pending_edge_idx
    ON response_cache_preparations (prepared_at, id) WHERE edge_stage_id IS NOT NULL AND publication_id IS NULL;

CREATE TABLE IF NOT EXISTS response_cache_preparation_gateways (
    preparation_id uuid NOT NULL REFERENCES response_cache_preparations(id) ON DELETE CASCADE,
    node_name text NOT NULL,
    stage_id uuid NOT NULL,
    boot_id uuid NOT NULL,
    generation bigint NOT NULL,
    PRIMARY KEY (preparation_id, node_name)
);

-- Routing may resolve this pointer only from a committed, current publication.
-- No pending response body or stage ID reaches the public request's routing view.
-- +goose StatementBegin
DO $$ BEGIN
    IF to_regclass('response_cache_committed_edge_stages') IS NULL THEN
        CREATE VIEW response_cache_committed_edge_stages AS
        SELECT p.app_id, p.target_deployment_id AS deployment_id, prep.edge_stage_id, p.revision, p.fresh_until
        FROM response_cache_preparations prep
        JOIN response_cache_publications p ON p.id = prep.publication_id
        WHERE prep.edge_stage_id IS NOT NULL AND p.state IN ('publishing', 'active')
            AND p.payload IS NOT NULL AND p.fresh_until > now()
            AND NOT EXISTS (
                SELECT 1 FROM response_cache_publication_members m WHERE m.publication_id = p.id
                AND NOT EXISTS (SELECT 1 FROM response_cache_publication_current_members c
                    WHERE c.publication_id = p.id AND c.rule_id = m.rule_id)
            );
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP VIEW response_cache_committed_edge_stages;
DROP TABLE response_cache_preparation_gateways;
DROP INDEX response_cache_preparation_pending_edge_idx;
DROP INDEX response_cache_preparation_edge_stage_idx;
ALTER TABLE response_cache_preparations DROP COLUMN edge_stage_id, DROP COLUMN edge_attempt_id;

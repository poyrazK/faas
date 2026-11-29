-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE gateway_traffic_runtime_observations ADD COLUMN IF NOT EXISTS response_cache_prepared_publication_boot uuid;

-- A preparation is private until production admission copies its body to a
-- publication revision. A consumed row keeps only the receipt's provenance.
CREATE TABLE IF NOT EXISTS response_cache_preparations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    plan_updated_at timestamptz NOT NULL,
    baseline_revision bigint NOT NULL,
    prepared_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    payload bytea CHECK (octet_length(payload) BETWEEN 1 AND 991232),
    publication_id uuid UNIQUE REFERENCES response_cache_publications(id) ON DELETE CASCADE,
    cutover_at timestamptz,
    CHECK ((publication_id IS NULL) = (payload IS NOT NULL)),
    CHECK ((publication_id IS NULL) = (cutover_at IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS response_cache_preparations_pending_idx
    ON response_cache_preparations (app_id) WHERE publication_id IS NULL;
CREATE INDEX IF NOT EXISTS response_cache_preparations_expiry_idx
    ON response_cache_preparations (expires_at) WHERE publication_id IS NULL;

CREATE OR REPLACE TRIGGER response_cache_deploy_failure_notice AFTER UPDATE OF state ON response_cache_publications
    FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.target_deployment_id IS NOT NULL
        AND NEW.reason NOT IN ('', 'deployment_superseded', 'preparation_expired'))
    EXECUTE FUNCTION enqueue_response_cache_deploy_failure();

-- +goose Down
DROP TRIGGER response_cache_deploy_failure_notice ON response_cache_publications;
CREATE TRIGGER response_cache_deploy_failure_notice AFTER UPDATE OF state ON response_cache_publications
    FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.target_deployment_id IS NOT NULL
        AND NEW.reason NOT IN ('', 'deployment_superseded'))
    EXECUTE FUNCTION enqueue_response_cache_deploy_failure();

DROP TABLE response_cache_preparations;
ALTER TABLE gateway_traffic_runtime_observations DROP COLUMN response_cache_prepared_publication_boot;

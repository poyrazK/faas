-- filename: 20261216163441150_preserve_rollback_upgrade_handoffs.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Old workers replace the public receipt when they finish readiness, change
-- status or move traffic. The receipt save is in the traffic transaction.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION preserve_rollback_request_protections() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF (OLD.receipt ? 'verification'
        AND jsonb_typeof(NEW.receipt->'verification') IS DISTINCT FROM 'object')
       OR (OLD.receipt ? 'pre_cutover_health'
           AND jsonb_typeof(NEW.receipt->'pre_cutover_health') IS DISTINCT FROM 'object')
       OR (OLD.receipt ? 'live_traffic'
           AND jsonb_typeof(NEW.receipt->'live_traffic') IS DISTINCT FROM 'object')
       OR (OLD.receipt ? 'cutover_deadline'
           AND jsonb_typeof(NEW.receipt->'cutover_deadline') IS DISTINCT FROM 'string')
       OR (OLD.receipt->'undo_on_health_failure' = 'true'::jsonb
           AND NEW.receipt->'undo_on_health_failure' IS DISTINCT FROM 'true'::jsonb)
       OR (OLD.receipt->'undo_on_live_traffic_failure' = 'true'::jsonb
           AND NEW.receipt->'undo_on_live_traffic_failure' IS DISTINCT FROM 'true'::jsonb)
       OR (OLD.receipt ? 'undo_of'
           AND NEW.receipt->'undo_of' IS DISTINCT FROM OLD.receipt->'undo_of')
    THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_request_protections',
            MESSAGE = 'cannot remove checked rollback protections from the receipt';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER preserve_rollback_request_protections
    BEFORE UPDATE OF receipt ON deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION preserve_rollback_request_protections();

ALTER TABLE gateway_traffic_runtime_observations
    ADD COLUMN IF NOT EXISTS progressive_rollback_boot uuid;

-- Hold the serving roster stable through a progressive traffic commit.
-- Acquire the lock only when membership changes. Heartbeats and address
-- updates that leave the same member serving do not contend on this lock.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_progressive_gateway_membership() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    before_name text;
    after_name text;
BEGIN
    IF TG_OP <> 'INSERT' AND OLD.active AND OLD.role IN ('compute-only', 'compute-node')
       AND nullif(btrim(OLD.gateway_target_url), '') IS NOT NULL
    THEN
        before_name := OLD.name;
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.lifecycle IN ('active', 'recovering') AND NEW.role IN ('compute-only', 'compute-node')
       AND nullif(btrim(NEW.gateway_target_url), '') IS NOT NULL
    THEN
        after_name := NEW.name;
    END IF;
    IF before_name IS DISTINCT FROM after_name THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('gregale.progressive-gateway-roster.v1:' || TG_RELID::text, 0));
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER guard_progressive_gateway_membership
    BEFORE INSERT OR DELETE OR UPDATE OF name, lifecycle, role, gateway_target_url ON compute_nodes
    FOR EACH ROW EXECUTE FUNCTION guard_progressive_gateway_membership();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER guard_progressive_gateway_membership ON compute_nodes;
DROP FUNCTION guard_progressive_gateway_membership();
ALTER TABLE gateway_traffic_runtime_observations DROP COLUMN progressive_rollback_boot;
DROP TRIGGER preserve_rollback_request_protections ON deployment_rollback_operations;
DROP FUNCTION preserve_rollback_request_protections();

-- filename: 20261216163441150_preserve_rollback_upgrade_handoffs.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Old workers replace the public receipt when they finish readiness, change
-- status or move traffic. The receipt save is in the traffic transaction.
-- +goose StatementBegin
CREATE FUNCTION preserve_rollback_request_protections() RETURNS trigger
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
CREATE TRIGGER preserve_rollback_request_protections
    BEFORE UPDATE OF receipt ON deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION preserve_rollback_request_protections();

-- Unreserved switches started by the previous worker can already have a
-- saved publication checkpoint. Pin their serving epoch at the legacy
-- checkpoint write or the next claim. A target that was live before the
-- fence or that returned to service after the checkpoint cannot qualify.
-- Reserved switches must always publish with their own atomic epoch.
-- +goose StatementBegin
CREATE FUNCTION capture_legacy_database_switch_promotion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.release_promotion_epoch IS NULL AND NEW.release_switched_at IS NOT NULL
       AND NEW.activated_at IS NULL AND NEW.phase IN ('switching', 'aborting')
       AND cardinality(NEW.undone_deployment_ids) > 0
       AND NOT EXISTS (SELECT 1 FROM release_database_switch_recoveries WHERE switch_id = NEW.id)
    THEN
        SELECT greatest(d.promoted_at, d.rollout_completed_at) INTO NEW.release_promotion_epoch
        FROM apps a JOIN deployments d ON d.app_id = a.id
        WHERE a.id = NEW.app_id AND a.managed_postgres_admission_cutover_id = NEW.cutover_id
          AND a.managed_postgres_admission_fenced_at = NEW.fenced_at
          AND d.id = NEW.target_deployment_id AND d.deleted_at IS NULL
          AND d.status = 'live' AND d.traffic_percent = 100
          AND greatest(d.promoted_at, d.rollout_completed_at) BETWEEN NEW.fenced_at AND NEW.release_switched_at;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER capture_legacy_database_switch_promotion
    BEFORE UPDATE OF lease_token, release_switched_at ON release_database_switches
    FOR EACH ROW EXECUTE FUNCTION capture_legacy_database_switch_promotion();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER capture_legacy_database_switch_promotion ON release_database_switches;
DROP FUNCTION capture_legacy_database_switch_promotion();
DROP TRIGGER preserve_rollback_request_protections ON deployment_rollback_operations;
DROP FUNCTION preserve_rollback_request_protections();

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- An older worker cannot distinguish missing evidence from a recovery.
-- Let its lease expire so an upgraded worker can classify the observation.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION preserve_rollback_latency_confirmation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.receipt->'undo_on_latency_failure' = 'true'::jsonb
        AND OLD.receipt->>'auto_undo_status' = 'pending'
        AND OLD.receipt#>>'{verification,current,code}' = 'live_latency_violated'
        AND NEW.receipt->>'auto_undo_status' = 'blocked'
        AND NEW.receipt->>'auto_undo_code' IN ('auto_undo_latency_not_confirmed', 'auto_undo_failure_not_reproduced')
    THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_latency_confirmation',
            MESSAGE = 'pending latency recovery requires a classified observation';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER preserve_rollback_latency_confirmation
    BEFORE UPDATE OF receipt ON deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION preserve_rollback_latency_confirmation();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER preserve_rollback_latency_confirmation ON deployment_rollback_operations;
DROP FUNCTION preserve_rollback_latency_confirmation();

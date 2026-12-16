-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Keep the consent and the first latency recovery decision intact across
-- mixed-version workers, including writers that merge the receipt.
-- +goose StatementBegin
CREATE FUNCTION public.preserve_rollback_latency_undo() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.receipt->'undo_on_latency_failure' IS DISTINCT FROM 'true'::jsonb THEN
        RETURN NEW;
    END IF;
    IF NEW.receipt->'undo_on_latency_failure' IS DISTINCT FROM 'true'::jsonb THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_latency_undo',
            MESSAGE = 'cannot remove rollback latency undo consent';
    END IF;
    IF OLD.receipt#>>'{live_traffic,status}' = 'checking'
        AND NEW.receipt#>>'{verification,current,id}' = NEW.id::text
        AND NEW.receipt#>>'{verification,current,code}' = 'live_latency_violated'
        AND NOT coalesce(
            (NEW.receipt->>'auto_undo_status' = 'pending'
                AND NEW.receipt->>'auto_undo_code' = 'awaiting_new_latency_window')
            OR (NEW.receipt->>'auto_undo_status' = 'skipped' AND NEW.receipt->>'auto_undo_code' IN (
                'manual_undo_started', 'no_confirmed_latency_breach', 'undo_unprotected', 'auto_undo_expired',
                'auto_undo_latency_confirmation_expired', 'auto_undo_latency_predecessor_unavailable',
                'auto_undo_latency_predecessor_slow')), false)
    THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_latency_undo',
            MESSAGE = 'latency failure requires a recovery decision';
    END IF;
    IF OLD.receipt->>'auto_undo_code' = 'awaiting_new_latency_window'
        AND NEW.receipt->>'auto_undo_code' = 'auto_undo_failure_not_reproduced'
    THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_latency_undo',
            MESSAGE = 'pending latency recovery requires a latency confirmation';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER preserve_rollback_latency_undo
    BEFORE UPDATE OF receipt ON public.deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION public.preserve_rollback_latency_undo();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER preserve_rollback_latency_undo ON public.deployment_rollback_operations;
DROP FUNCTION public.preserve_rollback_latency_undo();

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Old workers must not remove or rewrite a longer observation window when
-- saving the receipt in the same transaction as a traffic shift.
-- +goose StatementBegin
CREATE FUNCTION public.preserve_rollback_traffic_window() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.receipt ? 'traffic_window_seconds'
        AND NEW.receipt->'traffic_window_seconds' IS DISTINCT FROM OLD.receipt->'traffic_window_seconds'
    THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_traffic_window',
            MESSAGE = 'cannot change the rollback traffic window';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER preserve_rollback_traffic_window
    BEFORE UPDATE OF receipt ON public.deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION public.preserve_rollback_traffic_window();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER preserve_rollback_traffic_window ON public.deployment_rollback_operations;
DROP FUNCTION public.preserve_rollback_traffic_window();

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Older workers replace the receipt and may omit fields they do not recognize.
-- Reject that write so their traffic changes roll back in the same transaction.
-- +goose StatementBegin
CREATE FUNCTION public.preserve_rollback_regression_guard() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.receipt->'guard_regressions' = 'true'::jsonb AND (
        NEW.receipt->'guard_regressions' IS DISTINCT FROM 'true'::jsonb
        OR NEW.receipt->'progressive' IS DISTINCT FROM 'true'::jsonb
    ) THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_rollback_regression_guard',
            MESSAGE = 'cannot remove the rollback regression guard';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER preserve_rollback_regression_guard
    BEFORE UPDATE OF receipt ON public.deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION public.preserve_rollback_regression_guard();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER preserve_rollback_regression_guard ON public.deployment_rollback_operations;
DROP FUNCTION public.preserve_rollback_regression_guard();

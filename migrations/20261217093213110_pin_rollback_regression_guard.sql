-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Older workers replace the receipt and may omit fields they do not recognize.
-- Reject that write so their traffic changes roll back in the same transaction.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION preserve_rollback_regression_guard() RETURNS trigger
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

CREATE OR REPLACE TRIGGER preserve_rollback_regression_guard
    BEFORE UPDATE OF receipt ON deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION preserve_rollback_regression_guard();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER preserve_rollback_regression_guard ON deployment_rollback_operations;
DROP FUNCTION preserve_rollback_regression_guard();

-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = '10min';

ALTER TABLE edge_rule_change_log VALIDATE CONSTRAINT edge_rule_change_log_policy_versions_check;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('edge_rule_change_log_policy_transaction_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX edge_rule_change_log_policy_transaction_idx;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS edge_rule_change_log_policy_transaction_idx
    ON edge_rule_change_log (app_id, policy_transaction_id, id)
    WHERE policy_transaction_id IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS edge_rule_change_log_policy_transaction_idx;

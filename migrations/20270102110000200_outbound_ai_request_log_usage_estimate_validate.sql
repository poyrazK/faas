-- filename: 20270102110000200_outbound_ai_request_log_usage_estimate_validate.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261231150000 amendment 4: every existing row is null.
ALTER TABLE outbound_ai_request_log VALIDATE CONSTRAINT outbound_ai_request_log_usage_estimate_chk;

-- +goose Down
SELECT 1;

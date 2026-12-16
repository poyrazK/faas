-- filename: 20261215120000250_api_consumer_plan_max_members_validate.sql
-- migration-compat: expand
-- ADR-20261209184216 §2: validate the max_members CHECK added NOT VALID by
-- 20261215120000200, in its own transaction.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_plans VALIDATE CONSTRAINT api_consumer_plans_max_members_chk;

-- +goose Down
SELECT 1;

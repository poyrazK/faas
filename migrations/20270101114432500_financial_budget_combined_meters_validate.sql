-- filename: 20270101114432500_financial_budget_combined_meters_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20270101150000: VALIDATE takes SHARE UPDATE EXCLUSIVE, which does not
-- block writes. Every existing row passes the narrower check already.
ALTER TABLE financial_budget_policies VALIDATE CONSTRAINT financial_budget_policies_spec_v3_check;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd

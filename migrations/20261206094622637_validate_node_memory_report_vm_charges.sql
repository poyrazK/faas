-- filename: 20261206094622637_validate_node_memory_report_vm_charges.sql
-- migration-compat: expand
-- Validates the VM charge CHECKs that 20261206094622537 added NOT VALID
-- (ADR-20261205174347 §4 amendment 1). Every existing row has both columns
-- NULL.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE node_memory_reports VALIDATE CONSTRAINT node_memory_reports_vm_charge_mb_check;
SET LOCAL lock_timeout = '5s';
ALTER TABLE node_memory_reports VALIDATE CONSTRAINT node_memory_reports_vm_charge_at_check;

-- +goose Down
SELECT 1;

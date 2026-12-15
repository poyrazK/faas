-- filename: 20261206094622537_node_memory_report_vm_charges.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261205174347 §4 amendment 1: a node's own scheduler also publishes
-- each VM's charge (vmmd charge_bytes, MB) so a scheduler admitting sandbox
-- sessions onto a peer node charges them their measured memory. vm_charge_mb
-- maps instance id to MB; vm_charge_at is when vmmd's stats were read.
-- Peers judge freshness by vm_charge_at alone: a previous scheduler, which
-- upserts the row without these columns, leaves them aging out rather than
-- looking fresh. Both NULL when the node does not publish them. Nullable
-- columns, so older schedulers keep working. The CHECKs are added NOT VALID
-- (new writes are checked at once) and validated by 20261206094622637.
-- Every step is re-runnable.
ALTER TABLE node_memory_reports
    ADD COLUMN IF NOT EXISTS vm_charge_mb jsonb,
    ADD COLUMN IF NOT EXISTS vm_charge_at timestamptz;
DO $vm_charges$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'node_memory_reports'::regclass
                 AND conname = 'node_memory_reports_vm_charge_mb_check') THEN
    ALTER TABLE node_memory_reports ADD CONSTRAINT node_memory_reports_vm_charge_mb_check
      CHECK (jsonb_typeof(vm_charge_mb) = 'object') NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'node_memory_reports'::regclass
                 AND conname = 'node_memory_reports_vm_charge_at_check') THEN
    ALTER TABLE node_memory_reports ADD CONSTRAINT node_memory_reports_vm_charge_at_check
      CHECK ((vm_charge_at IS NULL) = (vm_charge_mb IS NULL)) NOT VALID;
  END IF;
END
$vm_charges$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE node_memory_reports DROP COLUMN IF EXISTS vm_charge_at, DROP COLUMN IF EXISTS vm_charge_mb;
-- +goose StatementEnd

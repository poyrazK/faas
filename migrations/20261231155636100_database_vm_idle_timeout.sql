-- filename: 20261231155636100_database_vm_idle_timeout.sql

-- ADR-1027 amendment 2026-12-30: a native database's own scale-to-zero
-- timeout, which apid's suspend timeout sweep writes through schedd. NULL is
-- the database scheduler's configured idle timeout. Only schedd's database
-- scheduler reads or writes the column; an older schedd ignores it.
-- migration-compat: expand
--
-- The CHECK is added NOT VALID and validated in its own statement, so
-- databases keep being written. Every step is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

ALTER TABLE database_vms ADD COLUMN IF NOT EXISTS idle_timeout_seconds integer;

-- +goose StatementBegin
DO $idle$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'database_vms'::regclass AND conname = 'database_vms_idle_timeout_check') THEN
    ALTER TABLE database_vms ADD CONSTRAINT database_vms_idle_timeout_check
      CHECK (idle_timeout_seconds IS NULL OR idle_timeout_seconds BETWEEN 60 AND 604800) NOT VALID;
  END IF;
END
$idle$;
-- +goose StatementEnd

ALTER TABLE database_vms VALIDATE CONSTRAINT database_vms_idle_timeout_check;

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

ALTER TABLE database_vms DROP CONSTRAINT IF EXISTS database_vms_idle_timeout_check;
ALTER TABLE database_vms DROP COLUMN IF EXISTS idle_timeout_seconds;

RESET lock_timeout;

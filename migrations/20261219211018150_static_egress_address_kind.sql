-- filename: 20261219211018150_static_egress_address_kind.sql
-- migration-compat: expand

-- +goose Up
-- A new column with a constant default, added without rewriting rows; its
-- CHECK is NOT VALID, so adding it locks the table briefly without scanning
-- it. 20261219211018200 validates it.
SET LOCAL lock_timeout = '5s';
-- ADR-20261220090000 §2: what a static egress address is for. app: an app's
-- pinned address (ADR-20261128090000). sandbox_pool: a compute node's own
-- address in the published pool sandbox sessions may ask for.
-- sandbox_dedicated: an account's own address for its sandbox sessions.
ALTER TABLE static_egress_addresses ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'app';
-- +goose StatementBegin
DO $static$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'static_egress_addresses'::regclass AND conname = 'static_egress_addresses_kind_check') THEN
    ALTER TABLE static_egress_addresses ADD CONSTRAINT static_egress_addresses_kind_check
      CHECK (kind IN ('app', 'sandbox_pool', 'sandbox_dedicated') AND (kind <> 'sandbox_pool' OR account_id IS NULL)) NOT VALID;
  END IF;
END
$static$;
-- +goose StatementEnd
COMMENT ON COLUMN static_egress_addresses.kind IS
    'ADR-20261220090000 app (an app pin), sandbox_pool (a node''s own address in the published sandbox pool, no account) or sandbox_dedicated (an account''s sandbox address).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE static_egress_addresses DROP CONSTRAINT IF EXISTS static_egress_addresses_kind_check;
ALTER TABLE static_egress_addresses DROP COLUMN IF EXISTS kind;

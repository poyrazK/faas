-- filename: 20261130105828100_mcp_behavior_checks.sql
-- ADR-20261129075023: behavior checks for sold MCP servers.
--
-- A listing keeps the seller's example calls (the canonical
-- mcphosting.SmokeSuite JSON) and their SHA-256. A check keeps the
-- candidate's results (mcphosting.BehaviorReport JSON), how many failed, and
-- the behavior override that admitted them. Overrides gain a third kind: the
-- kind CHECK is replaced online through a widened copy, added NOT VALID,
-- validated in its own step, then the old one dropped. The new CHECKs are
-- added NOT VALID. Every step is guarded, so a rerun after a partial failure
-- converges.
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE mcp_listings
    ADD COLUMN IF NOT EXISTS behavior_checks jsonb,
    ADD COLUMN IF NOT EXISTS behavior_checks_sha256 text NOT NULL DEFAULT '';
ALTER TABLE mcp_contract_checks
    ADD COLUMN IF NOT EXISTS behavior jsonb,
    ADD COLUMN IF NOT EXISTS behavior_failed integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS behavior_override_id uuid REFERENCES mcp_contract_overrides(id) ON DELETE SET NULL;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_contract_overrides'::regclass
                AND conname = 'mcp_contract_overrides_kind_behavior_chk') THEN
  ALTER TABLE mcp_contract_overrides ADD CONSTRAINT mcp_contract_overrides_kind_behavior_chk
    CHECK (kind IN ('contract', 'tool_scan', 'behavior')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE mcp_contract_overrides VALIDATE CONSTRAINT mcp_contract_overrides_kind_behavior_chk;
ALTER TABLE mcp_contract_overrides DROP CONSTRAINT IF EXISTS mcp_contract_overrides_kind_chk;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_listings'::regclass
                AND conname = 'mcp_listings_behavior_checks_chk') THEN
  ALTER TABLE mcp_listings ADD CONSTRAINT mcp_listings_behavior_checks_chk CHECK (
      (behavior_checks IS NULL) = (behavior_checks_sha256 = '')
      AND (behavior_checks IS NULL OR (jsonb_typeof(behavior_checks) = 'object' AND octet_length(behavior_checks::text) <= 131072))
      AND (behavior_checks_sha256 = '' OR behavior_checks_sha256 ~ '^[0-9a-f]{64}$')
      AND (behavior_checks IS NULL OR contract IS NOT NULL)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_contract_checks'::regclass
                AND conname = 'mcp_contract_checks_behavior_chk') THEN
  ALTER TABLE mcp_contract_checks ADD CONSTRAINT mcp_contract_checks_behavior_chk CHECK (
      (behavior IS NULL OR (jsonb_typeof(behavior) = 'object' AND octet_length(behavior::text) <= 65536))
      AND behavior_failed >= 0
      AND (behavior IS NOT NULL OR behavior_failed = 0)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE mcp_contract_checks DROP CONSTRAINT IF EXISTS mcp_contract_checks_behavior_chk;
ALTER TABLE mcp_listings DROP CONSTRAINT IF EXISTS mcp_listings_behavior_checks_chk;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_contract_overrides'::regclass
                AND conname = 'mcp_contract_overrides_kind_chk') THEN
  ALTER TABLE mcp_contract_overrides ADD CONSTRAINT mcp_contract_overrides_kind_chk
    CHECK (kind IN ('contract', 'tool_scan')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE mcp_contract_overrides DROP CONSTRAINT IF EXISTS mcp_contract_overrides_kind_behavior_chk;
ALTER TABLE mcp_contract_checks
    DROP COLUMN IF EXISTS behavior_override_id,
    DROP COLUMN IF EXISTS behavior_failed,
    DROP COLUMN IF EXISTS behavior;
ALTER TABLE mcp_listings
    DROP COLUMN IF EXISTS behavior_checks_sha256,
    DROP COLUMN IF EXISTS behavior_checks;
RESET lock_timeout;

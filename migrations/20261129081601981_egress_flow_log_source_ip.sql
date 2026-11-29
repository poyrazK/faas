-- filename: 20261129081601981_egress_flow_log_source_ip.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261128090000 amendment 2026-11-29: the public address a flow left
-- from when the instance's app pinned a static egress IP. NULL is the node's
-- shared egress address. Pins change over time, so an abuse report against a
-- static egress address is answered from these rows, not from the current pin.
ALTER TABLE egress_flow_log ADD COLUMN IF NOT EXISTS source_ip inet;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='egress_flow_log'::regclass AND conname='egress_flow_log_source_ip_check') THEN
    -- NOT VALID: every existing row is NULL, so there is nothing to scan.
    ALTER TABLE egress_flow_log ADD CONSTRAINT egress_flow_log_source_ip_check
      CHECK (source_ip IS NULL OR (family(source_ip) = 4 AND masklen(source_ip) = 32)) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE egress_flow_log DROP CONSTRAINT IF EXISTS egress_flow_log_source_ip_check;
ALTER TABLE egress_flow_log DROP COLUMN IF EXISTS source_ip;
-- +goose StatementEnd

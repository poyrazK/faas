-- filename: 20261224092600100_static_egress_ipv6_pool.sql
-- migration-compat: expand
-- ADR-20261220090000 §4: the published sandbox pool also names the nodes' own
-- public IPv6 addresses. The new address CHECK keeps IPv4 for every kind and
-- takes IPv6 only for sandbox_pool. Added NOT VALID, validated, then the
-- IPv4-only CHECK it replaces is dropped, each in its own transaction.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $static$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'static_egress_addresses'::regclass AND conname = 'static_egress_addresses_family_check') THEN
    ALTER TABLE static_egress_addresses ADD CONSTRAINT static_egress_addresses_family_check
      CHECK ((family(ip) = 4 AND masklen(ip) = 32) OR (family(ip) = 6 AND masklen(ip) = 128 AND kind = 'sandbox_pool')) NOT VALID;
  END IF;
END
$static$;
-- +goose StatementEnd
ALTER TABLE static_egress_addresses VALIDATE CONSTRAINT static_egress_addresses_family_check;
ALTER TABLE static_egress_addresses DROP CONSTRAINT IF EXISTS static_egress_addresses_ip_check;

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DELETE FROM static_egress_addresses WHERE family(ip) = 6;
ALTER TABLE static_egress_addresses ADD CONSTRAINT static_egress_addresses_ip_check
  CHECK (family(ip) = 4 AND masklen(ip) = 32) NOT VALID;
ALTER TABLE static_egress_addresses VALIDATE CONSTRAINT static_egress_addresses_ip_check;
ALTER TABLE static_egress_addresses DROP CONSTRAINT IF EXISTS static_egress_addresses_family_check;

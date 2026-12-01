-- filename: 20261201145730100_sandbox_tcp_public_ports.sql
-- migration-compat: expand
-- ADR-20261027090013 item 17 slice 2: an exposed sandbox port may also
-- take a public TCP port, apart from its preview's visibility, from the sandbox range 50000-59999, apart from
-- app TCP listeners' 40000-49999. apid allocates it; gatewayd-public's
-- sandbox tcpd binds it. A nullable column, so older binaries keep working;
-- the unique index is built concurrently so port writes never wait. The
-- check is NOT VALID: every existing row has no TCP port, and new writes are
-- checked at once.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_ports ADD COLUMN IF NOT EXISTS tcp_public_port integer;

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_ports_tcp_public_port_check') THEN
  ALTER TABLE sandbox_ports ADD CONSTRAINT sandbox_ports_tcp_public_port_check
   CHECK (tcp_public_port IS NULL OR tcp_public_port BETWEEN 50000 AND 59999) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_ports_tcp_public_port_uniq' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX sandbox_ports_tcp_public_port_uniq';
 END IF;
END $$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS sandbox_ports_tcp_public_port_uniq
    ON sandbox_ports (tcp_public_port) WHERE tcp_public_port IS NOT NULL;

COMMENT ON COLUMN sandbox_ports.tcp_public_port IS
    'ADR-20261027090013 item 17: the public TCP port (50000-59999) apid allocated to this public sandbox port; NULL when it has none.';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_ports_tcp_public_port_uniq;
ALTER TABLE sandbox_ports DROP CONSTRAINT IF EXISTS sandbox_ports_tcp_public_port_check;
ALTER TABLE sandbox_ports DROP COLUMN IF EXISTS tcp_public_port;

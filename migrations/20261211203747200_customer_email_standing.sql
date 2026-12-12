-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Customer email abuse controls (ADR-20261209094951 §7). A tenant with no
-- standing row, or one in state ok, is in good standing. A cleared or resumed
-- standing stays as ok so its revision keeps rising: owner notices and
-- operator reviews are keyed by revision. warned is informational; paused
-- (automatic, from bounce or complaint rates), suspended (operator kill
-- switch) and held (account abuse signal) refuse new sends and hold queued
-- mail until an operator resumes the tenant.
CREATE TABLE IF NOT EXISTS internal_mail_tenant_standing (
    namespace text PRIMARY KEY CHECK (namespace ~ '^t-[0-9a-f]{32}$'),
    state text NOT NULL CHECK (state IN ('ok','warned','paused','suspended','held')),
    reason text NOT NULL CHECK (reason IN ('none','bounce_rate','complaint_rate','operator','account_abuse')),
    samples bigint NOT NULL DEFAULT 0 CHECK (samples >= 0),
    bounces bigint NOT NULL DEFAULT 0 CHECK (bounces >= 0),
    complaints bigint NOT NULL DEFAULT 0 CHECK (complaints >= 0),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
    -- The revision apid last told the owner about (warned and paused).
    notified_revision bigint NOT NULL DEFAULT 0 CHECK (notified_revision >= 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);
-- A new sender's daily cap: the cap of the tenant's last sending day.
CREATE TABLE IF NOT EXISTS internal_mail_tenant_ramp (
    namespace text PRIMARY KEY CHECK (namespace ~ '^t-[0-9a-f]{32}$'),
    day date NOT NULL,
    day_cap bigint NOT NULL CHECK (day_cap >= 1)
);
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON internal_mail_tenant_standing, internal_mail_tenant_ramp TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS internal_mail_tenant_ramp;
DROP TABLE IF EXISTS internal_mail_tenant_standing;

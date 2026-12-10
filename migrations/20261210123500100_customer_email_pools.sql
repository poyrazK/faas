-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Customer email sending pools (ADR-20261209094951 §4). A tenant message
-- records the pool chosen at admission; platform mail keeps ''. The CHECK is
-- added NOT VALID so the column add never scans existing rows.
ALTER TABLE internal_mail_messages ADD COLUMN IF NOT EXISTS pool text NOT NULL DEFAULT '';
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='internal_mail_messages_pool_check' AND conrelid='internal_mail_messages'::regclass) THEN
  ALTER TABLE internal_mail_messages ADD CONSTRAINT internal_mail_messages_pool_check
      CHECK (pool IN ('','new','established')) NOT VALID;
 END IF;
END $$;
-- Recipients reserved for submission per pool and UTC day, against the
-- warm-up cap of customer_email_policy.
CREATE TABLE IF NOT EXISTS internal_mail_pool_days (
    pool text NOT NULL CHECK (pool IN ('new','established')),
    day date NOT NULL,
    reserved bigint NOT NULL CHECK (reserved >= 0),
    PRIMARY KEY (pool, day)
);
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON internal_mail_pool_days TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS internal_mail_pool_days;
ALTER TABLE internal_mail_messages DROP CONSTRAINT IF EXISTS internal_mail_messages_pool_check;
ALTER TABLE internal_mail_messages DROP COLUMN IF EXISTS pool;

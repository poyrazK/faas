-- filename: 20261225092836300_flag_event_usage_anonymous.sql
-- ADR-20261220100138 §3: counts the anonymous visitors' events inside
-- accepted, so they can take only part of the month's quota. An older apid
-- leaves the column alone, and it writes no such events. The CHECK is added
-- NOT VALID; 20261225092836400 validates it.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE flag_event_usage ADD COLUMN IF NOT EXISTS accepted_anonymous bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $usage$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'flag_event_usage'::regclass AND conname = 'flag_event_usage_anonymous_chk') THEN
    ALTER TABLE flag_event_usage ADD CONSTRAINT flag_event_usage_anonymous_chk
      CHECK (accepted_anonymous >= 0 AND accepted_anonymous <= accepted) NOT VALID;
  END IF;
END
$usage$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE flag_event_usage DROP CONSTRAINT IF EXISTS flag_event_usage_anonymous_chk;
ALTER TABLE flag_event_usage DROP COLUMN IF EXISTS accepted_anonymous;

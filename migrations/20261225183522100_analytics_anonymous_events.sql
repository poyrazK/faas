-- filename: 20261225183522100_analytics_anonymous_events.sql
-- ADR-20261220100138 §3: an anonymous visitor's event, sent with a browser
-- key, carries a subject and no customer. The CHECK is added NOT VALID, so
-- this locks analytics_events briefly without scanning it;
-- 20261225183522200 validates it. No such event is written until the
-- analytics_anonymous_visitors platform flag is on.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE analytics_events ALTER COLUMN customer_id DROP NOT NULL;
-- +goose StatementBegin
DO $customer$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'analytics_events'::regclass AND conname = 'analytics_events_customer_chk') THEN
    ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_customer_chk
      CHECK (customer_id IS NOT NULL OR (subject_hash IS NOT NULL AND source = 'browser')) NOT VALID;
  END IF;
END
$customer$;
-- +goose StatementEnd

-- +goose Down
-- Events without a customer cannot be kept under NOT NULL.
SET LOCAL lock_timeout = '5s';
DELETE FROM analytics_events WHERE customer_id IS NULL;
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_customer_chk;
ALTER TABLE analytics_events ALTER COLUMN customer_id SET NOT NULL;

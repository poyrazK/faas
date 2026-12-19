-- A single deployment is one trusted workspace. A lease is invalidated by
-- pause or delete, so a late HTTP response cannot recreate a watch.
CREATE TABLE IF NOT EXISTS web_watches (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  spec jsonb NOT NULL UNIQUE,
  origin text NOT NULL,
  paused boolean NOT NULL DEFAULT false,
  next_check timestamptz NOT NULL DEFAULT now(),
  last_check timestamptz,
  last_error text,
  baseline jsonb,
  lease uuid,
  lease_until timestamptz
);

-- This is also the outbox. The event and its corresponding baseline advance
-- in the same transaction. A retry always carries the original event ID.
CREATE TABLE IF NOT EXISTS web_watch_changes (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  watch_id uuid NOT NULL REFERENCES web_watches(id) ON DELETE CASCADE,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  details jsonb NOT NULL,
  delivery text NOT NULL,
  attempts integer NOT NULL DEFAULT 0,
  retry_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS web_watch_history ON web_watch_changes(watch_id, occurred_at DESC);

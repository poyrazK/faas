-- filename: 20261230225709100_issue_browser_errors.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261230093736: a page reports errors with a public key. The key is built
-- into the page, so it is stored as it is and can be read again.
CREATE TABLE IF NOT EXISTS issue_browser_keys (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
 environment text NOT NULL CHECK (environment ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
 name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64),
 public_key text NOT NULL UNIQUE CHECK (public_key ~ '^gib_[A-Za-z0-9_-]{43}$'),
 allowed_origins text[] NOT NULL CHECK (cardinality(allowed_origins) BETWEEN 1 AND 10),
 created_at timestamptz NOT NULL DEFAULT now(),
 last_used_at timestamptz,
 revoked_at timestamptz
);
CREATE INDEX IF NOT EXISTS issue_browser_keys_app_idx ON issue_browser_keys(app_id, created_at DESC);

-- Browser events have their own share of an app's retained events. No browser
-- event exists yet, so the new count starts right and needs no backfill.
ALTER TABLE issue_events ADD COLUMN IF NOT EXISTS browser boolean NOT NULL DEFAULT false;
ALTER TABLE issue_event_usage ADD COLUMN IF NOT EXISTS browser_count bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_event_usage_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO issue_event_usage (app_id, retained_count, initialized, browser_count)
 SELECT n.app_id, count(*)::bigint, false, count(*) FILTER (WHERE n.browser) FROM inserted_issue_events n JOIN apps a ON a.id=n.app_id
 GROUP BY n.app_id ORDER BY n.app_id
 ON CONFLICT (app_id) DO UPDATE SET retained_count=CASE WHEN issue_event_usage.initialized
  THEN issue_event_usage.retained_count+EXCLUDED.retained_count ELSE issue_event_usage.retained_count END,
  browser_count=issue_event_usage.browser_count+EXCLUDED.browser_count;
 RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_event_usage_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 -- An app without a usage row has never stored a browser event: the insert
 -- trigger above creates the row with the first one.
 INSERT INTO issue_event_usage (app_id, retained_count, initialized)
 SELECT d.app_id, count(*)::bigint, false FROM deleted_issue_events d JOIN apps a ON a.id=d.app_id
 GROUP BY d.app_id ORDER BY d.app_id
 ON CONFLICT (app_id) DO UPDATE SET retained_count=CASE WHEN issue_event_usage.initialized
  THEN issue_event_usage.retained_count-EXCLUDED.retained_count ELSE issue_event_usage.retained_count END,
  browser_count=issue_event_usage.browser_count
   -(SELECT count(*) FROM deleted_issue_events d WHERE d.app_id=issue_event_usage.app_id AND d.browser);
 RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_event_usage_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO issue_event_usage (app_id, retained_count, initialized)
 SELECT n.app_id, count(*)::bigint, false FROM inserted_issue_events n JOIN apps a ON a.id=n.app_id
 GROUP BY n.app_id ORDER BY n.app_id
 ON CONFLICT (app_id) DO UPDATE SET retained_count=CASE WHEN issue_event_usage.initialized
  THEN issue_event_usage.retained_count+EXCLUDED.retained_count ELSE issue_event_usage.retained_count END;
 RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_event_usage_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO issue_event_usage (app_id, retained_count, initialized)
 SELECT d.app_id, count(*)::bigint, false FROM deleted_issue_events d JOIN apps a ON a.id=d.app_id
 GROUP BY d.app_id ORDER BY d.app_id
 ON CONFLICT (app_id) DO UPDATE SET retained_count=CASE WHEN issue_event_usage.initialized
  THEN issue_event_usage.retained_count-EXCLUDED.retained_count ELSE issue_event_usage.retained_count END;
 RETURN NULL;
END $$;
-- +goose StatementEnd
ALTER TABLE issue_event_usage DROP COLUMN IF EXISTS browser_count;
ALTER TABLE issue_events DROP COLUMN IF EXISTS browser;
DROP TABLE IF EXISTS issue_browser_keys;

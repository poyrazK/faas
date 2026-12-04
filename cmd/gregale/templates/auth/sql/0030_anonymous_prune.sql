-- Anonymous-user retention one user at a time (ADR-1190). Deleting a batch
-- in one statement failed whole when an application table referenced one of
-- its users without ON DELETE CASCADE, and the next run picked the same
-- users, so retention stopped for good. prune_anonymous_users deletes each
-- idle anonymous user on its own; a user still referenced is kept, recorded
-- in anonymous_prune_kept and passed over for a day, so the rest are reached.
-- Rows go with their user. Only the auth owner reads or writes the table.
SET LOCAL lock_timeout = '5s';

CREATE TABLE gregale_auth.anonymous_prune_kept (
  user_id uuid PRIMARY KEY REFERENCES auth.users (id) ON DELETE CASCADE,
  kept_at timestamptz NOT NULL DEFAULT now()
);
REVOKE ALL ON gregale_auth.anonymous_prune_kept FROM PUBLIC;

-- prune_anonymous_users returns the IDs it deleted, at most batch of them.
CREATE OR REPLACE FUNCTION gregale_auth.prune_anonymous_users(days integer, batch integer) RETURNS SETOF uuid
LANGUAGE plpgsql VOLATILE SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  candidate uuid;
BEGIN
  -- A reference declared DEFERRABLE INITIALLY DEFERRED would otherwise be
  -- checked at commit, outside the per-user block, and fail the whole run.
  SET CONSTRAINTS ALL IMMEDIATE;
  FOR candidate IN
    SELECT u.id FROM auth.users u
    WHERE u.is_anonymous AND u.created_at < now() - make_interval(days => days)
      AND NOT EXISTS (SELECT 1 FROM auth.sessions s WHERE s.user_id = u.id
        AND greatest(s.created_at, s.updated_at, s.refreshed_at AT TIME ZONE 'UTC') > now() - make_interval(days => days))
      AND NOT EXISTS (SELECT 1 FROM gregale_auth.anonymous_prune_kept k WHERE k.user_id = u.id AND k.kept_at > now() - interval '1 day')
    ORDER BY u.created_at
    LIMIT batch
  LOOP
    BEGIN
      DELETE FROM auth.users WHERE id = candidate;
      RETURN NEXT candidate;
    EXCEPTION WHEN foreign_key_violation THEN
      INSERT INTO gregale_auth.anonymous_prune_kept (user_id) VALUES (candidate)
        ON CONFLICT (user_id) DO UPDATE SET kept_at = now();
    END;
  END LOOP;
END;
$$;
REVOKE ALL ON FUNCTION gregale_auth.prune_anonymous_users(integer, integer) FROM PUBLIC;

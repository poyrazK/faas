-- Impersonation sign-in events (ADR-1190). The session an operator opens as
-- a user is made by GoTrue's /verify, whose sessions trigger (sql/0003)
-- queues auth.user.signed_in before the impersonation is recorded. The
-- publisher could deliver that event before startImpersonation added
-- impersonated_by to it, and applications would see an ordinary sign-in.
-- startImpersonation now holds the user's sign-in events first: one queued
-- while the hold lasts waits until it ends, and recording the impersonation
-- marks the event and releases it. A hold left by a failed start expires, so
-- a sign-in by the user in that window is only delayed, never mislabeled.
-- Only the auth owner reads or writes the table.
SET LOCAL lock_timeout = '5s';

CREATE TABLE gregale_auth.impersonation_holds (
  user_id uuid PRIMARY KEY,
  until timestamptz NOT NULL
);
REVOKE ALL ON gregale_auth.impersonation_holds FROM PUBLIC;

CREATE FUNCTION gregale_auth.hold_impersonated_sign_in() RETURNS trigger
LANGUAGE plpgsql SET search_path = '' AS $$
DECLARE
  held_until timestamptz;
BEGIN
  SELECT h.until INTO held_until FROM gregale_auth.impersonation_holds h
  WHERE h.user_id = NEW.user_id AND h.until > now();
  IF held_until IS NOT NULL THEN
    NEW.next_attempt_at := greatest(NEW.next_attempt_at, held_until);
  END IF;
  RETURN NEW;
END
$$;

CREATE TRIGGER gregale_auth_impersonation_hold BEFORE INSERT ON gregale_auth.event_outbox
  FOR EACH ROW WHEN (NEW.type = 'auth.user.signed_in')
  EXECUTE FUNCTION gregale_auth.hold_impersonated_sign_in();

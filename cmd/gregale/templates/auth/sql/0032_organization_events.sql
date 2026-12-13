-- Organization events (ADR-20261209093623 slice 2). With AUTH_ORG_EVENTS=1
-- the outbox also records each organization created or deleted, so Gregale
-- can keep one platform tenant per organization. A row carries the
-- organization's ID and slug only: never its name, members or addresses.
-- Recording is off until the front turns it on at startup; turning it on
-- queues a created event for every existing organization, so linking an
-- app with organizations needs no separate backfill.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gregale_auth.event_settings ADD COLUMN org_events boolean NOT NULL DEFAULT false;

-- Organization events have no user.
ALTER TABLE gregale_auth.event_outbox ALTER COLUMN user_id DROP NOT NULL,
    DROP CONSTRAINT event_outbox_type_check,
    ADD CONSTRAINT event_outbox_type_check CHECK (type IN ('auth.user.created', 'auth.user.confirmed', 'auth.user.signed_in', 'auth.user.banned', 'auth.user.unbanned', 'auth.user.deleted', 'auth.user.locked', 'auth.user.new_device', 'auth.organization.created', 'auth.organization.deleted')),
    ADD CONSTRAINT event_outbox_user_check CHECK (user_id IS NOT NULL OR type IN ('auth.organization.created', 'auth.organization.deleted'));

CREATE FUNCTION gregale_auth.record_organization_event() RETURNS trigger
LANGUAGE plpgsql SET search_path = '' AS $$
BEGIN
    IF NOT (SELECT s.enabled AND s.org_events FROM gregale_auth.event_settings s) THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' THEN
        INSERT INTO gregale_auth.event_outbox (type, data)
        VALUES ('auth.organization.created', jsonb_build_object('org_id', NEW.id, 'slug', NEW.slug));
    ELSE
        INSERT INTO gregale_auth.event_outbox (type, data)
        VALUES ('auth.organization.deleted', jsonb_build_object('org_id', OLD.id, 'slug', OLD.slug));
    END IF;
    RETURN NULL;
END
$$;

CREATE TRIGGER gregale_auth_organization_events AFTER INSERT OR DELETE ON gregale_auth.organizations
    FOR EACH ROW EXECUTE FUNCTION gregale_auth.record_organization_event();

-- set_organization_events switches recording; turning it on queues every
-- existing organization once. The settings row lock makes instances that
-- start together queue them once between them. It returns the number queued.
CREATE FUNCTION gregale_auth.set_organization_events(turn_on boolean) RETURNS integer
LANGUAGE plpgsql SET search_path = '' AS $$
DECLARE
    changed boolean;
    queued integer := 0;
BEGIN
    UPDATE gregale_auth.event_settings SET org_events = turn_on
    WHERE org_events IS DISTINCT FROM turn_on RETURNING true INTO changed;
    IF changed AND turn_on AND (SELECT enabled FROM gregale_auth.event_settings) THEN
        INSERT INTO gregale_auth.event_outbox (type, data)
        SELECT 'auth.organization.created', jsonb_build_object('org_id', o.id, 'slug', o.slug)
        FROM gregale_auth.organizations o;
        GET DIAGNOSTICS queued = ROW_COUNT;
    END IF;
    RETURN queued;
END
$$;
REVOKE ALL ON FUNCTION gregale_auth.set_organization_events(boolean) FROM PUBLIC;

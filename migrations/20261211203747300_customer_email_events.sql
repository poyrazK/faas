-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Customer email delivery events on the platform event bus
-- (ADR-20261209094951 §8, ADR-20261207230000). A recipient event of a
-- customer's namespace (t-<account id hex>) publishes gregale.email in the
-- transaction that records it, kept only when a subscription or workflow
-- receives it. Data is IDs and small facts only: the message and recipient
-- IDs, the sending domain and a machine status code, never an address,
-- subject or provider diagnostic text.
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes', 'gregale.email') $$;

CREATE OR REPLACE FUNCTION publish_customer_email_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    typ text;
    recipient_status text;
    message uuid;
    domain text;
    data jsonb;
BEGIN
    typ := CASE NEW.kind
        WHEN 'accepted' THEN 'email.delivered'
        WHEN 'bounced' THEN 'email.bounced'
        WHEN 'complained' THEN 'email.complained'
        WHEN 'deferred' THEN 'email.deferred'
        WHEN 'expired' THEN 'email.expired'
        WHEN 'suppressed' THEN 'email.suppressed'
    END;
    IF typ IS NULL OR NEW.namespace !~ '^t-[0-9a-f]{32}$' THEN
        RETURN NULL;
    END IF;
    SELECT r.status, r.message_id, d.name INTO recipient_status, message, domain
      FROM internal_mail_recipients r
      JOIN internal_mail_messages m ON m.namespace = r.namespace AND m.id = r.message_id
      JOIN internal_mail_domains d ON d.namespace = m.namespace AND d.id = m.domain_id
     WHERE r.namespace = NEW.namespace AND r.id = NEW.recipient_id;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    -- A report recorded out of order does not change the recipient: a late
    -- acceptance after a bounce or complaint, or a bounce after a complaint.
    -- A repeat report (a second acceptance, or a provider and Postfix both
    -- reporting) under a new event ID leaves it as it was. The event row is
    -- inserted before the recipient's status changes, so recipient_status is
    -- the status before this report.
    IF (NEW.kind = 'accepted' AND recipient_status IN ('bounced', 'complained'))
       OR (NEW.kind = 'bounced' AND recipient_status = 'complained')
       OR (NEW.kind IN ('accepted', 'bounced', 'complained') AND recipient_status = NEW.kind) THEN
        RETURN NULL;
    END IF;
    data := jsonb_build_object('message_id', message::text, 'recipient_id', NEW.recipient_id::text,
                               'domain', domain);
    -- Only machine codes (dsn_5.1.1, smtp_450, recipient_suppressed); never
    -- free diagnostic text from a provider or remote server.
    IF NEW.code ~ '^[a-z0-9_.]{1,64}$' THEN
        data := data || jsonb_build_object('code', NEW.code);
    END IF;
    PERFORM publish_platform_event(substr(NEW.namespace, 3)::uuid, 'gregale.email', typ, data, NULL, NULL);
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS internal_mail_events_platform_events ON internal_mail_events;
CREATE TRIGGER internal_mail_events_platform_events AFTER INSERT ON internal_mail_events
    FOR EACH ROW WHEN (NEW.namespace LIKE 't-%')
    EXECUTE FUNCTION publish_customer_email_platform_events();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS internal_mail_events_platform_events ON internal_mail_events;
DROP FUNCTION IF EXISTS publish_customer_email_platform_events();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes') $$;
-- +goose StatementEnd

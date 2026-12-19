-- filename: 20261217122042030_capture_agent_platform_events.sql
-- migration-compat: expand
-- ADR-20261214074800. Install the events trigger in a separate transaction
-- after the owner and app foreign keys have committed.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION capture_agent_platform_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    details jsonb := NEW.data->'data';
    producer_app text := details->>'app_id';
    stamp timestamptz := clock_timestamp();
    facts jsonb;
BEGIN
    IF producer_app IS NULL OR NEW.data->>'producer' IS DISTINCT FROM 'app:' || producer_app
        OR NEW.data->>'accountid' IS DISTINCT FROM NEW.subject::text
        OR NEW.data ? 'platformtenantid' OR coalesce(NEW.data->>'environmentid','') <> ''
        OR coalesce(details->>'environment', 'production') <> 'production'
        OR coalesce(length(NEW.data->>'id'),0) NOT BETWEEN 1 AND 256 THEN
        RETURN NEW;
    END IF;
    -- Avoid projecting payloads on the ordinary, no-listener path.
    IF NOT EXISTS (SELECT 1 FROM agent_platform_subscriptions s
        WHERE s.account_id = NEW.subject AND s.source = NEW.data->>'source'
          AND s.event_type = NEW.data->>'type' AND s.app_id::text = producer_app
          AND s.cancelled_at IS NULL AND s.expires_at > stamp) THEN
        RETURN NEW;
    END IF;

    -- Positive projection only. Never forward customer lists, titles or
    -- other nested/free-form fields that a producer may add in the future.
    SELECT jsonb_object_agg(key, value) INTO facts FROM jsonb_each(details)
    WHERE key IN ('app_id','deployment_id','build_id','environment','status','error_code',
        'rollout_state','traffic_percent','failure_class','transition_id','issue_id','state',
        'regression_count','fixed_deployment_id','rule_id','episode_id','metric','opened_at',
        'resolved_at','bucket_id','receipt_id','operation','version_id','size_bytes','key')
      -- The RAP envelope escapes JSON a second time, including HTML characters.
      AND jsonb_typeof(value) IN ('string','number','boolean') AND octet_length(value::text) <= 256;
    IF details ? 'key' AND NOT facts ? 'key' THEN
        facts := facts || '{"key_omitted":true}'::jsonb;
    END IF;

    INSERT INTO agent_platform_receipts(subscription_id, event_id, event_body, received_at, next_attempt_at)
    SELECT s.id, NEW.data->>'id', convert_to(jsonb_build_object(
        'id', NEW.data->>'id', 'source', s.source, 'type', s.event_type, 'occurred_at', NEW.data->>'time',
        'data', facts)::text, 'UTF8'), stamp, stamp
    FROM agent_platform_current s
    WHERE s.account_id = NEW.subject AND s.source = NEW.data->>'source'
      AND s.event_type = NEW.data->>'type' AND s.app_id::text = producer_app
      AND s.cancelled_at IS NULL AND s.expires_at > stamp
      AND event_app_in_producer_reach(s.account_id, NEW.data->>'producer', s.inbox_app_id::text)
    ON CONFLICT (subscription_id,event_id) DO NOTHING;
    RETURN NEW;
END;
$$;

-- PostgreSQL runs same-kind triggers by name. Capture after the release
-- fence but before events_enqueue_fanout can drop an unreceived event.
CREATE OR REPLACE TRIGGER events_agent_platform_capture BEFORE INSERT ON events
FOR EACH ROW WHEN (NEW.kind = 'event.published' AND
    ((NEW.actor = 'platform' AND NEW.data->>'source' IN
        ('gregale.deployments','gregale.builds','gregale.apps','gregale.issues','gregale.alerts'))
     OR (NEW.actor = 'objectstorage' AND NEW.data->>'source' = 'gregale.storage')))
EXECUTE FUNCTION capture_agent_platform_event();
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS events_agent_platform_capture ON events;
DROP FUNCTION IF EXISTS capture_agent_platform_event();

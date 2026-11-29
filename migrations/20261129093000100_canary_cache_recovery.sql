-- +goose Up
ALTER TABLE canary_cache_preparations
    ADD COLUMN held_at timestamptz,
    ADD COLUMN recovery_action text NOT NULL DEFAULT '' CHECK (recovery_action IN ('', 'retry', 'regular_refresh')),
    ADD COLUMN recovery_at timestamptz,
    ADD COLUMN recovery_actor text NOT NULL DEFAULT '';

ALTER TABLE release_approval_events
    DROP CONSTRAINT release_approval_events_event_check,
    ADD CONSTRAINT release_approval_events_event_check CHECK (
        event IN ('requested', 'approved', 'rejected', 'expired', 'schedule_started', 'schedule_blocked')
        OR (event ~ '^cache_refresh_failed:[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}:'
            AND event = 'cache_refresh_failed:' || split_part(event, ':', 2) || ':' || channel_ids[1]::text
            AND cardinality(channel_ids) = 1)
        OR (event = 'canary_cache_held:' || channel_ids[1]::text AND cardinality(channel_ids) = 1)
    );

-- +goose StatementBegin
CREATE FUNCTION enqueue_canary_cache_hold_notice() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO release_approval_events (
        id, account_id, app_id, deployment_id, event, channel_ids, payload, next_attempt_at, state
    )
    SELECT gen_random_uuid(), a.account_id, a.id, d.id,
           'canary_cache_held:' || c.id::text, ARRAY[c.id],
           jsonb_build_object('event', 'canary_cache_held', 'app', a.slug, 'deployment_id', d.id::text,
               'revision', d.revision, 'traffic_percent', d.traffic_percent, 'detail', left(NEW.detail, 640)),
           now(), 'cache_pending'
    FROM deployments d
    JOIN apps a ON a.id = d.app_id
    JOIN response_cache_deploy_plans plan ON plan.app_id = a.id AND plan.updated_at = NEW.plan_updated_at
    JOIN notification_channels c ON c.account_id = a.account_id AND c.id = ANY(plan.notification_channel_ids)
    WHERE d.id = NEW.deployment_id AND d.app_id = NEW.app_id AND d.deleted_at IS NULL AND d.status = 'live'
        AND d.rollout_state IN ('pending', 'rolling_out') AND d.canary_step = NEW.step
        AND d.traffic_percent BETWEEN 1 AND 99 AND c.kind IN ('slack', 'email')
    ON CONFLICT (deployment_id, event) DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER canary_cache_hold_notice AFTER UPDATE OF state ON canary_cache_preparations
    FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.policy = 'hold')
    EXECUTE FUNCTION enqueue_canary_cache_hold_notice();

-- +goose Down
DROP TRIGGER canary_cache_hold_notice ON canary_cache_preparations;
DROP FUNCTION enqueue_canary_cache_hold_notice();
DELETE FROM release_approval_events WHERE event LIKE 'canary_cache_held:%';
ALTER TABLE release_approval_events
    DROP CONSTRAINT release_approval_events_event_check,
    ADD CONSTRAINT release_approval_events_event_check CHECK (
        event IN ('requested', 'approved', 'rejected', 'expired', 'schedule_started', 'schedule_blocked')
        OR (event ~ '^cache_refresh_failed:[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}:'
            AND event = 'cache_refresh_failed:' || split_part(event, ':', 2) || ':' || channel_ids[1]::text
            AND cardinality(channel_ids) = 1)
    );
ALTER TABLE canary_cache_preparations
    DROP COLUMN held_at, DROP COLUMN recovery_action, DROP COLUMN recovery_at, DROP COLUMN recovery_actor;

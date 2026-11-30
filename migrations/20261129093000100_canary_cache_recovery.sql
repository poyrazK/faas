-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE canary_cache_preparations
    ADD COLUMN IF NOT EXISTS held_at timestamptz,
    ADD COLUMN IF NOT EXISTS recovery_action text NOT NULL DEFAULT '' CHECK (recovery_action IN ('', 'retry', 'regular_refresh')),
    ADD COLUMN IF NOT EXISTS recovery_at timestamptz,
    ADD COLUMN IF NOT EXISTS recovery_actor text NOT NULL DEFAULT '';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_canary_cache_hold_notice() RETURNS trigger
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
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger WHERE tgrelid = 'canary_cache_preparations'::regclass
            AND tgname = 'canary_cache_hold_notice'
    ) THEN
        CREATE TRIGGER canary_cache_hold_notice AFTER UPDATE OF state ON canary_cache_preparations
            FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.policy = 'hold')
            EXECUTE FUNCTION enqueue_canary_cache_hold_notice();
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER canary_cache_hold_notice ON canary_cache_preparations;
DROP FUNCTION enqueue_canary_cache_hold_notice();
DELETE FROM release_approval_events WHERE event LIKE 'canary_cache_held:%';
ALTER TABLE canary_cache_preparations
    DROP COLUMN held_at, DROP COLUMN recovery_action, DROP COLUMN recovery_at, DROP COLUMN recovery_actor;

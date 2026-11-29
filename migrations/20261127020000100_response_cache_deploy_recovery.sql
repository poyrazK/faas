-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_deploy_plans
    ADD COLUMN IF NOT EXISTS notification_channel_ids uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(notification_channel_ids) <= 5);

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'response_cache_publications'::regclass AND attname = 'retry_of' AND NOT attisdropped
    ) THEN
        ALTER TABLE response_cache_publications
            ADD COLUMN IF NOT EXISTS retry_of uuid UNIQUE,
            ADD CONSTRAINT response_cache_publication_retry_check CHECK (retry_of IS NULL OR target_deployment_id IS NOT NULL);
        DROP INDEX response_cache_publication_deployment_idx;
        CREATE UNIQUE INDEX IF NOT EXISTS response_cache_publication_deployment_idx
            ON response_cache_publications (app_id, target_deployment_id)
            WHERE target_deployment_id IS NOT NULL AND retry_of IS NULL;
        CREATE INDEX IF NOT EXISTS response_cache_publication_deployment_attempts_idx
            ON response_cache_publications (app_id, target_deployment_id, created_at DESC, id DESC)
            WHERE target_deployment_id IS NOT NULL;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'release_approval_events'::regclass
            AND conname = 'release_approval_events_cache_state_check'
    ) THEN
        ALTER TABLE release_approval_events ADD CONSTRAINT release_approval_events_cache_state_check CHECK (state IN ('pending', 'cache_pending', 'delivered', 'failed')) NOT VALID;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'release_approval_events'::regclass
            AND conname = 'release_approval_events_cache_event_check'
    ) THEN
        ALTER TABLE release_approval_events ADD CONSTRAINT release_approval_events_cache_event_check CHECK (
                event IN ('requested', 'approved', 'rejected', 'expired', 'schedule_started', 'schedule_blocked')
                OR (event ~ '^cache_refresh_failed:[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}:'
                    AND event = 'cache_refresh_failed:' || split_part(event, ':', 2) || ':' || channel_ids[1]::text
                    AND cardinality(channel_ids) = 1)
                OR (event = 'canary_cache_held:' || channel_ids[1]::text AND cardinality(channel_ids) = 1)
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_response_cache_deploy_failure() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO release_approval_events (
        id, account_id, app_id, deployment_id, event, channel_ids, payload, next_attempt_at, state
    )
    SELECT gen_random_uuid(), a.account_id, a.id, NEW.target_deployment_id,
           'cache_refresh_failed:' || NEW.id::text || ':' || c.id::text,
           ARRAY[c.id], jsonb_build_object(
               'event', 'cache_refresh_failed', 'app', a.slug, 'deployment_id', NEW.target_deployment_id::text,
               'reason', NEW.reason, 'failed_path', nullif(left(NEW.failed_path, 320), ''),
               'cache_paths', ARRAY[left(NEW.request_path, 128)] || ARRAY(
                   SELECT left(route->>'path', 128) FROM jsonb_array_elements(NEW.additional_routes) AS route
               )
           ), now(), 'cache_pending'
    FROM response_cache_deploy_targets t
    JOIN response_cache_deploy_plans plan ON plan.app_id = t.app_id
    JOIN apps a ON a.id = t.app_id
    JOIN notification_channels c ON c.account_id = a.account_id AND c.id = ANY(plan.notification_channel_ids)
    WHERE t.app_id = NEW.app_id AND t.deployment_id = NEW.target_deployment_id
        AND t.updated_at = NEW.deploy_plan_updated_at AND c.kind IN ('slack', 'email')
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger WHERE tgrelid = 'response_cache_publications'::regclass
            AND tgname = 'response_cache_deploy_failure_notice'
    ) THEN
        CREATE TRIGGER response_cache_deploy_failure_notice AFTER UPDATE OF state ON response_cache_publications
            FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.target_deployment_id IS NOT NULL
                AND NEW.reason NOT IN ('', 'deployment_superseded'))
            EXECUTE FUNCTION enqueue_response_cache_deploy_failure();
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER response_cache_deploy_failure_notice ON response_cache_publications;
DROP FUNCTION enqueue_response_cache_deploy_failure();
DELETE FROM release_approval_events WHERE event LIKE 'cache_refresh_failed:%';
ALTER TABLE release_approval_events
    VALIDATE CONSTRAINT release_approval_events_event_check,
    VALIDATE CONSTRAINT release_approval_events_state_check,
    DROP CONSTRAINT release_approval_events_cache_event_check,
    DROP CONSTRAINT release_approval_events_cache_state_check;
DELETE FROM response_cache_publications WHERE retry_of IS NOT NULL;
DROP INDEX response_cache_publication_deployment_attempts_idx;
DROP INDEX response_cache_publication_deployment_idx;
ALTER TABLE response_cache_publications DROP CONSTRAINT response_cache_publication_retry_check, DROP COLUMN retry_of;
CREATE UNIQUE INDEX response_cache_publication_deployment_idx
    ON response_cache_publications (app_id, target_deployment_id) WHERE target_deployment_id IS NOT NULL;
ALTER TABLE response_cache_deploy_plans DROP COLUMN notification_channel_ids;

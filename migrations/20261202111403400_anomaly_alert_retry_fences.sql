-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE alert_deferred_fires ADD COLUMN IF NOT EXISTS superseded boolean NOT NULL DEFAULT false;
ALTER TABLE alert_deliveries ADD COLUMN IF NOT EXISTS webhook_url text;
ALTER TABLE alert_deliveries ADD COLUMN IF NOT EXISTS webhook_recovered boolean NOT NULL DEFAULT false;
ALTER TABLE alert_episodes ADD COLUMN IF NOT EXISTS webhook_fire_receipts jsonb NOT NULL DEFAULT '{}';
ALTER TABLE alert_episodes ADD COLUMN IF NOT EXISTS delivered_pagerduty_channel_ids uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE alert_episodes ADD COLUMN IF NOT EXISTS unsettled_pagerduty_fires jsonb NOT NULL DEFAULT '{}';
ALTER TABLE alert_episodes ADD COLUMN IF NOT EXISTS legacy_pagerduty_channel_ids uuid[];
ALTER TABLE notification_channels ADD COLUMN IF NOT EXISTS pagerduty_route_generation bigint NOT NULL DEFAULT 0;
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS environment_scope_id uuid;

-- A previous meterd reads next_attempt_at and deletes retries by rule ID.
-- Reserve a separate schedule for PagerDuty work that requires a lease.
ALTER TABLE alert_channel_resolve_retries ADD COLUMN IF NOT EXISTS recovery_due_at timestamptz;
ALTER TABLE alert_channel_stand_downs ADD COLUMN IF NOT EXISTS recovery_due_at timestamptz;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_channel_resolve_recovery_due_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX alert_channel_resolve_recovery_due_idx';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_channel_stand_down_recovery_due_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX alert_channel_stand_down_recovery_due_idx';
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_channel_resolve_recovery_due_idx
    ON alert_channel_resolve_retries (coalesce(recovery_due_at, next_attempt_at));
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_channel_stand_down_recovery_due_idx
    ON alert_channel_stand_downs (coalesce(recovery_due_at, next_attempt_at));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_keep_leased_channel_recovery() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'DELETE' THEN
        IF NEW.recovery_due_at IS NOT NULL THEN
            NEW.next_attempt_at = 'infinity'::timestamptz;
        END IF;
        RETURN NEW;
    END IF;
    -- Rule and channel foreign-key cascades still transfer or remove work.
    IF OLD.recovery_due_at IS NULL OR current_setting('faas.alert_recovery_writer', true) = 'on'
       OR NOT EXISTS (SELECT 1 FROM notification_channels c WHERE c.id = OLD.channel_id)
       OR (TG_TABLE_NAME = 'alert_channel_resolve_retries'
           AND NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.id = OLD.rule_id)) THEN
        RETURN OLD;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER alert_channel_resolve_keep_recovery
    BEFORE INSERT OR UPDATE OR DELETE ON alert_channel_resolve_retries
    FOR EACH ROW EXECUTE FUNCTION alert_keep_leased_channel_recovery();
CREATE OR REPLACE TRIGGER alert_channel_stand_down_keep_recovery
    BEFORE INSERT OR UPDATE OR DELETE ON alert_channel_stand_downs
    FOR EACH ROW EXECUTE FUNCTION alert_keep_leased_channel_recovery();

-- Existing anomaly recoveries carry the same responsibility after migration.
-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_channel_resolve_retries x SET recovery_due_at = x.next_attempt_at
          WHERE (x.rule_id, x.channel_id) IN (
             SELECT retry.rule_id, retry.channel_id
               FROM alert_channel_resolve_retries retry JOIN alert_rules r ON r.id = retry.rule_id
               JOIN notification_channels c ON c.id = retry.channel_id
              WHERE retry.recovery_due_at IS NULL AND c.kind = 'pagerduty'
                AND r.comparison IN ('above_baseline', 'below_baseline')
              ORDER BY retry.rule_id, retry.channel_id LIMIT 1000 FOR UPDATE OF retry
          );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- Customer route changes invalidate the old integration's fire receipts.
-- The host seal rewrap does not write updated_at and keeps the same route.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notification_channels_change_pagerduty_route() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.pagerduty_route_generation = OLD.pagerduty_route_generation + 1;
    UPDATE alert_episodes
       SET delivered_pagerduty_channel_ids = array_remove(delivered_pagerduty_channel_ids, OLD.id),
           legacy_pagerduty_channel_ids = array_remove(legacy_pagerduty_channel_ids, OLD.id),
           unsettled_pagerduty_fires = unsettled_pagerduty_fires - OLD.id::text
     WHERE account_id = OLD.account_id AND resolved_at IS NULL
       AND (OLD.id = ANY(delivered_pagerduty_channel_ids) OR OLD.id = ANY(legacy_pagerduty_channel_ids)
            OR unsettled_pagerduty_fires ? OLD.id::text);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER notification_channels_change_pagerduty_route
    BEFORE UPDATE OF updated_at ON notification_channels FOR EACH ROW
    WHEN (OLD.kind = 'pagerduty' AND (OLD.target_sealed, OLD.pagerduty_region)
          IS DISTINCT FROM (NEW.target_sealed, NEW.pagerduty_region))
    EXECUTE FUNCTION notification_channels_change_pagerduty_route();

-- Older API writers delete channels directly. Keep a queued terminal event
-- from cascading away while its owning account is still live.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notification_channels_keep_pagerduty_recovery() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM accounts a WHERE a.id = OLD.account_id)
       AND EXISTS (SELECT 1 FROM alert_channel_stand_downs s WHERE s.channel_id = OLD.id) THEN
        RAISE EXCEPTION 'PagerDuty channel has a queued recovery'
            USING ERRCODE = '23514', CONSTRAINT = 'notification_channels_pagerduty_recovery';
    END IF;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER notification_channels_keep_pagerduty_recovery
    BEFORE DELETE ON notification_channels FOR EACH ROW WHEN (OLD.kind = 'pagerduty')
    EXECUTE FUNCTION notification_channels_keep_pagerduty_recovery();

-- An older meterd can still claim fires after the migration runs. Its claim
-- holds the rule lock, sets alert_handoff_claim, and omits the webhook URL.
-- Capture the route while the lock is held and reset any receipt mode left
-- over from a closed episode before the old writer opens its next episode.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_deliveries_capture_legacy_route() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    -- A previous meterd may have already read an orphan before migration.
    IF EXISTS (SELECT 1 FROM alert_rules r WHERE r.id = NEW.rule_id
                 AND r.environment_scope NOT IN ('', 'default') AND r.environment_scope_id IS NULL) THEN
        RETURN NULL;
    END IF;

    SELECT r.webhook_url INTO NEW.webhook_url FROM alert_rules r
     WHERE r.id = NEW.rule_id AND r.comparison IN ('above_baseline', 'below_baseline')
       AND r.updated_at <= NEW.fired_at;

    UPDATE alert_rules r SET anomaly_episode_channels = NULL
     WHERE r.id = NEW.rule_id AND r.comparison IN ('above_baseline', 'below_baseline')
       AND r.anomaly_episode_channels IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM alert_episodes e WHERE e.rule_id = r.id AND e.resolved_at IS NULL);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER alert_deliveries_capture_legacy_route
    BEFORE INSERT ON alert_deliveries FOR EACH ROW
    WHEN (NEW.webhook_url IS NULL AND NEW.status = 'pending' AND NOT NEW.is_test
          AND current_setting('faas.alert_handoff_claim', true) = 'on')
    EXECUTE FUNCTION alert_deliveries_capture_legacy_route();

-- Freeze the older claim's PagerDuty bindings at open. A guarded claim
-- sets anomaly_episode_channels before inserting its episode and tracks
-- accepted recipients separately.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_episodes_capture_legacy_pagerduty() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM alert_rules r JOIN alert_deliveries d ON d.rule_id = r.id
         WHERE r.id = NEW.rule_id AND r.comparison IN ('above_baseline', 'below_baseline')
           AND r.anomaly_episode_channels IS NULL AND NOT d.is_test AND d.fired_at = NEW.opened_at
    ) THEN
        NEW.legacy_pagerduty_channel_ids = ARRAY(
            SELECT c.id FROM alert_rule_channels b JOIN notification_channels c ON c.id = b.channel_id
             WHERE b.rule_id = NEW.rule_id AND c.kind = 'pagerduty' ORDER BY c.id
        );
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER alert_episodes_capture_legacy_pagerduty
    BEFORE INSERT ON alert_episodes FOR EACH ROW
    WHEN (NEW.legacy_pagerduty_channel_ids IS NULL AND NEW.resolved_at IS NULL
          AND current_setting('faas.alert_handoff_claim', true) = 'on')
    EXECUTE FUNCTION alert_episodes_capture_legacy_pagerduty();

ALTER TABLE alert_webhook_stand_downs
    ADD COLUMN IF NOT EXISTS episode_opened_at timestamptz,
    ADD COLUMN IF NOT EXISTS account_id uuid,
    ADD COLUMN IF NOT EXISTS recipient_accepted boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS pending_fire_delivery_ids uuid[] NOT NULL DEFAULT '{}';

-- An older apid queues the pre-edit route while the episode is still open.
-- Keep the episode and account on those rows after the backfill has run.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_webhook_stand_downs_capture_legacy_episode() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    SELECT r.account_id, e.opened_at
      INTO NEW.account_id, NEW.episode_opened_at
      FROM alert_rules r
      LEFT JOIN LATERAL (
          SELECT opened_at FROM alert_episodes
           WHERE rule_id = r.id AND opened_at <= NEW.queued_at
             AND (resolved_at IS NULL OR resolved_at >= NEW.queued_at)
           ORDER BY opened_at DESC LIMIT 1
      ) e ON true
     WHERE r.id = NEW.rule_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER alert_webhook_stand_downs_capture_legacy_episode
    BEFORE INSERT ON alert_webhook_stand_downs FOR EACH ROW
    WHEN (NEW.recovery_due_at IS NULL)
    EXECUTE FUNCTION alert_webhook_stand_downs_capture_legacy_episode();
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_webhook_stand_downs_account_idx') AND NOT indisvalid) THEN
        -- A cancelled concurrent build leaves an invalid index behind.
        EXECUTE 'DROP INDEX alert_webhook_stand_downs_account_idx';
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_webhook_stand_downs_account_idx ON alert_webhook_stand_downs (account_id);

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_webhook_stand_downs'::regclass
                   AND conname = 'alert_webhook_stand_downs_account_id_fkey') THEN
        ALTER TABLE alert_webhook_stand_downs ADD CONSTRAINT alert_webhook_stand_downs_account_id_fkey
            FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE alert_webhook_stand_downs VALIDATE CONSTRAINT alert_webhook_stand_downs_account_id_fkey;

-- Legacy deliveries can establish a webhook destination only if the current
-- route was already in effect when the fire was recorded. Freeze the older
-- PagerDuty bindings separately from verified delivery receipts.
-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_deliveries d SET webhook_url = r.webhook_url
          FROM alert_rules r
         WHERE r.id = d.rule_id AND d.webhook_url IS NULL AND d.fired_at >= r.updated_at
           AND d.id IN (
               SELECT x.id FROM alert_deliveries x JOIN alert_rules a ON a.id = x.rule_id
                JOIN alert_episodes e ON e.rule_id = x.rule_id AND e.resolved_at IS NULL
                WHERE x.webhook_url IS NULL AND NOT x.is_test AND x.fired_at >= greatest(e.opened_at, a.updated_at)
                  AND a.comparison IN ('above_baseline', 'below_baseline') AND a.anomaly_episode_channels IS NULL
                  AND a.webhook_url <> ''
                ORDER BY x.id LIMIT 1000
           );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;

    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_episodes e
           SET legacy_pagerduty_channel_ids = ARRAY(
               SELECT c.id FROM alert_rule_channels b JOIN notification_channels c ON c.id = b.channel_id
                WHERE b.rule_id = e.rule_id AND c.kind = 'pagerduty' ORDER BY c.id
           ),
           webhook_fire_receipts = coalesce((
               SELECT jsonb_object_agg(receipt.webhook_url, receipt.fired_at) FROM (
                   SELECT d.webhook_url, max(d.fired_at) AS fired_at FROM alert_deliveries d
                    WHERE d.rule_id = e.rule_id AND d.fired_at >= e.opened_at
                      AND d.status = 'delivered' AND NOT d.is_test AND NOT d.webhook_recovered AND d.webhook_url <> ''
                    GROUP BY d.webhook_url
               ) receipt
           ), '{}'::jsonb) || e.webhook_fire_receipts
         WHERE e.resolved_at IS NULL AND e.legacy_pagerduty_channel_ids IS NULL AND e.id IN (
               SELECT x.id FROM alert_episodes x JOIN alert_rules r ON r.id = x.rule_id
                WHERE x.legacy_pagerduty_channel_ids IS NULL AND x.resolved_at IS NULL
                  AND r.comparison IN ('above_baseline', 'below_baseline') AND r.anomaly_episode_channels IS NULL
                ORDER BY x.id LIMIT 1000
           );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_webhook_stand_downs s SET account_id = r.account_id
          FROM alert_rules r WHERE s.rule_id = r.id AND s.account_id IS NULL
           AND s.id IN (
               SELECT x.id FROM alert_webhook_stand_downs x JOIN alert_rules a ON a.id = x.rule_id
                WHERE x.account_id IS NULL ORDER BY x.id LIMIT 1000
           );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;

    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_webhook_stand_downs s
           SET episode_opened_at = (SELECT max(e.opened_at) FROM alert_episodes e
                                     WHERE e.rule_id = s.rule_id AND e.opened_at <= s.queued_at)
         WHERE s.episode_opened_at IS NULL AND s.id IN (
             SELECT x.id FROM alert_webhook_stand_downs x WHERE x.episode_opened_at IS NULL
               AND EXISTS (SELECT 1 FROM alert_episodes e WHERE e.rule_id = x.rule_id AND e.opened_at <= x.queued_at)
             ORDER BY x.id LIMIT 1000
         );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_webhook_fire_accepted(rule_id uuid, episode_opened_at timestamptz, queued_at timestamptz, webhook_url text)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM alert_episodes e WHERE e.rule_id = $1 AND e.opened_at = $2
          AND (e.webhook_fire_receipts->>$4)::timestamptz <= $3
    ) OR EXISTS (
        SELECT 1 FROM alert_deliveries d WHERE d.rule_id = $1 AND d.status = 'delivered' AND NOT d.is_test
          AND NOT d.webhook_recovered AND d.fired_at >= $2 AND d.fired_at <= $3 AND d.webhook_url = $4
    );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_pagerduty_fire_accepted_or_active(rule_id uuid, channel_id uuid, at_time timestamptz)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM alert_episodes e WHERE e.rule_id = $1 AND e.resolved_at IS NULL
          AND ($2 = ANY(e.delivered_pagerduty_channel_ids) OR $2 = ANY(e.legacy_pagerduty_channel_ids)
               OR e.unsettled_pagerduty_fires ? $2::text
               OR (e.legacy_pagerduty_channel_ids IS NULL AND EXISTS (SELECT 1 FROM alert_rules r
                    WHERE r.id = $1 AND r.anomaly_episode_channels IS NULL)))
    ) OR EXISTS (
        SELECT 1 FROM alert_deferred_fires f JOIN alert_deliveries d ON d.id = f.delivery_id
         WHERE d.rule_id = $1 AND f.channel_id = $2 AND f.leased_until > $3
    );
$$;
-- +goose StatementEnd

-- Save the send deadline before deleting the delivery row cascades to its lease.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_rules_queue_channel_stand_downs() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    -- Retain the receipt or the leased deliveries that can still produce it.
    WITH pending AS (
        SELECT s.id, f.ids, f.deadline,
               alert_webhook_fire_accepted(s.rule_id, s.episode_opened_at, s.queued_at, s.webhook_url) AS accepted
          FROM alert_webhook_stand_downs s
          CROSS JOIN LATERAL (
              SELECT coalesce(array_agg(DISTINCT d.id), '{}') AS ids, max(f.leased_until) AS deadline
                FROM alert_deferred_fires f JOIN alert_deliveries d ON d.id = f.delivery_id
               WHERE d.rule_id = OLD.id AND f.webhook_url = s.webhook_url
                 AND d.fired_at BETWEEN s.episode_opened_at AND s.queued_at
                 AND f.leased_until > statement_timestamp()
          ) f
         WHERE s.rule_id = OLD.id
           AND EXISTS (SELECT 1 FROM accounts a WHERE a.id = OLD.account_id)
    )
    UPDATE alert_webhook_stand_downs s
       SET recipient_accepted = s.recipient_accepted OR p.accepted, account_id = OLD.account_id,
           pending_fire_delivery_ids = p.ids,
           recovery_due_at = greatest(coalesce(s.recovery_due_at, s.next_attempt_at), p.deadline),
           next_attempt_at = 'infinity'::timestamptz
      FROM pending p WHERE s.id = p.id;
    DELETE FROM alert_webhook_stand_downs s WHERE s.rule_id = OLD.id AND NOT s.recipient_accepted
        AND cardinality(s.pending_fire_delivery_ids) = 0;

    INSERT INTO alert_channel_stand_downs
        (rule_id, channel_id, account_id, app_id, rule_name, rule_metric, reason, queued_at, next_attempt_at,
         pagerduty_target_sealed, pagerduty_region, recovery_due_at)
    SELECT OLD.id, owed.channel_id, OLD.account_id, OLD.app_id, OLD.name, OLD.metric, 'deleted', now(),
           greatest(now(), fire.leased_until, retry.leased_until),
           CASE WHEN c.kind = 'pagerduty' THEN c.target_sealed END,
           CASE WHEN c.kind = 'pagerduty' THEN c.pagerduty_region END,
           CASE WHEN c.kind = 'pagerduty' AND (OLD.comparison IN ('above_baseline', 'below_baseline') OR retry.recovery_due_at IS NOT NULL)
                THEN greatest(now(), fire.leased_until, retry.leased_until) END
      FROM (
            SELECT b.channel_id FROM alert_rule_channels b JOIN notification_channels bound ON bound.id = b.channel_id
             WHERE b.rule_id = OLD.id
               AND (OLD.comparison NOT IN ('above_baseline', 'below_baseline') OR (
                   OLD.anomaly_episode_channels IS DISTINCT FROM false AND (
                       bound.kind <> 'pagerduty'
                       OR alert_pagerduty_fire_accepted_or_active(OLD.id, b.channel_id, now()))))
               AND EXISTS (SELECT 1 FROM alert_episodes e WHERE e.rule_id = OLD.id AND e.resolved_at IS NULL)
            UNION
            SELECT r.channel_id FROM alert_channel_resolve_retries r WHERE r.rule_id = OLD.id
            UNION
            SELECT pending.channel_id FROM alert_channel_stand_downs pending WHERE pending.rule_id = OLD.id
           ) owed
      JOIN notification_channels c ON c.id = owed.channel_id
      JOIN accounts a ON a.id = OLD.account_id
      LEFT JOIN alert_channel_resolve_retries retry ON retry.rule_id = OLD.id AND retry.channel_id = owed.channel_id
      LEFT JOIN LATERAL (
          SELECT max(f.leased_until) AS leased_until
            FROM alert_deferred_fires f JOIN alert_deliveries d ON d.id = f.delivery_id
           WHERE d.rule_id = OLD.id AND f.channel_id = owed.channel_id
      ) fire ON true
    ON CONFLICT (rule_id, channel_id) DO UPDATE SET
        next_attempt_at = greatest(alert_channel_stand_downs.next_attempt_at, EXCLUDED.next_attempt_at),
        recovery_due_at = greatest(alert_channel_stand_downs.recovery_due_at, EXCLUDED.recovery_due_at),
        pagerduty_target_sealed = coalesce(alert_channel_stand_downs.pagerduty_target_sealed, EXCLUDED.pagerduty_target_sealed),
        pagerduty_region = coalesce(alert_channel_stand_downs.pagerduty_region, EXCLUDED.pagerduty_region);
    RETURN OLD;
END;
$$;
-- +goose StatementEnd

ALTER TABLE alert_webhook_stand_downs DROP CONSTRAINT IF EXISTS alert_webhook_stand_downs_rule_id_fkey;

-- Keep the environment selected for evaluation separate from environment_id,
-- which owns a rule created through an environment-specific management API.

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_rules_environment_scope_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX alert_rules_environment_scope_idx';
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_rules_environment_scope_idx
    ON alert_rules (environment_scope_id) WHERE environment_scope_id IS NOT NULL;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass
                   AND conname = 'alert_rules_environment_scope_fkey') THEN
        ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_environment_scope_fkey
            FOREIGN KEY (environment_scope_id) REFERENCES project_environments(id) ON DELETE CASCADE NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_environment_scope_fkey;

-- Old API writers only provide the slug. Resolve new selections while the
-- environment row is still live. Enabling a legacy orphan requires an
-- explicit rebind, including when the slug happens to exist again.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_rules_bind_anomaly_environment() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.environment_scope IN ('', 'default') THEN
        NEW.environment_scope_id = NULL;
    ELSIF TG_OP = 'INSERT' OR NEW.environment_scope IS DISTINCT FROM OLD.environment_scope
          OR NEW.environment_scope_id IS DISTINCT FROM OLD.environment_scope_id THEN
        SELECT environment.id INTO NEW.environment_scope_id
          FROM apps app JOIN project_environments environment
            ON environment.project_id = app.project_id AND environment.account_id = app.account_id
         WHERE app.id = NEW.app_id AND app.account_id = NEW.account_id AND environment.slug = NEW.environment_scope
         FOR SHARE OF environment;
    END IF;
    IF NEW.environment_scope NOT IN ('', 'default') AND NEW.environment_scope_id IS NULL
       AND (NEW.enabled OR NEW.observation_enabled) THEN
        RAISE EXCEPTION 'alert environment must be selected again'
            USING ERRCODE = '23514', CONSTRAINT = 'alert_rules_named_scope_bound';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER alert_rules_bind_anomaly_environment
    BEFORE INSERT OR UPDATE OF environment_scope, enabled, observation_enabled
    ON alert_rules FOR EACH ROW EXECUTE FUNCTION alert_rules_bind_anomaly_environment();

-- Retain verifiable selections. Earlier rules without an environment
-- predating the rule may be orphaned, so pause them until explicitly rebound.
-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        WITH batch AS (
            SELECT r.id, e.id AS scope_id
              FROM alert_rules r
              JOIN apps a ON a.id = r.app_id AND a.account_id = r.account_id
              JOIN project_environments e ON e.project_id = a.project_id AND e.account_id = a.account_id
               AND e.slug = r.environment_scope AND (e.created_at <= r.created_at OR e.id = r.environment_id)
             WHERE r.environment_scope NOT IN ('', 'default') AND r.environment_scope_id IS NULL
             ORDER BY r.id LIMIT 1000 FOR UPDATE OF r FOR SHARE OF e
        )
        UPDATE alert_rules r SET environment_scope_id = b.scope_id FROM batch b WHERE r.id = b.id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;

    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_rules r SET enabled = false, observation_enabled = false, updated_at = greatest(r.updated_at, clock_timestamp())
          WHERE r.id IN (
              SELECT id FROM alert_rules WHERE environment_scope NOT IN ('', 'default')
               AND environment_scope_id IS NULL AND (enabled OR observation_enabled)
               ORDER BY id LIMIT 1000 FOR UPDATE
          );
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP TRIGGER alert_rules_bind_anomaly_environment ON alert_rules;
DROP FUNCTION alert_rules_bind_anomaly_environment();
ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_environment_scope_fkey;
DROP INDEX CONCURRENTLY alert_rules_environment_scope_idx;
DROP TRIGGER notification_channels_keep_pagerduty_recovery ON notification_channels;
DROP FUNCTION notification_channels_keep_pagerduty_recovery();
DROP TRIGGER notification_channels_change_pagerduty_route ON notification_channels;
DROP FUNCTION notification_channels_change_pagerduty_route();
ALTER TABLE notification_channels DROP COLUMN pagerduty_route_generation;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_rules_queue_channel_stand_downs() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO alert_channel_stand_downs
        (rule_id, channel_id, account_id, app_id, rule_name, rule_metric, reason, queued_at, next_attempt_at)
    SELECT OLD.id, owed.channel_id, OLD.account_id, OLD.app_id, OLD.name, OLD.metric, 'deleted', now(), now()
      FROM (
            SELECT b.channel_id FROM alert_rule_channels b
             WHERE b.rule_id = OLD.id
               AND EXISTS (SELECT 1 FROM alert_episodes e WHERE e.rule_id = OLD.id AND e.resolved_at IS NULL)
            UNION
            SELECT r.channel_id FROM alert_channel_resolve_retries r WHERE r.rule_id = OLD.id
           ) owed
      JOIN notification_channels c ON c.id = owed.channel_id
      JOIN accounts a ON a.id = OLD.account_id
    ON CONFLICT (rule_id, channel_id) DO NOTHING;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER alert_channel_resolve_keep_recovery ON alert_channel_resolve_retries;
DROP TRIGGER alert_channel_stand_down_keep_recovery ON alert_channel_stand_downs;
DROP FUNCTION alert_keep_leased_channel_recovery();
UPDATE alert_channel_resolve_retries SET next_attempt_at = recovery_due_at WHERE recovery_due_at IS NOT NULL;
UPDATE alert_channel_stand_downs SET next_attempt_at = recovery_due_at WHERE recovery_due_at IS NOT NULL;
DROP INDEX CONCURRENTLY alert_channel_resolve_recovery_due_idx;
DROP INDEX CONCURRENTLY alert_channel_stand_down_recovery_due_idx;
ALTER TABLE alert_channel_resolve_retries DROP COLUMN recovery_due_at;
ALTER TABLE alert_channel_stand_downs DROP COLUMN recovery_due_at;

DELETE FROM alert_webhook_stand_downs s WHERE NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.id = s.rule_id);
ALTER TABLE alert_webhook_stand_downs ADD CONSTRAINT alert_webhook_stand_downs_rule_id_fkey
    FOREIGN KEY (rule_id) REFERENCES alert_rules(id) ON DELETE CASCADE;
DROP FUNCTION alert_webhook_fire_accepted(uuid, timestamptz, timestamptz, text);
DROP FUNCTION alert_pagerduty_fire_accepted_or_active(uuid, uuid, timestamptz);
DROP TRIGGER alert_episodes_capture_legacy_pagerduty ON alert_episodes;
DROP FUNCTION alert_episodes_capture_legacy_pagerduty();
DROP TRIGGER alert_deliveries_capture_legacy_route ON alert_deliveries;
DROP FUNCTION alert_deliveries_capture_legacy_route();
ALTER TABLE alert_rules DROP COLUMN environment_scope_id;
DROP TRIGGER alert_webhook_stand_downs_capture_legacy_episode ON alert_webhook_stand_downs;
DROP FUNCTION alert_webhook_stand_downs_capture_legacy_episode();
ALTER TABLE alert_webhook_stand_downs DROP COLUMN pending_fire_delivery_ids, DROP COLUMN recipient_accepted, DROP COLUMN account_id, DROP COLUMN episode_opened_at;
ALTER TABLE alert_episodes DROP COLUMN legacy_pagerduty_channel_ids, DROP COLUMN delivered_pagerduty_channel_ids, DROP COLUMN unsettled_pagerduty_fires, DROP COLUMN webhook_fire_receipts;
ALTER TABLE alert_deliveries DROP COLUMN webhook_recovered, DROP COLUMN webhook_url;
ALTER TABLE alert_deferred_fires DROP COLUMN superseded;

RESET lock_timeout;

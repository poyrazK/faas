-- name: ReadReleaseEventHandlerCheck :one
SELECT * FROM release_event_handler_checks WHERE deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: LockReleaseEventHandlerCheck :one
SELECT * FROM release_event_handler_checks WHERE deployment_id = sqlc.arg(deployment_id)::uuid FOR UPDATE;

-- name: CheckReleaseEventHandlerPromotion :one
SELECT NOT EXISTS (SELECT 1 FROM release_event_handler_checks c JOIN deployments d ON d.id = c.deployment_id
    WHERE c.deployment_id = sqlc.arg(deployment_id)::uuid
      AND (c.status <> 'passed' OR c.artifact IS DISTINCT FROM release_event_handler_artifact(d)))::bool;

-- name: HasReleaseEventWatchRollbackPolicy :one
SELECT EXISTS (
    SELECT 1 FROM deployment_event_subscription_intents i
    WHERE i.deployment_id = sqlc.arg(deployment_id)::uuid
      AND (i.release_config#>>'{event_loss_watch,on_breach}' = 'rollback'
           OR i.release_config#>>'{event_execution_watch,on_breach}' = 'rollback')
);

-- name: ReadProjectReleaseEventCutovers :many
SELECT d.id, d.app_id,
       coalesce(jsonb_typeof(c.policy->'subscriber') = 'object', false)::boolean AS check_routing,
       coalesce(jsonb_typeof(i.release_config->'event_loss_policy') = 'object', false)::boolean AS check_loss
FROM deployments d
LEFT JOIN release_event_handler_checks c ON c.deployment_id = d.id
LEFT JOIN deployment_event_subscription_intents i ON i.deployment_id = d.id
WHERE d.id = ANY(sqlc.arg(deployment_ids)::uuid[])
  AND (jsonb_typeof(c.policy->'subscriber') = 'object' OR jsonb_typeof(i.release_config->'event_loss_policy') = 'object')
  AND d.id IS DISTINCT FROM full_production_event_release(d.app_id)
ORDER BY d.app_id;

-- name: CreateReleaseEventHandlerSandbox :one
INSERT INTO deployments(app_id, kind, image_digest, rootfs_path, rootfs_key, rootfs_bytes, handler,
    runtime_base, override_entrypoint, override_cmd, override_port, override_healthcheck, inferred_profile,
    api_hosting_receipt, full_rootfs_override, full_rootfs_allow_auto,
    status, traffic_percent, traffic_percent_explicit, stage_state, reason)
SELECT rehearsal.id, d.kind, d.image_digest, d.rootfs_path, d.rootfs_key, d.rootfs_bytes, d.handler,
    d.runtime_base, d.override_entrypoint, d.override_cmd, d.override_port, d.override_healthcheck, d.inferred_profile,
    jsonb_build_object('source',jsonb_build_object('kind',d.api_hosting_receipt#>'{source,kind}'),'profile',d.api_hosting_receipt->'profile'),
    d.full_rootfs_override, d.full_rootfs_allow_auto,
    'snapshotting', 100, true,
    jsonb_build_object('current', 'snapshot_prepare', 'current_started_at', clock_timestamp(), 'history', '[]'::jsonb),
    'release event handler check'
FROM deployments d JOIN apps owner ON owner.id = d.app_id
JOIN apps rehearsal ON rehearsal.id = sqlc.arg(sandbox_app_id)::uuid AND rehearsal.account_id = owner.account_id
JOIN scenario_test_action_policies p ON p.app_id = rehearsal.id AND p.account_id = rehearsal.account_id
WHERE d.id = sqlc.arg(deployment_id)::uuid AND d.status = 'live' AND d.deleted_at IS NULL
  AND (NOT sqlc.arg(staged_only)::boolean OR d.traffic_percent = 0)
  AND d.rootfs_key <> '' AND d.rootfs_bytes > 0 AND d.sidecars = '[]'::jsonb AND d.environment_workload_runtime IS NULL
  AND owner.account_id = sqlc.arg(account_id)::uuid AND owner.status <> 'deleted'
  AND rehearsal.project_id IS NULL AND rehearsal.preview_of_slug = owner.slug AND coalesce(rehearsal.preview_pr_number, 0) = 0
  AND rehearsal.status = 'active' AND rehearsal.public_auth_mode = 'internal_only'
  AND rehearsal.type = owner.type AND rehearsal.app_protocol = owner.app_protocol
  AND rehearsal.preview_expires_at > clock_timestamp()
  AND p.run_id = sqlc.arg(run_id)::text AND p.network_mode = 'contained' AND p.webhook_mode = 'capture'
  AND p.sealed_at IS NULL AND NOT EXISTS (SELECT 1 FROM deployments other WHERE other.app_id = rehearsal.id)
RETURNING id;

-- name: StartReleaseEventHandlerCheck :one
UPDATE release_event_handler_checks c SET sandbox_app_id = sqlc.arg(sandbox_app_id)::uuid,
    sandbox_deployment_id = sqlc.arg(sandbox_deployment_id)::uuid, status = 'running', artifact = release_event_handler_artifact(d),
    started_at = clock_timestamp(), deadline_at = clock_timestamp() + make_interval(secs => sqlc.arg(timeout_seconds)::int),
    next_check_at = clock_timestamp()
FROM deployments d WHERE c.deployment_id = sqlc.arg(deployment_id)::uuid AND d.id = c.deployment_id AND c.status = 'pending'
RETURNING c.*;

-- name: NotifyReleaseEventHandlerSandboxPrime :exec
INSERT INTO notification_outbox(channel,payload) VALUES ('snapshot_prime',
    jsonb_build_object('app_id', sqlc.arg(app_id)::uuid, 'deployment_id', sqlc.arg(deployment_id)::uuid)::text);

-- name: DueReleaseEventHandlerChecks :many
SELECT deployment_id FROM release_event_handler_checks WHERE status = 'running' AND next_check_at <= clock_timestamp()
ORDER BY next_check_at, deployment_id LIMIT sqlc.arg(page_limit)::integer;

-- name: ReadReleaseEventHandlerSandboxState :one
SELECT d.status, (
    d.deleted_at IS NULL AND (d.status <> 'live' OR d.traffic_percent = 100)
    AND a.status = 'active' AND a.public_auth_mode = 'internal_only' AND a.preview_expires_at > clock_timestamp()
    AND c.artifact = release_event_handler_artifact(candidate)
    AND c.artifact - 'build' = release_event_handler_artifact(d) - 'build'
    AND p.id_is_valid
)::boolean AS valid, a.account_id
FROM release_event_handler_checks c
JOIN deployments d ON d.id = c.sandbox_deployment_id AND d.app_id = c.sandbox_app_id
JOIN deployments candidate ON candidate.id = c.deployment_id AND candidate.deleted_at IS NULL AND candidate.status = 'live'
JOIN apps a ON a.id = d.app_id
CROSS JOIN LATERAL (SELECT EXISTS (SELECT 1 FROM scenario_test_action_policies s
    WHERE s.app_id = a.id AND s.account_id = a.account_id AND s.run_id = replace(c.deployment_id::text, '-', '')
      AND s.webhook_mode = 'capture' AND s.network_mode = 'contained' AND s.sealed_at IS NULL)::bool AS id_is_valid) p
WHERE c.deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: InsertReleaseEventHandlerFixture :exec
INSERT INTO release_event_handler_check_fixtures(invocation_id,deployment_id,ordinal,name,expected_result,require_ack)
VALUES (sqlc.arg(invocation_id)::uuid, sqlc.arg(deployment_id)::uuid, sqlc.arg(ordinal)::int, sqlc.arg(name)::text,
    sqlc.narg(expected_result)::jsonb, sqlc.arg(require_ack)::bool);

-- name: ReleaseEventHandlerFixtureProgress :many
SELECT f.name, coalesce(i.attempts, 0)::int AS attempts,
       coalesce(a.phase = 'completed' AND a.attempt = i.attempts AND a.replay_generation = 0, false)::bool AS acknowledged,
       coalesce(a.phase = 'awaiting' AND i.state = 'dispatching', false)::bool AS awaiting_acknowledgment,
       CASE
           WHEN i.id IS NULL OR i.replay_generation <> 0 OR (i.state = 'completed' AND i.completed_at IS NULL) THEN 'evidence_unavailable'
           WHEN i.state = 'completed' AND i.completed_at > c.deadline_at THEN 'fixture_timed_out'
           WHEN i.state = 'completed' AND i.outcome IS DISTINCT FROM 'success' THEN 'handler_failed'
           WHEN i.state = 'completed' AND f.require_ack AND a.phase IS DISTINCT FROM 'completed' THEN 'acknowledgment_missing'
           WHEN i.state = 'completed' AND f.expected_result IS NOT NULL AND i.result IS DISTINCT FROM f.expected_result THEN 'unexpected_result'
           WHEN i.state IN ('failed','dead_letter','cancelled','expired','superseded') THEN 'handler_failed'
           ELSE ''
       END::text AS code,
       coalesce(i.state, '')::text AS invocation_state
FROM release_event_handler_check_fixtures f
JOIN release_event_handler_checks c ON c.deployment_id = f.deployment_id
LEFT JOIN invocations i ON i.id = f.invocation_id AND i.app_id = c.sandbox_app_id
LEFT JOIN event_delivery_acknowledgments a ON a.invocation_id = f.invocation_id AND a.attempt = i.attempts AND a.replay_generation = i.replay_generation
WHERE f.deployment_id = sqlc.arg(deployment_id)::uuid ORDER BY f.ordinal;

-- name: SaveReleaseEventHandlerCheck :one
UPDATE release_event_handler_checks SET status = sqlc.arg(status)::text, code = sqlc.arg(code)::text,
    results = sqlc.arg(results)::jsonb, finished_at = CASE WHEN sqlc.arg(status)::text <> 'running' THEN clock_timestamp() END,
    next_check_at = CASE WHEN sqlc.arg(status)::text = 'running' THEN clock_timestamp() + interval '3 seconds' END
WHERE deployment_id = sqlc.arg(deployment_id)::uuid AND status = 'running' RETURNING *;

-- name: AuthorizeReleaseEventHandlerOutput :one
-- The run lock orders capture with check finalization. The invocation lock
-- also orders a tagged publish with the handler's completion or retry.
SELECT i.id FROM release_event_handler_check_fixtures f
JOIN release_event_handler_checks c ON c.deployment_id = f.deployment_id
JOIN invocations i ON i.id = f.invocation_id AND i.app_id = c.sandbox_app_id
JOIN apps a ON a.id = i.app_id
WHERE i.id = sqlc.arg(invocation_id)::uuid AND i.app_id = sqlc.arg(app_id)::uuid
  AND i.account_id = sqlc.arg(account_id)::uuid AND a.account_id = i.account_id
  AND replace(c.deployment_id::text, '-', '') = sqlc.arg(run_id)::text
  AND c.status = 'running' AND c.deadline_at > clock_timestamp()
  AND i.state = 'dispatching' AND i.replay_generation = 0 AND i.lease_expires_at > clock_timestamp()
FOR SHARE OF i;

-- name: ReadReleaseEventHandlerOutputAssertions :many
WITH check_run AS (
    SELECT c.deployment_id, c.policy, c.deadline_at, c.sandbox_app_id, a.account_id,
           replace(c.deployment_id::text, '-', '') AS run_id
    FROM release_event_handler_checks c JOIN apps a ON a.id = c.sandbox_app_id
    WHERE c.deployment_id = sqlc.arg(deployment_id)::uuid
), expected AS (
    SELECT f.name, f.ordinal, f.invocation_id, r.deadline_at,
           r.policy->'fixtures'->(f.ordinal - 1)->'expect_event' AS event
    FROM check_run r JOIN release_event_handler_check_fixtures f ON f.deployment_id = r.deployment_id
), captured AS MATERIALIZED (
    SELECT e.source, e.type, e.fixture_invocation_id, e.oversized, e.created_at, e.data
    FROM check_run r JOIN scenario_captured_events e ON e.account_id = r.account_id AND e.run_id = r.run_id
        AND e.app_id = r.sandbox_app_id
)
SELECT x.name, counts.accepted_count, CASE
    WHEN sqlc.arg(overflow)::boolean OR counts.incomplete THEN 'event_evidence_incomplete'
    WHEN counts.accepted_count = 0 THEN 'expected_event_missing'
    WHEN counts.accepted_count > 1 THEN 'expected_event_duplicated'
    WHEN NOT counts.data_matches THEN 'expected_event_data_mismatch'
    ELSE ''
END::text AS code
FROM expected x
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE e.fixture_invocation_id = x.invocation_id)::int AS accepted_count,
           coalesce(bool_or(e.fixture_invocation_id IS NULL OR e.oversized OR e.created_at > x.deadline_at), false)::boolean AS incomplete,
           coalesce(bool_and(e.data @> (x.event->>'data')::jsonb), false)::boolean AS data_matches
    FROM captured e WHERE e.source = x.event->>'source' AND e.type = x.event->>'type'
      AND (e.fixture_invocation_id = x.invocation_id OR e.fixture_invocation_id IS NULL)
) counts
WHERE jsonb_typeof(x.event) = 'object' ORDER BY x.ordinal;

-- name: ReadReleaseEventHandlerFixtureTarget :one
SELECT d.id, d.scope
FROM release_event_handler_check_fixtures f JOIN release_event_handler_checks c ON c.deployment_id = f.deployment_id
JOIN deployments d ON d.id = c.sandbox_deployment_id AND d.app_id = c.sandbox_app_id
JOIN apps a ON a.id = d.app_id
JOIN scenario_test_action_policies p ON p.app_id = a.id AND p.account_id = a.account_id
WHERE f.invocation_id = sqlc.arg(invocation_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
  AND c.status = 'running' AND c.deadline_at > clock_timestamp()
  AND d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent = 100
  AND c.artifact - 'build' = release_event_handler_artifact(d) - 'build'
  AND a.status = 'active' AND a.public_auth_mode = 'internal_only' AND a.preview_expires_at > clock_timestamp()
  AND p.run_id = replace(c.deployment_id::text, '-', '') AND p.webhook_mode = 'capture'
  AND p.network_mode = 'contained' AND p.sealed_at IS NULL;

-- name: AuthorizeReleaseEventHandlerFixtureAcknowledgment :one
SELECT a.account_id FROM release_event_handler_check_fixtures f
JOIN release_event_handler_checks c ON c.deployment_id = f.deployment_id
JOIN apps a ON a.id = c.sandbox_app_id
JOIN scenario_test_action_policies p ON p.app_id = a.id AND p.account_id = a.account_id
WHERE f.invocation_id = sqlc.arg(invocation_id)::uuid AND c.sandbox_app_id = sqlc.arg(app_id)::uuid
  AND a.slug = sqlc.arg(slug)::text AND a.status = 'active' AND a.public_auth_mode = 'internal_only'
  AND a.preview_expires_at > clock_timestamp()
  AND p.run_id = sqlc.arg(run_id)::text AND p.run_id = replace(c.deployment_id::text, '-', '')
  AND p.network_mode = 'contained' AND p.webhook_mode = 'capture' AND p.sealed_at IS NULL
  AND c.status = 'running' AND c.deadline_at > clock_timestamp();

-- name: SaveReleaseEventHandlerSubscriber :one
INSERT INTO release_event_handler_check_subscribers(deployment_id,source_deployment_id,sandbox_app_id,sandbox_deployment_id,
    artifact,publisher_subscriptions,subscriber_subscriptions)
SELECT c.deployment_id, source.id, sandbox.app_id, sandbox.id, release_event_handler_artifact(source),
    publisher_intent.release_config->'subscriptions', subscriber_intent.release_config->'subscriptions'
FROM release_event_handler_checks c JOIN deployments publisher ON publisher.id=c.deployment_id
JOIN apps owner ON owner.id=publisher.app_id
JOIN deployments source ON source.id=(c.policy#>>'{subscriber,deployment_id}')::uuid
JOIN apps subscriber ON subscriber.id=source.app_id AND subscriber.account_id=owner.account_id
    AND subscriber.org_id IS NOT DISTINCT FROM owner.org_id AND subscriber.id<>owner.id
JOIN deployments sandbox ON sandbox.id=sqlc.arg(sandbox_deployment_id)::uuid
JOIN apps a ON a.id=sandbox.app_id AND a.account_id=subscriber.account_id AND a.preview_of_slug=subscriber.slug
JOIN scenario_test_action_policies p ON p.app_id=a.id AND p.account_id=a.account_id
JOIN deployment_event_subscription_intents publisher_intent ON publisher_intent.deployment_id=publisher.id
JOIN deployment_event_subscription_intents subscriber_intent ON subscriber_intent.deployment_id=source.id
WHERE c.deployment_id=sqlc.arg(deployment_id)::uuid AND c.status='pending'
  AND subscriber.slug=c.policy#>>'{subscriber,app}' AND subscriber.preview_of_slug IS NULL
  AND source.scope IN ('default','prod','production') AND source.status='live' AND source.deleted_at IS NULL
  AND sandbox.status='snapshotting' AND a.public_auth_mode='internal_only'
  AND p.run_id=replace(c.deployment_id::text,'-','') AND p.workload_name='event-subscriber'
  AND p.network_mode='contained' AND p.webhook_mode='capture' AND p.sealed_at IS NULL
  AND release_event_handler_artifact(sandbox)-'build' = release_event_handler_artifact(source)-'build'
  AND jsonb_typeof(publisher_intent.release_config->'subscriptions')='array'
  AND jsonb_typeof(subscriber_intent.release_config->'subscriptions')='array'
RETURNING deployment_id;

-- name: ReadReleaseEventHandlerSubscriber :one
SELECT s.source_deployment_id, sandbox.app_id, sandbox.status, s.publisher_subscriptions,s.subscriber_subscriptions,
  (sandbox.deleted_at IS NULL AND (sandbox.status <> 'live' OR sandbox.traffic_percent=100)
    AND source.deleted_at IS NULL AND source.status='live'
    AND a.status='active' AND a.public_auth_mode='internal_only' AND a.preview_expires_at>clock_timestamp()
    AND s.artifact=release_event_handler_artifact(source)
    AND s.artifact-'build'=release_event_handler_artifact(sandbox)-'build'
    AND s.publisher_subscriptions=publisher_intent.release_config->'subscriptions'
    AND s.subscriber_subscriptions=subscriber_intent.release_config->'subscriptions'
    AND p.network_mode='contained' AND p.webhook_mode='capture' AND p.sealed_at IS NULL
  )::boolean AS valid
FROM release_event_handler_check_subscribers s
JOIN deployments source ON source.id=s.source_deployment_id
JOIN deployments sandbox ON sandbox.id=s.sandbox_deployment_id AND sandbox.app_id=s.sandbox_app_id
JOIN apps a ON a.id=sandbox.app_id
JOIN scenario_test_action_policies p ON p.app_id=a.id AND p.account_id=a.account_id AND p.run_id=replace(s.deployment_id::text,'-','')
JOIN deployment_event_subscription_intents publisher_intent ON publisher_intent.deployment_id=s.deployment_id
JOIN deployment_event_subscription_intents subscriber_intent ON subscriber_intent.deployment_id=source.id
WHERE s.deployment_id=sqlc.arg(deployment_id)::uuid;

-- name: ReadReleaseEventHandlerHopInputs :many
SELECT f.invocation_id AS fixture_invocation_id, f.name, f.ordinal, e.id AS capture_id,
    coalesce(e.event_id,'')::text AS event_id, e.source, e.type, e.schema_version,
    coalesce(e.event_time,'')::text AS event_time, e.data
FROM release_event_handler_checks c JOIN release_event_handler_check_fixtures f ON f.deployment_id=c.deployment_id
JOIN scenario_captured_events e ON e.fixture_invocation_id=f.invocation_id AND e.app_id=c.sandbox_app_id
    AND e.run_id=replace(c.deployment_id::text,'-','') AND e.account_id=sqlc.arg(account_id)::uuid
WHERE c.deployment_id=sqlc.arg(deployment_id)::uuid
  AND e.source=c.policy->'fixtures'->(f.ordinal-1)#>>'{expect_event,source}'
  AND e.type=c.policy->'fixtures'->(f.ordinal-1)#>>'{expect_event,type}'
  AND NOT e.oversized AND e.created_at<=c.deadline_at
ORDER BY f.ordinal;

-- name: InsertReleaseEventHandlerHop :exec
INSERT INTO release_event_handler_check_hops(fixture_invocation_id,invocation_id,captured_event_id,subscription_sha256,routing_envelope)
VALUES (sqlc.arg(fixture_invocation_id)::uuid, sqlc.arg(invocation_id)::uuid,sqlc.arg(captured_event_id)::uuid,
        sqlc.arg(subscription_sha256)::text,sqlc.arg(routing_envelope)::jsonb);

-- name: ReleaseEventHandlerHopProgress :many
SELECT f.name, h.invocation_id, h.captured_event_id, h.subscription_sha256, coalesce(i.attempts,0)::int AS attempts,
    coalesce(ack.phase='completed',false)::boolean AS acknowledged,
    coalesce(ack.phase='awaiting' AND i.state='dispatching',false)::boolean AS awaiting_acknowledgment,
    coalesce(i.state,'')::text AS invocation_state,
    CASE
        WHEN i.id IS NULL OR i.replay_generation<>0 OR (i.state='completed' AND i.completed_at IS NULL) THEN 'subscriber_evidence_unavailable'
        WHEN i.state='completed' AND i.completed_at>c.deadline_at THEN 'subscriber_timed_out'
        WHEN i.state='completed' AND i.outcome IS DISTINCT FROM 'success' THEN 'subscriber_failed'
        WHEN i.state IN ('failed','dead_letter','cancelled','expired','superseded') THEN 'subscriber_failed'
        ELSE ''
    END::text AS code
FROM release_event_handler_check_fixtures f JOIN release_event_handler_check_hops h ON h.fixture_invocation_id=f.invocation_id
JOIN release_event_handler_checks c ON c.deployment_id=f.deployment_id
JOIN release_event_handler_check_subscribers s ON s.deployment_id=c.deployment_id
LEFT JOIN invocations i ON i.id=h.invocation_id AND i.app_id=s.sandbox_app_id
LEFT JOIN event_delivery_acknowledgments ack ON ack.invocation_id=i.id AND ack.attempt=i.attempts AND ack.replay_generation=i.replay_generation
WHERE f.deployment_id=sqlc.arg(deployment_id)::uuid ORDER BY f.ordinal;

-- name: ReadReleaseEventHandlerHopTarget :one
SELECT d.id,d.scope
FROM release_event_handler_check_hops h JOIN release_event_handler_check_fixtures f ON f.invocation_id=h.fixture_invocation_id
JOIN release_event_handler_checks c ON c.deployment_id=f.deployment_id
JOIN release_event_handler_check_subscribers s ON s.deployment_id=c.deployment_id
JOIN deployments d ON d.id=s.sandbox_deployment_id AND d.app_id=s.sandbox_app_id
JOIN apps a ON a.id=d.app_id
JOIN scenario_test_action_policies p ON p.app_id=a.id AND p.account_id=a.account_id
WHERE h.invocation_id=sqlc.arg(invocation_id)::uuid AND d.app_id=sqlc.arg(app_id)::uuid
  AND c.status='running' AND c.deadline_at>clock_timestamp()
  AND d.status='live' AND d.traffic_percent=100 AND d.deleted_at IS NULL
  AND s.artifact-'build'=release_event_handler_artifact(d)-'build'
  AND a.status='active' AND a.public_auth_mode='internal_only' AND a.preview_expires_at>clock_timestamp()
  AND p.run_id=replace(c.deployment_id::text,'-','') AND p.network_mode='contained' AND p.webhook_mode='capture' AND p.sealed_at IS NULL;

-- name: AuthorizeReleaseEventHandlerHopAcknowledgment :one
SELECT a.account_id
FROM release_event_handler_check_hops h JOIN release_event_handler_check_fixtures f ON f.invocation_id=h.fixture_invocation_id
JOIN release_event_handler_checks c ON c.deployment_id=f.deployment_id
JOIN release_event_handler_check_subscribers s ON s.deployment_id=c.deployment_id
JOIN apps a ON a.id=s.sandbox_app_id
JOIN scenario_test_action_policies p ON p.app_id=a.id AND p.account_id=a.account_id
WHERE h.invocation_id=sqlc.arg(invocation_id)::uuid AND a.id=sqlc.arg(app_id)::uuid AND a.slug=sqlc.arg(slug)::text
  AND a.status='active' AND a.public_auth_mode='internal_only' AND a.preview_expires_at>clock_timestamp()
  AND p.run_id=sqlc.arg(run_id)::text AND p.run_id=replace(c.deployment_id::text,'-','')
  AND p.network_mode='contained' AND p.webhook_mode='capture' AND p.sealed_at IS NULL
  AND c.status='running' AND c.deadline_at>clock_timestamp();

-- name: ReadReleaseEventRoutingTarget :one
SELECT publisher.id AS publisher_id, coalesce(c.policy#>>'{subscriber,app}','')::text AS subscriber_slug,
    s.source_deployment_id,
    coalesce(subscriber.id::text,'')::text AS subscriber_id,
    coalesce((source.id=full_production_event_release(source.app_id)
      AND s.artifact=release_event_handler_artifact(source)
      AND s.subscriber_subscriptions=subscriber_intent.release_config->'subscriptions'
      AND subscriber_intent.status='activated'
      AND NOT EXISTS (SELECT 1 FROM production_event_releases(source.app_id) p WHERE p.deployment_id<>source.id)
      AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=subscriber.id)),false)::boolean AS serving,
    coalesce(s.publisher_subscriptions=publisher_intent.release_config->'subscriptions',false)::boolean AS publisher_pinned,
    (sqlc.arg(full_traffic)::boolean AND candidate.canary_total_steps=0
      AND (candidate.scope='production' OR (candidate.scope IN ('','default') AND NOT EXISTS (
        SELECT 1 FROM deployments d WHERE d.app_id=publisher.id AND d.scope='production'
           AND d.status='live' AND d.deleted_at IS NULL AND d.traffic_percent>0))))::boolean AS switches_publisher_routes
FROM release_event_handler_checks c
JOIN deployments candidate ON candidate.id=c.deployment_id
JOIN apps publisher ON publisher.id=candidate.app_id
LEFT JOIN release_event_handler_check_subscribers s ON s.deployment_id=c.deployment_id
LEFT JOIN deployments source ON source.id=s.source_deployment_id
LEFT JOIN apps subscriber ON subscriber.id=source.app_id AND subscriber.account_id=publisher.account_id
  AND subscriber.org_id IS NOT DISTINCT FROM publisher.org_id AND subscriber.preview_of_slug IS NULL
  AND subscriber.status <> 'deleted' AND subscriber.slug=c.policy#>>'{subscriber,app}'
LEFT JOIN deployment_event_subscription_intents publisher_intent ON publisher_intent.deployment_id=c.deployment_id
LEFT JOIN deployment_event_subscription_intents subscriber_intent ON subscriber_intent.deployment_id=source.id
WHERE c.deployment_id=sqlc.arg(deployment_id)::uuid AND jsonb_typeof(c.policy->'subscriber')='object';

-- name: LockReleaseEventRoutingFence :one
INSERT INTO release_event_routing_fences (account_id)
SELECT a.account_id FROM release_event_handler_checks c
JOIN deployments d ON d.id=c.deployment_id JOIN apps a ON a.id=d.app_id
WHERE c.deployment_id=sqlc.arg(deployment_id)::uuid AND jsonb_typeof(c.policy->'subscriber')='object'
ON CONFLICT (account_id) DO UPDATE SET revision=release_event_routing_fences.revision+1
RETURNING account_id;

-- name: ReadReleaseEventRoutingFixtures :many
SELECT coalesce(x.fixture->>'name','')::text AS name,
    coalesce(h.subscription_sha256,'')::text AS subscription_sha256,
    coalesce(h.routing_envelope, i.payload, 'null'::jsonb)::jsonb AS envelope
FROM release_event_handler_checks c
CROSS JOIN LATERAL jsonb_array_elements(c.policy->'fixtures') WITH ORDINALITY AS x(fixture, ordinal)
LEFT JOIN release_event_handler_check_fixtures f ON f.deployment_id=c.deployment_id AND f.ordinal=x.ordinal
LEFT JOIN release_event_handler_check_hops h ON h.fixture_invocation_id=f.invocation_id
LEFT JOIN release_event_handler_check_subscribers s ON s.deployment_id=c.deployment_id
LEFT JOIN invocations i ON i.id=h.invocation_id AND i.app_id=s.sandbox_app_id AND i.replay_generation=0
    AND i.state='completed' AND i.outcome='success'
WHERE c.deployment_id=sqlc.arg(deployment_id)::uuid AND jsonb_typeof(x.fixture->'expect_event')='object'
ORDER BY x.ordinal;

-- name: ReadReleaseEventRoutingMatches :many
-- Use the same source/type prefilter and producer reach as enqueue_event_fanout.
SELECT s.id, a.id AS app_id,
    CASE WHEN a.org_id IS NOT DISTINCT FROM p.org_id THEN a.slug ELSE '' END::text AS visible_app,
    s.source, s.type, s.filter, s.schema_versions, s.routing_retry_policy,
    EXISTS (SELECT 1 FROM event_subscription_work_bindings b WHERE b.subscription_id=s.id) AS work_bound
FROM apps p
JOIN event_subscriptions s ON s.account_id=p.account_id AND s.enabled AND s.deployment_scope=''
JOIN apps a ON a.id=s.app_id AND a.account_id=s.account_id AND a.status<>'deleted'
WHERE p.id=sqlc.arg(publisher_id)::uuid AND (NOT sqlc.arg(skip_publisher)::boolean OR a.id<>p.id)
    AND event_fanout_pattern_matches(s.source,sqlc.arg(source)::text)
    AND event_fanout_pattern_matches(s.type,sqlc.arg(event_type)::text)
    AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x WHERE x.app_id=a.id)
    AND event_app_in_producer_reach(p.account_id,'app:' || p.id::text,a.id::text)
ORDER BY a.id,s.id;

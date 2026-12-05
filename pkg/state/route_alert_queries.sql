-- name: RouteMonitorIncidentsSince :many
-- ADR-20261028110044: an app's production route monitor incidents open at any
-- time at or after since (still open, or closed at or after since), newest
-- first, for the route_monitor_incidents alert metric. total counts every
-- match, not only the rows returned.
SELECT id::text AS id, status, opened_at,
       COALESCE(entry #>> '{opening_report,reason}', '')::text AS reason,
       COALESCE(entry #>> '{evidence,0,method}', '')::text AS method,
       COALESCE(entry #>> '{evidence,0,path}', '')::text AS path,
       COALESCE(entry #>> '{evidence,0,signal}', '')::text AS signal,
       count(*) OVER ()::bigint AS total
FROM route_monitor_incidents
WHERE app_id = sqlc.arg(app_id)::text::uuid
  AND (status = 'open' OR closed_at >= sqlc.arg(since))
ORDER BY opened_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: RouteMonitorIncidentOpenedBy :one
-- The newest of an app's monitor incidents open at any time at or after since
-- that had opened by opened_by: the incident a fired route alert links to,
-- however many opened after it fired.
SELECT id::text AS id
FROM route_monitor_incidents
WHERE app_id = sqlc.arg(app_id)::text::uuid
  AND (status = 'open' OR closed_at >= sqlc.arg(since))
  AND opened_at <= sqlc.arg(opened_by)
ORDER BY opened_at DESC, id DESC
LIMIT 1;

-- name: RouteHealthHoldsSince :many
-- ADR-20261028110044: an app's in-flight canaries the enforce-mode route
-- health guard holds now, and its canaries the guard aborted at or after
-- since, newest first, for the route_health_holds alert metric. reason is the
-- newest holding decision's. total counts every match.
SELECT s.deployment_id::text AS deployment_id, s.status, s.updated_at,
       COALESCE(h.entry #>> '{decision,reason}', '')::text AS reason,
       count(*) OVER ()::bigint AS total
FROM deployments d
JOIN route_health_notification_state s ON s.deployment_id = d.id AND s.app_id = d.app_id
LEFT JOIN LATERAL (
  SELECT entry FROM route_health_history
  WHERE deployment_id = s.deployment_id AND entry #>> '{decision,status}' IN ('blocked', 'aborted')
  ORDER BY checked_at DESC, id DESC
  LIMIT 1
) h ON true
WHERE d.app_id = sqlc.arg(app_id)::text::uuid
  AND ((s.status IN ('blocked_unknown', 'blocked_regressed') AND d.status = 'live' AND d.deleted_at IS NULL
        AND d.canary_total_steps > 0 AND d.canary_step < d.canary_total_steps)
    OR (s.status = 'aborted' AND s.updated_at >= sqlc.arg(since)))
ORDER BY s.updated_at DESC, s.deployment_id
LIMIT sqlc.arg(row_limit)::int;

-- name: RouteTelemetryLost :one
-- ADR-20261028110044 amendments 1 and 2: whether a gateway may have lost
-- request telemetry that route evidence over [window_from, window_until)
-- reads. An active node whose last coverage report is at most
-- RouteTelemetrySilenceGrace older than window_from counts when its telemetry
-- is off or sampled, when it has not been continuously healthy since
-- window_from (a restart, a heartbeat gap, or rows it could not attribute to
-- an app), or when it fell silent before window_until. A gateway silent since
-- before the windows serves none of them, so it cannot hold every app's
-- evidence. Rows a gateway attributes to an app and drops (an account over its
-- telemetry rate) do not count: the app's remaining rows stay comparable.
SELECT EXISTS (
  SELECT 1 FROM request_telemetry_coverage c
  JOIN compute_nodes n ON n.name = c.node_name AND n.active
  WHERE c.source_at >= sqlc.arg(reported_since)::timestamptz
    AND (NOT c.enabled OR c.sampling_basis_points <> 10000
      OR c.healthy_since > sqlc.arg(window_from)::timestamptz
      OR c.source_at < sqlc.arg(window_until)::timestamptz)
)::boolean AS lost;

-- name: ObservedRouteLabels :many
-- ADR-20261028110044: which of the given route labels ("METHOD /path") the
-- app served at or after since, so saving a route guard or monitor can warn
-- about selectors no request matched.
SELECT DISTINCT route::text AS route
FROM request_telemetry
WHERE app_id = sqlc.arg(app_id)::text::uuid
  AND account_id = sqlc.arg(account_id)::text::uuid
  AND received_at >= sqlc.arg(since)
  AND route = ANY(sqlc.arg(labels)::text[]);

-- name: AbortRouteHealthHold :one
-- ADR-20261028110044 amendment 2: the hold deadline ended a held canary, so
-- its notification state records the abort. Returns the hold's first blocking
-- decision; no row when the canary was not held.
WITH held AS (
  SELECT deployment_id, blocked_decision_id FROM route_health_notification_state
  WHERE deployment_id = sqlc.arg(deployment_id)::text::uuid
    AND app_id = sqlc.arg(app_id)::text::uuid
    AND account_id = sqlc.arg(account_id)::text::uuid
    AND status IN ('blocked_unknown', 'blocked_regressed')
  FOR UPDATE
)
UPDATE route_health_notification_state s
SET status = 'aborted', blocked_decision_id = NULL, updated_at = sqlc.arg(aborted_at)
FROM held WHERE s.deployment_id = held.deployment_id
RETURNING coalesce(held.blocked_decision_id::text, '')::text AS blocked_decision_id;

-- name: RouteLabelPins :many
-- Keep app-level pins and include only the requested environment's budgets.
-- Inherited budgets already have the app monitor's pins.
SELECT ((r->>'method') || ' ' || (r->>'path'))::text AS label, bool_or(app_pin)::boolean AS app_pin
FROM (
  SELECT jsonb_array_elements(g.routes) AS r, true AS app_pin FROM route_health_gates g WHERE g.app_id = sqlc.arg(app_id)::text::uuid
  UNION ALL
  SELECT jsonb_array_elements(m.routes) AS r, true AS app_pin FROM route_monitors m WHERE m.app_id = sqlc.arg(app_id)::text::uuid
  UNION ALL
  SELECT jsonb_array_elements(b.routes) AS r, false AS app_pin
  FROM app_environment_route_budgets b JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id
  LEFT JOIN project_environments e ON e.id=b.environment_id AND e.project_id=b.project_id
    AND e.project_id=a.project_id AND e.account_id=a.account_id AND e.slug=b.scope
  WHERE b.app_id=sqlc.arg(app_id)::text::uuid AND b.scope=sqlc.arg(scope)::text AND b.enabled AND NOT b.inherit
    AND ((b.scope='default' AND b.project_id IS NULL AND b.environment_id IS NULL) OR e.id IS NOT NULL)
) selected
WHERE coalesce(r->>'method', '') <> '' AND coalesce(r->>'path', '') <> ''
GROUP BY label
ORDER BY label;

-- name: RouteRemovalBaselineDoc :one
-- ADR-20261028110044 amendment 6: the captured contract of the deployment an
-- app's route removal policy holds as its baseline. The gateway labels
-- requests with its templates when the app's current document no longer
-- declares them, so a removed route's traffic keeps its own label.
SELECT d.doc FROM app_route_removal_policies p
JOIN deployment_openapi_docs d ON d.deployment_id = p.baseline_deployment_id AND d.app_id = p.app_id AND d.account_id = p.account_id
WHERE p.app_id = sqlc.arg(app_id)::text::uuid AND p.account_id = sqlc.arg(account_id)::text::uuid AND NOT d.truncated;

-- name: ReadDeploymentPromotedAt :one
-- ADR-20261028110044 amendment 4: when a traffic change last took the
-- deployment to 100%, which anchors the monitor's rollback window.
SELECT promoted_at FROM deployments WHERE id = sqlc.arg(deployment_id)::text::uuid;

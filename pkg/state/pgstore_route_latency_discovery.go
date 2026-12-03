package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type DebugRouteLatencyDiscoveryReader interface {
	ReadDebugRouteLatencyDiscovery(ctx context.Context, accountID, appID, scope string, until, retentionStart time.Time, route *api.DebugRouteSelector) (api.DebugRouteDiscovery, error)
}

type DebugRouteStartupLatencyDiscoveryReader interface {
	ReadDebugRouteStartupLatencyDiscovery(ctx context.Context, accountID, appID, scope string, until, retentionStart time.Time, route *api.DebugRouteSelector, startupGroup string) (api.DebugRouteDiscovery, error)
}

// ReadDebugRouteLatencyDiscovery measures both windows and selects the slow
// request in one read-only snapshot of the selected scope.
func (s *PgStore) ReadDebugRouteLatencyDiscovery(ctx context.Context, accountID, appID, scope string, until, retentionStart time.Time, route *api.DebugRouteSelector) (api.DebugRouteDiscovery, error) {
	return s.readDebugRouteLatencyDiscovery(ctx, accountID, appID, scope, until, retentionStart, route, "")
}

// ReadDebugRouteStartupLatencyDiscovery compares latency and samples requests in one startup group.
func (s *PgStore) ReadDebugRouteStartupLatencyDiscovery(ctx context.Context, accountID, appID, scope string, until, retentionStart time.Time, route *api.DebugRouteSelector, startupGroup string) (api.DebugRouteDiscovery, error) {
	if !api.ValidDebugRouteStartupGroup(startupGroup) {
		return api.DebugRouteDiscovery{}, fmt.Errorf("invalid route latency startup group")
	}
	return s.readDebugRouteLatencyDiscovery(ctx, accountID, appID, scope, until, retentionStart, route, startupGroup)
}

func (s *PgStore) readDebugRouteLatencyDiscovery(ctx context.Context, accountID, appID, scope string, until, retentionStart time.Time, route *api.DebugRouteSelector, startupGroup string) (api.DebugRouteDiscovery, error) {
	currentStart := until.Add(-api.AppHealthMetricsWindow)
	out := api.DebugRouteDiscovery{AppID: appID, Scope: scope, WindowStart: currentStart, WindowEnd: until,
		ServingDeploymentIDs: []string{}, Coverage: "unavailable", Findings: []api.DebugRouteFinding{}, StartupGroup: startupGroup}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	window, err := readDebugRouteWindow(ctx, tx, accountID, appID, scope, currentStart, until)
	if err != nil {
		return out, err
	}
	out.ProjectID, out.EnvironmentID = window.projectID, window.environmentID
	out.ServingDeploymentIDs, out.Reason = window.serving, window.reason
	if out.Reason != "" {
		return out, nil
	}
	boundary := readDebugRouteRolloutBoundary(ctx, tx, appID, scope, until, window.serving)
	baselineEnd, basis := currentStart, "preceding_window"
	switch boundary.Reason {
	case "":
		var afterStart time.Time
		baselineEnd, afterStart = api.DebugRouteRolloutWindowBounds(*boundary.StartedAt, *boundary.CompletedAt)
		if currentStart.Before(afterStart) {
			out.Reason = "post_rollout_window_pending"
			return out, nil
		}
		basis = "before_rollout"
	case "rollout_unavailable", "rollout_outside_lookback", "traffic_changed_since_rollout":
		// Adjacent windows may be compared when both came from the serving release.
	default:
		out.Reason = boundary.Reason
		return out, nil
	}
	if !window.servingPeriodConfirmed(currentStart) {
		out.Reason = "serving_period_unconfirmed"
		return out, nil
	}
	baselineStart := baselineEnd.Add(-api.AppHealthMetricsWindow)
	if baselineStart.Before(retentionStart) {
		out.Reason = "baseline_expired"
		return out, nil
	}
	gaps, err := pgRequestAnalyticsCoverageGaps(ctx, tx, appID, baselineStart, baselineEnd, false)
	if err != nil {
		return out, err
	}
	if len(gaps) > 0 {
		out.Reason = "telemetry_incomplete"
		return out, nil
	}

	var baselineID, currentID string
	var baselineReleases, currentReleases, comparable int
	var scopeUnconfirmed bool
	var selected []byte
	var method, label string
	if route != nil {
		method, label = route.Method, route.Method+" "+route.Path
	}
	err = tx.QueryRow(ctx, debugRouteLatencyDiscoverySQL, accountID, appID, scope, currentStart, until,
		api.RouteHealthMaxPathBytes, baselineStart, baselineEnd, api.RouteHealthMinLatencyRequests, method, label, startupGroup).Scan(&currentID, &baselineID, &currentReleases,
		&baselineReleases, &scopeUnconfirmed, &out.AttributionIncomplete, &comparable, &selected)
	if err != nil {
		return out, fmt.Errorf("read scoped route latency: %w", err)
	}
	switch {
	case scopeUnconfirmed:
		out.Reason = "serving_release_mismatch"
	case currentReleases > 1 || baselineReleases > 1:
		out.Reason = "split_traffic"
	case currentReleases == 0 || baselineReleases == 0:
		out.Reason = "latency_samples_insufficient"
	case currentID != window.serving[0] || (baselineID == currentID) != (basis == "preceding_window"):
		out.Reason = "serving_release_mismatch"
	}
	if out.Reason != "" {
		return out, nil
	}
	out.Coverage = "observed_only"
	if len(selected) == 0 {
		switch {
		case out.AttributionIncomplete:
			out.Reason = "route_attribution_incomplete"
		case comparable == 0:
			out.Reason = "latency_samples_insufficient"
		default:
			out.Reason = "no_latency_regression"
		}
		return out, nil
	}
	var finding api.DebugRouteLatencyFinding
	if err := json.Unmarshal(selected, &finding); err != nil {
		return out, fmt.Errorf("decode scoped route latency: %w", err)
	}
	finding.BaselineBasis = basis
	finding.Baseline.WindowStart, finding.Baseline.WindowEnd, finding.Baseline.DeploymentID = baselineStart, baselineEnd, baselineID
	finding.Current.WindowStart, finding.Current.WindowEnd, finding.Current.DeploymentID = currentStart, until, currentID
	out.Latency = &finding
	return out, nil
}

// Exact routes share the debugger's retained weights and exclude pinned
// traffic, platform refusals, and streams. Nearest-rank p95 uses the same
// integer rank as the retained route latency diagnostics. Cold boots remain
// in the population so startup regressions can be observed.
const debugRouteLatencyPopulationSQL = `
, observed AS MATERIALIZED (
 SELECT w.current_side, d.id AS release_id, t.id, t.method, t.route, t.count, t.status, t.latency_ms, t.received_at, t.cold_boot, t.wake_id,
   t.method IN ('GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS')
   AND left(t.route, length(t.method)+2) = t.method || ' /'
   AND octet_length(substring(t.route FROM length(t.method)+2)) <= $6::int
   AND t.route !~ '[[:cntrl:]?#*]' AND substring(t.route FROM length(t.method)+2) !~ '[[:space:]]'
   AND strpos(t.route, chr(92)) = 0 AS usable
 FROM windows w
 JOIN request_telemetry t ON t.received_at >= w.from_at AND t.received_at < w.until_at
 LEFT JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
 WHERE t.account_id=$1::text::uuid AND t.app_id=$2::text::uuid AND (d.scope=$3 OR d.id IS NULL)
   AND NOT t.platform_refusal AND NOT t.deployment_pinned AND NOT t.long_lived
   AND t.count > 0 AND t.latency_ms >= 0
), population AS (
 SELECT COALESCE(MIN(release_id::text) FILTER (WHERE current_side),'') AS current_id,
        COALESCE(MIN(release_id::text) FILTER (WHERE NOT current_side),'') AS baseline_id,
        COUNT(DISTINCT release_id) FILTER (WHERE current_side) AS current_releases,
        COUNT(DISTINCT release_id) FILTER (WHERE NOT current_side) AS baseline_releases,
        COALESCE(BOOL_OR(release_id IS NULL),false) AS scope_unconfirmed
 FROM observed
), incomplete_methods AS (
 SELECT DISTINCT method FROM observed WHERE NOT usable
)`

const debugRouteLatencyPercentilesSQL = `
, ranked AS (
 SELECT *, SUM(weight) OVER (PARTITION BY current_side, method, route ORDER BY latency_ms ROWS UNBOUNDED PRECEDING) AS cumulative,
           (SUM(weight) OVER (PARTITION BY current_side, method, route))::bigint AS total
 FROM weighted
), aggregate AS (
 SELECT current_side, method, route, MAX(total)::bigint AS requests,
        MIN(latency_ms) FILTER (WHERE cumulative >= total-total/20) AS p95
 FROM ranked
 GROUP BY current_side, method, route
)`

const debugRouteLatencySampleSQL = `
, sample AS (
 SELECT o.method, o.route, o.release_id, o.cold_boot, o.received_at, r.p95,
        jsonb_build_object('request_id', o.id, 'deployment_id', o.release_id, 'status', o.status,
          'received_at', o.received_at, 'latency_ms', o.latency_ms) AS detail
 FROM sample_route r JOIN observed o USING (method, route)
 WHERE o.current_side AND o.count=1 AND o.latency_ms>=r.p95 AND o.status BETWEEN 100 AND 599
   AND (r.cold_boot IS NULL OR o.cold_boot=r.cold_boot)
 ORDER BY (r.cold_boot IS TRUE AND COALESCE(o.wake_id <> '',false)) DESC,
          (o.status BETWEEN 200 AND 299) DESC, o.latency_ms DESC, o.received_at DESC, o.id DESC LIMIT 1
)`

const debugRouteLatencyStartupSQL = `
, startup_weighted AS (
 SELECT o.current_side, o.cold_boot, o.latency_ms, SUM(o.count::bigint)::bigint AS weight
 FROM startup_route JOIN observed o USING (method, route)
 GROUP BY o.current_side, o.cold_boot, o.latency_ms
), startup_ranked AS (
 SELECT *, SUM(weight) OVER (PARTITION BY current_side, cold_boot ORDER BY latency_ms ROWS UNBOUNDED PRECEDING) AS cumulative,
           (SUM(weight) OVER (PARTITION BY current_side, cold_boot))::bigint AS total
 FROM startup_weighted
), startup_percentiles AS (
 SELECT current_side, cold_boot, MAX(total) AS request_count,
        MIN(latency_ms) FILTER (WHERE total >= $9::bigint AND cumulative >= total-total/20) AS p95
 FROM startup_ranked
 GROUP BY current_side, cold_boot
), startup_windows AS (
 SELECT *, jsonb_build_object('request_count',request_count,'p95_ms',p95) AS detail
 FROM startup_percentiles
)`

const debugRouteLatencyDiscoverySQL = `
WITH windows AS (
 SELECT * FROM (VALUES (true, $4::timestamptz, $5::timestamptz),
                       (false, $7::timestamptz, $8::timestamptz)) AS w(current_side, from_at, until_at)
)` + debugRouteLatencyPopulationSQL + `
, weighted AS (
 SELECT current_side, method, route, latency_ms, SUM(count::bigint)::bigint AS weight
 FROM observed o
 WHERE ($10::text = '' OR (o.method = $10 AND o.route = $11))
   AND ($10::text <> '' OR $12::text = '' OR o.cold_boot = ($12 = 'cold-start'))
   AND NOT EXISTS (SELECT 1 FROM incomplete_methods i WHERE i.method = o.method)
 GROUP BY current_side, method, route, latency_ms
)` + debugRouteLatencyPercentilesSQL + `
, comparable AS (
 SELECT c.method, c.route, b.p95 AS baseline_p95, c.p95 AS current_p95
 FROM aggregate c JOIN aggregate b USING (method, route)
 WHERE c.current_side AND NOT b.current_side AND ($10::text <> '' OR $12::text <> '' OR b.p95 > 0)
   AND c.requests >= $9::bigint AND b.requests >= $9::bigint
), winner AS (
 SELECT * FROM comparable WHERE $10::text <> '' OR current_p95::bigint*5 > baseline_p95::bigint*6
 ORDER BY (current_p95-baseline_p95) DESC, method COLLATE "C", route COLLATE "C" LIMIT 1
), startup_route AS (
 SELECT method, route FROM winner
)` + debugRouteLatencyStartupSQL + `
, winner_route_windows AS (
 SELECT a.current_side, a.requests, a.p95
 FROM winner JOIN aggregate a USING (method, route)
 WHERE $10::text <> '' OR $12::text = ''
 UNION ALL
 SELECT current_side, requests, p95
 FROM (
   WITH weighted AS (
    SELECT s.current_side, w.method, w.route, s.latency_ms, SUM(s.weight)::bigint AS weight
    FROM startup_weighted s CROSS JOIN winner w
    WHERE $10::text = '' AND $12::text <> ''
    GROUP BY s.current_side, w.method, w.route, s.latency_ms
   )` + debugRouteLatencyPercentilesSQL + `
   SELECT current_side, requests, p95 FROM aggregate
 ) route_wide
), sample_route AS (
 SELECT winner.method, winner.route, w.p95, NULL::boolean AS cold_boot
 FROM winner CROSS JOIN winner_route_windows w WHERE w.current_side AND $12::text = ''
 UNION ALL
 SELECT winner.method, winner.route, p.p95, p.cold_boot
 FROM winner CROSS JOIN startup_percentiles p
 WHERE p.current_side AND $12::text <> '' AND p.cold_boot = ($12 = 'cold-start')
)` + debugRouteLatencySampleSQL + `
, faster_sample AS (
 SELECT jsonb_build_object('request_id', o.id, 'deployment_id', o.release_id, 'status', o.status,
          'received_at', o.received_at, 'latency_ms', o.latency_ms) AS detail
 FROM sample s JOIN observed o USING (method, route, release_id, cold_boot)
 WHERE o.current_side AND o.count=1 AND o.status BETWEEN 200 AND 299
   AND (o.latency_ms > 0 OR $12::text <> '') AND o.latency_ms < s.p95
 ORDER BY ABS(EXTRACT(EPOCH FROM o.received_at - s.received_at)), o.received_at DESC, o.id DESC LIMIT 1
), baseline_sample AS (
 SELECT jsonb_build_object('request_id', o.id, 'deployment_id', o.release_id, 'status', o.status,
          'received_at', o.received_at, 'latency_ms', o.latency_ms) AS detail
 FROM sample s JOIN observed o USING (method, route, cold_boot)
 JOIN startup_percentiles p USING (current_side, cold_boot)
 WHERE $12::text <> '' AND NOT o.current_side AND o.count=1 AND o.status BETWEEN 100 AND 599
   AND s.p95::bigint*5 > p.p95::bigint*6
 ORDER BY ABS(o.latency_ms::bigint - p.p95),
          (o.cold_boot AND COALESCE(o.wake_id <> '',false)) DESC,
          (o.status BETWEEN 200 AND 299) DESC, o.received_at DESC, o.id DESC LIMIT 1
), cold_start_sample AS (
 SELECT jsonb_build_object('request_id', o.id, 'deployment_id', o.release_id, 'status', o.status,
          'received_at', o.received_at, 'latency_ms', o.latency_ms) AS detail
 FROM winner JOIN observed o USING (method, route)
 WHERE o.current_side AND o.count=1 AND o.cold_boot AND o.wake_id IS NOT NULL AND o.wake_id <> ''
   AND o.latency_ms > 0 AND o.status BETWEEN 100 AND 599
 ORDER BY (o.status BETWEEN 200 AND 299) DESC, o.latency_ms DESC, o.received_at DESC, o.id DESC LIMIT 1
), startup_breakdown AS (
 SELECT jsonb_object_agg(CASE WHEN c.cold_boot THEN 'cold_start' ELSE 'warm' END,
          jsonb_build_object('baseline', COALESCE(b.detail, jsonb_build_object('request_count',0)),
                             'current', COALESCE(a.detail, jsonb_build_object('request_count',0)))) AS detail
 FROM (VALUES (false), (true)) c(cold_boot)
 LEFT JOIN startup_windows b ON b.cold_boot = c.cold_boot AND NOT b.current_side
 LEFT JOIN startup_windows a ON a.cold_boot = c.cold_boot AND a.current_side
)
SELECT population.*, EXISTS(SELECT 1 FROM incomplete_methods WHERE $10::text = '' OR method = $10),
       (SELECT COUNT(*) FROM comparable),
       (SELECT jsonb_build_object('route',jsonb_build_object('method',method,'path',substring(route FROM length(method)+2)),
          'baseline',(SELECT jsonb_build_object('request_count',requests,'p95_ms',p95) FROM winner_route_windows WHERE NOT current_side),
          'current',(SELECT jsonb_build_object('request_count',requests,'p95_ms',p95) FROM winner_route_windows WHERE current_side),
          'sample',(SELECT detail FROM sample),'faster_sample',(SELECT detail FROM faster_sample),
          'baseline_sample',(SELECT detail FROM baseline_sample),
          'startup_breakdown',(SELECT detail FROM startup_breakdown),
          'cold_start_sample',(SELECT detail FROM cold_start_sample)) FROM winner)
FROM population`

func readDebugRouteLatencyRecovery(ctx context.Context, tx pgx.Tx, accountID, startupGroup string, out *api.DebugRouteRecoveryEvidence) error {
	if len(out.ServingDeploymentIDs) != 1 {
		out.Reason = "split_traffic"
		return nil
	}
	var release string
	var releases, p95 int
	var scopeUnconfirmed, unattributed bool
	var requests, errors int64
	var sample *api.DebugRouteLatencySample
	var startup *api.DebugRouteLatencyStartupWindow
	var startupSamples *api.DebugRouteLatencyStartupSamples
	var comparisonSample *api.DebugRouteLatencySample
	err := tx.QueryRow(ctx, debugRouteLatencyRecoverySQL, accountID, out.AppID, out.Scope, out.WindowStart, out.WindowEnd,
		api.RouteHealthMaxPathBytes, out.Route.Method, out.Route.Method+" "+out.Route.Path, api.RouteHealthMinLatencyRequests, startupGroup).
		Scan(&release, &releases, &scopeUnconfirmed, &unattributed, &requests, &p95, &errors, &sample, &startup, &startupSamples, &comparisonSample)
	if err != nil {
		return fmt.Errorf("read post-change route latency: %w", err)
	}
	switch {
	case scopeUnconfirmed || releases == 1 && release != out.ServingDeploymentIDs[0]:
		out.Reason = "serving_release_mismatch"
	case releases > 1:
		out.Reason = "split_traffic"
	case unattributed:
		out.Reason = "route_attribution_incomplete"
	default:
		out.Coverage, out.RequestCount, out.ServerErrors = "observed_only", requests, errors
		out.Latency = &api.DebugRouteLatencyWindow{WindowStart: out.WindowStart, WindowEnd: out.WindowEnd,
			DeploymentID: out.ServingDeploymentIDs[0], RequestCount: requests, P95MS: p95}
		out.LatencySample = sample
		out.StartupBreakdown = startup
		out.StartupSamples = startupSamples
		out.StartupGroup, out.StartupComparisonSample = startupGroup, comparisonSample
	}
	return nil
}

const debugRouteLatencyRecoverySQL = `
WITH windows AS (
 SELECT true AS current_side, $4::timestamptz AS from_at, $5::timestamptz AS until_at
)` + debugRouteLatencyPopulationSQL + `
, weighted AS (
 SELECT current_side, method, route, latency_ms, SUM(count::bigint)::bigint AS weight
 FROM observed WHERE method=$7 AND route=$8
 GROUP BY current_side, method, route, latency_ms
)` + debugRouteLatencyPercentilesSQL + `
, sample_route AS (
 SELECT method, route, p95, NULL::boolean AS cold_boot FROM aggregate WHERE requests >= $9::bigint
)` + debugRouteLatencySampleSQL + `
, startup_route AS (
 SELECT $7::text AS method, $8::text AS route
)` + debugRouteLatencyStartupSQL + `
, startup_breakdown AS (
 SELECT jsonb_object_agg(CASE WHEN c.cold_boot THEN 'cold_start' ELSE 'warm' END,
          COALESCE(w.detail, jsonb_build_object('request_count',0))) AS detail
 FROM (VALUES (false), (true)) c(cold_boot)
 LEFT JOIN startup_windows w USING (cold_boot)
), startup_sample_candidates AS (
 SELECT DISTINCT ON (o.cold_boot) o.cold_boot,
        jsonb_build_object('request_id',o.id,'deployment_id',o.release_id,'status',o.status,
                           'received_at',o.received_at,'latency_ms',o.latency_ms) AS detail
 FROM startup_route JOIN observed o USING (method, route)
 JOIN startup_percentiles p USING (current_side, cold_boot)
 WHERE o.current_side AND o.count=1 AND o.latency_ms>=p.p95 AND o.status BETWEEN 100 AND 599
 ORDER BY o.cold_boot, (o.cold_boot AND COALESCE(o.wake_id <> '',false)) DESC,
          (o.status BETWEEN 200 AND 299) DESC, o.latency_ms DESC, o.received_at DESC, o.id DESC
), startup_samples AS (
 SELECT COALESCE(jsonb_object_agg(CASE WHEN cold_boot THEN 'cold_start' ELSE 'warm' END, detail),'{}'::jsonb) AS detail
 FROM startup_sample_candidates
), startup_comparison_sample AS (
 SELECT jsonb_build_object('request_id',o.id,'deployment_id',o.release_id,'status',o.status,
                           'received_at',o.received_at,'latency_ms',o.latency_ms) AS detail
 FROM startup_route JOIN observed o USING (method, route)
 JOIN startup_percentiles p USING (current_side, cold_boot)
 WHERE $10::text <> '' AND o.cold_boot = ($10 = 'cold-start') AND p.p95 IS NOT NULL
   AND o.current_side AND o.count=1 AND o.status BETWEEN 100 AND 599
 ORDER BY ABS(o.latency_ms::bigint - p.p95),
          (o.cold_boot AND COALESCE(o.wake_id <> '',false)) DESC,
          (o.status BETWEEN 200 AND 299) DESC, o.received_at DESC, o.id DESC LIMIT 1
)
SELECT current_id, current_releases, scope_unconfirmed, EXISTS(SELECT 1 FROM incomplete_methods WHERE method=$7),
       COALESCE((SELECT requests FROM aggregate),0), COALESCE((SELECT p95 FROM aggregate),0),
       COALESCE((SELECT SUM(count::bigint)::bigint FROM observed WHERE method=$7 AND route=$8 AND status BETWEEN 500 AND 599),0),
       (SELECT detail FROM sample), (SELECT detail FROM startup_breakdown), (SELECT detail FROM startup_samples),
       (SELECT detail FROM startup_comparison_sample)
FROM population`

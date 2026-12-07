package state

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type DebugRouteDiscoveryReader interface {
	ReadDebugRouteDiscovery(ctx context.Context, accountID, appID, scope string, until time.Time) (api.DebugRouteDiscovery, error)
}

func (s *PgStore) ReadDebugRouteDiscovery(ctx context.Context, accountID, appID, scope string, until time.Time) (api.DebugRouteDiscovery, error) {
	out := api.DebugRouteDiscovery{AppID: appID, Scope: scope, WindowEnd: until, WindowStart: until.Add(-api.AppHealthMetricsWindow),
		ServingDeploymentIDs: []string{}, Coverage: "unavailable", Findings: []api.DebugRouteFinding{}}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	window, err := readDebugRouteWindow(ctx, tx, accountID, appID, scope, out.WindowStart, out.WindowEnd)
	if err != nil {
		return out, err
	}
	out.ProjectID, out.EnvironmentID = window.projectID, window.environmentID
	out.ServingDeploymentIDs, out.Reason = window.serving, window.reason
	if out.Reason != "" {
		return out, nil
	}
	if !window.servingPeriodConfirmed(out.WindowStart) {
		out.Reason = "serving_period_unconfirmed"
		return out, nil
	}

	var observed int64
	var raw []byte
	err = tx.QueryRow(ctx, debugRouteDiscoverySQL, accountID, appID, window.serving, out.WindowStart, out.WindowEnd,
		api.AppHealthMinRequests, api.AppHealthMinServerErrors, strconv.FormatFloat(api.AppHealthWarningErrorRatePct, 'f', -1, 64), api.RouteHealthMaxPathBytes,
		api.DebugRouteDiscoveryLimit+1).Scan(&observed, &out.AttributionIncomplete, &raw)
	if err != nil {
		return out, fmt.Errorf("read route discovery telemetry: %w", err)
	}
	var findings []api.DebugRouteFinding
	if err := json.Unmarshal(raw, &findings); err != nil {
		return out, fmt.Errorf("decode route discovery telemetry: %w", err)
	}
	out.Coverage = "observed_only"
	out.Truncated = len(findings) > api.DebugRouteDiscoveryLimit
	for _, finding := range findings[:min(len(findings), api.DebugRouteDiscoveryLimit)] {
		if !finding.Route.Valid() {
			out.AttributionIncomplete = true
			continue
		}
		out.Findings = append(out.Findings, finding)
	}
	if observed == 0 {
		out.Reason = "no_observed_routes"
		if out.AttributionIncomplete {
			out.Reason = "route_attribution_incomplete"
		}
	}
	return out, nil
}

// Use the same weighted, unpinned serving population as an exact route read.
// Unknown labels can hide traffic for any route using that method. Grade and
// rank all groups before limiting so high-volume healthy routes cannot crowd
// out failing ones.
const debugRouteDiscoverySQL = `
WITH observed AS (
 SELECT method, route, SUM(count::bigint)::bigint AS requests,
   COALESCE(SUM(count::bigint) FILTER (WHERE status BETWEEN 500 AND 599), 0)::bigint AS errors
 FROM request_telemetry
 WHERE account_id = $1::text::uuid AND app_id = $2::text::uuid
   AND deployment_id = ANY($3::text[]::uuid[])
   AND received_at >= $4 AND received_at < $5
   AND NOT platform_refusal AND NOT deployment_pinned
 GROUP BY method, route
), labels AS (
 SELECT *, substring(route FROM length(method)+2) AS path
 FROM observed
), checked AS (
 SELECT *, method IN ('GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS')
   AND left(route, length(method)+2) = method || ' /'
   AND octet_length(path) <= $9::integer AND path !~ '[[:space:][:cntrl:]?#*]' AND strpos(path, chr(92)) = 0 AS usable
 FROM labels
), attributed AS (
 SELECT *, BOOL_OR(NOT usable) OVER (PARTITION BY method) AS method_incomplete
 FROM checked
), classified AS (
 SELECT method, path, requests, errors,
  CASE
   WHEN method_incomplete THEN 'route_attribution_incomplete'
   WHEN errors >= $7::bigint AND (errors = requests OR (requests >= $6::bigint AND errors::numeric * 100 >= requests * $8::text::numeric))
    THEN 'http_5xx_threshold_met'
   WHEN requests < $6::bigint THEN 'insufficient_traffic'
   WHEN errors::numeric * 100 >= requests * $8::text::numeric THEN 'insufficient_error_samples'
   ELSE ''
  END AS reason
 FROM attributed WHERE usable
), ranked AS (
 SELECT *, row_number() OVER (
  ORDER BY (reason = 'http_5xx_threshold_met') DESC, errors DESC, method COLLATE "C", path COLLATE "C") AS position
 FROM classified WHERE reason <> ''
 ORDER BY position LIMIT $10::integer
)
SELECT (SELECT COUNT(*) FILTER (WHERE usable) FROM checked),
       (SELECT COALESCE(BOOL_OR(NOT usable), false) FROM checked),
       COALESCE((SELECT jsonb_agg(jsonb_build_object(
         'route', jsonb_build_object('method', method, 'path', path), 'request_count', requests,
         'server_errors', errors, 'reason', reason) ORDER BY position) FROM ranked), '[]'::jsonb)`

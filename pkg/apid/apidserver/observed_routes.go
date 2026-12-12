package apidserver

// Fleet-wide observed-route collection for the customer routes and automatic
// OpenAPI surfaces. Production Prometheus already discovers every active
// compute gateway from the compute-node registry and attaches the stable
// node_id label. Reading that local, authenticated aggregate avoids opening
// gatewayd-internal's loopback-only control listener across the network while
// still retaining enough scrape health to distinguish complete, partial, and
// unavailable observations.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

const observedRoutesOther = "__route_other__"

type observedRoutesSnapshot struct {
	Routes             []string
	RetainedOnlyRoutes []string
	Source             string
	Coverage           string
	WindowStart        *time.Time
	WindowEnd          *time.Time
	CollectorsExpected int
	CollectorsHealthy  int
	CapHit             bool
	InventoryAvailable bool
	InventoryCapHit    bool
}

func unavailableObservedRoutes(expected int) observedRoutesSnapshot {
	return observedRoutesSnapshot{
		Routes:             []string{},
		Source:             api.AppRoutesSourceUnavailable,
		CollectorsExpected: expected,
	}
}

func (o observedRoutesSnapshot) available() bool {
	return o.Source == api.AppRoutesSourceLive || o.Source == api.AppRoutesSourcePartial || o.InventoryAvailable
}

func (o observedRoutesSnapshot) capHit() bool {
	return o.CapHit || o.InventoryCapHit
}

func (o observedRoutesSnapshot) rows() []openapidiff.RouteRow {
	rows := make([]openapidiff.RouteRow, 0, len(o.Routes))
	for _, route := range o.Routes {
		rows = append(rows, openapidiff.RouteRow{Route: route})
	}
	return rows
}

// cacheSHA includes collector coverage as well as the route union. A node
// becoming unavailable may leave the same route labels behind in Prometheus
// for a short staleness window; including coverage prevents a cached "live"
// automatic document from masking that transition (and vice versa).
func (o observedRoutesSnapshot) cacheSHA() [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(o.Source))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(o.CollectorsExpected)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(o.CollectorsHealthy)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.FormatBool(o.InventoryAvailable)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.FormatBool(o.InventoryCapHit)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.FormatBool(o.CapHit)))
	for _, route := range o.Routes {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(route))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// collectObservedRoutes uses the fleet aggregate whenever Prometheus is
// configured and the single gateway control URL only as a development
// fallback. It then adds the durable catalog, if available; a failed catalog
// read does not mask the live telemetry result.
func (s *server) collectObservedRoutes(ctx context.Context, accountID, appID, slug string) observedRoutesSnapshot {
	var snapshot observedRoutesSnapshot
	if s.promqlClient != nil {
		end := time.Now().UTC()
		start := end.Add(-api.RouteMetricsObservedWindow)
		snapshot = s.collectFleetObservedRoutes(ctx, appID, end)
		snapshot.Coverage = "fleet_metrics"
		snapshot.WindowStart, snapshot.WindowEnd = &start, &end
	} else {
		snapshot = s.collectLegacyObservedRoutes(ctx, appID, slug)
		snapshot.Coverage = "gateway_snapshot"
	}
	return s.includeDiscoveredRoutes(ctx, accountID, appID, snapshot)
}

// includeDiscoveredRoutes joins the opt-in, durable route catalog with the
// current telemetry snapshot. Persistent discovery covers routes seen before
// the current metrics window; live telemetry still contributes newly active
// routes while its usage events are being delivered to the catalog.
func (s *server) includeDiscoveredRoutes(ctx context.Context, accountID, appID string, snapshot observedRoutesSnapshot) observedRoutesSnapshot {
	store, ok := s.store.(state.APIRouteInventoryStore)
	if !ok {
		return snapshot
	}

	readCtx, cancel := context.WithTimeout(ctx, routesDialTimeout)
	defer cancel()
	routes, capHit, err := store.ListDiscoveredAPIRoutes(readCtx, accountID, appID, state.DiscoveredRouteLimit)
	if err != nil {
		if s.log != nil {
			s.log.Warn("observed routes inventory read failed", "account_id", accountID, "app_id", appID, "err", err)
		}
		return snapshot
	}
	if len(routes) == 0 {
		return snapshot
	}

	set := make(map[string]struct{}, len(snapshot.Routes)+len(routes))
	for _, route := range snapshot.Routes {
		route = strings.TrimSpace(route)
		if route != "" {
			set[route] = struct{}{}
		}
	}
	for _, route := range routes {
		route := strings.TrimSpace(route.RouteTemplate)
		if route == "" || route == observedRoutesOther {
			continue
		}
		if _, exists := set[route]; !exists {
			snapshot.RetainedOnlyRoutes = append(snapshot.RetainedOnlyRoutes, route)
		}
		set[route] = struct{}{}
	}

	merged := make([]string, 0, len(set))
	for route := range set {
		merged = append(merged, route)
	}
	sort.Strings(merged)
	sort.Strings(snapshot.RetainedOnlyRoutes)
	snapshot.Routes = merged
	snapshot.InventoryAvailable = true
	snapshot.InventoryCapHit = capHit
	return snapshot
}

func (s *server) collectFleetObservedRoutes(ctx context.Context, appID string, at time.Time) observedRoutesSnapshot {
	nodes, err := s.store.ListComputeNodes(ctx, false)
	if err != nil {
		if s.log != nil {
			s.log.Warn("observed routes compute registry read failed", "err", err)
		}
		return unavailableObservedRoutes(0)
	}
	expected := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		// This matches the Prometheus HTTP-SD eligibility contract. An active
		// legacy/synthetic row without a gateway endpoint is not a route
		// collector and therefore must not lower fleet coverage.
		if node.Active && node.GatewayTargetURL != nil && strings.TrimSpace(node.ID) != "" {
			expected[node.ID] = struct{}{}
		}
	}
	if len(expected) == 0 {
		return unavailableObservedRoutes(0)
	}

	queryCtx, cancel := context.WithTimeout(ctx, routesDialTimeout)
	defer cancel()
	// Gateways drop an idle app's per-route series (ADR-20261024154324), so
	// look back over the observed window rather than at current series only.
	// Only answers that prove the route exists count (api.RouteDiscoverableStatus).
	routeQuery := fmt.Sprintf(`max by (node_id, route) (last_over_time(gateway_requests_by_route_total{app=%s,code=~%s}[%ds]))`,
		strconv.Quote(appID), strconv.Quote(api.RouteDiscoverableCodeRegex), int(api.RouteMetricsObservedWindow.Seconds()))
	healthQuery := `max by (node_id) (up{job="gatewayd-internal"})`

	var routeSamples, healthSamples []promql.VectorSample
	var routeErr, healthErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		routeSamples, routeErr = s.promqlClient.QueryVectorAt(queryCtx, routeQuery, at)
	}()
	go func() {
		defer wg.Done()
		healthSamples, healthErr = s.promqlClient.QueryVectorAt(queryCtx, healthQuery, at)
	}()
	wg.Wait()
	if routeErr != nil || healthErr != nil {
		if s.log != nil {
			s.log.Warn("fleet observed routes query failed", "routes_err", routeErr, "health_err", healthErr)
		}
		return unavailableObservedRoutes(len(expected))
	}

	healthyIDs := make(map[string]struct{}, len(healthSamples))
	for _, sample := range healthSamples {
		id := strings.TrimSpace(sample.Labels["node_id"])
		if sample.Value == 1 {
			if _, ok := expected[id]; ok {
				healthyIDs[id] = struct{}{}
			}
		}
	}
	if len(healthyIDs) == 0 {
		// Route counter series can remain queryable briefly after every
		// collector goes down. Do not advertise those stale rows as current.
		return unavailableObservedRoutes(len(expected))
	}

	routes, capHit := mergeObservedRouteSamples(routeSamples, healthyIDs)

	source := api.AppRoutesSourceLive
	if len(healthyIDs) < len(expected) {
		source = api.AppRoutesSourcePartial
	}
	return observedRoutesSnapshot{
		Routes:             routes,
		Source:             source,
		CollectorsExpected: len(expected),
		CollectorsHealthy:  len(healthyIDs),
		CapHit:             capHit,
	}
}

func (s *server) collectLegacyObservedRoutes(ctx context.Context, appID, slug string) observedRoutesSnapshot {
	controlURL := s.gatewayControlURL(ctx)
	if controlURL == "" {
		return unavailableObservedRoutes(0)
	}
	dialCtx, cancel := context.WithTimeout(ctx, routesDialTimeout)
	defer cancel()
	endpoint, err := url.JoinPath(controlURL, "v1", "internal", "apps", slug, "routes")
	if err != nil {
		return unavailableObservedRoutes(1)
	}
	req, err := http.NewRequestWithContext(dialCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return unavailableObservedRoutes(1)
	}
	resp, err := (&http.Client{Timeout: routesDialTimeout}).Do(req)
	if err != nil {
		if s.log != nil {
			s.log.Debug("apid to gatewayd observed-routes dial failed", "err", err, "url", endpoint)
		}
		return unavailableObservedRoutes(1)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return unavailableObservedRoutes(1)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return unavailableObservedRoutes(1)
	}
	var upstream routesUpstreamResponse
	if err := json.Unmarshal(body, &upstream); err != nil {
		return unavailableObservedRoutes(1)
	}
	if upstream.Routes == nil {
		upstream.Routes = []string{}
	}
	// Trust the app already authorized by apid, not an optional identity in
	// the unauthenticated loopback response.
	_ = appID
	return observedRoutesSnapshot{
		Routes:             upstream.Routes,
		Source:             api.AppRoutesSourceLive,
		CollectorsExpected: 1,
		CollectorsHealthy:  1,
		CapHit:             upstream.CapHit,
	}
}

// mergeObservedRouteSamples unions the healthy collectors' route series.
func mergeObservedRouteSamples(routeSamples []promql.VectorSample, healthyIDs map[string]struct{}) ([]string, bool) {
	routeSet := make(map[string]struct{}, len(routeSamples))
	// __route_other__ also counts requests that ended without a route label
	// (a timeout or an OOM), so its presence alone is not the 50-route cap:
	// an app with 9 routes was told it had hit the cap (prod 2026-11-19).
	sawOther := false
	for _, sample := range routeSamples {
		if _, ok := healthyIDs[strings.TrimSpace(sample.Labels["node_id"])]; !ok {
			// Ignore stale series from a drained/replaced node and any series
			// missing the registry identity attached by HTTP-SD.
			continue
		}
		route := strings.TrimSpace(sample.Labels["route"])
		switch route {
		case "":
			continue
		case observedRoutesOther:
			sawOther = true
			continue
		default:
			routeSet[route] = struct{}{}
		}
	}
	routes := make([]string, 0, len(routeSet)+1)
	for route := range routeSet {
		routes = append(routes, route)
	}
	sort.Strings(routes)
	capHit := len(routes) >= api.RouteMetricsPerAppCap
	if len(routes) > api.RouteMetricsPerAppCap {
		routes = routes[:api.RouteMetricsPerAppCap]
	}
	if capHit || sawOther {
		routes = append(routes, observedRoutesOther)
	}
	return routes, capHit
}

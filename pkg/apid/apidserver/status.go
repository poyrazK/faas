package apidserver

// Status page handlers (spec §12, M8 acceptance).
//
// Two routes, both unauthenticated by design:
//   GET /status         → static HTML (three progress bars)
//   GET /status/slo.json → JSON snapshot the HTML reads
//
// Why unauthenticated: the status page is a public surface
// (spec §12 row "public status page"); it's read by prospects
// before sign-up and by customers during an incident. There is no
// tenant data on it — only fleet-wide SLI/SLO numbers.
//
// Why apid serves it (not a separate daemon): apid is the only
// public listener on the box (spec §Component ownership). Putting
// status on its own daemon would create a second public port + a
// second TLS cert + an inter-daemon dependency. apid is also the
// only place that already has the public hostname plumbing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/publicstatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// StatusPage is the JSON shape the public status page reads. Defined
// in pkg/api so the faas CLI can import it without a back-reference
// into cmd/apid; this file uses the same alias so the existing call
// sites don't need to be rewritten. Renames here must propagate to
// deploy/statuspage/index.html.
type StatusPage = api.StatusPage

const (
	// A 5xx the customer's app returned is not platform unavailability; only
	// gateway_platform_errors_total (5xx produced before any guest response
	// byte) counts against the public figure (production-us hunt #9).
	statusAPIAvailabilityQuery = `(
		((1 - (sum(rate(gateway_platform_errors_total{app!="-"}[5m])) or vector(0)) / (sum(rate(gateway_requests_total{app!="-",code=~"2..|5.."}[5m])) - (sum(rate(gateway_service_requests_total{app!="-",code=~"2..|5.."}[5m])) or vector(0)))) * 100)
		and (sum(rate(gateway_requests_total{app!="-",code=~"2..|5.."}[5m])) - (sum(rate(gateway_service_requests_total{app!="-",code=~"2..|5.."}[5m])) or vector(0))) > 0
	) or vector(100)`
	statusWakeP95Query = `(
		(histogram_quantile(0.95, sum(rate(gateway_platform_wake_latency_seconds_bucket[30m])) by (le)) * 1000)
		and sum(increase(gateway_platform_wake_latency_seconds_count[30m])) >= 20
	)`
	// statusWakeOverTargetAppsQuery names the apps with a platform wake above
	// the status target in statusWakeP95Query's window (ADR-20261219122834).
	// The gateway creates an app's series on its first such wake, at 1, where
	// increase() cannot see it; the unless branch keeps series that appeared
	// in the window.
	statusWakeOverTargetAppsQuery = `sum by (app) (
		(increase(gateway_platform_wake_over_target_total[30m]) > 0)
		or (gateway_platform_wake_over_target_total unless gateway_platform_wake_over_target_total offset 30m)
	) > 0`
	statusBuildSuccessQuery = `(
		(sum(rate(builderd_ops_total{op="build",code=~"ok|cache_hit"}[5m])) / sum(rate(builderd_ops_total{op="build",code!="user_error"}[5m])) * 100)
		and sum(rate(builderd_ops_total{op="build",code!="user_error"}[5m])) > 0
	) or vector(100)`
	statusAlertQuery = `ALERTS{alertstate="firing",family!~"alert_preset_signals|alert_preset_correlation",public_status=~"degraded|partial_outage"}`
)

// statusHandler serves GET /status. Reads the static HTML from disk
// (path from FAAS_STATUSPAGE_PATH or /etc/faas/statuspage/index.html
// in production, deploy/statuspage/index.html in dev). On any read
// failure we return a tiny inline "status source unavailable" page
// — the page should never 5xx just because the HTML file is missing.
func (s *server) statusHandler(w http.ResponseWriter, r *http.Request) {
	path := s.statusPagePath
	if path == "" {
		path = "/etc/faas/statuspage/index.html"
	}
	body, err := os.ReadFile(path)
	if err != nil {
		// Fall back to a minimal embedded page so the route is always
		// usable in dev (where the file isn't installed). The full
		// page lives in deploy/statuspage/index.html.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte("<!doctype html><title>faas status</title>" +
			"<body><h1>faas status</h1>" +
			"<p>Status source unavailable. JSON: <a href='/status/slo.json'>/status/slo.json</a>.</body>"))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write(body)
}

// statusJSONHandler serves GET /status/slo.json. The cached statusPagePath
// is configured via WithStatusCache (see server.go).
func (s *server) statusJSONHandler(w http.ResponseWriter, r *http.Request) {
	if s.statusCache == nil {
		writeJSON(w, http.StatusOK, StatusPage{
			AsOf: time.Now().UTC(), Source: appmetrics.SourceDegradedPrefix + "status evaluator is not configured",
		})
		return
	}
	snap, err := s.statusCache.Get(r.Context())
	if err != nil {
		// Even on error, return 200 with the last cached snapshot so a
		// transient Prometheus hiccup doesn't make the status page 5xx.
		// We do still surface the error in `Source` so an operator can
		// tell the snapshot is degraded.
		fallback := StatusPage{
			AsOf:   time.Now().UTC(),
			Source: appmetrics.SourceDegradedPrefix + appmetrics.TelemetryDegradedReason(err),
		}
		writeJSON(w, http.StatusOK, fallback)
		return
	}
	if s.store != nil {
		degraded, listErr := s.statusEventsDegraded(r.Context())
		if listErr != nil {
			snap.Source = appmetrics.SourceDegradedPrefix + "status event source unavailable"
		} else if degraded {
			snap.Degraded = true
			snap.Source = appmetrics.SourceDegradedPrefix + "operator status event"
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// Monitors poll this feed hardest during an incident, when the CP
	// database is usually the thing in trouble: let the CDN absorb bursts
	// (bug hunt 2026-10-28 O25). Same policy as /v1/status.
	w.Header().Set("Cache-Control", "public, max-age=15, stale-while-revalidate=45")
	_ = json.NewEncoder(w).Encode(snap)
}

// statusOverlayTTL is how long slo.json reuses its operator-event read.
const statusOverlayTTL = 15 * time.Second

// statusOverlayCache holds slo.json's last operator-event read. The feed
// is unauthenticated and read CP Postgres (up to 200 rows) on every
// request (O25).
type statusOverlayCache struct {
	mu       sync.Mutex
	at       time.Time
	degraded bool
	err      error
}

// statusEventsDegraded reports whether active operator status events
// degrade the platform, read at most once per statusOverlayTTL. Concurrent
// callers wait for one read.
func (s *server) statusEventsDegraded(ctx context.Context) (bool, error) {
	c := &s.statusOverlay
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < statusOverlayTTL {
		return c.degraded, c.err
	}
	events, err := s.store.ListPublicStatusEvents(ctx, state.StatusEventListOptions{ActiveOnly: true, Limit: 200})
	degraded := false
	if err == nil {
		states := publicstatus.ApplyOverlays(publicstatus.Evaluate(nil, nil), statusEventOverlays(events))
		degraded = publicstatus.Overall(states, true) != publicstatus.StateOperational
	}
	// A caller that went away says nothing about the event source.
	if err == nil || ctx.Err() == nil {
		c.at, c.degraded, c.err = time.Now(), degraded, err
	}
	return degraded, err
}

// statusCache is a 30s in-process cache around the Prometheus query.
// The dashboard's auto-refresh (every 30s) would otherwise hit
// Prometheus on every page load — fine at M8's tenant count, but the
// cache bounds the work and makes the JSON endpoint safe to scrape
// from external monitoring (e.g. statuspage.io).
type statusCache struct {
	client *promql.Client
	log    *slog.Logger
	store  state.Store
	// excludedAccounts returns the operator's status_excluded_account_ids
	// (nil: count every account).
	excludedAccounts func() []string

	mu        sync.Mutex
	lastEval  time.Time
	cached    statusEvaluation
	hasCached bool

	publicMu       sync.Mutex
	publicCached   api.PublicStatusOverview
	publicCachedAt time.Time
	hasPublic      bool
}

type statusEvaluation struct {
	legacy             StatusPage
	states             map[publicstatus.Component]publicstatus.State
	indicatorAvailable map[string]bool
	dataStatus         string
	updatedAt          time.Time
	telemetryAvailable bool
	// deploymentFailedAccounts is the number of distinct accounts behind the
	// durable aggregate's platform failures. deploymentTenantsCounted is false
	// when the percentage came from Prometheus, which cannot tell them apart.
	deploymentFailedAccounts int
	deploymentTenantsCounted bool
	// deploymentRecentFailures counts the platform-attributed failures in the
	// last statusDeploymentRecentFailureWindow. deploymentRecencyKnown is
	// false when that count is unavailable, and the breach then stands as
	// before.
	deploymentRecentFailures int
	deploymentRecencyKnown   bool
	// wakeSlowAccounts is the number of distinct accounts whose apps had a
	// platform wake above the status target in the wake p95 window, counted
	// up to statusWakeBreachMinSlowAccounts. wakeTenantsCounted is false when
	// they were not counted (no breach, a failed query or lookup, or gateways
	// that do not emit the counter), and a breach then stands as before.
	wakeSlowAccounts   int
	wakeTenantsCounted bool
}

type deploymentOutcomeCounter interface {
	CountDeploymentOutcomesSince(context.Context, time.Time, ...string) (state.DeploymentOutcomeCounts, error)
}

const statusDeploymentOutcomeWindow = 24 * time.Hour

// statusDeploymentBreachMinFailedAccounts is how many distinct accounts must
// have platform-attributed deployment failures in the window before deployment
// success can degrade public status. One tenant's failing apps, for example
// apps that never become ready, point at that tenant rather than the
// platform: at ~16 deploys a day a single failure is already below the 99%
// target (Hunt 14 H14-22).
const statusDeploymentBreachMinFailedAccounts = 2

// statusWakeBreachMinSlowAccounts is how many distinct accounts must have a
// platform wake above the status target in the wake p95 window before a wake
// p95 breach degrades App execution (ADR-20261219122834). One app whose first
// reply after a restore is slow points at that app, not the platform: on
// 2026-12-19 one free-plan app's four slow first replies set the public p95
// during a rollout while its restores took 15 ms at p50.
const statusWakeBreachMinSlowAccounts = 2

// statusDeploymentRecentFailureWindow is how recent a platform-attributed
// deployment failure must be for deployment success to degrade the
// Deployments component (ADR-20261127103000). The 24-hour percentage stays as
// published; without this, three rollout failures on 2026-11-27 kept the
// page degraded for a day while every deploy after them went live.
const statusDeploymentRecentFailureWindow = time.Hour

// newStatusCache builds a cache. promURL is the local Prometheus base
// (e.g. "http://10.0.0.1:9090"); empty string disables the cache and
// the JSON handler returns a degraded payload. The HTTP transport
// lives in pkg/promql so tests can inject an httptest.Server and
// issue #273 / ADR-042 can reuse the client for the per-app metrics
// endpoint.
func newStatusCache(promURL string, log *slog.Logger) *statusCache {
	return newStatusCacheWithStore(promURL, nil, log)
}

func newStatusCacheWithStore(promURL string, store state.Store, log *slog.Logger) *statusCache {
	var c *promql.Client
	if promURL != "" {
		c = promql.NewClient(promURL, nil)
	}
	if log == nil {
		log = slog.Default()
	}
	return &statusCache{client: c, log: log, store: store}
}

// Get returns the current snapshot, refreshing if the cache is stale
// or empty.
func (c *statusCache) Get(ctx context.Context) (StatusPage, error) {
	evaluation, err := c.getEvaluation(ctx)
	return evaluation.legacy, err
}

func (c *statusCache) getPublic() (api.PublicStatusOverview, bool) {
	c.publicMu.Lock()
	defer c.publicMu.Unlock()
	return c.publicCached, c.hasPublic
}

func (c *statusCache) getFreshPublic(now time.Time) (api.PublicStatusOverview, bool) {
	c.publicMu.Lock()
	defer c.publicMu.Unlock()
	if !c.hasPublic || now.Sub(c.publicCachedAt) >= 15*time.Second {
		return api.PublicStatusOverview{}, false
	}
	if now.Sub(c.publicCached.UpdatedAt) > 90*time.Second {
		return api.PublicStatusOverview{}, false
	}
	return c.publicCached, true
}

func (c *statusCache) setPublic(snapshot api.PublicStatusOverview, now time.Time) {
	c.publicMu.Lock()
	c.publicCached = snapshot
	c.publicCachedAt = now
	c.hasPublic = true
	c.publicMu.Unlock()
}

func (c *statusCache) invalidatePublic() {
	c.publicMu.Lock()
	c.publicCachedAt = time.Time{}
	c.publicMu.Unlock()
}

func (c *statusCache) getEvaluation(ctx context.Context) (statusEvaluation, error) {
	c.mu.Lock()
	if time.Since(c.lastEval) < 15*time.Second && c.hasCached {
		snap := c.cached
		if time.Since(snap.updatedAt) > 90*time.Second {
			snap.dataStatus = "stale"
		}
		c.mu.Unlock()
		return snap, nil
	}
	c.mu.Unlock()

	snap, err := c.fetch(ctx)
	if err != nil {
		// Surface a stale cache rather than failing the request.
		c.mu.Lock()
		if c.hasCached {
			stale := c.cached
			stale.legacy.Source = appmetrics.SourceDegradedPrefix + appmetrics.TelemetryDegradedReason(err)
			stale.dataStatus = "stale"
			c.mu.Unlock()
			return stale, nil
		}
		c.mu.Unlock()
		return statusEvaluation{}, err
	}

	c.mu.Lock()
	c.cached = snap
	c.lastEval = time.Now()
	c.hasCached = true
	c.mu.Unlock()
	return snap, nil
}

// fetch runs the four PromQL queries against the local Prometheus
// and assembles a StatusPage. Each query has its own short timeout;
// per-field failures are logged and represented as unavailable fields. If
// every indicator and the labeled alert query fail, the function returns an
// error so the caller can fall back to the last cached snapshot.
//
// We track per-query success instead of inferring failure from
// "all values are zero". A period with no wake observations has no p95,
// rather than a synthetic 0 ms value. API and build availability use 100% when their
// denominator is empty because no request or build failed.
func (c *statusCache) fetch(ctx context.Context) (statusEvaluation, error) {
	if c.client == nil {
		return statusEvaluation{}, fmt.Errorf("no prometheus URL configured")
	}

	now := time.Now().UTC()
	snap := statusEvaluation{
		legacy:             emptyStatusPage(now, appmetrics.SourcePrometheus),
		states:             publicstatus.Evaluate(nil, nil),
		indicatorAvailable: map[string]bool{}, dataStatus: "stale", updatedAt: now,
	}
	var firstErr error
	okCount := 0

	// 1. API availability over last 5m: 2xx / eligible 2xx+5xx outcomes
	// for resolved apps. Client/application 4xx responses and requests that
	// never reached a tenant route are not platform failures.
	if pct, err := c.client.QueryScalar(ctx, availabilityQueryExcluding(c.excludedAppIDs(ctx))); err == nil {
		snap.legacy.APIAvailabilityPct = pct
		snap.indicatorAvailable["api_availability"] = true
		okCount++
	} else {
		c.log.Warn("status: api_availability query failed", "err", err)
		if firstErr == nil {
			firstErr = err
		}
	}

	// 2. Platform wake p95 (seconds → ms). QueryVector deliberately keeps a
	// successful empty result distinct from a Prometheus failure. A quiet or
	// low-population window is healthy telemetry with no statistically valid
	// sample, so it remains null without making the whole snapshot stale.
	if samples, err := c.client.QueryVector(ctx, statusWakeP95Query); err == nil {
		snap.indicatorAvailable["wake_p95"] = true
		okCount++
		if len(samples) > 0 {
			ms := samples[0].Value
			snap.legacy.WakeP95MS = &ms
		}
	} else {
		c.log.Warn("status: wake_p95 query failed", "err", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	if ms := snap.legacy.WakeP95MS; ms != nil && *ms > api.StatusTargetWakeP95MS {
		c.countWakeOverTargetAccounts(ctx, &snap)
	}

	// 3. Deployment success over an authoritative rolling database window.
	// The legacy field name remains build_success_pct for wire compatibility,
	// but the numerator covers deployments that reached live and the
	// denominator also covers platform-attributable build, scan, snapshot,
	// and readiness failures. User-code build failures are excluded by the
	// store aggregate. Prometheus remains a compatibility fallback for
	// embedders without the aggregate and for an idle database window. A
	// bounded window prevents one old failure from advertising continuous
	// downtime forever.
	buildAvailable := false
	queryPrometheusBuild := true
	if counter, ok := c.store.(deploymentOutcomeCounter); ok {
		var excluded []string
		if c.excludedAccounts != nil {
			excluded = c.excludedAccounts()
		}
		counts, countErr := counter.CountDeploymentOutcomesSince(ctx, now.Add(-statusDeploymentOutcomeWindow), excluded...)
		switch {
		case countErr == nil && counts.Succeeded+counts.Failed > 0:
			queryPrometheusBuild = false
			buildAvailable = true
			snap.legacy.BuildSuccessPct = float64(counts.Succeeded) / float64(counts.Succeeded+counts.Failed) * 100
			snap.deploymentFailedAccounts, snap.deploymentTenantsCounted = counts.FailedAccounts, true
			c.countRecentDeploymentFailures(ctx, counter, now, counts, excluded, &snap)
		case countErr == nil && len(excluded) > 0:
			// An empty window after exclusions means only excluded
			// accounts deployed. Prometheus cannot filter accounts, so
			// falling back would let them drive the indicator again; the
			// indicator is unavailable until a counted deployment lands.
			queryPrometheusBuild = false
		case countErr != nil:
			queryPrometheusBuild = false
			c.log.Warn("status: deployment outcome aggregate failed", "err", countErr)
			if firstErr == nil {
				firstErr = countErr
			}
		}
	}
	if queryPrometheusBuild {
		if pct, err := c.client.QueryScalar(ctx, statusBuildSuccessQuery); err == nil {
			snap.legacy.BuildSuccessPct = pct
			buildAvailable = true
		} else {
			c.log.Warn("status: build_success query failed", "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if buildAvailable {
		snap.indicatorAvailable["build_success"] = true
		okCount++
	}

	// 4. Degraded flag: at least one alert explicitly declares a supported
	// public_status impact. Operator severity is deliberately independent:
	// an urgent page may be internal-only, while customer impact must be opted
	// in and classified by the rule author. A query error here is logged but treated as
	// "no firing alerts" — the flag is intentionally conservative so
	// a transient ALERTS{} hiccup doesn't poison the public snapshot.
	// The full-pipeline failure (Prometheus unreachable) still
	// surfaces via Source = "degraded: <error>" because the primary
	// three queries would have failed first.
	if samples, err := c.client.QueryVector(ctx, statusAlertQuery); err == nil {
		alerts := make([]publicstatus.Alert, 0, len(samples))
		for _, sample := range samples {
			alerts = append(alerts, publicstatus.Alert{Severity: sample.Labels["severity"], Labels: sample.Labels})
		}
		snap.states = publicstatus.Evaluate(alerts, nil)
		snap.telemetryAvailable = true
		if publicstatus.Overall(snap.states, true) != publicstatus.StateOperational {
			snap.legacy.Degraded = true
			snap.legacy.Source = "degraded: customer-impacting alerts"
		}
	} else {
		c.log.Warn("status: labeled alert query failed", "err", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	if _, durable := c.store.(deploymentOutcomeCounter); durable && !buildAvailable {
		snap.states[publicstatus.ComponentDeployments] = publicstatus.StateUnknown
	}
	applyStatusIndicatorBreaches(&snap)
	if okCount == 3 && snap.telemetryAvailable {
		snap.dataStatus = "fresh"
	} else if snap.legacy.Source == appmetrics.SourcePrometheus {
		snap.legacy.Source = appmetrics.SourceDegradedPrefix + "partial telemetry"
	}

	// Fail only when both the indicators and the labeled alert source are
	// unavailable. A successful empty ALERTS vector is still authoritative
	// component telemetry; the missing indicators remain null in /v1/status.
	if okCount == 0 && !snap.telemetryAvailable {
		return snap, firstErr
	}
	c.populateHistory(ctx, &snap.legacy)
	return snap, nil
}

// applyStatusIndicatorBreaches keeps the legacy and structured status
// projections consistent with the SLO values they publish. Alert evaluation
// remains useful for failures that do not have a public indicator, but it must
// not leave a component operational while an authoritative indicator is
// already outside its advertised target.
//
// Platform wake p95 measures admission queue, scheduling and VM restore until
// the first upstream byte, so it belongs to App execution. It used to degrade
// Networking, which made the public page report a network problem whenever
// wakes were slow.
func applyStatusIndicatorBreaches(snap *statusEvaluation) {
	type indicator struct {
		available bool
		value     *float64
		target    float64
		breached  func(float64, float64) bool
		component publicstatus.Component
		name      string
	}
	indicators := []indicator{
		{snap.indicatorAvailable["api_availability"], float64Ptr(snap.legacy.APIAvailabilityPct), api.StatusTargetAPIAvailabilityPct, func(v, target float64) bool { return v < target }, publicstatus.ComponentNetworking, "API availability"},
		{snap.indicatorAvailable["wake_p95"], snap.legacy.WakeP95MS, api.StatusTargetWakeP95MS, func(v, target float64) bool { return v > target }, publicstatus.ComponentAppExecution, "platform wake p95"},
		{snap.indicatorAvailable["build_success"], float64Ptr(snap.legacy.BuildSuccessPct), api.StatusTargetDeploymentSuccessPct, func(v, target float64) bool { return v < target }, publicstatus.ComponentDeployments, "deployment success"},
	}
	for _, current := range indicators {
		if !current.available || current.value == nil || !current.breached(*current.value, current.target) {
			continue
		}
		if current.component == publicstatus.ComponentDeployments && !deploymentBreachIsCurrent(snap) {
			continue
		}
		if current.component == publicstatus.ComponentAppExecution && !wakeBreachIsCurrent(snap) {
			continue
		}
		snap.states[current.component] = publicstatus.Worse(snap.states[current.component], publicstatus.StateDegraded)
		if !snap.legacy.Degraded {
			snap.legacy.Source = appmetrics.SourceDegradedPrefix + current.name + " target breached"
		}
		snap.legacy.Degraded = true
	}
}

// deploymentBreachIsCurrent reports whether a deployment-success value below
// target describes deploys failing now. It needs platform failures from at
// least two accounts in the 24-hour window (ADR-20261025131406) and at least
// one in the last hour (ADR-20261127103000). The Prometheus fallback can tell
// neither, and a missing recent count keeps the breach.
func deploymentBreachIsCurrent(snap *statusEvaluation) bool {
	if !snap.deploymentTenantsCounted {
		return true
	}
	if snap.deploymentFailedAccounts < statusDeploymentBreachMinFailedAccounts {
		return false
	}
	return !snap.deploymentRecencyKnown || snap.deploymentRecentFailures > 0
}

// wakeBreachIsCurrent reports whether a wake p95 above target should degrade
// App execution: its over-target wakes came from at least
// statusWakeBreachMinSlowAccounts accounts, or they could not be counted.
func wakeBreachIsCurrent(snap *statusEvaluation) bool {
	return !snap.wakeTenantsCounted || snap.wakeSlowAccounts >= statusWakeBreachMinSlowAccounts
}

// countWakeOverTargetAccounts counts the distinct accounts whose apps had a
// platform wake above the status target in the wake p95 window, stopping at
// statusWakeBreachMinSlowAccounts. An app whose row no longer exists counts
// as its own account, as deleted apps do for deployment failures. A failed
// query or lookup, or a window in which no app is named (gateways older than
// ADR-20261219122834), leaves the accounts uncounted so the breach stands:
// the page over-reports rather than hides a fault.
func (c *statusCache) countWakeOverTargetAccounts(ctx context.Context, snap *statusEvaluation) {
	if c.store == nil {
		return
	}
	samples, err := c.client.QueryVector(ctx, statusWakeOverTargetAppsQuery)
	if err != nil {
		c.log.Warn("status: wake over-target apps query failed", "err", err)
		return
	}
	accounts := make(map[string]struct{}, statusWakeBreachMinSlowAccounts)
	for _, sample := range samples {
		appID := sample.Labels["app"]
		if appID == "" {
			continue
		}
		app, err := c.store.AppByID(ctx, appID)
		switch {
		case errors.Is(err, state.ErrNotFound):
			accounts["app:"+appID] = struct{}{}
		case err != nil:
			c.log.Warn("status: wake over-target app lookup failed", "app", appID, "err", err)
			return
		default:
			accounts[app.AccountID] = struct{}{}
		}
		if len(accounts) >= statusWakeBreachMinSlowAccounts {
			break
		}
	}
	if len(accounts) == 0 {
		return
	}
	snap.wakeSlowAccounts, snap.wakeTenantsCounted = len(accounts), true
}

// countRecentDeploymentFailures records how many platform-attributed failures
// fall in the last statusDeploymentRecentFailureWindow. It skips the query
// when the 24-hour window has none, since the shorter window is inside it.
// The aggregate dates a failure by rollout_aborted_at, which every failed
// deployment carries (deployments_failed_traffic_fence_chk), so a deploy that
// queued for hours and failed just now still counts as recent.
func (c *statusCache) countRecentDeploymentFailures(ctx context.Context, counter deploymentOutcomeCounter, now time.Time, day state.DeploymentOutcomeCounts, excluded []string, snap *statusEvaluation) {
	if day.Failed == 0 {
		snap.deploymentRecentFailures, snap.deploymentRecencyKnown = 0, true
		return
	}
	recent, err := counter.CountDeploymentOutcomesSince(ctx, now.Add(-statusDeploymentRecentFailureWindow), excluded...)
	if err != nil {
		c.log.Warn("status: recent deployment outcome aggregate failed", "err", err)
		return
	}
	snap.deploymentRecentFailures, snap.deploymentRecencyKnown = recent.Failed, true
}

const statusHistoryDays = 30

func emptyStatusPage(asOf time.Time, source string) StatusPage {
	return StatusPage{
		AsOf:      asOf,
		Source:    source,
		Uptime30d: make([]api.StatusUptimeBucket, 0, statusHistoryDays),
		Incidents: make([]api.StatusIncident, 0),
	}
}

// populateHistory preserves the legacy status endpoint's best-effort history.
// Database failures do not turn healthy live telemetry into an outage.
func (c *statusCache) populateHistory(ctx context.Context, snap *StatusPage) {
	history, ok := c.store.(state.StatusHistoryStore)
	if !ok || history == nil {
		return
	}
	now := time.Now().UTC()
	since := time.Date(now.Year(), now.Month(), now.Day()-statusHistoryDays+1, 0, 0, 0, 0, time.UTC)
	historyCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	buckets, err := history.StatusUptimeBuckets(historyCtx, since)
	if err != nil {
		c.log.Warn("status: uptime history query failed", "err", err)
	} else {
		byDay := make(map[time.Time]state.StatusUptimeBucket, len(buckets))
		var successful, total int64
		for _, bucket := range buckets {
			day := bucket.Day.UTC()
			byDay[day] = bucket
			successful += bucket.Successful
			total += bucket.Total
		}
		if total > 0 {
			pct := float64(successful) / float64(total) * 100
			snap.Uptime30dPct = &pct
		}
		snap.Uptime30d = make([]api.StatusUptimeBucket, 0, statusHistoryDays)
		for i := statusHistoryDays - 1; i >= 0; i-- {
			day := time.Date(now.Year(), now.Month(), now.Day()-i, 0, 0, 0, 0, time.UTC)
			bucket := byDay[day]
			var pct *float64
			if bucket.Total > 0 {
				value := float64(bucket.Successful) / float64(bucket.Total) * 100
				pct = &value
			}
			snap.Uptime30d = append(snap.Uptime30d, api.StatusUptimeBucket{
				Date: day, UptimePct: pct, Successful: bucket.Successful, Total: bucket.Total,
			})
		}
	}

	incidents, err := history.ListStatusIncidentsSince(historyCtx, since, 100)
	if err != nil {
		c.log.Warn("status: incident history query failed", "err", err)
		return
	}
	snap.Incidents = make([]api.StatusIncident, 0, len(incidents))
	for _, incident := range incidents {
		projected := api.StatusIncident{
			Component: incident.Component, StartedAt: incident.PostedAt.UTC(),
			Severity: incident.Severity, Summary: incident.Message,
		}
		if incident.ResolvedAt != nil {
			resolved := incident.ResolvedAt.UTC()
			projected.ResolvedAt = &resolved
		}
		snap.Incidents = append(snap.Incidents, projected)
	}
}

var publicStatusComponentNames = map[publicstatus.Component]string{
	publicstatus.ComponentAPIConsole:    "API & Console",
	publicstatus.ComponentDeployments:   "Deployments",
	publicstatus.ComponentAppExecution:  "App execution",
	publicstatus.ComponentNetworking:    "Networking",
	publicstatus.ComponentObservability: "Observability",
}

func (s *server) publicStatusOverviewHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=15, stale-while-revalidate=45")
	now := time.Now().UTC()
	if s.statusCache != nil {
		if cached, ok := s.statusCache.getFreshPublic(now); ok {
			writeJSON(w, http.StatusOK, cached)
			return
		}
	}
	evaluation := unavailableStatusEvaluation()
	if s.statusCache != nil {
		if current, err := s.statusCache.getEvaluation(r.Context()); err == nil {
			evaluation = current
		}
	}
	active, upcoming, resolved := []state.StatusIncident{}, []state.StatusIncident{}, []state.StatusIncident{}
	eventsAvailable := true
	if s.store != nil {
		events, err := s.store.ListPublicStatusEvents(r.Context(), state.StatusEventListOptions{Limit: 200})
		if err != nil {
			eventsAvailable = false
			s.log.Warn("status: event history unavailable", "err", err)
			if s.statusCache != nil {
				if cached, ok := s.statusCache.getPublic(); ok {
					cached.DataStatus = "stale"
					writeJSON(w, http.StatusOK, cached)
					return
				}
			}
		}
		for _, event := range events {
			switch {
			case event.Kind == publicstatus.KindIncident && event.ResolvedAt == nil:
				active = append(active, event)
			case event.Kind == publicstatus.KindMaintenance && event.State == publicstatus.LifecycleInProgress:
				active = append(active, event)
			case event.Kind == publicstatus.KindMaintenance && event.State == publicstatus.LifecycleScheduled && event.ScheduledStartAt != nil && !event.ScheduledStartAt.Before(now) && event.ScheduledStartAt.Before(now.Add(30*24*time.Hour)):
				upcoming = append(upcoming, event)
			case event.Kind == publicstatus.KindIncident && event.ResolvedAt != nil && event.ResolvedAt.After(now.Add(-90*24*time.Hour)) && len(resolved) < 20:
				resolved = append(resolved, event)
			}
		}
	}

	states := make(map[publicstatus.Component]publicstatus.State, 5)
	for _, component := range publicstatus.AllComponents() {
		if evaluation.telemetryAvailable && eventsAvailable {
			states[component] = evaluation.states[component]
		} else {
			states[component] = publicstatus.StateUnknown
		}
	}
	states = publicstatus.ApplyOverlays(states, statusEventOverlays(active))
	if !eventsAvailable {
		evaluation.dataStatus = "unavailable"
	}

	buckets := []state.StatusBucket{}
	startDay := utcDay(now).AddDate(0, 0, -29)
	if s.store != nil {
		var err error
		buckets, err = s.store.ListStatusBuckets(r.Context(), startDay, utcDay(now).Add(24*time.Hour))
		if err != nil {
			s.log.Warn("status: daily history unavailable", "err", err)
		}
	}
	declared := s.declaredIncidentSpans(r.Context(), startDay, active, now)
	components := make([]api.PublicStatusComponent, 0, 5)
	launchAt, launchErr := configuredPublicStatusLaunchAt(os.Getenv)
	if launchErr != nil {
		// Invalid launch metadata must not turn pre-launch burn-in into
		// customer-visible uptime. Fail closed at the current instant and
		// surface the configuration fault through the data-status contract.
		s.log.Error("status: invalid public launch boundary", "err", launchErr)
		launchAt = now
		evaluation.dataStatus = "unavailable"
	}
	for _, component := range publicstatus.AllComponents() {
		dailyDomain := make([]publicstatus.DailyObservation, 0, 30)
		dailyAPI := make([]api.PublicStatusDaily, 0, 30)
		for offset := 0; offset < 30; offset++ {
			day := startDay.AddDate(0, 0, offset)
			expected := publicStatusExpectedBuckets(day, now, launchAt)
			var selected []publicstatus.Bucket
			for _, bucket := range buckets {
				if bucket.Component == component && !bucket.BucketAt.Before(day) && bucket.BucketAt.Before(day.Add(24*time.Hour)) &&
					(launchAt.IsZero() || !bucket.BucketAt.Before(launchAt)) {
					selected = append(selected, publicstatus.Bucket{At: bucket.BucketAt, State: bucket.State, HasTelemetry: bucket.HasTelemetry})
				}
			}
			observation := publicstatus.SummarizeDay(day, selected, expected)
			observation = publicstatus.ApplyDeclaredIncidents(observation, component, declared)
			dailyDomain = append(dailyDomain, observation)
			status := string(observation.State)
			if !launchAt.IsZero() && expected == 0 && day.Before(launchAt) {
				status = "pre_release"
			}
			dailyAPI = append(dailyAPI, api.PublicStatusDaily{Date: day.Format("2006-01-02"), Status: status, UptimePct: observation.UptimePct, CoveragePct: observation.CoveragePct})
		}
		uptime, coverage, available := publicstatus.ThirtyDayUptime(dailyDomain)
		var uptimePtr *float64
		if available {
			uptimePtr = &uptime
		}
		components = append(components, api.PublicStatusComponent{
			ID: string(component), Name: publicStatusComponentNames[component], Status: string(states[component]),
			Uptime30DayPct: uptimePtr, Coverage30DayPct: coverage, Daily: dailyAPI,
		})
	}

	response := api.PublicStatusOverview{
		OverallStatus: string(publicstatus.Overall(states, evaluation.telemetryAvailable && eventsAvailable)),
		DataStatus:    evaluation.dataStatus, UpdatedAt: evaluation.updatedAt, RegionScope: "single-region",
		Components: components,
		Indicators: []api.PublicStatusIndicator{
			statusIndicator("api_availability", "API availability", float64Ptr(evaluation.legacy.APIAvailabilityPct), evaluation.indicatorAvailable["api_availability"], "%", 99.9, "gte"),
			statusIndicator("wake_p95", "Platform wake p95", evaluation.legacy.WakeP95MS, evaluation.indicatorAvailable["wake_p95"], "ms", 350, "lte"),
			statusIndicator("build_success", "Deployment success", float64Ptr(evaluation.legacy.BuildSuccessPct), evaluation.indicatorAvailable["build_success"], "%", 99, "gte"),
		},
		ActiveEvents: publicStatusEvents(active), UpcomingMaintenance: publicStatusEvents(upcoming), ResolvedIncidents: publicStatusEvents(resolved),
	}
	if s.statusCache != nil {
		s.statusCache.setPublic(response, now)
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) publicStatusIncidentHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=15, stale-while-revalidate=45")
	if _, err := uuid.Parse(r.PathValue("public_id")); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad event id", "expected a public UUID"))
		return
	}
	if s.store == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Status event not found", "No public event exists with that id."))
		return
	}
	event, err := s.store.StatusEventByPublicID(r.Context(), r.PathValue("public_id"))
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Status event not found", "No public event exists with that id."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("status event is temporarily unavailable"))
		return
	}
	writeJSON(w, http.StatusOK, publicStatusEvent(event))
}

func unavailableStatusEvaluation() statusEvaluation {
	states := make(map[publicstatus.Component]publicstatus.State, 5)
	for _, component := range publicstatus.AllComponents() {
		states[component] = publicstatus.StateUnknown
	}
	now := time.Now().UTC()
	return statusEvaluation{legacy: StatusPage{AsOf: now, Source: "degraded: unavailable"}, states: states, indicatorAvailable: map[string]bool{}, dataStatus: "unavailable", updatedAt: now}
}

func statusIndicator(id, label string, value *float64, available bool, unit string, target float64, comparison string) api.PublicStatusIndicator {
	sampleStatus := "unavailable"
	if !available {
		value = nil
	}
	if available {
		sampleStatus = "no_sample"
		if value != nil {
			sampleStatus = "available"
		}
	}
	return api.PublicStatusIndicator{ID: id, Label: label, Value: value, SampleStatus: sampleStatus, Unit: unit, Target: target, Comparison: comparison}
}

func float64Ptr(value float64) *float64 {
	return &value
}

func publicStatusEvents(events []state.StatusIncident) []api.PublicStatusEvent {
	out := make([]api.PublicStatusEvent, 0, len(events))
	for _, event := range events {
		out = append(out, publicStatusEvent(event))
	}
	return out
}

func publicStatusEvent(event state.StatusIncident) api.PublicStatusEvent {
	components := make([]string, len(event.Components))
	for i, component := range event.Components {
		components[i] = string(component)
	}
	updates := make([]api.PublicStatusUpdate, len(event.Updates))
	for i, update := range event.Updates {
		var impact *string
		if update.Impact != nil {
			value := string(*update.Impact)
			impact = &value
		}
		components := make([]string, len(update.Components))
		for j, component := range update.Components {
			components[j] = string(component)
		}
		updates[i] = api.PublicStatusUpdate{
			ID: update.ID, State: string(update.State), Message: update.Message, PostedAt: update.At,
			EditedAt: update.EditedAt, Impact: impact, Components: components,
		}
	}
	return api.PublicStatusEvent{
		ID: event.PublicID, Kind: string(event.Kind), Title: event.Title, Impact: string(event.Impact), Components: components,
		State: string(event.State), StartsAt: event.StartsAt, ScheduledStartAt: event.ScheduledStartAt,
		ScheduledEndAt: event.ScheduledEndAt, UpdatedAt: event.UpdatedAt, EditedAt: event.EditedAt,
		ResolvedAt: event.ResolvedAt, Updates: updates,
	}
}

func utcDay(value time.Time) time.Time {
	year, month, day := value.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

const publicStatusBucketInterval = 5 * time.Minute

func configuredPublicStatusLaunchAt(getenv func(string) string) (time.Time, error) {
	raw := strings.TrimSpace(getenv("FAAS_PUBLIC_STATUS_LAUNCH_AT"))
	if raw == "" {
		return time.Time{}, nil
	}
	launchAt, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("FAAS_PUBLIC_STATUS_LAUNCH_AT must be RFC3339: %w", err)
	}
	return launchAt.UTC(), nil
}

// publicStatusExpectedBuckets counts five-minute UTC bucket boundaries inside
// one day that are both at/after the public launch and at/before now. This
// excludes burn-in data and correctly weights a partial first public day.
func publicStatusExpectedBuckets(day, now, launchAt time.Time) int {
	day = utcDay(day)
	now = now.UTC()
	dayEnd := day.Add(24 * time.Hour)
	if now.Before(day) || (!launchAt.IsZero() && now.Before(launchAt)) {
		return 0
	}

	first := 0
	if !launchAt.IsZero() && launchAt.After(day) {
		if !launchAt.Before(dayEnd) {
			return 0
		}
		delta := launchAt.Sub(day)
		first = int((delta + publicStatusBucketInterval - 1) / publicStatusBucketInterval)
	}

	last := 287
	if now.Before(dayEnd) {
		last = int(now.Sub(day) / publicStatusBucketInterval)
	}
	if last < first {
		return 0
	}
	return last - first + 1
}

func (s *server) runStatusEvaluator(ctx context.Context) {
	if s.statusCache == nil || s.store == nil {
		return
	}
	evaluate := func() { s.runStatusEvaluationOnce(ctx) }
	evaluate()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			evaluate()
		}
	}
}

func (s *server) runStatusEvaluationOnce(ctx context.Context) {
	evaluation, err := s.statusCache.getEvaluation(ctx)
	if err != nil {
		s.statusMetrics.observeEvaluation("error")
		s.log.Warn("status: scheduled evaluation failed", "err", err)
		return
	}
	events, err := s.store.ListPublicStatusEvents(ctx, state.StatusEventListOptions{ActiveOnly: true, Limit: 200})
	if err != nil {
		s.statusMetrics.observeEvaluation("error")
		s.log.Warn("status: active event evaluation failed", "err", err)
		return
	}
	evaluation.states = publicstatus.ApplyOverlays(evaluation.states, statusEventOverlays(events))
	s.statusMetrics.observeEvaluation(evaluation.dataStatus)
	bucketAt := time.Now().UTC().Truncate(5 * time.Minute)
	// Component state is sourced from the labeled alert query. Indicator
	// failures must not create gaps in otherwise authoritative component
	// history, especially during normal idle intervals.
	if !evaluation.telemetryAvailable {
		return
	}
	rollupSucceeded := true
	for _, component := range publicstatus.AllComponents() {
		stateValue := evaluation.states[component]
		if err := s.store.RecordStatusBucket(ctx, state.StatusBucket{Component: component, BucketAt: bucketAt, State: stateValue, HasTelemetry: true}); err != nil {
			rollupSucceeded = false
			s.log.Warn("status: record rollup bucket failed", "component", component, "err", err)
		}
	}
	if rollupSucceeded {
		s.statusMetrics.markRollupSuccess(time.Now())
	}
}

// declaredIncidentSpans lists the operator-declared incidents that can touch
// the public day bars: every incident updated since startDay plus the active
// ones (an open incident may not have been updated inside the window). It is
// a separate query so the 200-event cap of the overview list cannot push an
// older incident off its day.
func (s *server) declaredIncidentSpans(ctx context.Context, startDay time.Time, active []state.StatusIncident, now time.Time) []publicstatus.DeclaredSpan {
	incidents := append([]state.StatusIncident{}, active...)
	if s.store != nil {
		recent, err := s.store.ListPublicStatusEvents(ctx, state.StatusEventListOptions{Kind: publicstatus.KindIncident, Since: startDay, Limit: 200})
		if err != nil {
			s.log.Warn("status: declared incident history unavailable", "err", err)
		}
		incidents = append(incidents, recent...)
	}
	spans := make([]publicstatus.DeclaredSpan, 0, len(incidents))
	for _, incident := range incidents {
		if incident.Kind != publicstatus.KindIncident {
			continue
		}
		start := incident.PostedAt
		if incident.StartsAt != nil {
			start = *incident.StartsAt
		}
		end := now
		if incident.ResolvedAt != nil {
			end = *incident.ResolvedAt
		}
		spans = append(spans, publicstatus.DeclaredSpan{Start: start, End: end, Components: incident.Components})
	}
	return spans
}

func statusEventOverlays(events []state.StatusIncident) []publicstatus.Overlay {
	overlays := make([]publicstatus.Overlay, 0, len(events))
	for _, event := range events {
		activeIncident := event.Kind == publicstatus.KindIncident && event.ResolvedAt == nil
		activeMaintenance := event.Kind == publicstatus.KindMaintenance && event.State == publicstatus.LifecycleInProgress
		if activeIncident || activeMaintenance {
			overlays = append(overlays, publicstatus.Overlay{State: event.Impact, Components: event.Components})
		}
	}
	return overlays
}

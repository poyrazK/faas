package apidserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type scopedRoutesTestStore struct {
	*state.MemStore // teststorecheck:allow scoped routes type-asserts the optional state.ScopedRouteStore
	extraRoutes     int
}

type scopedTelemetryIdentityTestStore struct {
	Store       state.Store
	environment state.ProjectEnvironment
	err         error
}

func (s scopedTelemetryIdentityTestStore) ProjectEnvironmentBySlug(context.Context, string, string, string) (state.ProjectEnvironment, error) {
	return s.environment, s.err
}

func TestScopedTelemetryIdentityClassifiesLookupErrors(t *testing.T) {
	env := state.ProjectEnvironment{ID: "selected-environment", Slug: "staging"}
	for _, tc := range []struct {
		name   string
		store  scopedTelemetryIdentityTestStore
		status int
	}{
		{name: "same environment", store: scopedTelemetryIdentityTestStore{environment: env}},
		{name: "replaced", store: scopedTelemetryIdentityTestStore{environment: state.ProjectEnvironment{ID: "replacement"}}, status: http.StatusConflict},
		{name: "deleted", store: scopedTelemetryIdentityTestStore{err: fmt.Errorf("environment lookup: %w", state.ErrNotFound)}, status: http.StatusConflict},
		{name: "temporary lookup failure", store: scopedTelemetryIdentityTestStore{err: context.DeadlineExceeded}, status: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{store: statetest.NewStore(tc.store)}
			problem := s.scopedTelemetryIdentity(t.Context(), state.Account{}, state.App{}, env)
			if tc.status == 0 && problem != nil || tc.status != 0 && (problem == nil || problem.Status != tc.status) {
				t.Fatalf("identity problem = %+v, want status %d", problem, tc.status)
			}
		})
	}
}

type routeComparisonHTTPStore struct {
	*state.MemStore // teststorecheck:allow route traffic type-asserts the optional routeTrafficReader
	previousUntil   time.Time
}

func (s routeComparisonHTTPStore) RouteReleaseTelemetryCompleteness(context.Context, string, time.Time, time.Time, time.Time) ([]string, error) {
	return nil, nil
}

func (s routeComparisonHTTPStore) ReadRouteTraffic(_ context.Context, args sqlc.ReadRouteTrafficParams) (sqlc.ReadRouteTrafficRow, error) {
	row := sqlc.ReadRouteTrafficRow{Requests: 900, ErrorRequests: 9, LatencyRequests: 900, P95Ms: 181}
	if args.Scope == "staging" && args.EnvironmentID != "" {
		row = sqlc.ReadRouteTrafficRow{Requests: 120, ErrorRequests: 6, LatencyRequests: 120, P95Ms: 42}
	}
	if args.WindowUntil.Time.Equal(s.previousUntil) {
		row.Requests /= 2
		row.LatencyRequests /= 2
		row.ErrorRequests = 0
		row.P95Ms /= 2
	}
	return row, nil
}

func (s scopedRoutesTestStore) ListScopedObservedRoutes(_ context.Context, _, _, scope, environmentID string, _, _ time.Time) ([]string, error) {
	if scope == "production" && environmentID != "" {
		routes := []string{"GET /default", "GET /production", "GET __route_other__"}
		for i := range s.extraRoutes {
			routes = append(routes, fmt.Sprintf("GET /extra-%d", i))
		}
		return routes, nil
	}
	return []string{"GET /" + scope, "GET __route_other__"}, nil
}

func TestScopedTelemetryHTTP(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	project, err := e.store.CreateProject(ctx, state.Project{AccountID: e.acct.ID, Slug: "telemetry"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, ProjectID: project.ID, Slug: "telemetry-app", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 5, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	env, err := e.store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: e.acct.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"routes", "operational-summary"} {
		for _, query := range []string{"?scope=default&environment=staging", "?scope=all", "?environment=staging&environment=production", "?environment=missing"} {
			r := e.do(t, http.MethodGet, "/v1/apps/telemetry-app/"+path+query, nil, nil)
			if r.Code == http.StatusOK {
				t.Fatal("invalid scope returned aggregate telemetry")
			}
		}
	}
	r := e.do(t, http.MethodGet, "/v1/apps/telemetry-app/routes?environment=staging", nil, nil)
	var routes api.AppRoutesResponse
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &routes) != nil || routes.Scope != "staging" || routes.EnvironmentID != env.ID || routes.Source != "unavailable" {
		t.Fatalf("scoped route identity=%d %s", r.Code, r.Body)
	}
	trafficURL := "/v1/apps/telemetry-app/routes/traffic?method=GET&path=%2Forders&environment=staging"
	r = e.do(t, http.MethodGet, trafficURL, nil, nil)
	var traffic api.RouteTraffic
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &traffic) != nil || traffic.EnvironmentID != env.ID ||
		traffic.Scope != "staging" || traffic.Method != "GET" || traffic.Path != "/orders" || traffic.Requests != nil {
		t.Fatalf("scoped route traffic should retain identity without evidence: %d %s", r.Code, r.Body)
	}
	if bad := e.do(t, http.MethodGet, trafficURL+"&scope=default", nil, nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("conflicting traffic selectors: %d %s", bad.Code, bad.Body)
	}
	// A scoped reader contributes only the selected namespace; the aggregate
	// Prometheus/catalog paths are not used by an explicit selector.
	e.s.store = scopedRoutesTestStore{MemStore: e.store}
	r = e.do(t, http.MethodGet, "/v1/apps/telemetry-app/routes?scope=default", nil, nil)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "GET /default") || strings.Contains(r.Body.String(), "GET /staging") {
		t.Fatal("default route snapshot mixed environments")
	}
	legacy, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: api.DefaultEnvScope, ImageDigest: "sha256:legacy-production"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, legacy.ID); err != nil {
		t.Fatal(err)
	}
	r = e.do(t, http.MethodGet, "/v1/apps/telemetry-app/routes?environment=production", nil, nil)
	routes = api.AppRoutesResponse{}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &routes) != nil || routes.Scope != "production" || routes.EnvironmentID == "" || len(routes.Routes) != 2 || routes.Routes[0] != "GET /default" || routes.Routes[1] != "GET /production" || routes.CapHit || routes.ObservedCapHit {
		t.Fatalf("production should show both lanes without treating unclassified requests as overflow: %d %s", r.Code, r.Body)
	}
	e.s.store = scopedRoutesTestStore{MemStore: e.store, extraRoutes: api.RouteMetricsPerAppCap - 1}
	r = e.do(t, http.MethodGet, "/v1/apps/telemetry-app/routes?environment=production", nil, nil)
	routes = api.AppRoutesResponse{}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &routes) != nil ||
		len(routes.Routes) != api.RouteMetricsPerAppCap || !routes.CapHit || !routes.ObservedCapHit {
		t.Fatalf("production should report truncation when there are too many named routes: %d %s", r.Code, r.Body)
	}
	compareUntil := time.Now().UTC().Add(-api.RouteReleaseEvidenceSettleLag - time.Minute).Truncate(time.Minute)
	e.s.store = routeComparisonHTTPStore{MemStore: e.store, previousUntil: compareUntil.Add(-time.Hour)}
	for _, tc := range []struct {
		environment string
		requests    int64
		p95         int32
	}{{"staging", 120, 42}, {"production", 900, 181}} {
		query := url.Values{"method": {"GET"}, "path": {"/orders"}, "environment": {tc.environment}, "since": {"1h"}, "until": {compareUntil.Format(time.RFC3339)}, "compare": {"previous"}}
		r := e.do(t, http.MethodGet, "/v1/apps/telemetry-app/routes/traffic?"+query.Encode(), nil, nil)
		var compared api.RouteTraffic
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &compared) != nil || compared.Scope != tc.environment ||
			compared.Requests == nil || *compared.Requests != tc.requests || compared.P95MS == nil || *compared.P95MS != tc.p95 ||
			compared.Previous == nil || compared.Previous.Requests == nil || *compared.Previous.Requests != tc.requests/2 ||
			!compared.Previous.Until.Equal(compared.From) {
			t.Fatalf("%s comparison mixed scope or windows: %d %s", tc.environment, r.Code, r.Body)
		}
	}
	e.s.store = e.store
	r = e.do(t, http.MethodGet, "/v1/apps/telemetry-app/operational-summary?environment=staging", nil, nil)
	var summary api.AppOperationalSummary
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &summary) != nil || summary.EnvironmentID != env.ID || summary.Scope != "staging" || summary.Health == nil || summary.Health.Scope != "staging" || summary.Recovery.Coverage != "explicit_scope_only" {
		t.Fatalf("summary identity=%d %s", r.Code, r.Body)
	}
	if summary.Monitoring.Available || summary.Recovery.RestartsAvailable {
		t.Fatal("unattributable monitoring/restart source reported scoped availability")
	}
	if rows, err := e.store.ListInstancesForApp(ctx, app.ID); err != nil || len(rows) != 0 {
		t.Fatal("telemetry woke an app")
	}
}

func TestWorkerRolloutObservationHTTP(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "worker-observation", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 5, Status: state.AppActive, Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeWorker}})
	if err != nil {
		t.Fatal(err)
	}
	base, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", ImageDigest: "sha256:base"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, base.ID); err != nil {
		t.Fatal(err)
	}
	old, err := e.store.CreateInstanceWithMode(ctx, app.ID, base.ID, "draining", 256, state.DefaultLocalNodeName, uuid.NewString(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "default", ImageDigest: "sha256:new"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, candidate.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateInstanceWithMode(ctx, app.ID, candidate.ID, "running", 256, state.DefaultLocalNodeName, uuid.NewString(), "worker"); err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/worker-observation/rollouts/" + candidate.ID + "/observation?scope=default"
	r := e.do(t, http.MethodGet, path, nil, nil)
	var out api.WorkerRolloutObservation
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || out.RetiredResidents != 1 || out.GenerationConverged || out.QueueProcessingConfirmed {
		t.Fatalf("drain observation=%d %s", r.Code, r.Body)
	}
	if err := e.store.UpdateInstanceState(ctx, old.ID, "stopped"); err != nil {
		t.Fatal(err)
	}
	r = e.do(t, http.MethodGet, path, nil, nil)
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || !out.GenerationConverged || out.QueueProcessingConfirmed {
		t.Fatal("generation convergence confused with queue processing")
	}
	if bad := e.do(t, http.MethodGet, strings.Split(path, "?")[0], nil, nil); bad.Code == 200 {
		t.Fatal("unscoped worker observation accepted")
	}
}

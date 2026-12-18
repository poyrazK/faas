package postgresdiagnosis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestIncidentCorrelatesRecordedEvidence(t *testing.T) {
	const private = "fixture-private-value"
	for _, tc := range []struct {
		name, wantCode                          string
		fresh, regress, spans, allowDiagnostics bool
	}{
		{name: "app regression", wantCode: "app_postgres_regression", fresh: true, regress: true, spans: true, allowDiagnostics: true},
		{name: "stale provider observation", wantCode: "partial_incident_evidence", spans: true, allowDiagnostics: true},
		{name: "empty retained spans", wantCode: "no_retained_postgres_spans", fresh: true, allowDiagnostics: true},
		{name: "diagnostic access is separate", wantCode: "app_diagnostics_access_required", fresh: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end := time.Now().UTC()
			target := IncidentTarget{App: "checkout", AppID: "app-1", DatabaseID: "db-1", Organization: "acme",
				Scope: "staging", ProjectID: "proj-1", EnvironmentID: "env-1"}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				switch r.URL.Path {
				case "/v1/apps/checkout/release-review":
					if r.URL.Query().Get("environment") != "staging" {
						t.Errorf("unscoped release read: %s", r.URL)
					}
					_ = json.NewEncoder(w).Encode(api.AppReleaseReview{AppID: "app-1", Scope: "staging", ProjectID: "proj-1",
						EnvironmentID: "env-1", LatestDeploymentID: private, ServingDeploymentIDs: []string{"serving-1"}})
				case "/v1/orgs/acme/postgres/databases/db-1":
					_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabase{ID: "db-1", Name: "orders", State: "ready",
						Health: &api.ManagedPostgresHealth{Enabled: true, Fresh: tc.fresh, Status: "healthy", ComputeState: "suspended",
							CheckedAt: end.Format(time.RFC3339Nano), LastErrorCode: private}})
				case "/v1/orgs/acme/postgres/databases/db-1/activity":
					since, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
					if err != nil {
						t.Errorf("activity since: %v", err)
					}
					_ = json.NewEncoder(w).Encode(api.ManagedPostgresActivity{DatabaseID: "db-1", Since: since, Until: end,
						Starts: 1, ComputeStarts: []api.ManagedPostgresActivityComputeStart{{StartedAt: since.Add(time.Minute), Detail: private, AppSlug: private}}})
				case "/v1/postgres/databases/db-1/connection-budget":
					// Older APIs can omit the optional budget endpoint.
					w.WriteHeader(http.StatusNotFound)
				case "/v1/apps/checkout/debug/dependencies":
					if !tc.allowDiagnostics || r.URL.Query().Get("since") != "30m0s" {
						t.Errorf("unexpected dependency read: %s", r.URL)
					}
					out := api.DebugDependencyLatencyResponse{AppID: "app-1", Complete: true,
						WindowStart: end.Add(-30 * time.Minute).Format(time.RFC3339Nano), WindowEnd: end.Format(time.RFC3339Nano)}
					if tc.spans {
						out.SpanSamples = 20
						var incidentErrors int64
						if tc.regress {
							incidentErrors = 2
						}
						out.Dependencies = []api.DebugDependencyLatencyItem{{Kind: "redis", Calls: 15, Regression: true},
							{Kind: "postgresql", Name: private, TopErrorType: private, Calls: 20, ErrorCalls: incidentErrors, P95MS: 200, Regression: tc.regress,
								Queries: []api.DebugDependencyQueryItem{{Pattern: private}}}}
					}
					_ = json.NewEncoder(w).Encode(out)
				default:
					t.Errorf("unexpected read %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer backend.Close()
			got := ReadIncident(t.Context(), api.NewClient(backend.URL, "fixture"), target, 30*time.Minute, tc.allowDiagnostics)
			if got.Code != tc.wantCode || got.Database != "orders" || len(got.Release.ServingDeploymentIDs) != 1 ||
				got.Release.ServingDeploymentIDs[0] != "serving-1" || got.Activity.Starts == nil || *got.Activity.Starts != 1 ||
				len(got.Activity.RecentStarts) != 1 || got.Activity.Scope != "database_wide" || got.Dependencies.Scope != "app_wide" ||
				got.ConnectionBudget.Code != "connection_budget_unavailable" {
				t.Fatalf("unexpected incident: %+v", got)
			}
			if tc.spans && (len(got.Dependencies.Groups) != 1 || (got.Dependencies.Groups[0].ErrorCalls == 2) != tc.regress) {
				t.Fatalf("unexpected PostgreSQL projection: %+v", got.Dependencies)
			}
			if !tc.fresh && got.Health.Status != "stale" {
				t.Fatalf("health freshness was lost: %+v", got.Health)
			}
			raw, err := json.Marshal(got)
			if err != nil || strings.Contains(string(raw), private) {
				t.Fatalf("unsafe incident projection: %s (%v)", raw, err)
			}
		})
	}
}

func TestIncidentLockFindingPriority(t *testing.T) {
	for _, tc := range []struct {
		name         string
		db           Check
		dependencies IncidentDependencyGroup
		wantCode     string
		wantStatus   string
	}{
		{name: "healthy retained spans", wantCode: "lock_waits_observed", wantStatus: "attention"},
		{name: "pending operation", db: Check{Status: Pending, Code: "database_pending"}, wantCode: "database_pending", wantStatus: "inconclusive"},
		{name: "observed app regression", dependencies: IncidentDependencyGroup{LatencyRegression: true}, wantCode: "app_postgres_regression", wantStatus: "attention"},
		{name: "observed app errors", dependencies: IncidentDependencyGroup{ErrorCalls: 2}, wantCode: "app_postgres_errors_observed", wantStatus: "attention"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			observed := IncidentEvidence{Status: "observed"}
			pressure := &IncidentLivePressure{IncidentEvidence: observed, SampledAt: &now, Transactions: &IncidentLiveTransactions{LockWaits: 1}}
			pressure.LockFinding = projectIncidentLockFinding(pressure)
			report := IncidentReport{
				Health: IncidentHealth{IncidentEvidence: observed}, Release: IncidentRelease{IncidentEvidence: observed},
				Activity:     IncidentActivity{IncidentEvidence: observed},
				Dependencies: IncidentDependencies{IncidentEvidence: observed, Groups: []IncidentDependencyGroup{tc.dependencies}},
				LivePressure: pressure,
			}
			report.summarize(tc.db)
			if report.Code != tc.wantCode || report.Status != tc.wantStatus || report.LivePressure.LockFinding == nil ||
				report.LivePressure.LockFinding.Code != "lock_waits_observed" {
				t.Fatalf("unexpected assessment: %+v", report)
			}
		})
	}
}

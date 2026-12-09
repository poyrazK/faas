package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestPostgresIncidentAndCapacityKeepSeparateDiagnosticConsent(t *testing.T) {
	fixture := &queryFixture{operationFixture: &operationFixture{base: newLocalFixture(t, true, "release-base"), revision: 1, values: map[string]string{}}}
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const dbPath = "/v1/postgres/databases/" + databaseID
	var dependencies, health, budgetReads, pressureReads, sessionReads atomic.Int32
	backendStart := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			appID := fixture.base.app.ID
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "b-1", DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"}}}})
		case dbPath + "/connection-budget":
			budgetReads.Add(1)
			now := time.Now().UTC()
			capacity := int64(8)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: databaseID, DatabaseName: "orders", State: "within_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{ControlHeadroom: 1, ModeledPeakConnections: 1},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &capacity}, Reasons: []string{}})
		case dbPath:
			health.Add(1)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabase{ID: databaseID, Name: "orders", State: "ready"})
		case dbPath + "/diagnostics":
			pressureReads.Add(1)
			blockerAge := int64(8000)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDiagnostics{DatabaseID: databaseID, Diagnostics: dbguest.Diagnostics{
				State: dbguest.DiagnosticsAvailable, Sample: &dbguest.ActivitySample{
					SampledAt: time.Now().UTC(), Connections: 3, ConnectionLimit: 8, LockWaits: 1,
					BlockedSessions: []dbguest.LockWait{{PID: 123, BlockingPIDs: []int32{456}}},
					BlockerSessions: []dbguest.LockBlockerSession{
						{PID: 456, State: "idle in transaction", TransactionAgeMS: &blockerAge,
							ApplicationName: "checkout-worker", WaitEventType: "Client", WaitEvent: "ClientRead", BackendStart: &backendStart},
					},
				},
			}})
		case dbPath + "/sessions":
			sessionReads.Add(1)
			if r.URL.Query().Get("pid") != "456" || r.URL.Query().Get("backend_start") != backendStart.Format(time.RFC3339Nano) {
				t.Errorf("unexpected session lookup scope: %s", r.URL)
			}
			now := time.Now().UTC()
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresSessions{DatabaseID: databaseID, Sessions: dbguest.Sessions{State: dbguest.DiagnosticsAvailable},
				Lookup: &api.ManagedPostgresSessionLookup{PID: 456, Status: api.PostgresSessionFound, SampledAt: &now,
					Session: &dbguest.SessionRow{PID: 456, State: "idle in transaction", BackendStart: &backendStart}}})
		case dbPath + "/activity":
			since, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresActivity{DatabaseID: databaseID, Since: since, Until: time.Now()})
		case "/v1/apps/alpha/release-review":
			_ = json.NewEncoder(w).Encode(api.AppReleaseReview{AppID: fixture.base.app.ID, Scope: api.DefaultEnvScope, ServingDeploymentIDs: []string{"release-base"}})
		case "/v1/apps/alpha/debug/dependencies":
			dependencies.Add(1)
			end := time.Now().UTC()
			_ = json.NewEncoder(w).Encode(api.DebugDependencyLatencyResponse{AppID: fixture.base.app.ID, Complete: true,
				WindowStart: end.Add(-30 * time.Minute).Format(time.RFC3339Nano), WindowEnd: end.Format(time.RFC3339Nano)})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	args := postgresIncidentArgs{App: "alpha", Database: "orders"}
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
		Capabilities: []string{api.ScopeManagedPostgresRead}, Environments: &EnvironmentConsent{}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	report := callTool(t, ctx, client, postgresIncidentTool, args, false)
	var budget struct {
		Headroom int64 `json:"headroom_connections"`
	}
	if err := json.Unmarshal(report["connection_budget"], &budget); err != nil || budget.Headroom != 7 ||
		report["promotion_queries"] != nil || report["live_pressure"] != nil || pressureReads.Load() != 0 ||
		string(report["code"]) != `"app_diagnostics_access_required"` || health.Load() != 1 || dependencies.Load() != 0 || budgetReads.Load() != 1 {
		t.Fatalf("unexpected restricted report: %v", report)
	}
	unbound := args
	unbound.Database = "unbound"
	callTool(t, ctx, client, postgresIncidentTool, unbound, true)
	if health.Load() != 1 || dependencies.Load() != 0 || budgetReads.Load() != 1 {
		t.Fatal("an unbound database reached incident evidence routes")
	}

	capacity := postgresCapacityArgs{App: "alpha", Database: "orders", ExtraInstances: 2, PoolMax: 5}
	preview := callTool(t, ctx, client, postgresCapacityTool, capacity, false)
	if string(preview["status"]) != `"over_budget"` || string(preview["shortfall_connections"]) != "3" ||
		health.Load() != 1 || dependencies.Load() != 0 || budgetReads.Load() != 2 {
		t.Fatalf("unexpected capacity preview: %v", preview)
	}
	capacity.Database = "unbound"
	callTool(t, ctx, client, postgresCapacityTool, capacity, true)
	if budgetReads.Load() != 2 {
		t.Fatal("an unbound database reached the budget route")
	}

	opts.Environments = &EnvironmentConsent{RequestReadApps: map[string]string{"alpha": fixture.base.app.ID}}
	client, ctx = connectSelectedTestServer(t, backend, opts, "2026-07-28")
	report = callTool(t, ctx, client, postgresIncidentTool, args, false)
	if string(report["code"]) != `"no_retained_postgres_spans"` || health.Load() != 2 || dependencies.Load() != 1 {
		t.Fatalf("unexpected consented report: %v", report)
	}

	args.LivePressure = true
	report = callTool(t, ctx, client, postgresIncidentTool, args, false)
	var pressure postgresdiagnosis.IncidentLivePressure
	if err := json.Unmarshal(report["live_pressure"], &pressure); err != nil || pressure.Status != "observed" ||
		pressure.Transactions == nil || pressure.Transactions.LockWaits != 1 ||
		pressureReads.Load() != 1 || strings.Contains(string(report["live_pressure"]), "blocked_sessions") || pressure.LockDetails != nil ||
		pressure.LockFinding == nil || pressure.LockFinding.Code != "lock_waits_observed" ||
		string(report["code"]) != `"lock_waits_observed"` || string(report["next_action"]) != `"collect_lock_details"` {
		t.Fatalf("unexpected live pressure: %s (%v)", report["live_pressure"], err)
	}

	collect := incidentLockFindingFromResult(t, report)
	wantCall := postgresIncidentCall{Tool: postgresIncidentTool,
		Arguments: postgresIncidentFollowUpArgs{postgresIncidentArgs: postgresIncidentArgs{App: "alpha", Database: databaseID, LockDetails: true}}}
	if collect.FollowUp == nil || *collect.FollowUp != wantCall {
		t.Fatalf("collect lock details did not provide an exact follow-up: %s", report["live_pressure"])
	}
	report = callTool(t, ctx, client, collect.FollowUp.Tool, collect.FollowUp.Arguments, false)
	pressure = postgresdiagnosis.IncidentLivePressure{}
	if err := json.Unmarshal(report["live_pressure"], &pressure); err != nil || pressure.Status != "observed" ||
		pressure.LockDetails == nil || pressure.LockDetails.TotalWaiters != 1 || pressure.LockDetails.Truncated ||
		len(pressure.LockDetails.Blockers) != 1 || pressure.LockDetails.Blockers[0].PID != 456 ||
		len(pressure.LockDetails.Blockers[0].WaiterPIDs) != 1 || pressure.LockDetails.Blockers[0].WaiterPIDs[0] != 123 ||
		pressureReads.Load() != 2 {
		t.Fatalf("unexpected opt-in lock details: %s (%v)", report["live_pressure"], err)
	}
	session := pressure.LockDetails.Blockers[0].Session
	if session.Status != "observed" || session.State != "idle in transaction" ||
		session.TransactionAgeMS == nil || *session.TransactionAgeMS != 8000 ||
		session.WaitingOnLock == nil || *session.WaitingOnLock ||
		session.ApplicationName != "checkout-worker" || session.WaitEventType != "Client" || session.WaitEvent != "ClientRead" {
		t.Fatalf("unexpected blocker context: %+v", session)
	}
	locks := pressure.LockDetails
	if len(locks.RootBlockers) != 1 || locks.RootBlockers[0].PID != 456 ||
		!slices.Equal(locks.RootBlockers[0].WaiterPIDs, []int32{123}) ||
		!slices.Equal(locks.RootBlockers[0].ExampleChain, []int32{123, 456}) ||
		locks.UnresolvedWaiters == nil || len(locks.UnresolvedWaiters) != 0 {
		t.Fatalf("unexpected lock chains: %s", report["live_pressure"])
	}
	finding := pressure.LockFinding
	if finding == nil || finding.Code != "lock_waits_observed" || string(report["next_action"]) != `"inspect_root_blocker"` ||
		finding.NextAction != "inspect_root_blocker" || pressure.SampledAt == nil || !finding.SampledAt.Equal(*pressure.SampledAt) ||
		!slices.Equal(finding.EvidenceRefs, []string{"/live_pressure/transactions/lock_waits", "/live_pressure/lock_details/root_blockers/0"}) {
		t.Fatalf("unexpected lock finding: %s", report["live_pressure"])
	}
	sessionCall := incidentLockFindingFromResult(t, report).FollowUp
	if sessionCall == nil || sessionCall.Tool != postgresSessionTool || sessionCall.Arguments.PID != 456 ||
		sessionCall.Arguments.Database != databaseID || sessionCall.Arguments.App != "alpha" ||
		sessionCall.Arguments.BackendStart == nil || !sessionCall.Arguments.BackendStart.Equal(backendStart) {
		t.Fatalf("root inspection did not pin the observed session: %s", report["live_pressure"])
	}
	lookup := callTool(t, ctx, client, sessionCall.Tool, sessionCall.Arguments, false)
	var inspected api.ManagedPostgresSessionLookup
	if err := json.Unmarshal(lookup["lookup"], &inspected); err != nil || inspected.Status != api.PostgresSessionFound ||
		inspected.Session == nil || inspected.Session.PID != 456 || lookup["sample"] != nil || sessionReads.Load() != 1 {
		t.Fatalf("unexpected session lookup: %v (%v)", lookup, err)
	}

	opts.AllowedApps = map[string]string{"alpha": fixture.base.app.ID}
	client, ctx = connectSelectedTestServer(t, backend, opts, "2026-07-28")
	rejected := callTool(t, ctx, client, collect.FollowUp.Tool, collect.FollowUp.Arguments, true)
	if string(rejected["code"]) != `"app_access_denied"` || pressureReads.Load() != 2 {
		t.Fatalf("app-limited connection reached database-wide diagnostics: %v", rejected)
	}
	rejected = callTool(t, ctx, client, sessionCall.Tool, sessionCall.Arguments, true)
	if string(rejected["code"]) != `"app_access_denied"` || sessionReads.Load() != 1 {
		t.Fatalf("app-limited connection reached targeted session diagnostics: %v", rejected)
	}
}

func incidentLockFindingFromResult(t *testing.T, result map[string]json.RawMessage) *postgresIncidentLockFinding {
	t.Helper()
	var pressure postgresIncidentLivePressure
	if err := json.Unmarshal(result["live_pressure"], &pressure); err != nil || pressure.LockFinding == nil {
		t.Fatalf("missing lock finding: %s (%v)", result["live_pressure"], err)
	}
	return pressure.LockFinding
}

func TestPostgresIncidentPromotion(t *testing.T) {
	const promotionID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const databaseID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const previousID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const activeID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	const projectPath = "/v1/projects/shop/environments/production"
	const queryPath = "/v1/postgres/databases/" + databaseID + "/query-insights"
	for _, tc := range []struct {
		name, code                 string
		promotionReads, queryReads int32
		isError, latest            bool
		lockResample               bool
	}{
		{name: "compared", code: "promotion_query_windows_compared", promotionReads: 1, queryReads: 2},
		{name: "waiting", code: "waiting_for_samples", promotionReads: 1},
		{name: "lock resample alongside promotion", code: "waiting_for_samples", promotionReads: 1, lockResample: true},
		{name: "latest waiting", code: "waiting_for_samples", promotionReads: 1, latest: true},
		{name: "latest missing", code: "promotion_not_found", latest: true},
		{name: "latest release moved", code: "release_changed_again", promotionReads: 1, latest: true},
		{name: "app-only", code: "app_access_denied", isError: true},
		{name: "latest app-only", code: "app_access_denied", isError: true, latest: true},
		{name: "no source consent", code: "environment_access_denied", promotionReads: 1, isError: true},
		{name: "latest no source consent", code: "environment_access_denied", promotionReads: 1, isError: true, latest: true},
		{name: "source changed", code: "environment_access_denied", promotionReads: 1, queryReads: 2, isError: true},
		{name: "query access denied", code: "query_window_unavailable", promotionReads: 1, queryReads: 1},
		{name: "unbound database", code: "database_not_bound", isError: true},
		{name: "invalid promotion", code: "invalid_argument", isError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &environmentFixture{projectID: "project-one", productionID: "env-production", stagingID: "env-staging", appID: "app-one"}
			cutover := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
			if tc.code == "waiting_for_samples" {
				cutover = cutover.Add(55 * time.Minute)
			}
			verified := cutover.Add(time.Minute)
			bootAt := cutover.Add(-3 * time.Hour)
			expires := cutover.Add(time.Hour)
			previous := api.ProjectReleaseSetResponse{ID: previousID, ProjectID: fixture.projectID, Environment: "production",
				CreatedAt: cutover.Add(-time.Hour), ExpiresAt: &expires, TTLSeconds: 3600,
				Members: []api.ProjectReleaseSetMemberResponse{{AppID: fixture.appID, DeploymentID: "previous"}}}
			active := api.ProjectReleaseSetResponse{ID: activeID, ProjectID: fixture.projectID, Environment: "production",
				CreatedAt: cutover.Add(-time.Second), Active: true,
				Members: []api.ProjectReleaseSetMemberResponse{{AppID: fixture.appID, DeploymentID: "active"}}}
			var promotionReads, insightsReads, activeReads, pressureReads atomic.Int32
			var unbound atomic.Bool
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("incident attempted a write: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				var body any
				switch r.URL.Path {
				case "/v1/apps/alpha/resource-inventory":
					items := []api.AppResourceInventoryItem{{ID: databaseID, AppID: fixture.appID, Scope: "production", Name: "orders",
						State: "ready", Region: "test", PostgresMajor: 17,
						Binding: &api.AppResourceInventoryBinding{ID: "binding-one", DatabaseID: databaseID, AppID: fixture.appID, Scope: "production",
							State: "ready", Access: "read_write", EnvironmentKey: "DATABASE_URL"}}}
					if tc.lockResample {
						const otherID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
						collision := api.AppResourceInventoryItem{ID: otherID, AppID: fixture.appID, Scope: "production", Name: databaseID,
							State: "ready", Region: "test", PostgresMajor: 17,
							Binding: &api.AppResourceInventoryBinding{ID: "binding-two", DatabaseID: otherID, AppID: fixture.appID, Scope: "production",
								State: "ready", Access: "read_write", EnvironmentKey: "OTHER_DATABASE_URL"}}
						if unbound.Load() {
							items = []api.AppResourceInventoryItem{collision}
						} else {
							items = append([]api.AppResourceInventoryItem{collision}, items...)
						}
					}
					body = api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: fixture.appID, Scope: "production", ProjectID: fixture.projectID,
						EnvironmentID: fixture.productionID, Kind: "databases", Limit: 100, Total: int64(len(items)), GeneratedAt: time.Now(), Items: items}
				case "/v1/postgres/databases/" + databaseID:
					if !tc.lockResample {
						fixture.serve(w, r)
						return
					}
					body = api.ManagedPostgresDatabase{ID: databaseID, Name: "orders", State: "updating"}
				case "/v1/postgres/databases/" + databaseID + "/diagnostics":
					pressureReads.Add(1)
					body = api.ManagedPostgresDiagnostics{DatabaseID: databaseID, Diagnostics: dbguest.Diagnostics{
						State: dbguest.DiagnosticsAvailable, Sample: &dbguest.ActivitySample{
							SampledAt: time.Now().UTC(), ConnectionLimit: 8, LockWaits: 2,
							BlockedSessions: []dbguest.LockWait{{PID: 123, BlockingPIDs: []int32{456}}},
						},
					}}
				case "/v1/projects/shop/environments/staging":
					id := fixture.stagingID
					if tc.name == "source changed" && insightsReads.Load() != 0 {
						id = "env-recreated"
					}
					body = api.ProjectEnvironmentResponse{ID: id, ProjectID: fixture.projectID, Slug: "staging"}
				case projectPath + "/promotions/" + promotionID:
					promotionReads.Add(1)
					body = api.ProjectEnvironmentPromotionStatusResponse{PromotionID: promotionID, ProjectSlug: "shop", ToEnvironment: "production",
						FromEnvironment: "staging", Status: "succeeded", VerificationStatus: "verified",
						CreatedAt: cutover.Add(-time.Minute).Format(time.RFC3339), CompletedAt: verified.Format(time.RFC3339),
						ReleaseGraph: &api.ProjectEnvironmentPromotionReleaseGraphResponse{TargetReleaseSetID: activeID, PreviousTargetReleaseSetID: previousID}}
				case projectPath + "/promotions":
					items := []api.ProjectEnvironmentPromotionSummaryResponse{}
					if tc.name != "latest missing" {
						items = append(items, api.ProjectEnvironmentPromotionSummaryResponse{PromotionID: promotionID, ProjectSlug: "shop",
							ToEnvironment: "production", FromEnvironment: "staging", Status: "succeeded", VerificationStatus: "verified"})
					}
					body = api.ProjectEnvironmentPromotionListResponse{Items: items}
				case projectPath + "/release-sets/" + previousID:
					body = previous
				case projectPath + "/release-sets/active":
					current := active
					if activeReads.Add(1) > 1 && tc.name == "latest release moved" {
						current.ID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
					}
					body = current
				case projectPath + "/release-sets":
					body = api.ProjectReleaseSetListResponse{Items: []api.ProjectReleaseSetResponse{active, previous}}
				case queryPath:
					insightsReads.Add(1)
					if tc.name == "query access denied" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					from, fromErr := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
					to, toErr := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
					isBefore := from.Equal(cutover.Add(-30*time.Minute)) && to.Equal(cutover)
					isAfter := from.Equal(verified) && to.Equal(verified.Add(30*time.Minute))
					if fromErr != nil || toErr != nil || !(isBefore || isAfter) {
						t.Errorf("unexpected query window: %s", r.URL)
					}
					boots := 1
					execMS := 1000.0
					if isAfter {
						execMS = 2000
					}
					body = api.ManagedPostgresQueryInsights{DatabaseID: databaseID, Enabled: true, Since: from, Until: &to, ObservedBoots: &boots,
						ObservedThrough: &to, ObservedSeconds: int64((30 * time.Minute).Seconds()),
						Queries: []api.ManagedPostgresQueryInsight{{QueryID: "1", BootAt: bootAt, Calls: 100, TotalExecutionMS: execMS}}}
				default:
					fixture.serve(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(body)
			}))
			t.Cleanup(backend.Close)
			opts := environmentTestOptions(backend, false)
			opts.Toolsets = []string{ToolsetDiagnose}
			opts.Capabilities = []string{api.ScopeManagedPostgresRead}
			if tc.code != "app_access_denied" {
				opts.AllowedApps = nil
			}
			if tc.name == "no source consent" || tc.name == "latest no source consent" {
				delete(opts.Environments.Named, "shop/staging")
			}
			args := postgresIncidentArgs{App: "alpha", Project: "shop", Environment: "production", Database: "orders", PromotionID: promotionID}
			if tc.lockResample {
				args.LockDetails, args.Since = true, "45m"
			}
			if tc.latest {
				args.PromotionID = "latest"
			}
			switch tc.name {
			case "unbound database":
				args.Database = "other"
			case "invalid promotion":
				args.PromotionID = "not-a-promotion"
			}
			client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
			report := callTool(t, ctx, client, postgresIncidentTool, args, tc.isError)
			if promotionReads.Load() != tc.promotionReads || insightsReads.Load() != tc.queryReads {
				t.Fatalf("promotion reads = %d, insights reads = %d", promotionReads.Load(), insightsReads.Load())
			}
			if tc.isError {
				if string(report["code"]) != `"`+tc.code+`"` || report["promotion_queries"] != nil {
					t.Fatalf("unexpected error: %s", report)
				}
				return
			}
			var impact struct {
				postgresdiagnosis.PromotionQueryImpact
				RetryArguments *postgresIncidentArgs `json:"retry_arguments"`
			}
			if err := json.Unmarshal(report["promotion_queries"], &impact); err != nil {
				t.Fatal(err)
			}
			wantID := promotionID
			if tc.name == "latest missing" {
				wantID = ""
			}
			wantHeadline := `"app_diagnostics_access_required"`
			if tc.lockResample {
				wantHeadline = `"database_pending"`
			}
			if impact.Code != tc.code || impact.PromotionID != wantID || impact.Scope != "database_wide" ||
				string(report["code"]) != wantHeadline {
				t.Fatalf("unexpected report: %s", report)
			}
			switch tc.code {
			case "waiting_for_samples":
				retry := args
				retry.Database, retry.PromotionID = databaseID, promotionID
				if impact.Comparison != nil || impact.RetryAt == nil || !impact.RetryAt.Equal(verified.Add(30*time.Minute)) ||
					impact.RetryArguments == nil || *impact.RetryArguments != retry {
					t.Fatalf("unexpected pending comparison: %s", report["promotion_queries"])
				}
			case "promotion_query_windows_compared":
				if impact.RetryAt != nil || impact.Comparison == nil || len(impact.Comparison.Queries) != 1 ||
					impact.Comparison.Queries[0].Verdict != "slower" {
					t.Fatalf("unexpected query comparison: %s", report["promotion_queries"])
				}
			default:
				if impact.Comparison != nil || impact.RetryAt != nil || impact.RetryArguments != nil {
					t.Fatalf("unexpected query evidence: %s", report["promotion_queries"])
				}
			}
			if tc.lockResample {
				finding := incidentLockFindingFromResult(t, report)
				wantArgs := args
				wantArgs.Database, wantArgs.PromotionID = databaseID, ""
				if finding.NextAction != "resample_lock_details" || finding.FollowUp == nil ||
					finding.FollowUp.Tool != postgresIncidentTool || finding.FollowUp.Arguments.postgresIncidentArgs != wantArgs {
					t.Fatalf("resample did not pin the named database scope: %s", report["live_pressure"])
				}
				replay := callTool(t, ctx, client, finding.FollowUp.Tool, finding.FollowUp.Arguments, false)
				if string(replay["database_id"]) != `"`+databaseID+`"` || replay["promotion_queries"] != nil ||
					incidentLockFindingFromResult(t, replay).NextAction != "resample_lock_details" ||
					pressureReads.Load() != 2 || promotionReads.Load() != 1 {
					t.Fatalf("follow-up read the wrong target or repeated promotion work: %v", replay)
				}
				unbound.Store(true)
				rejected := callTool(t, ctx, client, finding.FollowUp.Tool, finding.FollowUp.Arguments, true)
				if string(rejected["code"]) != `"database_not_bound"` || pressureReads.Load() != 2 {
					t.Fatalf("follow-up reached a database after its binding was removed: %v", rejected)
				}
			}
		})
	}
}

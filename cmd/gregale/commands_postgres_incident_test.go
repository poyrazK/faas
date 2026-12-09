package main

import (
	"bytes"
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

func TestPostgresIncidentCommand(t *testing.T) {
	const id = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const promotionID = "f89feda6-8ff5-44fa-b7b0-39cb8007448f"
	const latestID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const previousID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const activeID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const envPath = "/v1/projects/shop/environments/production"
	const dbPath = "/v1/postgres/databases/" + id
	cutover := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	expires := cutover.Add(time.Hour)
	member := []api.ProjectReleaseSetMemberResponse{{AppID: "app-1", DeploymentID: "release-1"}}
	var pressureReads atomic.Int32
	var databaseHeld atomic.Bool
	databaseHeld.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var response any
		switch r.URL.Path {
		case "/v1/apps/checkout":
			response = api.AppResponse{ID: "app-1", Slug: "checkout", ProjectID: "project-1"}
		case dbPath + "/bindings":
			response = api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{
				{ID: "binding-1", AppID: "app-1", DatabaseID: id, Scope: "default", State: "ready"},
				{ID: "binding-2", AppID: "app-1", DatabaseID: id, Scope: "production", State: "ready"},
			}}
		case dbPath:
			database := api.ManagedPostgresDatabase{ID: id, Name: "orders", State: "ready"}
			if databaseHeld.Load() {
				database.Hold = api.ManagedPostgresHoldComputeCeiling
			}
			response = database
		case dbPath + "/diagnostics":
			pressureReads.Add(1)
			blockerAge := int64(8000)
			response = api.ManagedPostgresDiagnostics{DatabaseID: id, Diagnostics: dbguest.Diagnostics{
				State: dbguest.DiagnosticsAvailable, Sample: &dbguest.ActivitySample{
					SampledAt: cutover.Add(5 * time.Minute), Connections: 12, ConnectionLimit: 12,
					LockWaits: 3, IdleInTransaction: 1, OldestIdleTransactionMS: 1500,
					BlockedSessions: []dbguest.LockWait{
						{PID: 101, BlockingPIDs: []int32{100}},
						{PID: 100, BlockingPIDs: []int32{789, 790, 0}},
					},
					BlockerSessions: []dbguest.LockBlockerSession{
						{PID: 100, State: "active", WaitingOnLock: true,
							ApplicationName: "migration\n\x1b", WaitEventType: "Lock", WaitEvent: "transactionid"},
						{PID: 789, State: "idle in transaction", TransactionAgeMS: &blockerAge,
							ApplicationName: "checkout-worker", WaitEventType: "Client", WaitEvent: "ClientRead"},
					},
				},
			}}
		case dbPath + "/connection-budget":
			now := time.Now().UTC()
			capacity := int64(8)
			response = api.ManagedPostgresConnectionBudget{Version: 1, DatabaseID: id, DatabaseName: "orders", State: "over_budget",
				Model: "canonical_runtime_pools", CheckedAt: now.Format(time.RFC3339Nano), ExpiresAt: now.Add(25 * time.Second).Format(time.RFC3339Nano),
				Demand:   api.ConnectionBudgetDemand{DataAPIWakeEstimate: 9, ControlHeadroom: 1, ModeledPeakConnections: 10},
				Capacity: api.ConnectionBudgetCapacity{State: "verified", UsableConnections: &capacity}, Reasons: []string{}}
		case dbPath + "/activity":
			since, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
			if err != nil {
				t.Errorf("invalid since: %v", err)
			}
			response = api.ManagedPostgresActivity{DatabaseID: id, Since: since, Until: time.Now()}
		case "/v1/apps/checkout/release-review":
			response = api.AppReleaseReview{AppID: "app-1", Scope: r.URL.Query().Get("environment"), ProjectID: "project-1", ServingDeploymentIDs: []string{"release-1"}}
		case "/v1/projects":
			response = []api.ProjectSummaryResponse{{ID: "project-1", Slug: "shop"}}
		case envPath + "/promotions/" + promotionID:
			response = api.ProjectEnvironmentPromotionStatusResponse{
				PromotionID: promotionID, ProjectSlug: "shop", ToEnvironment: "production", Status: "running",
			}
		case envPath + "/promotions":
			response = api.ProjectEnvironmentPromotionListResponse{Items: []api.ProjectEnvironmentPromotionSummaryResponse{
				{PromotionID: latestID, ProjectSlug: "shop", ToEnvironment: "production", FromEnvironment: "staging", Status: "succeeded", VerificationStatus: "verified"},
			}}
		case envPath + "/promotions/" + latestID:
			response = api.ProjectEnvironmentPromotionStatusResponse{PromotionID: latestID, ProjectSlug: "shop", ToEnvironment: "production",
				FromEnvironment: "staging", Status: "succeeded", VerificationStatus: "verified",
				CreatedAt: cutover.Add(-time.Minute).Format(time.RFC3339), CompletedAt: cutover.Format(time.RFC3339),
				ReleaseGraph: &api.ProjectEnvironmentPromotionReleaseGraphResponse{TargetReleaseSetID: activeID, PreviousTargetReleaseSetID: previousID}}
		case envPath + "/release-sets/active":
			response = api.ProjectReleaseSetResponse{ID: activeID, ProjectID: "project-1", Environment: "production", Active: true,
				CreatedAt: cutover.Add(-time.Second), Members: member}
		case envPath + "/release-sets/" + previousID:
			response = api.ProjectReleaseSetResponse{ID: previousID, ProjectID: "project-1", Environment: "production",
				CreatedAt: cutover.Add(-time.Hour), ExpiresAt: &expires, TTLSeconds: 3600, Members: member}
		case "/v1/apps/checkout/debug/dependencies":
			w.WriteHeader(http.StatusForbidden)
			return
		default:
			t.Errorf("unexpected read %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	if exit := run([]string{"--json", "postgres", "incident", id, "--app", "checkout", "--scope", "default", "--since", "30m"}); exit != 0 {
		t.Fatalf("incident command exited %d: %s", exit, &out)
	}
	var got postgresdiagnosis.IncidentReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != "attention" ||
		got.Code != "compute_ceiling" || got.NextAction != "review_usage" || got.Dependencies.Status != "unavailable" || got.Release.Status != "observed" {
		t.Fatalf("unexpected incident report: %s (%v)", &out, err)
	}
	if got.ConnectionBudget.Code != "connection_budget_exceeded" || got.ConnectionBudget.HeadroomConnections == nil ||
		*got.ConnectionBudget.HeadroomConnections != -2 || got.ConnectionBudget.ExpiresAt == nil {
		t.Fatalf("unexpected budget: %+v", got.ConnectionBudget)
	}
	if got.PromotionQueries != nil || got.LivePressure != nil || pressureReads.Load() != 0 {
		t.Fatalf("unrequested optional incident sources: %+v", got)
	}
	out.Reset()
	renderPostgresIncident(&out, got)
	for _, want := range []string{"modeled peak 10, qualified usable capacity 8", "Connection headroom -2", "expires "} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}

	out.Reset()
	if exit := run([]string{"--json", "postgres", "incident", id, "--app", "checkout", "--scope", "production", "--promotion", promotionID, "--live-pressure"}); exit != 0 {
		t.Fatalf("incident command exited %d: %s", exit, &out)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.PromotionQueries == nil ||
		got.PromotionQueries.PromotionID != promotionID || got.PromotionQueries.Code != "cutover_unverified" {
		t.Fatalf("missing requested promotion query evidence: %s (%v)", &out, err)
	}
	pressure := got.LivePressure
	if pressure == nil || pressure.Status != "observed" || pressureReads.Load() != 1 ||
		pressure.Connections == nil || pressure.Connections.Scope != "primary_instance" ||
		pressure.Transactions == nil || pressure.Transactions.Scope != "database_wide" || pressure.Transactions.LockWaits != 3 ||
		pressure.LockDetails != nil || pressure.LockFinding == nil || pressure.LockFinding.NextAction != "collect_lock_details" ||
		got.Code != "compute_ceiling" || got.NextAction != "review_usage" {
		t.Fatalf("missing requested live pressure: %s", &out)
	}
	out.Reset()
	renderPostgresIncident(&out, got)
	for _, want := range []string{
		"Primary connections: 12 / 12 ordinary slots", "Database lock waiters: 3", "Database sessions idle in transaction: 1 (oldest 1.5s)",
		"Lock finding (lock_waits_observed)", "Lock follow-up · Rerun the incident with lock details",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
	out.Reset()
	databaseHeld.Store(false)
	if exit := run([]string{"--json", "postgres", "incident", id, "--app", "checkout", "--scope", "production", "--promotion", "latest", "--lock-details"}); exit != 0 {
		t.Fatalf("incident command exited %d: %s", exit, &out)
	}
	got = postgresdiagnosis.IncidentReport{}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.PromotionQueries == nil ||
		got.PromotionQueries.PromotionID != latestID || got.PromotionQueries.Code != "waiting_for_samples" || got.PromotionQueries.RetryAt == nil {
		t.Fatalf("missing latest promotion and retry timestamp: %s (%v)", &out, err)
	}
	if got.LivePressure == nil || got.LivePressure.LockDetails == nil || !got.LivePressure.LockDetails.Truncated ||
		got.LivePressure.LockDetails.SampledWaiters != 2 || pressureReads.Load() != 2 {
		t.Fatalf("lock details did not reuse one live-pressure read: %s", &out)
	}
	locks := got.LivePressure.LockDetails
	if len(locks.RootBlockers) != 1 || locks.RootBlockers[0].PID != 789 ||
		!slices.Equal(locks.RootBlockers[0].WaiterPIDs, []int32{100, 101}) ||
		!slices.Equal(locks.RootBlockers[0].ExampleChain, []int32{101, 100, 789}) ||
		len(locks.UnresolvedWaiters) != 2 {
		t.Fatalf("unexpected lock chains: %s", &out)
	}
	blocker := slices.IndexFunc(locks.Blockers, func(blocker postgresdiagnosis.IncidentLockBlocker) bool { return blocker.PID == 789 })
	if blocker < 0 || locks.Blockers[blocker].Session.ApplicationName != "checkout-worker" ||
		locks.Blockers[blocker].Session.WaitEventType != "Client" || locks.Blockers[blocker].Session.WaitEvent != "ClientRead" {
		t.Fatalf("unexpected blocker session context: %s", &out)
	}
	finding := got.LivePressure.LockFinding
	if finding == nil || got.Status != "attention" || got.Code != "lock_waits_observed" ||
		got.NextAction != "resample_lock_details" || got.NextAction != finding.NextAction ||
		!finding.SampledAt.Equal(cutover.Add(5*time.Minute)) ||
		!slices.Contains(finding.EvidenceRefs, "/live_pressure/lock_details/root_blockers/0") ||
		!slices.Contains(finding.EvidenceRefs, "/live_pressure/lock_details/unresolved_waiters") {
		t.Fatalf("unexpected lock finding: %s", &out)
	}
	out.Reset()
	renderPostgresIncident(&out, got)
	if !strings.Contains(out.String(), "with --promotion "+latestID) {
		t.Fatalf("retry should use the resolved promotion: %s", &out)
	}
	for _, want := range []string{
		"Lock details: 2 of 3 waiters sampled (partial)",
		`Blocker PID 789, waiting PIDs [100] · idle in transaction, transaction age 8s, reported application "checkout-worker", wait event "Client/ClientRead"`,
		`Blocker PID 100, waiting PIDs [101] · active, reported application "migration\n\x1b", wait event "Lock/transactionid"`,
		"Blocker PID 790, waiting PIDs [100] · session details unavailable",
		"Prepared transactions, waiting PIDs [100]",
		`Root blocker PID 789, sampled waiters 2 · reported application "checkout-worker"`,
		"Example chain 101 → 100 → 789",
		"Unresolved chain for waiting PID 101 (missing blocker evidence, prepared transaction)",
		"attention (lock_waits_observed)",
		"PID 789 is an observed root for 2 of the sampled waiters.",
		"Next action: If contention continues, rerun the incident with lock details to refresh the sample.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
	if strings.ContainsRune(out.String(), '\x1b') {
		t.Fatalf("rendered an unescaped terminal control: %q", &out)
	}
}

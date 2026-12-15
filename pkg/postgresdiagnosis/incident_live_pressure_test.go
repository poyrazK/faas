package postgresdiagnosis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
)

func TestIncidentLivePressure(t *testing.T) {
	const path = "/v1/orgs/acme/postgres/databases/db-1/diagnostics"
	sampledAt := time.Now().UTC()
	emptySample := dbguest.ActivitySample{SampledAt: sampledAt, ConnectionLimit: 12}
	pressureSample := dbguest.ActivitySample{
		SampledAt: sampledAt, ConnectionLimit: 12, Connections: 12,
		LockWaits: 1, IdleInTransaction: 1, OldestIdleTransactionMS: 7500,
		BlockedSessions: []dbguest.LockWait{{PID: 123, BlockingPIDs: []int32{456}}},
	}
	for _, tc := range []struct {
		name, dbID, state, status, code string
		sample                          *dbguest.ActivitySample
		problem                         *api.Problem
	}{
		{name: "lock pressure", dbID: "db-1", state: "available", sample: &pressureSample, status: "observed", code: "live_pressure_observed"},
		{name: "observed zeroes", dbID: "db-1", state: "available", sample: &emptySample, status: "observed", code: "live_pressure_observed"},
		{name: "parked", dbID: "db-1", state: "parked", status: "parked", code: "database_parked"},
		{name: "unavailable", dbID: "db-1", state: "unavailable", status: "unavailable", code: "live_pressure_unavailable"},
		{name: "missing sample", dbID: "db-1", state: "available", status: "unavailable", code: "live_pressure_unavailable"},
		{name: "different database", dbID: "db-2", state: "available", sample: &pressureSample, status: "unavailable", code: "live_pressure_unavailable"},
		{name: "insufficient access", status: "unavailable", code: "live_pressure_access_required",
			problem: api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Forbidden", "fixture-private-diagnostics")},
		{name: "unsupported provider", status: "unavailable", code: "live_pressure_unsupported",
			problem: api.NewProblem(http.StatusUnprocessableEntity, "managed_postgres_unsupported", "Unsupported", "fixture-private-diagnostics")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != path || r.URL.RawQuery != "" {
					t.Errorf("unexpected diagnostics request %s %s", r.Method, r.URL)
				}
				if tc.problem != nil {
					api.WriteProblem(w, tc.problem)
					return
				}
				_ = json.NewEncoder(w).Encode(api.ManagedPostgresDiagnostics{
					DatabaseID: tc.dbID, Diagnostics: dbguest.Diagnostics{State: tc.state, Sample: tc.sample},
				})
			}))
			defer backend.Close()
			got := ReadIncidentLivePressure(t.Context(), api.NewClient(backend.URL, "fixture"),
				IncidentTarget{Organization: "acme", DatabaseID: "db-1"}, true)
			if got.Status != tc.status || got.Code != tc.code || got.Path != path {
				t.Fatalf("unexpected pressure status %+v", got)
			}
			if tc.status != "observed" {
				if got.SampledAt != nil || got.Connections != nil || got.Transactions != nil || got.LockDetails != nil || got.LockFinding != nil {
					t.Fatalf("missing evidence looked like observed data: %+v", got)
				}
				return
			}
			if got.SampledAt == nil || !got.SampledAt.Equal(sampledAt) ||
				got.LockDetails == nil || got.LockDetails.TotalWaiters != tc.sample.LockWaits ||
				got.LockDetails.SampledWaiters != len(tc.sample.BlockedSessions) ||
				got.Connections == nil || *got.Connections != (IncidentLiveConnections{"primary_instance", tc.sample.Connections, 12}) ||
				got.Transactions == nil || got.Transactions.Scope != "database_wide" ||
				got.Transactions.LockWaits != tc.sample.LockWaits || got.Transactions.IdleInTransaction != tc.sample.IdleInTransaction {
				t.Fatalf("unexpected live sample: %+v", got)
			}
			age := got.Transactions.OldestIdleTransactionMS
			if tc.sample.IdleInTransaction == 0 && age != nil ||
				tc.sample.IdleInTransaction > 0 && (age == nil || *age != tc.sample.OldestIdleTransactionMS) {
				t.Fatalf("unexpected idle transaction age: %+v", got.Transactions)
			}
			if tc.sample.LockWaits == 0 {
				if got.LockFinding != nil {
					t.Fatalf("zero lock waits produced a finding: %+v", got.LockFinding)
				}
			} else if got.LockFinding == nil || got.LockFinding.Code != "lock_waits_observed" ||
				got.LockFinding.NextAction != "resample_lock_details" || !got.LockFinding.SampledAt.Equal(sampledAt) {
				t.Fatalf("unexpected unresolved lock finding: %+v", got.LockFinding)
			}
		})
	}
}

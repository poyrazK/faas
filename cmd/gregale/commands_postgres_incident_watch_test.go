package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

func TestPostgresIncidentWatchTransitions(t *testing.T) {
	now := time.Now()
	observed := func(at time.Time, blockerPID int32, age int64) *postgresdiagnosis.IncidentLivePressure {
		pressure := &postgresdiagnosis.IncidentLivePressure{
			IncidentEvidence: postgresdiagnosis.IncidentEvidence{Status: "observed"},
			SampledAt:        &at,
			Transactions:     &postgresdiagnosis.IncidentLiveTransactions{},
		}
		if blockerPID > 0 {
			pressure.Transactions.LockWaits = 1
			pressure.LockDetails = &postgresdiagnosis.IncidentLockDetails{
				TotalWaiters: 1, SampledWaiters: 1,
				Blockers: []postgresdiagnosis.IncidentLockBlocker{{
					PID: blockerPID, WaiterPIDs: []int32{10},
					Session: postgresdiagnosis.IncidentLockSession{Status: "observed", TransactionAgeMS: &age},
				}},
			}
		}
		return pressure
	}
	unavailable := &postgresdiagnosis.IncidentLivePressure{
		IncidentEvidence: postgresdiagnosis.IncidentEvidence{Status: "unavailable", Code: "live_pressure_unavailable"},
	}
	parked := &postgresdiagnosis.IncidentLivePressure{
		IncidentEvidence: postgresdiagnosis.IncidentEvidence{Status: "parked", Code: "database_parked"},
	}
	samples := []*postgresdiagnosis.IncidentLivePressure{
		observed(now, 0, 0), observed(now, 20, 1000), observed(now.Add(time.Second), 20, 2000),
		unavailable, unavailable, observed(now, 20, 3000), observed(now, 30, 1000), unavailable, observed(now, 0, 0), parked,
	}
	target := postgresdiagnosis.IncidentTarget{App: "checkout", Scope: "production", DatabaseID: "db-1"}
	var polls int
	var kinds []string
	err := runPostgresIncidentWatch(t.Context(), target, 0, func(context.Context) *postgresdiagnosis.IncidentLivePressure {
		if polls >= len(samples) {
			t.Fatal("watch sampled past the parked observation")
		}
		pressure := samples[polls]
		polls++
		return pressure
	}, func(event postgresIncidentWatchEvent) error {
		kinds = append(kinds, event.Type)
		if event.Type == "sample_unavailable" && event.LivePressure.Transactions != nil {
			t.Errorf("unavailable event included stale lock counts: %+v", event)
		}
		return nil
	})
	want := []string{"snapshot", "lock_waits_started", "sample_unavailable", "sample_recovered",
		"lock_chain_changed", "sample_unavailable", "lock_waits_cleared", "database_parked"}
	if err != nil || !slices.Equal(kinds, want) || polls != len(samples) {
		t.Fatalf("watch emitted %v across %d polls, want %v (%v)", kinds, polls, want, err)
	}
}

func TestPostgresIncidentWatchStopsOnDeadlineAccessOrOutputError(t *testing.T) {
	unavailable := func(code string) *postgresdiagnosis.IncidentLivePressure {
		return &postgresdiagnosis.IncidentLivePressure{
			IncidentEvidence: postgresdiagnosis.IncidentEvidence{Status: "unavailable", Code: code},
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	err := runPostgresIncidentWatch(ctx, postgresdiagnosis.IncidentTarget{}, time.Hour, func(ctx context.Context) *postgresdiagnosis.IncidentLivePressure {
		<-ctx.Done()
		return unavailable("live_pressure_unavailable")
	}, func(event postgresIncidentWatchEvent) error {
		t.Fatal("watch emitted a sample after the deadline")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("watch deadline returned %v", err)
	}
	var events []string
	err = runPostgresIncidentWatch(t.Context(), postgresdiagnosis.IncidentTarget{}, time.Hour, func(context.Context) *postgresdiagnosis.IncidentLivePressure {
		return unavailable("live_pressure_access_required")
	}, func(event postgresIncidentWatchEvent) error {
		events = append(events, event.Type)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "account-wide") || !slices.Equal(events, []string{"sample_unavailable"}) {
		t.Fatalf("watch access failure returned %v after %v", err, events)
	}
	err = runPostgresIncidentWatch(t.Context(), postgresdiagnosis.IncidentTarget{}, time.Hour, func(context.Context) *postgresdiagnosis.IncidentLivePressure {
		return unavailable("live_pressure_unavailable")
	}, func(postgresIncidentWatchEvent) error {
		return io.ErrClosedPipe
	})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("watch output failure returned %v", err)
	}
}

func TestPostgresIncidentWatchCommand(t *testing.T) {
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const dbPath = "/v1/postgres/databases/" + databaseID
	var requests, polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var response any
		switch r.URL.Path {
		case "/v1/apps/checkout":
			response = api.AppResponse{ID: "app-1", Slug: "checkout"}
		case dbPath + "/bindings":
			response = api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{{
				ID: "binding-1", AppID: "app-1", DatabaseID: databaseID, Scope: "production", State: "ready",
			}}}
		case dbPath + "/diagnostics":
			diagnostics := dbguest.Diagnostics{State: dbguest.DiagnosticsAvailable, Sample: &dbguest.ActivitySample{
				SampledAt: time.Now().UTC(), ConnectionLimit: 12,
			}}
			switch polls.Add(1) {
			case 1:
				diagnostics.Sample.LockWaits = 1
				diagnostics.Sample.BlockedSessions = []dbguest.LockWait{{PID: 100, BlockingPIDs: []int32{200}}}
				diagnostics.Sample.BlockerSessions = []dbguest.LockBlockerSession{{PID: 200, State: "idle in transaction", ApplicationName: "checkout-worker"}}
			case 2:
				diagnostics = dbguest.Diagnostics{State: dbguest.DiagnosticsUnavailable}
			case 3:
			case 4:
				diagnostics = dbguest.Diagnostics{State: dbguest.DiagnosticsParked}
			default:
				t.Error("continued reading after the database parked")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			response = api.ManagedPostgresDiagnostics{DatabaseID: databaseID, Diagnostics: diagnostics}
		default:
			t.Errorf("unexpected watch read %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := osStdout
	osStdout = &stdout
	t.Cleanup(func() { osStdout = previous })
	args := []string{"--json", "postgres", "incident", databaseID, "--app", "checkout", "--scope", "production"}
	for _, flags := range [][]string{
		{"--interval", "1s"}, {"--watch", "--since", "5m"}, {"--watch", "--promotion", "latest"},
		{"--watch", "--interval", "100ms"}, {"--watch", "--timeout", "0s"}, {"--watch", "--timeout", "31m"},
	} {
		if exit := run(append(slices.Clone(args), flags...)); exit != 1 || requests.Load() != 0 {
			t.Fatalf("invalid watch flags %v exited %d after %d network requests", flags, exit, requests.Load())
		}
	}
	stdout.Reset()
	if exit := run(append(args, "--watch", "--interval", "1s", "--timeout", "10s")); exit != 0 || polls.Load() != 4 || requests.Load() != 6 {
		t.Fatalf("watch exited %d with %d diagnostics polls and %d requests: %s", exit, polls.Load(), requests.Load(), &stdout)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	want := []string{"snapshot", "sample_unavailable", "lock_waits_cleared", "database_parked"}
	if len(lines) != len(want) {
		t.Fatalf("watch did not emit one JSON object per event: %s", &stdout)
	}
	var human bytes.Buffer
	for i, line := range lines {
		var event postgresIncidentWatchEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil || event.SchemaVersion != 1 || event.Type != want[i] ||
			event.ObservedAt.IsZero() || event.DatabaseID != databaseID || event.App != "checkout" || event.Scope != "production" ||
			event.LivePressure == nil {
			t.Fatalf("unexpected watch event %s (%v)", line, err)
		}
		if err := renderPostgresIncidentWatchEvent(&human, event); err != nil {
			t.Fatal(err)
		}
	}
	for _, message := range []string{"Initial lock sample · 1 waiting", "reported application \"checkout-worker\"",
		"Live lock sample unavailable", "Lock waits cleared · 0 waiting", "Database parked. Watch ended."} {
		if !strings.Contains(human.String(), message) {
			t.Fatalf("missing %q in watch output %s", message, &human)
		}
	}
}

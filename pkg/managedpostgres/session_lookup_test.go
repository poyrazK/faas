package managedpostgres

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
)

func TestProjectSessionLookup(t *testing.T) {
	start := time.Now().UTC().Add(-time.Minute)
	later := start.Add(time.Second)
	sample := func(pid int32, rows ...dbguest.SessionRow) *dbguest.SessionSample {
		return &dbguest.SessionSample{SampledAt: time.Now().UTC(), SelectedPID: pid, Sessions: rows}
	}
	for _, tc := range []struct {
		name, state, want string
		sample            *dbguest.SessionSample
	}{
		{"matching backend", dbguest.DiagnosticsAvailable, api.PostgresSessionFound, sample(789, dbguest.SessionRow{PID: 789, BackendStart: &start, TargetID: "not-for-inspection"})},
		{"disconnected", dbguest.DiagnosticsAvailable, api.PostgresSessionGone, sample(789)},
		{"PID reused", dbguest.DiagnosticsAvailable, api.PostgresSessionPIDReused, sample(789, dbguest.SessionRow{PID: 789, BackendStart: &later})},
		{"older guest ignored selector", dbguest.DiagnosticsAvailable, api.PostgresSessionUnavailable, sample(0)},
		{"start unavailable", dbguest.DiagnosticsAvailable, api.PostgresSessionUnavailable, sample(789, dbguest.SessionRow{PID: 789})},
		{"other PID", dbguest.DiagnosticsAvailable, api.PostgresSessionUnavailable, sample(789, dbguest.SessionRow{PID: 790})},
		{"parked", dbguest.DiagnosticsParked, api.PostgresSessionParked, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := projectSessionLookup("db", 789, &start, dbguest.Sessions{State: tc.state, Sample: tc.sample})
			if got.Lookup == nil || got.Lookup.Status != tc.want || got.Lookup.PID != 789 || got.Sample != nil {
				t.Fatalf("unexpected lookup: %+v", got)
			}
			if tc.want == api.PostgresSessionFound {
				if got.Lookup.Session == nil || got.Lookup.Session.TargetID != "" {
					t.Fatalf("unexpected matching session: %+v", got.Lookup)
				}
			} else if got.Lookup.Session != nil {
				t.Fatalf("unexpected session details: %+v", got.Lookup)
			}
		})
	}
}

package postgresrehearsal

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEvaluateTrafficBudget(t *testing.T) {
	const path = "apps/orders/migrations/002.sql"
	var zero, ten int64 = 0, 10
	limits := TrafficBudgetLimits{MaxReadExtraMS: &ten}
	for _, tc := range []struct {
		name   string
		change func(*api.PostgresMigrationTraffic)
		limits *TrafficBudgetLimits
		code   string
	}{
		{"default policy", nil, &TrafficBudgetLimits{}, api.PostgresMigrationTrafficBudgetPassed},
		{"exact limit", nil, &limits, api.PostgresMigrationTrafficBudgetPassed},
		{"older evidence", nil, nil, api.PostgresMigrationTrafficBudgetUnavailable},
		{"unmeasured", func(t *api.PostgresMigrationTraffic) { t.During = nil }, &limits, api.PostgresMigrationTrafficSamplesMissing},
		{"partial overlap", func(t *api.PostgresMigrationTraffic) { t.During.Write = nil }, &limits, api.PostgresMigrationTrafficSamplesIncomplete},
		{"unattributed timeout", func(t *api.PostgresMigrationTraffic) {
			t.During.Write.Status, t.During.Write.LockWaitObserved = "lock_timeout", true
		}, &limits, api.PostgresMigrationTrafficSamplesIncomplete},
		{"attributed timeout", func(t *api.PostgresMigrationTraffic) {
			t.During.Write.Status, t.During.Write.LockWaitObserved, t.During.Write.BlockedByMigration = "lock_timeout", true, true
		}, &limits, api.PostgresMigrationTrafficLockTimeout},
		{"read latency", nil, &TrafficBudgetLimits{MaxReadExtraMS: &zero}, api.PostgresMigrationTrafficLatencyExceeded},
		{"write latency", func(t *api.PostgresMigrationTraffic) {
			t.During.Write.DurationMS = 25
		}, &TrafficBudgetLimits{MaxWriteExtraMS: &ten}, api.PostgresMigrationTrafficLatencyExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := &api.PostgresMigrationTrafficPhase{
				Read:  &api.PostgresMigrationTrafficSample{Status: "completed", DurationMS: 3},
				Write: &api.PostgresMigrationTrafficSample{Status: "completed", DurationMS: 5},
			}
			during := &api.PostgresMigrationTrafficPhase{
				Read:  &api.PostgresMigrationTrafficSample{Status: "completed", DurationMS: 13},
				Write: &api.PostgresMigrationTrafficSample{Status: "completed", DurationMS: 5},
			}
			evidence := api.PostgresMigrationTraffic{Outcome: api.PostgresMigrationTrafficMeasured, Path: path,
				LockBudgetMS: api.PostgresMigrationTrafficLockBudgetMS, Baseline: before, During: during}
			if tc.change != nil {
				tc.change(&evidence)
			}
			got := EvaluateTrafficBudget(evidence, tc.limits)
			if got.Code != tc.code || got.NextAction == "" {
				t.Fatalf("got %+v, want %s with guidance", got, tc.code)
			}
			switch got.Code {
			case api.PostgresMigrationTrafficLockTimeout:
				if got.Path != path || got.Operation != "write" || got.LimitMS == nil || *got.LimitMS != 500 || got.ObservedMS != nil {
					t.Fatalf("incorrect lock timeout diagnostics: %+v", got)
				}
			case api.PostgresMigrationTrafficLatencyExceeded:
				if got.Path != path || got.LimitMS == nil || got.ObservedMS == nil || *got.ObservedMS <= *got.LimitMS ||
					got.Operation+" latency" != tc.name {
					t.Fatalf("incorrect added latency diagnostics: %+v", got)
				}
			}
		})
	}
}

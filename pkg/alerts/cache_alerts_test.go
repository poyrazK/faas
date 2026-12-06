package alerts_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// adr: 20261116192126 amendment 2 — managed cache alerts read the usage
// samples the gateway takes on client connections.
func TestEvaluatorCacheAlerts(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	const runA, runB = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	type sample struct {
		ago     time.Duration
		run     string
		usedMB  int64
		evicted int64
	}
	steady := []sample{{10 * time.Minute, runA, 50, 0}, {5 * time.Minute, runA, 60, 0}}
	for _, tc := range []struct {
		name     string
		metric   state.AlertMetric
		samples  []sample
		wantFire bool
		observed float64
	}{
		{name: "memory used fires on the highest sample", metric: state.AlertMetricCacheMemoryUsedPct, samples: steady, wantFire: true, observed: 60},
		{name: "no samples stay quiet", metric: state.AlertMetricCacheMemoryUsedPct},
		{name: "evictions in the window fire", metric: state.AlertMetricCacheEvictedKeys,
			samples: []sample{{10 * time.Minute, runA, 90, 3}, {5 * time.Minute, runA, 99, 10}}, wantFire: true, observed: 7},
		{name: "no evictions stay quiet", metric: state.AlertMetricCacheEvictedKeys, samples: steady},
		{name: "a new run id on the same deployment fires", metric: state.AlertMetricCacheResets,
			samples: []sample{{10 * time.Minute, runA, 50, 0}, {5 * time.Minute, runB, 1, 0}}, wantFire: true, observed: 1},
		{name: "one run id stays quiet", metric: state.AlertMetricCacheResets, samples: steady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			rule, ident := seedRouteAlertRule(t, store, tc.metric)
			for _, s := range tc.samples {
				if err := store.RecordManagedValkeyCacheSample(context.Background(), state.ManagedValkeyCacheSample{
					AppID: rule.AppID, SampledAt: now.Add(-s.ago), DeploymentID: "dep-1", InstanceID: "inst-1", RunID: s.run,
					UsedMemoryBytes: s.usedMB << 20, MaxmemoryBytes: 100 << 20, EvictedKeys: s.evicted,
				}); err != nil {
					t.Fatal(err)
				}
			}
			channels := &recordingChannels{}
			ev := alerts.NewEvaluator(alerts.EvaluatorOptions{
				Store: store, Audit: audit.New(store, discardLog(), nil, "meterd"),
				Identity: func() *agekey.Identity { return ident }, Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200, Attempts: 1}},
				Channels: channels, Now: func() time.Time { return now }, Log: discardLog(),
			})
			stats, err := ev.RunOnce(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if fired := stats.Fired == 1; fired != tc.wantFire {
				t.Fatalf("fired=%v want %v (stats=%+v)", fired, tc.wantFire, stats)
			}
			if tc.wantFire && (len(channels.sent) != 1 || channels.sent[0].msg.Observed != tc.observed) {
				t.Fatalf("sent %+v, want one notification observing %v", channels.sent, tc.observed)
			}
		})
	}
}

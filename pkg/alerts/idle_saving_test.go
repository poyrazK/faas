// adr: 20261107122928 — amendment 10: alert rules on the GB-hours a week an
// app would bill less by sleeping while idle or at a smaller ram_mb.
package alerts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// idleMinutesStore serves the rule app's resource minutes.
type idleMinutesStore struct {
	MemStore *state.MemStore
	rows     []routeresources.InstanceMinute
	err      error
}

// AppByID serves the app at 1024 MB.
func (s *idleMinutesStore) AppByID(ctx context.Context, id string) (state.App, error) {
	app, err := s.MemStore.AppByID(ctx, id)
	app.RAMMB = 1024
	return app, err
}

func (s *idleMinutesStore) InstanceResourceMinutes(context.Context, uuid.UUID, time.Time, time.Time, int) ([]routeresources.InstanceMinute, bool, error) {
	return s.rows, false, s.err
}

// idleMinutes is an hour a day awake on the app's own CPU, at a peak of 16
// MB in a 1024 MB app, plus one minute from before the window.
func idleMinutes(now time.Time) []routeresources.InstanceMinute {
	var rows []routeresources.InstanceMinute
	for i := 1; i <= 60; i++ {
		rows = append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-time.Duration(i) * time.Minute),
			Samples: 60, AwakeReason: api.AwakeReasonCPU, MemPeakMB: 16, MemLimitMB: 984})
	}
	return append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-30 * time.Hour), Samples: 60, MemPeakMB: 16, MemLimitMB: 984})
}

func TestEvaluatorIdleSaving(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		metric    state.AlertMetric
		rows      bool
		err       error
		want      float64
		wantState state.AlertState
	}{
		// 3600 s × 1032 MB × 7 = 7.06 GB-h.
		{name: "an app awake on its own CPU fires", metric: state.AlertMetricSleepSaving, rows: true, want: 7.1, wantState: state.AlertStateFiring},
		// 3600 s × (1024 - 256) MB × 7 = 5.25 GB-h.
		{name: "an oversized app fires", metric: state.AlertMetricRAMSaving, rows: true, want: 5.3, wantState: state.AlertStateFiring},
		{name: "no minutes degrade", metric: state.AlertMetricSleepSaving, wantState: state.AlertStateDegraded},
		{name: "a read error degrades", metric: state.AlertMetricRAMSaving, err: errors.New("down"), wantState: state.AlertStateDegraded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := state.NewMemStore()
			rule, ident := seedRouteAlertRule(t, mem, tc.metric)
			store := &idleMinutesStore{MemStore: mem, err: tc.err}
			if tc.rows {
				store.rows = idleMinutes(now)
			}
			stats, channels := runFailureCountEvaluator(t, statetest.NewMem(store), ident, now)
			if fired := stats.Fired == 1; fired != (tc.wantState == state.AlertStateFiring) {
				t.Fatalf("fired=%v (stats=%+v)", fired, stats)
			}
			if tc.wantState == state.AlertStateFiring && (len(channels.sent) != 1 || channels.sent[0].msg.Observed != tc.want) {
				t.Fatalf("sent %+v, want one notification observing %v GB-h", channels.sent, tc.want)
			}
			got, err := mem.AlertRuleByID(context.Background(), rule.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != tc.wantState {
				t.Fatalf("state=%q want %q", got.State, tc.wantState)
			}
		})
	}
}

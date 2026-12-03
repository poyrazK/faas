// adr: 20261107122928 — amendment 10: with the inbound-only switch on, an
// instance whose only open flows are its own outbound connections parks at
// its idle timeout; with it off, or where the direction is unknown, the
// total still keeps it running.
package sched_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// splitFlowCounter reports a total and an inbound count per instance. A
// missing inbound entry is an unknown direction, as from an older node.
type splitFlowCounter struct {
	total   map[string]int64
	inbound map[string]int64
}

func (c splitFlowCounter) Open(_ context.Context, id string) (int64, error) {
	return c.total[id], nil
}

func (c splitFlowCounter) OpenInbound(_ context.Context, id string) (int64, error) {
	v, ok := c.inbound[id]
	if !ok {
		return 0, errors.New("direction unknown")
	}
	return v, nil
}

func TestRunReaperInboundFlowsOnly(t *testing.T) {
	cases := []struct {
		name       string
		switchOn   bool
		inbound    int64
		inboundSet bool
		wantState  state.State
	}{
		{name: "switch off keeps outbound-only", switchOn: false, inboundSet: true, wantState: state.StateRunning},
		{name: "switch on parks outbound-only", switchOn: true, inboundSet: true, wantState: state.StateParked},
		{name: "switch on keeps inbound", switchOn: true, inbound: 1, inboundSet: true, wantState: state.StateRunning},
		{name: "switch on, unknown direction keeps total", switchOn: true, wantState: state.StateRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			_, app, _ := sched.SeedApp(t, store, api.PlanFree, 256, 5)
			engine := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			res, err := engine.Wake(ctx, app.ID, "", "", "")
			if err != nil {
				t.Fatalf("Wake: %v", err)
			}
			if _, err := store.TouchInstancesLastSeen(ctx, []state.InstanceTouch{
				{InstanceID: res.InstanceID, LastRequest: time.Now().Add(-time.Hour)},
			}); err != nil {
				t.Fatalf("touch: %v", err)
			}
			fc := splitFlowCounter{total: map[string]int64{res.InstanceID: 4}, inbound: map[string]int64{}}
			if tc.inboundSet {
				fc.inbound[res.InstanceID] = tc.inbound
			}
			on := tc.switchOn
			loop := sched.NewLoop(nil, engine, sched.TestLog()).WithFlowCounter(fc).WithInboundFlowsOnly(func() bool { return on })
			loop.XRunReaper(ctx)

			ins, _ := store.InstanceByID(ctx, res.InstanceID)
			if ins.State != string(tc.wantState) {
				t.Fatalf("state = %q, want %q", ins.State, tc.wantState)
			}
		})
	}
}

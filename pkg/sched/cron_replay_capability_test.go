// adr: 20261026201726 — a replay of a cron run is the cron's work.
package sched_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCronRunReplayIsGatedByCrons(t *testing.T) {
	t.Parallel()
	cronID := "5b3f8c2e-1d4a-4f6b-9c7e-2a1b3c4d5e6f"
	empty := ""
	for _, tc := range []struct {
		name string
		inv  state.Invocation
		want string
	}{
		{"cron run", state.Invocation{Source: state.InvocationCron, CronID: &cronID}, "crons"},
		{"replay of a cron run", state.Invocation{Source: state.InvocationReplay, CronID: &cronID}, "crons"},
		{"replay of an async invoke", state.Invocation{Source: state.InvocationReplay}, "async-invocations"},
		{"replay with an empty cron id", state.Invocation{Source: state.InvocationReplay, CronID: &empty}, "async-invocations"},
		{"async invoke", state.Invocation{Source: state.InvocationAsyncInvoke}, "async-invocations"},
	} {
		if got := sched.InvocationCapability(tc.inv); got != tc.want {
			t.Errorf("%s: capability = %q, want %q", tc.name, got, tc.want)
		}
	}
}

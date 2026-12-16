// adr: 20261026201726 — the guest learns a replay is its cron's only from the gateway.
package main

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCronRunReplayHeader(t *testing.T) {
	cronID := "2d803e1c-5b3f-4c70-8d4e-9f1a2b3c4d5e"
	for _, tc := range []struct {
		name string
		inv  state.Invocation
		want string
	}{
		{"replay of a cron run", state.Invocation{Source: state.InvocationReplay, Attempts: 1, CronID: &cronID, ReplayedFromInvocationID: "parent"}, "cron"},
		{"replay of an async invoke", state.Invocation{Source: state.InvocationReplay, Attempts: 1, ReplayedFromInvocationID: "parent"}, ""},
		{"async invoke", state.Invocation{Source: state.InvocationAsyncInvoke, Attempts: 1}, ""},
	} {
		headers := http.Header{}
		// A persisted copy (an async invoke's customer headers, replayed)
		// never reaches the guest.
		headers.Set(api.InvocationReplayOfHeader, "cron")
		applyInvocationAttemptHeaders(headers, tc.inv)
		if got := headers.Get(api.InvocationReplayOfHeader); got != tc.want {
			t.Errorf("%s: %s = %q, want %q", tc.name, api.InvocationReplayOfHeader, got, tc.want)
		}
	}
}

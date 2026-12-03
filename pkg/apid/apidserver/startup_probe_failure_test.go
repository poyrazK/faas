package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentStartupProbeFailure(t *testing.T) {
	const prefix = "snapshot prime failed: sched: prime: cold boot: app_startup_timeout: startup_phase=handler_healthcheck: guest i-1 answered 9 readiness probes at "
	for _, tc := range []struct {
		name, code, message string
		state               state.DeploymentStatus
		want                *api.StartupProbeFailure
	}{
		{"redirect", api.CodeAppStartupTimeout, prefix + "/readyz without a 2xx response (last status 307) before 24s", state.DeployFailed, &api.StartupProbeFailure{Method: "GET", Path: "/readyz", HTTPStatus: 307}},
		{"unavailable", api.CodeAppStartupTimeout, prefix + "/internal/health without a 2xx response (last status 503) before 24.1s", state.DeployFailed, &api.StartupProbeFailure{Method: "GET", Path: "/internal/health", HTTPStatus: 503}},
		{"not failed", api.CodeAppStartupTimeout, prefix + "/readyz without a 2xx response (last status 307) before 24s", state.DeployLive, nil},
		{"different code", api.CodeAppNotListening, prefix + "/readyz without a 2xx response (last status 307) before 24s", state.DeployFailed, nil},
		{"not HTTP", api.CodeAppStartupTimeout, "snapshot prime failed: sched: prime: cold boot: app_startup_timeout: startup_phase=handler_healthcheck: guest i-1 accepted probes but answered without HTTP", state.DeployFailed, nil},
		{"timeout", api.CodeAppStartupTimeout, "cold_boot_timeout", state.DeployFailed, nil},
		{"query", api.CodeAppStartupTimeout, prefix + "/health?token=private without a 2xx response (last status 500) before 24s", state.DeployFailed, nil},
		{"authority", api.CodeAppStartupTimeout, prefix + "//example.test/health without a 2xx response (last status 500) before 24s", state.DeployFailed, nil},
		{"success status", api.CodeAppStartupTimeout, prefix + "/health without a 2xx response (last status 200) before 24s", state.DeployFailed, nil},
		{"log-like suffix", api.CodeAppStartupTimeout, "app output:\n" + prefix + "/health without a 2xx response (last status 503) before 24s", state.DeployFailed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := deploymentStartupProbeFailure(state.Deployment{Status: tc.state, ErrorCode: tc.code, Error: tc.message})
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

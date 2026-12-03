package apidserver

import (
	"regexp"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Only the scheduler's saved, typed HTTP startup diagnostic proves an
// observed response. Do not derive it from logs, probe settings or hints.
// Recover it at read time so old deployments and mixed-version workers work
// without a data migration. Only a simple path is exposed, never a query,
// absolute URL, redirect target, header, response body, or instance ID.
var startupProbeResult = regexp.MustCompile(`^snapshot prime failed: (?:sched: prime: cold boot: )?app_startup_timeout: startup_phase=handler_healthcheck: guest [a-zA-Z0-9_-]+ answered [1-9][0-9]* readiness probes at (/[a-zA-Z0-9/_.~-]{0,255}) without a 2xx response \(last status ([1-5][0-9]{2})\) before [0-9.hmsµns]+$`)

func deploymentStartupProbeFailure(d state.Deployment) *api.StartupProbeFailure {
	if d.Status != state.DeployFailed || d.ErrorCode != api.CodeAppStartupTimeout || len(d.Error) > 1024 {
		return nil
	}
	match := startupProbeResult.FindStringSubmatch(d.Error)
	if match == nil || len(match[1]) > 1 && match[1][1] == '/' {
		return nil
	}
	status, _ := strconv.Atoi(match[2]) // Three digits by construction.
	if status/100 == 2 {
		return nil
	}
	return &api.StartupProbeFailure{Method: "GET", Path: match[1], HTTPStatus: status}
}

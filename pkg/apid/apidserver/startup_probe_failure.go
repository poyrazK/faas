package apidserver

import (
	"regexp"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/startupprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

// Only the scheduler's saved, typed HTTP startup diagnostic proves an
// observed response. Do not derive it from logs, probe settings or hints.
// Old workers do not distinguish the final status from the one at the
// requested path, so omit structured evidence for their ambiguous records.
// Only a sanitized path is exposed, never a query,
// absolute URL, redirect target, header, response body, or instance ID.
var startupProbeResult = regexp.MustCompile(`^snapshot prime failed: (?:sched: prime: cold boot: )?app_startup_timeout: startup_phase=handler_healthcheck: guest [a-zA-Z0-9_-]+ answered [1-9][0-9]* readiness probes at (/\S*|<unavailable>) without a 2xx response \((?:last status [1-5][0-9]{2}|no final HTTP response)\) before [0-9.hmsµn]+; initial probe status ([1-5][0-9]{2})$`)

func deploymentStartupProbeFailure(d state.Deployment) *api.StartupProbeFailure {
	if d.Status != state.DeployFailed || d.ErrorCode != api.CodeAppStartupTimeout || len(d.Error) > 1024 {
		return nil
	}
	match := startupProbeResult.FindStringSubmatch(d.Error)
	if match == nil {
		return nil
	}
	// An empty path means it could not be displayed safely. The observed
	// status is still useful; do not invent or truncate an exact request path.
	path := startupprobe.DiagnosticPath(match[1])
	status, _ := strconv.Atoi(match[2]) // Three digits by construction.
	if status/100 == 2 {
		return nil
	}
	return &api.StartupProbeFailure{Method: "GET", Path: path, HTTPStatus: status}
}

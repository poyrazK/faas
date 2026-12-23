package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/sched"
)

const appTaskDispatchConcurrencyEnv = "FAAS_SCHEDD_APP_TASK_DISPATCH_CONCURRENCY"

// appTaskDispatchEnabled is an exact opt-in because enabling it starts
// claiming durable commands and booting deployment-attached VMs.
func appTaskDispatchEnabled(value string) bool {
	return strings.TrimSpace(value) == "1"
}

// appForksEnabled is the exact opt-in for the ADR-732 fork coordinator: it
// restores quarantined copies of production memory, so it never starts by
// accident. apid's FAAS_APP_FORKS gate admits the intent separately.
func appForksEnabled(value string) bool {
	return strings.TrimSpace(value) == "1"
}

func appTaskDispatchConcurrencyFromEnv(value string) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return sched.DefaultAppTaskDispatchConcurrency, nil
	}
	concurrency, err := strconv.Atoi(value)
	if err != nil || concurrency < 1 || concurrency > sched.MaxAppTaskDispatchConcurrency {
		return 0, fmt.Errorf("%s must be an integer between 1 and %d: %q", appTaskDispatchConcurrencyEnv, sched.MaxAppTaskDispatchConcurrency, value)
	}
	return concurrency, nil
}

// appTaskCoordinatorConfig scopes claims to the apps engine owns
// (Engine.ClaimNodeID). ownerNodeID alone does not: it is empty on the
// control plane's schedd, which then claimed release tasks of apps on compute
// nodes and failed those whose developer layer was still uploading
// (ADR-20261204195146; production-us, 2026-12-22).
func appTaskCoordinatorConfig(engine *sched.Engine, ownerNodeID string, maxConcurrent int, metrics *sched.AppTaskMetrics) sched.AppTaskCoordinatorConfig {
	owner := strings.TrimSpace(ownerNodeID)
	if owner == "" {
		owner = "schedd"
	}
	return sched.AppTaskCoordinatorConfig{
		Enabled: true, Owner: owner, NodeID: engine.ClaimNodeID(), MaxConcurrent: maxConcurrent, Metrics: metrics,
	}
}

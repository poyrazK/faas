package state

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// workflowDefinitionScope is one workflow's concurrency scope: a stage may
// reuse a production workflow name, so the environment lane (the run's
// deployment scope, "" for production) is part of it
// (ADR-20261104120000 amendment 2026-11-29).
type workflowDefinitionScope struct{ appID, name, lane string }

type workflowDispatchOccupancy struct {
	apps        map[string]int
	tenants     map[workflowDispatchScope]int
	definitions map[workflowDefinitionScope]int
	// lane maps a run's deployment to its environment lane.
	lane func(deploymentID string) string
}

// Shared by admission and diagnostics so parked waits occupy definition
// capacity while only unexpired running leases occupy dispatch capacity.
func (m *MemStore) workflowDispatchOccupancyLocked(now time.Time) workflowDispatchOccupancy {
	counts := workflowDispatchOccupancy{make(map[string]int), make(map[workflowDispatchScope]int), make(map[workflowDefinitionScope]int), m.workflowRunLaneLocked}
	for _, run := range m.workflowRuns {
		live := run.Status == WorkflowRunStatusRunning && m.workflowDispatchDeadlineLocked(run).After(now)
		if live {
			if _, operation := m.operationForWorkflowLocked(run.ID); !operation {
				counts.apps[run.AppID]++
				counts.tenants[workflowDispatchScope{run.AppID, run.PlatformTenantID}]++
			}
		}
		if live || run.Status == WorkflowRunStatusAwaitingEvent || (run.Status == WorkflowRunStatusPending && run.StartedAt != nil) {
			counts.definitions[workflowDefinitionScope{run.AppID, run.WorkflowName, m.workflowRunLaneLocked(run.DeploymentID)}]++
		}
	}
	return counts
}

// workflowRunLaneLocked is a run's environment lane: its deployment's scope,
// "" for production (no deployment, or scope "", default or production).
func (m *MemStore) workflowRunLaneLocked(deploymentID string) string {
	if deploymentID == "" {
		return ""
	}
	scope := m.deployments[deploymentID].Scope
	if IsProductionScope(scope) {
		return ""
	}
	return scope
}

func (counts workflowDispatchOccupancy) capacityReason(run WorkflowRun) string {
	return counts.capacityReasonFor(run, false)
}

// Operation workflows share per-definition concurrency with native runs but
// are admitted and dispatched under the Operations plan. They therefore do
// not consume the legacy app and tenant dispatch slots.
func (counts workflowDispatchOccupancy) capacityReasonFor(run WorkflowRun, operation bool) string {
	if !operation {
		if counts.apps[run.AppID] >= api.WorkflowDispatchMaxPerApp {
			return api.StoredWorkflowQueueAppCapacity
		}
		if run.PlatformTenantID != "" && counts.tenants[workflowDispatchScope{run.AppID, run.PlatformTenantID}] >= api.WorkflowDispatchMaxPerTenant {
			return api.StoredWorkflowQueueTenantCapacity
		}
	}
	lane := ""
	if counts.lane != nil {
		lane = counts.lane(run.DeploymentID)
	}
	active := counts.definitions[workflowDefinitionScope{run.AppID, run.WorkflowName, lane}]
	if run.Status == WorkflowRunStatusAwaitingEvent || (run.Status == WorkflowRunStatusPending && run.StartedAt != nil) {
		active--
	}
	if limit := workflowRunMaxConcurrentRuns(run.DefinitionSnapshot); limit > 0 && active >= limit {
		return api.StoredWorkflowQueueWorkflowCapacity
	}
	return ""
}

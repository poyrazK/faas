package apphealth

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

// EvidenceStore reads recorded platform evidence. It cannot wake a workload.
type EvidenceStore interface {
	LiveDeployments(context.Context, string) ([]state.Deployment, error)
	ListDeploymentsForApp(context.Context, string, int, int) ([]state.Deployment, error)
	ComputeNodeByID(context.Context, string) (state.ComputeNode, error)
}

// Collect is shared by on-demand reads and the independent history collector.
func Collect(ctx context.Context, store EvidenceStore, client *promql.Client, app state.App, metricsAllowed bool) api.AppHealthResponse {
	return CollectScope(ctx, store, client, app, metricsAllowed, api.DefaultEnvScope)
}

func CollectScope(ctx context.Context, store EvidenceStore, client *promql.Client, app state.App, metricsAllowed bool, scope string) api.AppHealthResponse {
	return CollectScopeWith(ctx, store, client, app, scope, Options{MetricsAllowed: metricsAllowed})
}

// Options are the per-account decisions a collection follows.
type Options struct {
	MetricsAllowed bool
	// AssessWorkers is the app_health_workers platform flag
	// (ADR-20261102091500).
	AssessWorkers bool
	// AssessMemory is the app_health_memory platform flag
	// (ADR-20261102124306).
	AssessMemory bool
	// Plan is the account's plan, for the memory check's RAM suggestion.
	Plan api.Plan
}

func CollectScopeWith(ctx context.Context, store EvidenceStore, client *promql.Client, app state.App, scope string, opts Options) api.AppHealthResponse {
	e := Evidence{App: app, MetricsAllowed: opts.MetricsAllowed, AssessWorkers: opts.AssessWorkers,
		AssessMemory: opts.AssessMemory, Plan: opts.Plan, Scope: evidenceScope(scope)}
	collectDeployments(ctx, store, &e)
	collectInstances(ctx, store, &e)
	if e.AssessMemory {
		collectMemory(ctx, store, &e)
		e.MemoryPeak, e.Awake = ReadResourceEvidence(ctx, store, app.ID, time.Now().UTC())
	}
	if e.AssessWorkers && app.Manifest.ExecutionMode == api.ExecutionModeWorker {
		// A worker serves no requests; its queue is the workload evidence.
		collectWorkerQueue(ctx, store, &e, time.Now().UTC())
		e.Now = time.Now().UTC()
		return Evaluate(e)
	}
	if e.MetricsAllowed && e.DeploymentsKnown {
		serving := servingDeploymentsInScope(e.Live, e.Scope)
		ids := make([]string, 0, len(serving))
		for _, d := range serving {
			ids = append(ids, d.ID)
		}
		e.Metrics = appmetrics.FetchRequestHealth(ctx, client, app.ID, ids)
		if len(serving) > 1 && e.Metrics.Source == appmetrics.SourcePrometheus {
			// A rollout step can change weights without changing the release IDs.
			current, err := store.LiveDeployments(ctx, app.ID)
			if err != nil || state.ServiceAbortPending(current, e.Scope) ||
				!sameSplitServingPeriod(serving, servingDeploymentsInScope(current, e.Scope)) {
				e.Metrics = appmetrics.RequestHealth{Source: appmetrics.SourceDegraded, Reason: "serving_period_unconfirmed"}
			}
		}
	}
	e.Now = time.Now().UTC()
	return Evaluate(e)
}

func sameSplitServingPeriod(before, after []state.Deployment) bool {
	if len(before) != len(after) {
		return false
	}
	byID := make(map[string]state.Deployment, len(before))
	for _, d := range before {
		byID[d.ID] = d
	}
	for _, current := range after {
		previous, ok := byID[current.ID]
		oldHandoff, newHandoff := previous.ServiceRolloutHandoff, current.ServiceRolloutHandoff
		if !ok || previous.TrafficPercent != current.TrafficPercent ||
			(previous.DeletedAt == nil) != (current.DeletedAt == nil) ||
			oldHandoff.Action != newHandoff.Action || oldHandoff.Phase != newHandoff.Phase || oldHandoff.Generation != newHandoff.Generation {
			return false
		}
		oldSince, oldConfirmed := oldHandoff.PromotionServingSince(previous.TrafficPercent)
		newSince, newConfirmed := newHandoff.PromotionServingSince(current.TrafficPercent)
		if oldConfirmed != newConfirmed || !oldSince.Equal(newSince) {
			return false
		}
		delete(byID, current.ID)
	}
	return true
}

func collectDeployments(ctx context.Context, store EvidenceStore, e *Evidence) {
	live, err := store.LiveDeployments(ctx, e.App.ID)
	if err == nil {
		e.Live, e.DeploymentsKnown = live, true
	}
	history, err := store.ListDeploymentsForApp(ctx, e.App.ID, api.AppHealthDeploymentHistoryLimit, 0)
	if err != nil {
		return
	}
	e.HistoryComplete = len(history) < api.AppHealthDeploymentHistoryLimit
	for _, d := range history {
		if evidenceScope(d.Scope) == evidenceScope(e.Scope) {
			e.Latest = &d
			break
		}
	}
}

// livenessFailedKind is schedd's transition kind when a serving instance's
// process exits or its liveness probe fails (sched DestroyForLivenessFailure).
const livenessFailedKind = "liveness_failed"

// collectLivenessFailures marks recent STOPPED instances that schedd stopped
// because their process exited or their liveness probe failed, in one events
// read. A worker's process may end its work and exit, so workers are left
// out. Best effort, like RecentInstances: a read error marks none.
func collectLivenessFailures(ctx context.Context, store EvidenceStore, e *Evidence) {
	events, ok := store.(state.EventSubjectKindLister)
	if !ok {
		return
	}
	since := time.Now().UTC().Add(-BootFailureWindow)
	var candidates []string
	for _, i := range e.RecentInstances {
		// last_request_at is touched when schedd records the failure.
		if state.State(i.State) == state.StateStopped && i.Mode != string(state.InstanceModeWorker) && !i.LastRequestAt.Before(since) {
			candidates = append(candidates, i.ID)
		}
	}
	if len(candidates) == 0 {
		return
	}
	failed, err := events.ListEventSubjectsWithKind(ctx, candidates, livenessFailedKind, since)
	if err != nil || len(failed) == 0 {
		return
	}
	e.LivenessFailed = failed
}

func collectInstances(ctx context.Context, store EvidenceStore, e *Evidence) {
	lister, ok := store.(interface {
		ListActiveInstancesForApp(context.Context, string, int) ([]state.Instance, error)
	})
	if !ok {
		return
	}
	instances, err := lister.ListActiveInstancesForApp(ctx, e.App.ID, api.AppHealthInstanceLimit+1)
	if err != nil || len(instances) > api.AppHealthInstanceLimit {
		return
	}
	e.Instances, e.InstancesKnown = instances, true
	if recent, ok := store.(interface {
		ListLatestInstancesForApp(context.Context, string, int) ([]state.Instance, error)
	}); ok {
		// Best effort: without it, failed boots simply go unreported.
		e.RecentInstances, _ = recent.ListLatestInstancesForApp(ctx, e.App.ID, RecentInstanceScan)
		collectLivenessFailures(ctx, store, e)
	}
	ids := make([]string, 0, len(instances))
	e.Nodes = make(map[string]state.ComputeNode)
	seen := make(map[string]bool)
	for _, i := range instances {
		ids = append(ids, i.ID)
		if seen[i.NodeID] || i.NodeID == "" {
			continue
		}
		seen[i.NodeID] = true
		node, err := store.ComputeNodeByID(ctx, i.NodeID)
		if err == nil {
			e.Nodes[i.NodeID] = node
		}
	}
	if reader, ok := store.(state.InstanceReadinessBySourceReader); ok {
		e.Readiness, _ = reader.LatestInstanceReadinessBySource(ctx, ids)
	}
}

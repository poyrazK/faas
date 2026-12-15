package sched

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

var (
	// errRuntimeRefreshIdle reports an app with no live deployment and no
	// resident instance: nothing runs the previous configuration.
	errRuntimeRefreshIdle = errors.New("sched: runtime config restart: no live deployment and no resident instance")
	// errRuntimeRefreshAwaitingLive reports resident instances of a
	// deployment that is not live yet.
	errRuntimeRefreshAwaitingLive = errors.New("sched: runtime config restart: resident instances await a live deployment")
)

// refreshRuntimeConfigRolling is the durable apply-now path for env and secret
// changes. It keeps the app active while creating fresh instances, then
// withdraws stale instances from routing and waits for the route/drain barriers
// before destroying them. StateDraining is non-routable but remains fully
// accounted as resident and concurrent until vmmd confirms destruction; unlike
// Park, this path never asks vmmd to write a snapshot.
func (e *Engine) refreshRuntimeConfigRolling(ctx context.Context, appID, wakeID string) (CoordOutcome, error) {
	refreshScope, _ := ctx.Value(runtimeRefreshScopeKey{}).(string)
	_, standardRefresh := ctx.Value(applicationStandardRefreshKey{}).(state.ApplicationStandardRuntimeRefreshRequest)
	if err := e.checkApplicationStandardRefresh(ctx); err != nil {
		return CoordOutcome{}, err
	}
	release := e.lockApp(appID)
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		release()
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: load app %s: %w", appID, err)
	}
	if !e.ownsApp(app) {
		release()
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: app %s is owned by node %s", appID, app.NodeID)
	}
	if app.Status != state.AppActive && app.Status != state.AppEvictedCold {
		release()
		return CoordOutcome{}, nil
	}
	release()
	deployments, err := e.store.ListDeploymentsForApp(ctx, appID, 0, 0)
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: list deployments for %s: %w", appID, err)
	}
	instances, err := e.liveInstancesForApp(ctx, appID)
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: list initial instances for %s: %w", appID, err)
	}
	selected := make(map[string]bool)
	if applicationStandardRefreshLifecycleBusy(ctx, instances) {
		return CoordOutcome{}, state.ErrApplicationStandardRefreshDeferred
	}
	deploymentScopes := make(map[string]string)
	for _, deployment := range deployments {
		selected[deployment.ID] = refreshScope == "" || normalizedDeploymentScope(deployment.Scope) == refreshScope
		deploymentScopes[deployment.ID] = deployment.Scope
	}
	resident := make(map[string]bool)
	for _, instance := range instances {
		if selected[instance.DeploymentID] && runtimeConfigResident(instance) {
			resident[instance.DeploymentID] = true
		}
	}
	if (refreshScope != "" || standardRefresh) && len(resident) == 0 {
		return CoordOutcome{}, e.releaseScopedRefreshClaim(ctx, app, instances)
	}
	live := make([]state.Deployment, 0, len(deployments))
	liveByID := make(map[string]state.Deployment)
	deployedApps := make(map[string]state.App)
	for _, deployment := range deployments {
		if deployment.Status == state.DeployLive && selected[deployment.ID] && (refreshScope == "" && !standardRefresh || resident[deployment.ID]) {
			deployedApp, err := state.ResolveAppForDeployment(ctx, e.store, app, deployment)
			if err != nil {
				return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: deployed settings for %s: %w", deployment.ID, err)
			}
			live = append(live, deployment)
			liveByID[deployment.ID] = deployment
			deployedApps[deployment.ID] = deployedApp
		}
	}
	if len(live) == 0 {
		// No live deployment (ADR-20261110120000). With nothing resident, no
		// runtime holds a previous credential and the refresh is complete.
		// Instances of a deployment that is not live yet (a first deploy
		// still snapshotting) keep the old value until it goes live, so the
		// refresh waits for it instead of failing on every delivery.
		for _, instance := range instances {
			if runtimeConfigResident(instance) {
				return CoordOutcome{}, errors.Join(db.ErrNotificationDeferred, errRuntimeRefreshAwaitingLive)
			}
		}
		return CoordOutcome{}, errRuntimeRefreshIdle
	}
	// A live deployment staged at 0% traffic (deploy --no-traffic) serves no
	// production requests. Replacing it boots a VM nothing routes to and, under
	// the concurrency cap, takes the one temporary slot the serving
	// deployment's replacement needs: production-us rc.251 retried such a
	// restart forever, cold-booting the 0% revision on every attempt. Its stale
	// instances are retired first instead; its next request boots fresh.
	live, unrouted := splitRoutedDeployments(live)
	unroutedIDs := make(map[string]bool, len(unrouted))
	for _, deployment := range unrouted {
		unroutedIDs[deployment.ID] = true
		delete(liveByID, deployment.ID)
	}
	if app.Status == state.AppEvictedCold {
		if changed, err := compareAndSetAppStatus(ctx, e.store, appID, state.AppEvictedCold, state.AppActive); err != nil || !changed {
			return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: activate app %s: %w", appID, errors.Join(err, state.ErrConflict))
		}
		app.Status = state.AppActive
	}
	account, err := state.AppResourceAccount(ctx, e.store, app)
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: load account %s: %w", app.AccountID, err)
	}
	limits, ok := api.LimitsFor(account.Plan)
	if !ok {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: unknown account plan %q", account.Plan)
	}
	var serviceDeployments []state.Deployment
	for _, deployment := range live {
		if deployedApps[deployment.ID].Manifest.ExecutionMode == api.ExecutionModeService {
			serviceDeployments = append(serviceDeployments, deployment)
		}
	}
	serviceTargets := make(map[string]int)
	if len(serviceDeployments) > 0 {
		serviceTargets, err = e.serviceReplicaTargets(ctx, app, serviceDeployments)
		if err != nil {
			return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: deployed replica targets: %w", err)
		}
	}

	readBoundary := func() (time.Time, bool, error) {
		if standardRefresh {
			return time.Unix(0, 0).UTC(), true, nil // Receipt checks retain each environment's own intent.
		}
		if refreshScope != "" {
			return state.RuntimeConfigChangedAtForScope(ctx, e.store, appID, refreshScope)
		}
		return e.store.AppRuntimeConfigChangedAt(ctx, appID)
	}
	changedAt, stamped, err := readBoundary()
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: read change stamp for %s: %w", appID, err)
	}
	if !stamped {
		// Direct Engine callers and old queued requests may not have passed
		// through apid's config-mutation path. Stamp only when absent so an
		// outbox replay never moves the freshness boundary forward.
		if _, err := state.InvalidateAppSnapshots(ctx, e.store, appID); err != nil {
			return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: invalidate snapshots for %s: %w", appID, err)
		}
		changedAt, stamped, err = readBoundary()
		if err != nil || !stamped {
			return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: load change stamp for %s: %w", appID, err)
		}
	}
	staleInputs := func(instance state.Instance) bool {
		return e.standardRefreshInstanceStale(ctx, instance) || e.runtimeConfigReceiptStale(ctx, instance, changedAt, deploymentScopes[instance.DeploymentID])
	}

	// Clear stale non-serving VMs within the selected environment. An
	// application-wide request retains its existing coverage of every scope.
	for _, instance := range instances {
		if !selected[instance.DeploymentID] || !staleInputs(instance) {
			continue
		}
		switch state.State(instance.State) {
		case state.StateWaking, state.StateColdBooting, state.StateWarm, state.StateFrozen:
			if err := e.destroyStaleRuntimeConfigInstance(ctx, instance); err != nil {
				return CoordOutcome{}, err
			}
		case state.StateRunning, state.StateDraining:
			if unroutedIDs[instance.DeploymentID] {
				if err := e.retireRuntimeConfigInstance(ctx, appID, instance.DeploymentID, instance); err != nil {
					return CoordOutcome{}, err
				}
			}
		}
	}

	var firstReady *CoordInstance
	for _, deployment := range live {
		deployedApp := deployedApps[deployment.ID]
		target := runtimeConfigRefreshTarget(deployedApp, serviceTargets[deployment.ID])
		maxConcurrency := effectiveMaxConcurrency(deployedApp, limits)
		for {
			if err := e.checkApplicationStandardRefresh(ctx); err != nil {
				return CoordOutcome{}, err
			}
			currentApp, appErr := e.store.AppByID(ctx, appID)
			if appErr != nil {
				return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: reload app %s: %w", appID, appErr)
			}
			if currentApp.Status != state.AppActive {
				// A newer park/delete wins over this refresh. The lifecycle event
				// owns any remaining serving rows; do not create more VMs.
				return CoordOutcome{}, nil
			}
			instances, listErr := e.liveInstancesForApp(ctx, appID)
			if listErr != nil {
				return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: list instances for %s: %w", appID, listErr)
			}
			var fresh, freshStarting []state.Instance
			var staleServing, staleDraining []state.Instance
			var staleBooting []state.Instance
			for _, instance := range instances {
				stale := staleInputs(instance)
				if instance.DeploymentID == deployment.ID && !stale {
					switch state.State(instance.State) {
					case state.StateRunning:
						fresh = append(fresh, instance)
					case state.StateWaking, state.StateColdBooting:
						freshStarting = append(freshStarting, instance)
					}
				}
				if !stale {
					continue
				}
				if instance.DeploymentID != deployment.ID {
					continue
				}
				switch state.State(instance.State) {
				case state.StateRunning:
					staleServing = append(staleServing, instance)
				case state.StateDraining:
					staleDraining = append(staleDraining, instance)
				case state.StateWaking, state.StateColdBooting, state.StateWarm, state.StateFrozen:
					staleBooting = append(staleBooting, instance)
				}
			}
			sort.Slice(staleServing, func(i, j int) bool { return staleServing[i].StartedAt.Before(staleServing[j].StartedAt) })
			sort.Slice(staleDraining, func(i, j int) bool { return staleDraining[i].StartedAt.Before(staleDraining[j].StartedAt) })
			sort.Slice(staleBooting, func(i, j int) bool { return staleBooting[i].StartedAt.Before(staleBooting[j].StartedAt) })

			// Old boot attempts and warm VMs are not serving traffic. Remove
			// them before admitting a fresh candidate so they cannot later
			// resume with stale credentials.
			if len(staleBooting) > 0 {
				if err := e.destroyStaleRuntimeConfigInstance(ctx, staleBooting[0]); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}

			if firstReady == nil && len(fresh) > 0 {
				firstReady = runtimeConfigCoordInstance(fresh[0], deployment)
			}
			if len(freshStarting) > 0 {
				if err := e.waitForRuntimeConfigCandidate(ctx, freshStarting[0].ID); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}

			if len(staleDraining) > 0 && len(fresh) > 0 {
				if err := e.retireRuntimeConfigInstance(ctx, appID, deployment.ID, staleDraining[0]); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}

			if len(fresh) >= target {
				if len(staleServing) == 0 {
					break
				}
				if err := e.retireRuntimeConfigInstance(ctx, appID, deployment.ID, staleServing[0]); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}

			// App concurrency is bounded at max+1. Once a fresh candidate
			// reaches that temporary one-slot allowance, retire one predecessor
			// only after the candidate is running; a replay resumes by observing
			// the same durable counts.
			if len(fresh) > 0 && len(staleServing) > 0 && e.ledger.Concurrency(appID) >= maxConcurrency+1 {
				if err := e.retireRuntimeConfigInstance(ctx, appID, deployment.ID, staleServing[0]); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}

			// More instances than the app's slots allow (max_concurrency was
			// lowered after scale-out): no candidate can be admitted, so retire
			// surplus predecessors first, always keeping one serving. On
			// production-us a restart after lowering max_concurrency from 3 to
			// 1 retried forever on "max_concurrency is 2; 3 already live"
			// (hunt #10, H10-39).
			if len(fresh) == 0 && len(staleServing) > 1 && e.ledger.Concurrency(appID) >= maxConcurrency+1 {
				if err := e.retireRuntimeConfigInstance(ctx, appID, deployment.ID, staleServing[0]); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}

			candidateCtx := withRequestedWakeID(WithScope(ctx, deployment.Scope), wakeID)
			if err := e.checkApplicationStandardRefresh(ctx); err != nil {
				return CoordOutcome{}, err
			}
			result, wakeErr := e.admitAndDispatchWithOptions(candidateCtx, appID, deployment.ID,
				instanceModeForApp(deployedApp), TriggerRuntimeConfigRestart, false, true)
			if wakeErr != nil && len(staleServing) > 0 && isConcurrencyRefusal(wakeErr) {
				// The replacement takes the one-slot grant, so a refusal here
				// means the ledger counts a slot no serving instance holds.
				// Waiting for it to clear held a restart (and the credential
				// rotation behind it) until an instance idled out (production
				// 2026-11-15). Retire one predecessor instead: the gateway
				// holds requests through the replacement's boot.
				e.logRuntimeConfigCapRefusal(appID, deployment.ID, instances, wakeErr)
				if err := e.retireRuntimeConfigInstance(ctx, appID, deployment.ID, staleServing[0]); err != nil {
					return CoordOutcome{}, err
				}
				continue
			}
			if wakeErr != nil {
				return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: boot replacement for deployment %s: %w", deployment.ID, wakeErr)
			}
			if result.AtCapacity || result.InstanceID == "" {
				return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: replacement for deployment %s was not admitted", deployment.ID)
			}
		}
	}

	// Retire stale instances from superseded/preview deployments only after
	// every live scope has at least its fresh configured serving capacity.
	instances, err = e.liveInstancesForApp(ctx, appID)
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: list final stale instances for %s: %w", appID, err)
	}
	for _, instance := range instances {
		if !selected[instance.DeploymentID] {
			continue
		}
		if _, isLive := liveByID[instance.DeploymentID]; isLive || !staleInputs(instance) {
			continue
		}
		switch state.State(instance.State) {
		case state.StateRunning, state.StateDraining:
			if err := e.retireRuntimeConfigInstance(ctx, appID, instance.DeploymentID, instance); err != nil {
				return CoordOutcome{}, err
			}
		case state.StateWaking, state.StateColdBooting, state.StateWarm, state.StateFrozen:
			if err := e.destroyStaleRuntimeConfigInstance(ctx, instance); err != nil {
				return CoordOutcome{}, err
			}
		}
	}
	instances, err = e.liveInstancesForApp(ctx, appID)
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: verify refreshed instances for %s: %w", appID, err)
	}
	// Revalidate every scope at the acknowledgement boundary. A candidate
	// may have failed or been removed while a later scope was rolling; never
	// acknowledge the durable request unless all currently live scopes still
	// have their configured fresh serving capacity.
	firstReady = nil
	for _, deployment := range live {
		target := runtimeConfigRefreshTarget(deployedApps[deployment.ID], serviceTargets[deployment.ID])
		ready := 0
		for _, instance := range instances {
			stale := staleInputs(instance)
			if instance.DeploymentID != deployment.ID || stale || state.State(instance.State) != state.StateRunning {
				continue
			}
			ready++
			if firstReady == nil {
				firstReady = runtimeConfigCoordInstance(instance, deployment)
			}
		}
		if ready < target {
			return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: deployment %s has %d/%d fresh serving instances", deployment.ID, ready, target)
		}
	}
	if firstReady == nil {
		return CoordOutcome{}, errors.New("sched: runtime config restart completed without a ready replacement")
	}
	return CoordOutcome{Instance: firstReady}, nil
}

func runtimeConfigRefreshTarget(app state.App, serviceTarget int) int {
	if app.Manifest.ExecutionMode == api.ExecutionModeService && serviceTarget > 1 {
		return serviceTarget
	}
	return 1
}

// splitRoutedDeployments separates live deployments that carry production
// traffic from those staged at 0%. When none carries traffic (rows without a
// traffic weight), every deployment counts as routed.
func splitRoutedDeployments(live []state.Deployment) (routed, unrouted []state.Deployment) {
	for _, deployment := range live {
		if deployment.TrafficPercent > 0 {
			routed = append(routed, deployment)
		} else {
			unrouted = append(unrouted, deployment)
		}
	}
	if len(routed) == 0 {
		return live, nil
	}
	return routed, unrouted
}

func runtimeConfigInstanceStale(instance state.Instance, boundary time.Time) bool {
	return !runtimeConfigResolvedAt(instance).After(boundary)
}

// releaseScopedRefreshClaim returns an app to active when a scoped refresh
// finds nothing of its scope resident. apid claimed the whole app (active →
// evicted_cold) when it queued the refresh; the full path activates it again
// before rolling, but this early return used to leave it parked while
// another environment's instances kept serving, and the reaper stops a
// parked app's instances. With nothing resident anywhere the app is idle and
// stays parked.
func (e *Engine) releaseScopedRefreshClaim(ctx context.Context, app state.App, instances []state.Instance) error {
	if app.Status != state.AppEvictedCold {
		return nil
	}
	for _, instance := range instances {
		if runtimeConfigResident(instance) {
			if _, err := compareAndSetAppStatus(ctx, e.store, app.ID, state.AppEvictedCold, state.AppActive); err != nil {
				return fmt.Errorf("sched: runtime config restart: activate app %s: %w", app.ID, err)
			}
			return nil
		}
	}
	return nil
}

func runtimeConfigResident(instance state.Instance) bool {
	switch state.State(instance.State) {
	case state.StateWaking, state.StateColdBooting, state.StateRunning, state.StateWarm, state.StateFrozen, state.StateDraining:
		return true
	default:
		return false
	}
}

func (e *Engine) destroyStaleRuntimeConfigInstance(ctx context.Context, instance state.Instance) error {
	if err := e.checkApplicationStandardRefresh(ctx); err != nil {
		return err
	}
	release := e.lockApp(instance.AppID)
	defer release()
	fresh, err := e.store.InstanceByID(ctx, instance.ID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("sched: runtime config restart: reload stale instance %s: %w", instance.ID, err)
	}
	switch state.State(fresh.State) {
	case state.StateFrozen:
		// ADR-1151: a frozen VM holds the old inputs; park it so it can
		// never thaw with them. Its deployment's snapshot stays.
		e.parkFrozenLocked(ctx, fresh, "config_changed")
	case state.StateWaking, state.StateColdBooting, state.StateWarm:
		if err := e.destroyForRuntimeConfigRestart(ctx, fresh); err != nil {
			return fmt.Errorf("sched: runtime config restart: destroy stale instance %s: %w", fresh.ID, err)
		}
	}
	return nil
}

func runtimeConfigCoordInstance(instance state.Instance, deployment state.Deployment) *CoordInstance {
	return &CoordInstance{
		InstanceID: instance.ID, NodeID: instance.NodeID, DeploymentID: instance.DeploymentID,
		WakeID: instance.WakeID, Port: int32(deploymentRuntimePort(deployment)), ColdBoot: true,
	}
}

func (e *Engine) waitForRuntimeConfigCandidate(ctx context.Context, instanceID string) error {
	deadline := time.NewTimer(60 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		instance, err := e.store.InstanceByID(ctx, instanceID)
		if err != nil {
			if errors.Is(err, state.ErrNotFound) {
				return nil
			}
			return fmt.Errorf("sched: runtime config restart: read in-flight replacement %s: %w", instanceID, err)
		}
		switch state.State(instance.State) {
		case state.StateRunning:
			return nil
		case state.StateFailed, state.StateStopped, state.StateParked:
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("sched: runtime config restart: replacement %s is still %s", instanceID, instance.State)
		case <-ticker.C:
		}
	}
}

func (e *Engine) retireRuntimeConfigInstance(ctx context.Context, appID, deploymentID string, instance state.Instance) error {
	if err := e.checkApplicationStandardRefresh(ctx); err != nil {
		return err
	}
	// Serialize against park/snapshot so we never destroy a VM while another
	// lifecycle operation is capturing or resuming it.
	release := e.lockApp(appID)
	fresh, err := e.store.InstanceByID(ctx, instance.ID)
	if err != nil {
		release()
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("sched: runtime config restart: reload retiring instance %s: %w", instance.ID, err)
	}
	if state.State(fresh.State) == state.StateRunning {
		changed, transitionErr := e.transitionWithKindCAS(ctx, fresh.ID, appID, state.StateDraining,
			"runtime_config_restart", "fresh_replacement_ready")
		if transitionErr != nil {
			release()
			return fmt.Errorf("sched: runtime config restart: withdraw instance %s: %w", fresh.ID, transitionErr)
		}
		_ = changed // the row remains fully accounted while route/drain retries resume
	}
	fresh, err = e.store.InstanceByID(ctx, instance.ID)
	release()
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("sched: runtime config restart: verify withdrawn instance %s: %w", instance.ID, err)
	}
	if state.State(fresh.State) == state.StateStopped {
		return nil
	}
	if state.State(fresh.State) != state.StateDraining {
		return fmt.Errorf("sched: runtime config restart: instance %s changed to unexpected state %s", fresh.ID, fresh.State)
	}

	acknowledgedAt, fleetBarrier, converged := e.waitForServiceRouteConvergenceForRollout(
		ctx, appID, "", deploymentID, "runtime_config_restart")
	if !converged {
		return fmt.Errorf("sched: runtime config restart: route convergence failed for instance %s", fresh.ID)
	}
	if fleetBarrier {
		if err := e.waitForRuntimeConfigInstanceDrain(ctx, appID, fresh.ID, acknowledgedAt); err != nil {
			return err
		}
	}
	if err := e.checkApplicationStandardRefresh(ctx); err != nil {
		return err
	}
	if err := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
		return fmt.Errorf("sched: runtime config restart: destroy withdrawn instance %s: %w", fresh.ID, err)
	}
	changed, err := e.transitionWithKindCAS(ctx, fresh.ID, appID, state.StateStopped,
		"runtime_config_restart", "runtime_configuration_changed")
	if err != nil {
		return fmt.Errorf("sched: runtime config restart: stop withdrawn instance %s: %w", fresh.ID, err)
	}
	if !changed {
		current, readErr := e.store.InstanceByID(ctx, fresh.ID)
		if readErr != nil {
			return readErr
		}
		if state.State(current.State) != state.StateStopped {
			return fmt.Errorf("sched: runtime config restart: instance %s remained %s", fresh.ID, current.State)
		}
	}
	e.ledger.Release(fresh.ID)
	return nil
}

const runtimeConfigDrainStatsRPCTimeout = 2 * time.Second

type runtimeConfigDrainReason string

const (
	runtimeConfigDrainReasonRequestsActive   runtimeConfigDrainReason = "requests_active"
	runtimeConfigDrainReasonTelemetryMissing runtimeConfigDrainReason = "telemetry_missing"
	runtimeConfigDrainReasonQuietPeriod      runtimeConfigDrainReason = "quiet_period_not_elapsed"
)

type runtimeConfigDrainFailure struct {
	instanceID string
	nodeID     string
	reason     runtimeConfigDrainReason
	inflight   int64
	cause      error
}

func (f runtimeConfigDrainFailure) Error() string {
	return fmt.Sprintf(
		"sched: runtime config restart: drain incomplete instance=%s node=%s reason=%s inflight_requests=%d: %v",
		f.instanceID, f.nodeID, f.reason, f.inflight, f.cause,
	)
}

func (f runtimeConfigDrainFailure) Unwrap() error { return f.cause }

// waitForRuntimeConfigInstanceDrain queries vmmd on the node that physically
// hosts the withdrawn instance. The local ReportCapacity cache is scoped to a
// schedd receiver; after app ownership moves, it may not contain the old
// physical node's reports. Each routed Stats RPC is initiated after the
// gateway route barrier, so its local receipt time provides the freshness
// boundary without comparing clocks between hosts.
func (e *Engine) waitForRuntimeConfigInstanceDrain(ctx context.Context, appID, instanceID string, acknowledgedAt time.Time) error {
	drainCtx, cancel := context.WithTimeout(ctx, time.Duration(api.ServiceReplicaDrainTimeoutSeconds)*time.Second)
	defer cancel()
	quietFor := time.Duration(api.ServiceReplicaDrainQuietSeconds) * time.Second
	ticker := time.NewTicker(time.Duration(api.ServiceReplicaDrainPollMilliseconds) * time.Millisecond)
	defer ticker.Stop()
	var (
		zeroSince        time.Time
		lastZeroObserved time.Time
		lastNodeID       string
		lastReason       runtimeConfigDrainReason
		lastInflight     int64
		lastStatsErr     error
	)
	for {
		instance, err := e.store.InstanceByID(drainCtx, instanceID)
		if errors.Is(err, state.ErrNotFound) || (err == nil && state.State(instance.State) != state.StateDraining) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("sched: runtime config restart: drain state unavailable instance=%s: %w", instanceID, err)
		}
		lastNodeID = e.nodeForRoute(instance.NodeID)
		statsCtx, statsCancel := context.WithTimeout(drainCtx, runtimeConfigDrainStatsRPCTimeout)
		stats, statsErr := e.vmm.Stats(statsCtx, lastNodeID)
		statsCancel()
		receivedAt := time.Now()
		var (
			inflight int64
			observed bool
		)
		if statsErr == nil && stats != nil {
			for _, row := range stats.Instances {
				if row.InstanceID == instanceID {
					inflight = row.InflightRequests
					observed = true
					break
				}
			}
		}
		if statsErr != nil || !observed || !receivedAt.After(acknowledgedAt) {
			lastReason = runtimeConfigDrainReasonTelemetryMissing
			lastInflight = 0
			lastStatsErr = statsErr
			if statsErr == nil && !observed {
				lastStatsErr = errors.New("vmmd stats did not report the resident instance")
			} else if statsErr == nil && !receivedAt.After(acknowledgedAt) {
				lastStatsErr = errors.New("vmmd stats receipt predates route acknowledgement")
			}
			zeroSince = time.Time{}
			lastZeroObserved = time.Time{}
		} else if inflight > 0 {
			lastReason = runtimeConfigDrainReasonRequestsActive
			lastInflight = inflight
			lastStatsErr = nil
			zeroSince = time.Time{}
			lastZeroObserved = time.Time{}
		} else if inflight < 0 {
			lastReason = runtimeConfigDrainReasonTelemetryMissing
			lastInflight = inflight
			lastStatsErr = errors.New("vmmd reported a negative in-flight request count")
			zeroSince = time.Time{}
			lastZeroObserved = time.Time{}
		} else {
			lastReason = runtimeConfigDrainReasonQuietPeriod
			lastInflight = 0
			lastStatsErr = nil
			if zeroSince.IsZero() || (!lastZeroObserved.IsZero() && receivedAt.Sub(lastZeroObserved) > TelemetryFreshness) {
				zeroSince = receivedAt
			}
			lastZeroObserved = receivedAt
			if receivedAt.Sub(zeroSince) >= quietFor {
				return nil
			}
		}
		select {
		case <-drainCtx.Done():
			failure := runtimeConfigDrainFailure{
				instanceID: instanceID,
				nodeID:     lastNodeID,
				reason:     lastReason,
				inflight:   lastInflight,
				cause:      drainCtx.Err(),
			}
			if e.log != nil {
				fields := []any{"app", appID, "instance", instanceID, "node_id", lastNodeID,
					"drain_reason", lastReason, "inflight_requests", lastInflight, "err", drainCtx.Err()}
				if lastStatsErr != nil {
					fields = append(fields, "telemetry_error", lastStatsErr)
				}
				e.log.Warn("sched: runtime config request drain incomplete", fields...)
			}
			return failure
		case <-ticker.C:
		}
	}
}

// isConcurrencyRefusal reports an admission refused at the app's concurrency
// ceiling.
func isConcurrencyRefusal(err error) bool {
	var problem *api.Problem
	return errors.As(err, &problem) && problem.Code == api.CodePlanLimitConcur
}

// logRuntimeConfigCapRefusal records what the ledger counted against an app
// whose restart replacement was refused at the cap, beside the instance rows
// the restart saw, so a leaked reservation can be named.
func (e *Engine) logRuntimeConfigCapRefusal(appID, deploymentID string, instances []state.Instance, refusal error) {
	if e.log == nil {
		return
	}
	rows := make([]string, 0, len(instances))
	for _, instance := range instances {
		rows = append(rows, instance.ID+"="+instance.State)
	}
	held := e.ledger.AppReservations(appID)
	reservations := make([]string, 0, len(held))
	for _, r := range held {
		reservations = append(reservations, fmt.Sprintf("%s deployment=%s env=%q node=%s counts=%t frozen=%t admitted=%s",
			r.Instance, r.DeploymentID, r.EnvironmentKey, r.NodeID, r.CountsConcurrency, r.Frozen, r.AdmittedAt.UTC().Format(time.RFC3339)))
	}
	e.log.Warn("sched: runtime config restart refused at the concurrency cap; retiring a predecessor first",
		"app", appID, "deployment", deploymentID, "err", refusal, "instances", rows, "ledger", reservations)
}

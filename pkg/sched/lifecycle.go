package sched

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

const serviceRolloutTimeout = 10 * time.Minute

func instanceModeForApp(app state.App) string {
	switch app.Manifest.ExecutionMode {
	case api.ExecutionModeService:
		return string(state.InstanceModeService)
	case api.ExecutionModeWorker:
		return string(state.InstanceModeWorker)
	case api.ExecutionModeJob:
		return string(state.InstanceModeJob)
	default:
		return string(state.InstanceModeNormal)
	}
}

// refusesRequestWake reports whether request-driven admission refuses app,
// booting in mode, because it has no request listener (PR-D, issue #462).
func refusesRequestWake(app state.App, mode string) bool {
	return app.WorkloadClass == state.WorkloadClassWorker ||
		mode == string(state.InstanceModeWorker) || mode == string(state.InstanceModeJob)
}

func desiredServiceReplicas(manifest state.AppManifest) int {
	if manifest.ServiceReplicas == nil {
		return 1
	}
	return manifest.ServiceReplicas.Desired
}

// serviceReplicaStatus is the scheduler's readiness projection for one
// service deployment. A service target is about healthy serving capacity, not
// merely rows that still hold a RAM reservation:
//
//   - ready replicas are RUNNING and pass every configured ingress probe;
//   - unready running replicas reserve capacity while readiness recovers;
//   - starting replicas are still in WAKING/COLD_BOOTING;
//   - draining replicas are leaving service (SNAPSHOTTING/MIGRATING); and
//   - unavailable replicas are paused (WARM/FROZEN); parked and terminal
//     rows are not listed (listServiceReplicas).
//
// The in-flight buckets are deliberately separate from ready. This prevents a
// scale-down from parking the last healthy replica just because a replacement
// is still booting, while still preventing the reconciler from admitting
// duplicate replacements for work already in flight.
type serviceReplicaStatus struct {
	ready       int
	unready     int
	starting    int
	draining    int
	unavailable int
}

func (s serviceReplicaStatus) inFlight() int {
	return s.starting + s.draining
}

func (s serviceReplicaStatus) managed() int {
	return s.ready + s.unready + s.inFlight()
}

func normalizedInstanceMode(mode string) string {
	if mode == "" {
		return string(state.InstanceModeNormal)
	}
	return mode
}

func instanceModeUsesSnapshots(mode string) bool {
	switch state.InstanceMode(normalizedInstanceMode(mode)) {
	case state.InstanceModeWorker, state.InstanceModeJob:
		return false
	default:
		return true
	}
}

func instanceModeMatchesApp(app state.App, ins state.Instance) bool {
	return normalizedInstanceMode(ins.Mode) == instanceModeForApp(app)
}

// listServiceReplicas returns the live service-mode rows of a deployment. Live,
// not CountsForConcurrency: a replica leaving service (snapshotting, migrating)
// must stay distinct from a boot already in flight. Parked and terminal rows
// are left out: they never serve again (a wake creates a new row), every
// caller acts only on live states, and they are the bulk of an app's
// retained history.
func listServiceReplicas(ctx context.Context, store state.Store, appID, deploymentID string) ([]state.Instance, error) {
	instances, err := liveInstancesOf(ctx, store, appID)
	if err != nil {
		return nil, err
	}
	replicas := make([]state.Instance, 0, len(instances))
	for _, ins := range instances {
		if ins.DeploymentID == deploymentID && ins.Mode == string(state.InstanceModeService) {
			replicas = append(replicas, ins)
		}
	}
	return replicas, nil
}

func classifyServiceReplicas(replicas []state.Instance) serviceReplicaStatus {
	var status serviceReplicaStatus
	for _, replica := range replicas {
		switch state.State(replica.State) {
		case state.StateRunning:
			status.ready++
		case state.StateWaking, state.StateColdBooting:
			status.starting++
		case state.StateDraining, state.StateSnapshotting, state.StateMigrating:
			status.draining++
		default:
			status.unavailable++
		}
	}
	return status
}

// Unready running replicas still reserve capacity, but cannot replace serving traffic.
func (e *Engine) classifyServiceReplicas(ctx context.Context, dep state.Deployment, replicas []state.Instance) (serviceReplicaStatus, error) {
	ready, err := state.ReadyServiceReplicas(ctx, e.store, dep, replicas)
	if err != nil {
		return serviceReplicaStatus{}, err
	}
	status := classifyServiceReplicas(replicas)
	for _, replica := range replicas {
		if state.State(replica.State) == state.StateRunning && !ready[replica.ID] {
			status.ready--
			status.unready++
		}
	}
	return status, nil
}

// observeServiceReplicaStatus projects the current serving capacity of an
// app onto the scheduler metrics registry. Terminal and parked rows remain
// in the instance table for reconciliation and retention, so unavailable is
// derived as the desired-capacity shortfall after active ready, starting, and
// draining rows are counted rather than treating historical rows as live
// replicas.
func (e *Engine) observeServiceReplicaStatus(ctx context.Context, app state.App, deployments []state.Deployment) {
	if e.ops == nil {
		return
	}
	desired := 0
	targets, err := e.serviceReplicaTargets(ctx, app, deployments)
	if err != nil {
		e.log.Warn("sched: observe deployed service targets", "app", app.ID, "err", err)
		return
	}
	for _, target := range targets {
		desired += target
	}
	instances, err := e.liveInstancesForApp(ctx, app.ID)
	if err != nil {
		e.log.Warn("sched: observe service replica status", "app", app.ID, "err", err)
		return
	}
	var status serviceReplicaStatus
	for _, dep := range deployments {
		var replicas []state.Instance
		for _, ins := range instances {
			if ins.DeploymentID == dep.ID && ins.Mode == string(state.InstanceModeService) {
				replicas = append(replicas, ins)
			}
		}
		actual, err := e.classifyServiceReplicas(ctx, dep, replicas)
		if err != nil {
			e.log.Warn("sched: observe service readiness", "deployment", dep.ID, "err", err)
			return
		}
		status.ready += actual.ready
		status.starting += actual.starting
		status.draining += actual.draining
	}
	status.unavailable = desired - status.ready - status.starting - status.draining
	if status.unavailable < 0 {
		status.unavailable = 0
	}
	e.ops.SetServiceReplicaStatus(app.ID, desired, status.ready, status.starting, status.draining, status.unavailable)
}

func listLiveDeploymentInstances(ctx context.Context, store state.Store, appID, deploymentID string) ([]state.Instance, error) {
	instances, err := liveInstancesOf(ctx, store, appID)
	if err != nil {
		return nil, err
	}
	live := make([]state.Instance, 0, len(instances))
	for _, ins := range instances {
		if ins.DeploymentID != deploymentID || !state.State(ins.State).CountsForConcurrency() {
			continue
		}
		live = append(live, ins)
	}
	return live, nil
}

func detachedServiceContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

func (e *Engine) scheduleServiceReconcile(ctx context.Context, deploymentID string) {
	if e == nil || e.store == nil || deploymentID == "" {
		return
	}
	e.mu.Lock()
	submit := e.serviceReconcileSubmit
	e.mu.Unlock()
	if submit != nil {
		dep, err := e.store.DeploymentByID(ctx, deploymentID)
		if err != nil {
			e.log.Warn("service recovery: resolve event app", "deployment", deploymentID, "err", err)
			return
		}
		submit(ctx, dep.AppID)
		return
	}
	go e.ReconcileServiceDeployment(detachedServiceContext(ctx), deploymentID)
}

// lockServiceDeployment takes deploymentID's replica reconciliation lock
// and returns its unlock.
func (e *Engine) lockServiceDeployment(deploymentID string) func() {
	return e.serviceMu.lock(deploymentID)
}

// lockServiceApp takes appID's service convergence lock and returns its
// unlock.
func (e *Engine) lockServiceApp(appID string) func() {
	return e.serviceAppMu.lock(appID)
}

// allocateServiceReplicaTargets distributes one scope's app-level service
// target across its live deployment generations. Traffic weights are used as
// the allocation signal, but every positive-weight generation gets one
// replica when the target is large enough to support it. This keeps a small
// canary warm without allowing a second live generation to duplicate the
// full target.
//
// The caller supplies deployments in deterministic order (LiveDeployments is
// newest first). That order is the final tie-breaker for equal weights and
// equal remainders.
func allocateServiceReplicaTargets(deployments []state.Deployment, desired int) map[string]int {
	targets := make(map[string]int, len(deployments))
	for _, dep := range deployments {
		targets[dep.ID] = 0
	}
	if len(deployments) == 0 || desired <= 0 {
		return targets
	}
	if len(deployments) == 1 {
		targets[deployments[0].ID] = desired
		return targets
	}

	weights := make([]int64, len(deployments))
	positive := make([]int, 0, len(deployments))
	var totalWeight int64
	for i, dep := range deployments {
		if dep.TrafficPercent <= 0 {
			continue
		}
		weights[i] = int64(dep.TrafficPercent)
		totalWeight += weights[i]
		positive = append(positive, i)
	}
	if len(positive) == 0 || totalWeight <= 0 {
		// Corrupt or legacy traffic metadata must not make every generation
		// unavailable. LiveDeployments is newest first, so prefer the newest
		// generation while the traffic split is repaired.
		targets[deployments[0].ID] = desired
		return targets
	}

	if desired < len(positive) {
		// The target cannot give every generation a floor. Prefer the highest
		// traffic weights, with the stable input order as the tie-breaker.
		sort.SliceStable(positive, func(i, j int) bool {
			return weights[positive[i]] > weights[positive[j]]
		})
		for _, index := range positive[:desired] {
			targets[deployments[index].ID]++
		}
		return targets
	}

	for _, index := range positive {
		targets[deployments[index].ID] = 1
	}
	remaining := desired - len(positive)
	if remaining == 0 {
		return targets
	}

	type remainder struct {
		index  int
		value  int64
		weight int64
	}
	remainders := make([]remainder, 0, len(positive))
	assigned := 0
	for _, index := range positive {
		numerator := int64(remaining) * weights[index]
		whole := int(numerator / totalWeight)
		targets[deployments[index].ID] += whole
		assigned += whole
		remainders = append(remainders, remainder{
			index:  index,
			value:  numerator % totalWeight,
			weight: weights[index],
		})
	}

	// Largest remainder makes the integer allocation sum exactly to desired.
	// Higher traffic wins exact ties so a 25/75 split with four replicas is
	// allocated 1/3 rather than depending on map or database iteration order.
	sort.SliceStable(remainders, func(i, j int) bool {
		if remainders[i].value != remainders[j].value {
			return remainders[i].value > remainders[j].value
		}
		return remainders[i].weight > remainders[j].weight
	})
	for i := assigned; i < remaining; i++ {
		index := remainders[i-assigned].index
		targets[deployments[index].ID]++
	}
	return targets
}

func normalizedDeploymentScope(scope string) string {
	if scope == "" {
		return "default"
	}
	return scope
}

// serviceReplicaTargets computes allocations independently per deployment
// scope. Canary generations in one scope share that scope's target; unrelated
// staging/prod scopes retain their own service capacity.
func (e *Engine) serviceReplicaTargets(ctx context.Context, app state.App, deployments []state.Deployment) (map[string]int, error) {
	rules, err := e.store.ListMirrorRules(ctx, app.ID)
	if err != nil {
		return nil, err
	}
	mirrorDeployments := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		mirrorDeployments[rule.MirrorDeploymentID] = struct{}{}
	}

	byScope := make(map[string][]state.Deployment)
	for _, dep := range deployments {
		if _, mirror := mirrorDeployments[dep.ID]; mirror {
			continue
		}
		scope := normalizedDeploymentScope(dep.Scope)
		byScope[scope] = append(byScope[scope], dep)
	}

	targets := make(map[string]int, len(deployments))
	for _, scoped := range byScope {
		deployedApp, active, err := e.serviceReplicaTargetApp(ctx, app, scoped)
		if err != nil {
			return nil, err
		}
		desired := 0
		if active && instanceModeForApp(deployedApp) == string(state.InstanceModeService) {
			desired = desiredServiceReplicas(deployedApp.Manifest)
		}
		for deploymentID, target := range allocateServiceReplicaTargets(scoped, desired) {
			targets[deploymentID] = target
		}
	}

	// Temporary graph staging and active graph members keep their exact targets
	// without reducing the traffic-weight allocation of serving generations.
	if store, ok := e.store.(state.ProjectReleaseStagingStore); ok {
		readiness, err := store.ServiceReleaseReadinessTargets(ctx, app.ID)
		if err != nil {
			return nil, err
		}
		for id, desired := range readiness {
			if _, managed := targets[id]; managed && desired > targets[id] {
				targets[id] = desired
			}
		}
	}
	return targets, nil
}

// Select the deployed settings through the same active release/traffic lane
// as wakes. A newer dark generation or desired head cannot replace them.
func (e *Engine) serviceReplicaTargetApp(ctx context.Context, app state.App, deployments []state.Deployment) (state.App, bool, error) {
	scope := normalizedDeploymentScope(deployments[0].Scope)
	selected, err := state.ResolveEnvironmentDeployment(ctx, e.store, app.ID, scope)
	if errors.Is(err, state.ErrNotFound) {
		// Retain the established repair fallback for all-zero legacy traffic.
		for _, deployment := range deployments {
			if deployment.TrafficPercent > 0 {
				return state.App{}, false, err
			}
		}
		selected, err = deployments[0], nil
	}
	if err != nil {
		return state.App{}, false, err
	}
	if normalizedDeploymentScope(selected.Scope) != scope {
		return state.App{}, false, nil // The other production alias owns traffic.
	}
	for _, deployment := range deployments {
		if deployment.ID == selected.ID {
			resolved, err := state.ResolveAppForDeployment(ctx, e.store, app, deployment)
			if err != nil {
				return state.App{}, false, err
			}
			resolved, err = state.AppForDeploymentRuntime(resolved, deployment)
			return resolved, true, err
		}
	}
	return state.App{}, false, state.ErrConflict
}

func serviceRolloutScope(dep state.Deployment) string {
	return normalizedDeploymentScope(dep.Scope)
}

func activeServiceRollouts(deployments []state.Deployment) map[string]state.Deployment {
	rollouts := make(map[string]state.Deployment)
	for _, dep := range deployments {
		if dep.Status != state.DeployLive || !state.IsServiceRollout(dep) {
			continue
		}
		scope := serviceRolloutScope(dep)
		current, ok := rollouts[scope]
		if !ok || dep.CreatedAt.After(current.CreatedAt) ||
			(dep.CreatedAt.Equal(current.CreatedAt) && dep.ID > current.ID) {
			rollouts[scope] = dep
		}
	}
	return rollouts
}

func previousServiceDeployment(rollout state.Deployment, deployments []state.Deployment) state.Deployment {
	var previous state.Deployment
	for _, dep := range deployments {
		if pinned := rollout.ServiceRolloutHandoff.PredecessorDeploymentID; pinned != "" && dep.ID != pinned {
			continue
		}
		if dep.ID == rollout.ID || dep.AppID != rollout.AppID || dep.Status != state.DeployLive ||
			serviceRolloutScope(dep) != serviceRolloutScope(rollout) ||
			state.IsServiceRollout(dep) {
			continue
		}
		if rollout.ServiceRolloutHandoff.PredecessorDeploymentID == "" && !rollout.CreatedAt.IsZero() && dep.CreatedAt.After(rollout.CreatedAt) {
			continue
		}
		if previous.ID == "" || dep.CreatedAt.After(previous.CreatedAt) ||
			(dep.CreatedAt.Equal(previous.CreatedAt) && dep.ID > previous.ID) {
			previous = dep
		}
	}
	return previous
}

func serviceRolloutStartedAt(dep state.Deployment) time.Time {
	if dep.RolloutStartedAt != nil {
		return *dep.RolloutStartedAt
	}
	return dep.CreatedAt
}

func serviceRolloutTimedOut(dep state.Deployment, now time.Time) bool {
	started := serviceRolloutStartedAt(dep)
	return !started.IsZero() && now.Sub(started) >= serviceRolloutTimeout
}

func (e *Engine) emitServiceRolloutChange(ctx context.Context, appID, deploymentID string, status state.DeploymentStatus) {
	payload, _ := json.Marshal(map[string]any{
		"kind":          "service_rollout",
		"status":        string(status),
		"app_id":        appID,
		"deployment_id": deploymentID,
	})
	if err := e.Notifier().Notify(ctx, db.NotifyDeploymentChanged, string(payload)); err != nil {
		e.log.Warn("sched: notify service rollout change", "app", appID, "deployment", deploymentID, "status", status, "err", err)
	}
}

// drainServiceDeploymentInstances releases a generation after the traffic
// handoff. A successful generation is parked so its snapshot remains a useful
// rollback cache; an aborted, never-serving generation is hard-stopped.
func (e *Engine) drainServiceDeploymentInstances(ctx context.Context, deploymentID string, preserveSnapshot bool) {
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service rollout drain", "deployment", deploymentID, "err", err)
		}
		return
	}
	replicas, err := listServiceReplicas(ctx, e.store, dep.AppID, deploymentID)
	if err != nil {
		e.log.Warn("sched: list service rollout drain", "deployment", deploymentID, "err", err)
		return
	}
	for _, replica := range replicas {
		fresh, err := e.store.InstanceByID(ctx, replica.ID)
		if err != nil {
			continue
		}
		switch state.State(fresh.State) {
		case state.StateRunning:
			if preserveSnapshot {
				if err := e.Park(ctx, fresh.ID); err != nil {
					e.log.Warn("sched: park old service rollout replica", "instance", fresh.ID, "deployment", deploymentID, "err", err)
				}
				continue
			}
			if err := e.Evict(ctx, fresh.ID); err != nil {
				e.log.Warn("sched: stop aborted service rollout replica", "instance", fresh.ID, "deployment", deploymentID, "err", err)
			}
		case state.StateWaking, state.StateColdBooting:
			destroyCtx := context.WithoutCancel(ctx)
			if err := e.timedDestroy(destroyCtx, fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
				e.log.Warn("sched: destroy service rollout wake", "instance", fresh.ID, "deployment", deploymentID, "err", err)
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
		case state.StateDraining:
			// Runtime-config refresh owns this non-routable row and its
			// route/request drain barriers. Leave it to that durable handoff.
		}
	}
}

// drainDeploymentInstances releases every serving instance for a deployment
// after a stable cutover (including request-mode/function instances). The
// service rollout helper above intentionally scopes to service replicas; a
// rollback of a hot request deployment needs the same lifecycle handoff or a
// one-instance plan can remain occupied by the superseded revision.
//
// Every schedd receives the deployment_changed notification; only the app's
// owner drains (production-us hunt #8: three schedds parked the same
// instance at once, failing with "exclusive operation busy" and "illegal
// edge stopped→parked", and the instances lingered until the idle timeout).
// The reaper repeats this drain for superseded deployments that still have
// live instances, so a lost or failed notification is repaired.
//
// preserveSnapshot is ignored for a managed cache's deployment: its VMs are
// always stopped, running and frozen alike, never parked or captured
// (ADR-20261116192126 amendment 9). Both callers drain a superseded or ended
// deployment, whose data a newer VM holds or nobody needs; a caller that must
// keep a cache's memory has to park it instead.
func (e *Engine) drainDeploymentInstances(ctx context.Context, deploymentID string, preserveSnapshot bool) {
	if e == nil || e.store == nil || deploymentID == "" {
		return
	}
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load deployment drain", "deployment", deploymentID, "err", err)
		}
		return
	}
	app, err := e.store.AppByID(ctx, dep.AppID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load app for deployment drain", "deployment", deploymentID, "app", dep.AppID, "err", err)
		}
		return
	}
	if !e.ownsApp(app) {
		return
	}
	if runsManagedValkey(dep) {
		// A replaced cache VM is stopped, not parked: the VM that replaced
		// it holds the data, a park would capture an older copy (retired
		// again by ADR-20261116192126 amendment 7), and a cache's pooled
		// clients keep canceling the park, which left the old VM answering
		// stale reads until the reaper (amendment 9).
		preserveSnapshot = false
	}
	instances, err := e.liveInstancesForApp(ctx, dep.AppID)
	if err != nil {
		e.log.Warn("sched: list deployment drain", "deployment", deploymentID, "err", err)
		return
	}
	for _, candidate := range instances {
		if candidate.DeploymentID != deploymentID {
			continue
		}
		fresh, err := e.store.InstanceByID(ctx, candidate.ID)
		if err != nil {
			continue
		}
		switch state.State(fresh.State) {
		case state.StateRunning:
			if fresh.Mode == string(state.InstanceModeWorker) {
				if err := e.beginWorkerStop(ctx, fresh, e.workerStopOptions(app)); err != nil {
					e.log.Warn("sched: drain superseded worker", "instance", fresh.ID, "err", err)
				}
				continue
			}
			if preserveSnapshot {
				if err := e.Park(ctx, fresh.ID); err != nil {
					e.log.Warn("sched: park superseded deployment instance", "instance", fresh.ID, "deployment", deploymentID, "err", err)
				}
			} else if err := e.Evict(ctx, fresh.ID); err != nil {
				e.log.Warn("sched: evict superseded deployment instance", "instance", fresh.ID, "deployment", deploymentID, "err", err)
			}
		case state.StateWaking, state.StateColdBooting:
			if err := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
				e.log.Warn("sched: destroy superseded deployment wake", "instance", fresh.ID, "deployment", deploymentID, "err", err)
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
		case state.StateFrozen:
			// ADR-1151: a frozen VM of a superseded deployment is never
			// thawed again. Park it while its snapshot is kept, stop it
			// when the snapshot goes too.
			if preserveSnapshot {
				if err := e.ParkFrozen(ctx, fresh.ID, "superseded"); err != nil {
					e.log.Warn("sched: park superseded frozen instance", "instance", fresh.ID, "deployment", deploymentID, "err", err)
				}
				continue
			}
			if err := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
				e.log.Warn("sched: destroy superseded frozen instance", "instance", fresh.ID, "deployment", deploymentID, "err", err)
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
		case state.StateSnapshotting:
			// An in-flight snapshot is already releasing the serving slot;
			// let it finish so the rollback cache remains valid.
		case state.StateDraining:
			// Runtime-config refresh owns this withdrawn row through teardown.
		}
	}
}

type serviceRouteSubscriber interface {
	Subscribe(context.Context, []string) (<-chan db.Notification, error)
}

func serviceRouteAckStreamFailure(waitCtx context.Context) (reason, outcome string) {
	if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		return "route_convergence_timeout", "timeout"
	}
	return "route_ack_stream_closed", "error"
}

type serviceRouteGenerationStore interface {
	NextDeploymentRouteGeneration(context.Context) (int64, error)
}

func servingGatewayNames(nodes []state.ComputeNode) map[string]struct{} {
	expected := make(map[string]struct{})
	for _, node := range nodes {
		name := strings.TrimSpace(node.Name)
		role := ""
		if node.Role != nil {
			role = strings.TrimSpace(*node.Role)
		}
		if name == "" || !node.Active || (role != "compute-only" && role != "compute-node") ||
			node.GatewayTargetURL == nil || strings.TrimSpace(*node.GatewayTargetURL) == "" {
			continue
		}
		expected[name] = struct{}{}
	}
	return expected
}

func serviceRouteFleetConfigured(nodes []state.ComputeNode, ownerNodeID string) bool {
	if strings.TrimSpace(ownerNodeID) != "" {
		return true
	}
	for _, node := range nodes {
		name := strings.TrimSpace(node.Name)
		if name != "" && name != state.DefaultLocalNodeName {
			return true
		}
	}
	return false
}

func sortedServiceGatewaySet(values map[string]struct{}) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) updateServiceRolloutHandoff(ctx context.Context, deploymentID string, mutate func(*state.ServiceRolloutHandoff)) {
	// A runtime-configuration restart converges routes without a deployment
	// rollout and passes no rollout id. Looking up "" made Postgres reject
	// the uuid on every phase update (production-us hunt #9, H9-102: a burst
	// of "load service rollout handoff: invalid input syntax for type uuid"
	// warnings per restart).
	if deploymentID == "" {
		return
	}
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service rollout handoff", "deployment", deploymentID, "err", err)
		}
		return
	}
	handoff := dep.ServiceRolloutHandoff
	mutate(&handoff)
	now := time.Now().UTC()
	handoff.UpdatedAt = &now
	if _, err := e.store.UpdateServiceRolloutHandoff(ctx, deploymentID, handoff); err != nil &&
		!errors.Is(err, state.ErrServiceRolloutInvalid) && !errors.Is(err, state.ErrNotFound) {
		e.log.Warn("sched: persist service rollout handoff", "deployment", deploymentID, "phase", handoff.Phase, "err", err)
	}
}

func (e *Engine) failServiceRolloutHandoff(ctx context.Context, deploymentID, phase, reason string, missing []string) {
	e.updateServiceRolloutHandoff(ctx, deploymentID, func(h *state.ServiceRolloutHandoff) {
		h.Phase = phase
		h.LastError = reason
		h.MissingGateways = append([]string(nil), missing...)
	})
}

// waitForServiceRouteConvergence publishes a unique routing generation and
// waits for every registered serving gateway to confirm that both its weight
// table and live targets reflect the cutover. The caller has already retained
// the predecessor as a live zero-weight generation, so every failure path is
// safe: old requests continue while reconciliation retries.
func (e *Engine) waitForServiceRouteConvergence(ctx context.Context, appID, deploymentID string) (acknowledgedAt time.Time, fleetBarrier bool, ok bool) {
	return e.waitForServiceRouteConvergenceForRollout(ctx, appID, deploymentID, deploymentID, state.ServiceRolloutActionPromote)
}

func (e *Engine) waitForServiceRouteConvergenceForRollout(ctx context.Context, appID, rolloutID, deploymentID, action string) (acknowledgedAt time.Time, fleetBarrier bool, ok bool) {
	started := time.Now()
	nodes, err := e.store.ListComputeNodes(ctx, false)
	if err != nil {
		e.log.Warn("sched: list serving gateways for rollout", "app", appID, "deployment", deploymentID, "err", err)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "list_serving_gateways_failed", nil)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, false, false
	}
	expected := servingGatewayNames(nodes)
	if len(expected) == 0 {
		if serviceRouteFleetConfigured(nodes, e.ownerNodeID) {
			e.log.Warn("sched: no active serving gateways registered for rollout", "app", appID, "deployment", deploymentID)
			e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "no_active_serving_gateways", nil)
			e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "timeout", time.Since(started).Seconds())
			return time.Time{}, true, false
		}
		// Legacy single-box and unit-test installs have no registered gateway
		// identity. Preserve their existing notify path without pretending it
		// provides a fleet acknowledgement or telemetry drain barrier.
		e.emitServiceRolloutChange(ctx, appID, deploymentID, state.DeployLive)
		now := time.Now().UTC()
		e.updateServiceRolloutHandoff(ctx, rolloutID, func(h *state.ServiceRolloutHandoff) {
			h.Phase = state.ServiceRolloutPhaseDraining
			h.LastError = ""
			h.AcknowledgedAt = &now
		})
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "success", time.Since(started).Seconds())
		return now, false, true
	}
	expectedNames := sortedServiceGatewaySet(expected)
	subscriber, available := e.notif.(serviceRouteSubscriber)
	if !available {
		e.log.Warn("sched: deployment route acknowledgement subscriber unavailable", "app", appID, "deployment", deploymentID)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_ack_subscriber_unavailable", expectedNames)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, true, false
	}
	allocator, available := e.store.(serviceRouteGenerationStore)
	if !available {
		e.log.Warn("sched: deployment route generation store unavailable", "app", appID, "deployment", deploymentID)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_generation_store_unavailable", expectedNames)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, true, false
	}
	generation, err := allocator.NextDeploymentRouteGeneration(ctx)
	if err != nil {
		e.log.Warn("sched: allocate deployment route generation", "app", appID, "deployment", deploymentID, "err", err)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_generation_allocation_failed", expectedNames)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, true, false
	}
	e.updateServiceRolloutHandoff(ctx, rolloutID, func(h *state.ServiceRolloutHandoff) {
		h.Phase = state.ServiceRolloutPhaseRouting
		h.Generation = generation
		h.ExpectedGateways = append([]string(nil), expectedNames...)
		h.AcknowledgedGateways = nil
		h.MissingGateways = append([]string(nil), expectedNames...)
		h.LastError = ""
	})
	payloadBytes, err := json.Marshal(db.DeploymentRouteChangedPayload{
		AppID: appID, DeploymentID: deploymentID, Generation: generation,
	})
	if err != nil {
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_payload_encode_failed", expectedNames)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, true, false
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(api.ServiceRouteConvergenceTimeoutSeconds)*time.Second)
	defer cancel()
	events, err := subscriber.Subscribe(waitCtx, []string{db.NotifyDeploymentRouteAck})
	if err != nil {
		e.log.Warn("sched: subscribe deployment route acknowledgements", "app", appID, "deployment", deploymentID, "generation", generation, "err", err)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_ack_subscribe_failed", expectedNames)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, true, false
	}
	payload := string(payloadBytes)
	if err := e.Notifier().Notify(waitCtx, db.NotifyDeploymentRouteChanged, payload); err != nil {
		e.log.Warn("sched: publish deployment route generation", "app", appID, "deployment", deploymentID, "generation", generation, "err", err)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_publish_failed", expectedNames)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
		return time.Time{}, true, false
	}
	retry := time.NewTicker(time.Duration(api.ServiceRouteNotificationRetryMilliseconds) * time.Millisecond)
	defer retry.Stop()
	seen := make(map[string]struct{}, len(expected))
	for len(seen) < len(expected) {
		if action == state.ServiceRolloutActionPromote && e.serviceRolloutReadinessLost(waitCtx, rolloutID) {
			e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "candidate_readiness_withdrawn", expectedNames)
			e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "error", time.Since(started).Seconds())
			return time.Time{}, true, false
		}

		select {
		case <-waitCtx.Done():
			missing := make([]string, 0, len(expected)-len(seen))
			for node := range expected {
				if _, found := seen[node]; !found {
					missing = append(missing, node)
				}
			}
			sort.Strings(missing)
			e.log.Warn("sched: deployment route convergence incomplete", "app", appID, "deployment", deploymentID, "generation", generation, "missing", strings.Join(missing, ","))
			e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, "route_convergence_timeout", missing)
			e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "timeout", time.Since(started).Seconds())
			return time.Time{}, true, false
		case event, open := <-events:
			if !open {
				// SubscribeWithReconnect closes its output when waitCtx expires.
				// Both this case and waitCtx.Done are then ready, so select may
				// choose the channel first; preserve the actual timeout outcome.
				reason, outcome := serviceRouteAckStreamFailure(waitCtx)
				missing := expectedNames
				if outcome == "timeout" {
					missing = make([]string, 0, len(expected)-len(seen))
					for node := range expected {
						if _, found := seen[node]; !found {
							missing = append(missing, node)
						}
					}
					sort.Strings(missing)
					e.log.Warn("sched: deployment route convergence incomplete", "app", appID, "deployment", deploymentID, "generation", generation, "missing", strings.Join(missing, ","))
				}
				e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseRouting, reason, missing)
				e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, outcome, time.Since(started).Seconds())
				return time.Time{}, true, false
			}
			ack, parseErr := db.ParseDeploymentRouteAckPayload(event.Payload)
			if parseErr != nil || ack.Generation != generation {
				continue
			}
			if _, wanted := expected[ack.Node]; wanted {
				seen[ack.Node] = struct{}{}
				missing := make(map[string]struct{}, len(expected)-len(seen))
				for node := range expected {
					if _, ok := seen[node]; !ok {
						missing[node] = struct{}{}
					}
				}
				acknowledged := sortedServiceGatewaySet(seen)
				missingNames := sortedServiceGatewaySet(missing)
				e.updateServiceRolloutHandoff(ctx, rolloutID, func(h *state.ServiceRolloutHandoff) {
					h.AcknowledgedGateways = acknowledged
					h.MissingGateways = missingNames
				})
			}
		case <-retry.C:
			_ = e.Notifier().Notify(waitCtx, db.NotifyDeploymentRouteChanged, payload)
		}
	}
	now := time.Now().UTC()
	e.updateServiceRolloutHandoff(ctx, rolloutID, func(h *state.ServiceRolloutHandoff) {
		h.Phase = state.ServiceRolloutPhaseDraining
		h.LastError = ""
		h.MissingGateways = nil
		h.AcknowledgedAt = &now
	})
	e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseRouting, "success", time.Since(started).Seconds())
	return now, true, true
}

// waitForServiceDeploymentDrain requires post-ack, fresh telemetry showing a
// quiet zero-inflight window for every predecessor replica. Missing or stale
// telemetry fails safe and keeps the predecessor resident.
func (e *Engine) waitForServiceDeploymentDrain(ctx context.Context, appID, rolloutID, deploymentID, action string, acknowledgedAt time.Time) bool {
	started := time.Now()
	replicas, err := listServiceReplicas(ctx, e.store, appID, deploymentID)
	if err != nil {
		e.log.Warn("sched: list predecessor replicas for drain", "app", appID, "deployment", deploymentID, "err", err)
		e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseDraining, "list_drain_replicas_failed", nil)
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseDraining, "error", time.Since(started).Seconds())
		return false
	}
	ids := make([]string, 0, len(replicas))
	for _, replica := range replicas {
		if state.State(replica.State) == state.StateRunning {
			ids = append(ids, replica.ID)
		}
	}
	return e.waitForServiceReplicaDrain(ctx, appID, rolloutID, deploymentID, action, acknowledgedAt, ids)
}

func (e *Engine) waitForServiceReplicaDrain(ctx context.Context, appID, rolloutID, deploymentID, action string, acknowledgedAt time.Time, ids []string) bool {
	started := time.Now()
	if len(ids) == 0 {
		e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseDraining, "success", time.Since(started).Seconds())
		return true
	}
	drainCtx, cancel := context.WithTimeout(ctx, time.Duration(api.ServiceReplicaDrainTimeoutSeconds)*time.Second)
	defer cancel()
	quietFor := time.Duration(api.ServiceReplicaDrainQuietSeconds) * time.Second
	zeroSince := make(map[string]time.Time, len(ids))
	ticker := time.NewTicker(time.Duration(api.ServiceReplicaDrainPollMilliseconds) * time.Millisecond)
	defer ticker.Stop()
	for {
		if action == state.ServiceRolloutActionPromote && e.serviceRolloutReadinessLost(drainCtx, rolloutID) {
			e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseDraining, "candidate_readiness_withdrawn", nil)
			e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseDraining, "error", time.Since(started).Seconds())
			return false
		}

		now := time.Now()
		allQuiet := true
		for _, instanceID := range ids {
			fresh, loadErr := e.store.InstanceByID(drainCtx, instanceID)
			if errors.Is(loadErr, state.ErrNotFound) || (loadErr == nil && state.State(fresh.State) != state.StateRunning && state.State(fresh.State) != state.StateDraining) {
				continue
			}
			if loadErr != nil {
				allQuiet = false
				continue
			}
			inflight, receivedAt, observed := e.telemetryCache.LookupInflightRequests(instanceID, now)
			if !observed || !receivedAt.After(acknowledgedAt) {
				delete(zeroSince, instanceID)
				allQuiet = false
				continue
			}
			if inflight > 0 {
				delete(zeroSince, instanceID)
				allQuiet = false
				continue
			}
			started, seenZero := zeroSince[instanceID]
			if !seenZero {
				zeroSince[instanceID] = receivedAt
				allQuiet = false
				continue
			}
			if receivedAt.Sub(started) < quietFor {
				allQuiet = false
			}
		}
		if allQuiet {
			e.updateServiceRolloutHandoff(ctx, rolloutID, func(h *state.ServiceRolloutHandoff) { h.LastError = "" })
			e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseDraining, "success", time.Since(started).Seconds())
			return true
		}
		select {
		case <-drainCtx.Done():
			e.log.Warn("sched: predecessor request drain incomplete", "app", appID, "deployment", deploymentID)
			e.failServiceRolloutHandoff(ctx, rolloutID, state.ServiceRolloutPhaseDraining, "request_drain_timeout", nil)
			e.ops.ObserveServiceRolloutHandoffPhase(action, state.ServiceRolloutPhaseDraining, "timeout", time.Since(started).Seconds())
			return false
		case <-ticker.C:
		}
	}
}

// Route/drain waits must observe readiness changes while the app reconcile
// mutex is held; queued notifications alone cannot interrupt those waits.
func (e *Engine) serviceRolloutReadinessLost(ctx context.Context, rolloutID string) bool {
	if rolloutID == "" {
		return false
	}
	dep, err := e.store.DeploymentByID(ctx, rolloutID)
	if err != nil || dep.Status != state.DeployLive || !state.IsServiceRollout(dep) || dep.TrafficPercent == 0 || dep.ServiceRolloutHandoff.ActiveAbort() {
		return false
	}
	app, err := state.AppForDeployment(ctx, e.store, dep)
	if err != nil {
		return false
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		return false
	}
	replicas, err := listServiceReplicas(ctx, e.store, dep.AppID, dep.ID)
	if err != nil {
		return false
	}
	actual, err := e.classifyServiceReplicas(ctx, dep, replicas)
	return err == nil && actual.ready < state.ServiceRolloutReadyTarget(desiredServiceReplicas(app.Manifest), dep.TrafficPercent)
}

// A promotion can lose readiness after publishing weights but before its route
// and drain barriers finish. Persist the reverse direction before any traffic
// write so restarts and binding workers resume the same fenced abort.
func (e *Engine) recoverServiceRolloutReadiness(ctx context.Context, app state.App, rollout state.Deployment) bool {
	current, err := e.store.DeploymentByID(ctx, rollout.ID)
	if err != nil || current.Status != state.DeployLive || !state.IsServiceRollout(current) || current.TrafficPercent == 0 || current.ServiceRolloutHandoff.ActiveAbort() {
		return false
	}
	replicas, err := listServiceReplicas(ctx, e.store, app.ID, current.ID)
	if err != nil {
		return false
	}
	actual, err := e.classifyServiceReplicas(ctx, current, replicas)
	if err != nil || actual.ready >= state.ServiceRolloutReadyTarget(desiredServiceReplicas(app.Manifest), current.TrafficPercent) {
		return false
	}
	handoff := current.ServiceRolloutHandoff
	if handoff.PredecessorDeploymentID == "" {
		return false
	}
	now := e.now().UTC()
	handoff.Action, handoff.Phase = state.ServiceRolloutActionAbort, state.ServiceRolloutPhasePending
	handoff.Reason, handoff.LastError = "candidate readiness withdrawn", ""
	handoff.Generation, handoff.AcknowledgedAt, handoff.CompletedAt = 0, nil, nil
	handoff.ExpectedGateways, handoff.AcknowledgedGateways, handoff.MissingGateways = nil, nil, nil
	handoff.UpdatedAt = &now
	updated, err := e.store.UpdateServiceRolloutHandoff(ctx, current.ID, handoff)
	if err != nil {
		e.log.Warn("sched: persist readiness withdrawal recovery", "deployment", current.ID, "err", err)
		return false
	}
	e.reverseServiceRollout(ctx, app, updated)
	return true
}

func (e *Engine) finishServiceRollout(ctx context.Context, app state.App, rollout, previous state.Deployment) bool {
	if pinned := rollout.ServiceRolloutHandoff.PredecessorDeploymentID; pinned != "" && previous.ID != pinned {
		e.failServiceRolloutHandoff(ctx, rollout.ID, state.ServiceRolloutPhasePending, "predecessor_missing", nil)
		return false
	}

	if previous.ID != "" {
		if _, err := e.store.BeginServiceRolloutCutover(ctx, rollout.ID); err != nil {
			if !errors.Is(err, state.ErrServiceRolloutInvalid) && !errors.Is(err, state.ErrNotFound) {
				e.log.Warn("sched: begin service rollout cutover", "app", app.ID, "deployment", rollout.ID, "err", err)
			}
			if errors.Is(err, state.ErrServiceRolloutNotReady) {
				e.recoverServiceRolloutReadiness(ctx, app, rollout)
			}
			return false
		}
		acknowledgedAt, fleetBarrier, converged := e.waitForServiceRouteConvergenceForRollout(ctx, app.ID, rollout.ID, rollout.ID, state.ServiceRolloutActionPromote)
		if !converged {
			e.recoverServiceRolloutReadiness(ctx, app, rollout)
			return false
		}
		if fleetBarrier && !e.waitForServiceDeploymentDrain(ctx, app.ID, rollout.ID, previous.ID, state.ServiceRolloutActionPromote, acknowledgedAt) {
			e.recoverServiceRolloutReadiness(ctx, app, rollout)
			return false
		}
	}
	updated, err := e.store.FinalizeServiceRollout(ctx, rollout.ID)
	if err != nil {
		if !errors.Is(err, state.ErrServiceRolloutInvalid) && !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: finalize service rollout", "app", app.ID, "deployment", rollout.ID, "err", err)
		}
		if errors.Is(err, state.ErrServiceRolloutNotReady) {
			e.recoverServiceRolloutReadiness(ctx, app, rollout)
		}
		return false
	}
	if previous.ID != "" {
		e.drainServiceDeploymentInstances(ctx, previous.ID, true)
	}
	e.emitServiceRolloutChange(ctx, app.ID, updated.ID, updated.Status)
	return true
}

func (e *Engine) reverseServiceRollout(ctx context.Context, app state.App, rollout state.Deployment) bool {
	if err := e.prepareServiceAbortRecipient(ctx, rollout); err != nil {
		e.failServiceRolloutHandoff(ctx, rollout.ID, state.ServiceRolloutPhasePending, "abort_recipient_not_ready", nil)
		e.log.Warn("sched: restore service abort recipient", "deployment", rollout.ID, "err", err)
		return false
	}
	updated, err := e.store.BeginServiceRolloutAbort(ctx, rollout.ID)
	if err != nil {
		if !errors.Is(err, state.ErrServiceRolloutInvalid) && !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: begin service rollout abort", "app", app.ID, "deployment", rollout.ID, "err", err)
		}
		return false
	}
	predecessorID := updated.ServiceRolloutHandoff.PredecessorDeploymentID
	if predecessorID == "" {
		e.failServiceRolloutHandoff(ctx, rollout.ID, state.ServiceRolloutPhaseRouting, "predecessor_missing", nil)
		return false
	}
	acknowledgedAt, fleetBarrier, converged := e.waitForServiceRouteConvergenceForRollout(ctx, app.ID, rollout.ID, predecessorID, state.ServiceRolloutActionAbort)
	if !converged {
		return false
	}
	if fleetBarrier && !e.waitForServiceDeploymentDrain(ctx, app.ID, rollout.ID, rollout.ID, state.ServiceRolloutActionAbort, acknowledgedAt) {
		return false
	}
	if !e.finishServiceRolloutReplicaDrains(ctx, app.ID, updated, state.ServiceRolloutActionAbort) {
		return false
	}
	final, err := e.store.AbortServiceRollout(ctx, rollout.ID, updated.ServiceRolloutHandoff.Reason)
	if err != nil {
		if !errors.Is(err, state.ErrServiceRolloutInvalid) && !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: finalize service rollout abort", "app", app.ID, "deployment", rollout.ID, "err", err)
		}
		return false
	}
	e.drainServiceDeploymentInstances(ctx, rollout.ID, false)
	e.emitServiceRolloutChange(ctx, app.ID, predecessorID, state.DeployLive)
	e.emitServiceRolloutChange(ctx, app.ID, final.ID, final.Status)
	return true
}

// Reversing weights cannot replace a surviving candidate with an empty service
// generation. Repair the recipient under the normal admission gates first.
// A partial repair may be sufficient to route safely; the remaining replicas
// can recover after candidate teardown releases their overlap reservations.
func (e *Engine) prepareServiceAbortRecipient(ctx context.Context, rollout state.Deployment) error {
	id := rollout.ServiceRolloutHandoff.PredecessorDeploymentID
	if id == "" {
		return state.ErrServiceRolloutInvalid
	}
	previous, err := e.store.DeploymentByID(ctx, id)
	if err != nil {
		return err
	}
	if previous.AppID != rollout.AppID || serviceRolloutScope(previous) != serviceRolloutScope(rollout) || previous.Status != state.DeployLive {
		return state.ErrServiceRolloutInvalid
	}
	deployed, err := state.AppForDeployment(ctx, e.store, previous)
	if err != nil {
		return err
	}
	deployed, err = state.AppForDeploymentRuntime(deployed, previous)
	if err != nil || instanceModeForApp(deployed) != string(state.InstanceModeService) {
		return err
	}
	ready := func() (serviceReplicaStatus, error) {
		replicas, err := listServiceReplicas(ctx, e.store, rollout.AppID, id)
		if err != nil {
			return serviceReplicaStatus{}, err
		}
		return e.classifyServiceReplicas(ctx, previous, replicas)
	}
	status, err := ready()
	if err != nil || status.ready > 0 {
		return err
	}
	// Do not park existing reservations or exceed the declared target just
	// because an admitted replica has not completed its readiness gate.
	admitErr := e.convergeServiceReplicasToTarget(ctx, id, max(desiredServiceReplicas(deployed.Manifest), status.managed()), true)
	status, err = ready()
	if err != nil {
		return err
	}
	if status.ready > 0 {
		return nil
	}
	return errors.Join(state.ErrServiceRolloutNotReady, admitErr)
}

func (e *Engine) abortServiceRollout(ctx context.Context, app state.App, rollout state.Deployment, reason string) bool {
	updated, err := e.store.AbortServiceRollout(ctx, rollout.ID, reason)
	if err != nil {
		if !errors.Is(err, state.ErrServiceRolloutInvalid) && !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: abort service rollout", "app", app.ID, "deployment", rollout.ID, "err", err)
		}
		return false
	}
	e.drainServiceDeploymentInstances(ctx, rollout.ID, false)
	live, listErr := e.store.LiveDeployments(ctx, app.ID)
	if listErr == nil && len(live) > 0 {
		e.emitServiceRolloutChange(ctx, app.ID, live[0].ID, live[0].Status)
	} else {
		e.emitServiceRolloutChange(ctx, app.ID, updated.ID, updated.Status)
	}
	return true
}

// reconcileServiceRollout retains the full predecessor while the candidate is
// dark. At capacity it shifts verified traffic shares and drains the replaced
// predecessor replicas before admitting the next candidate replicas.
func (e *Engine) reconcileServiceRollout(ctx context.Context, app state.App, rollout state.Deployment, deployments []state.Deployment) error {
	if rollout.ServiceRolloutHandoff.ActiveAbort() {
		e.reverseServiceRollout(ctx, app, rollout)
		return nil
	}
	if len(rollout.ServiceRolloutHandoff.RetiringInstanceIDs) > 0 {
		if !e.finishServiceRolloutReplicaDrains(ctx, app.ID, rollout, state.ServiceRolloutActionPromote) {
			e.recoverServiceRolloutReadiness(ctx, app, rollout)
			return nil
		}
		current, err := e.store.DeploymentByID(ctx, rollout.ID)
		if err != nil {
			return err
		}
		rollout = current
	}
	desired := desiredServiceReplicas(app.Manifest)
	previous := previousServiceDeployment(rollout, deployments)
	replicas, err := listServiceReplicas(ctx, e.store, app.ID, rollout.ID)
	if err != nil {
		e.log.Warn("sched: list new service rollout replicas", "app", app.ID, "deployment", rollout.ID, "err", err)
		return err
	}
	status, err := e.classifyServiceReplicas(ctx, rollout, replicas)
	if err != nil {
		return err
	}
	if status.ready >= desired {
		e.finishServiceRollout(ctx, app, rollout, previous)
		return nil
	}
	if rollout.TrafficPercent > 0 && e.recoverServiceRolloutReadiness(ctx, app, rollout) {
		return nil
	}
	if serviceRolloutTimedOut(rollout, e.now().UTC()) {
		if rollout.TrafficPercent > 0 {
			e.requestServiceRolloutTimeoutAbort(ctx, app, rollout)
		} else {
			e.abortServiceRollout(ctx, app, rollout, "readiness timeout")
		}
		return nil
	}
	if previous.ID != "" {
		previousApp, err := state.AppForDeployment(ctx, e.store, previous)
		if err != nil {
			return err
		}
		previousApp, err = state.AppForDeploymentRuntime(previousApp, previous)
		if err != nil {
			return err
		}
		// Repair the predecessor allocation backed by its current traffic share.
		if instanceModeForApp(previousApp) == string(state.InstanceModeService) {
			target := desiredServiceReplicas(previousApp.Manifest)
			if rollout.TrafficPercent > 0 {
				replicas, err := listServiceReplicas(ctx, e.store, app.ID, previous.ID)
				if err != nil {
					return err
				}
				actual, err := e.classifyServiceReplicas(ctx, previous, replicas)
				if err != nil {
					return err
				}
				// Only the durable withdrawal handoff may remove replicas.
				target = max(actual.managed(), state.ServiceRolloutPredecessorTarget(target, rollout.TrafficPercent))
			}
			if err := e.convergeServiceReplicasToTarget(ctx, previous.ID, target, true); err != nil {
				return err
			}
		}
	}
	admitErr := e.convergeServiceReplicasToTarget(ctx, rollout.ID, desired, true)
	// Admission may synchronously reach RUNNING. Re-read so a fast boot can
	// complete the rollout without waiting for a second notification.
	ready, readErr := listServiceReplicas(ctx, e.store, app.ID, rollout.ID)
	if readErr == nil {
		status, err := e.classifyServiceReplicas(ctx, rollout, ready)
		if err != nil {
			return err
		}
		if status.ready >= desired {
			e.finishServiceRollout(ctx, app, rollout, previous)
		} else if previous.ID != "" && errors.Is(admitErr, errServiceCapacity) && e.advanceServiceRolloutStep(ctx, app, rollout, status.ready, desired) {
			return nil
		}
	}
	return errors.Join(readErr, admitErr)
}

// ReconcileServiceDeployment restores the app's service allocation after a
// deployment or instance notification. The allocation is app-scoped because
// a canary and its predecessor are both live during a rollout.
func (e *Engine) ReconcileServiceDeployment(ctx context.Context, deploymentID string) {
	ctx = detachedServiceContext(ctx)
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dep, err := e.store.DeploymentByID(readCtx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service deployment for app reconcile", "deployment", deploymentID, "err", err)
		}
		return
	}
	e.ReconcileServiceApp(ctx, dep.AppID)
}

// ReconcileServiceApp applies one globally consistent service allocation to
// every live deployment of an app. Steady-state surplus is parked before a
// deficit is admitted. Active rollout scopes are handled separately above and
// never park healthy predecessor capacity merely to make candidate headroom.
type serviceAllocationRecheckKey struct{}
type serviceGraphAdmissionKey struct{}

func (e *Engine) reconcileServiceAppOnce(ctx context.Context, appID string) error {
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service app", "app", appID, "err", err)
		}
		return err
	}
	if !e.ownsApp(app) {
		return nil
	}
	if app.Status != state.AppActive {
		return nil
	}
	deployments, err := e.store.LiveDeployments(ctx, appID)
	if err != nil {
		e.log.Warn("sched: list live service deployments", "app", appID, "err", err)
		return err
	}
	defer e.observeServiceReplicaStatus(ctx, app, deployments)
	handledScopes := make(map[string]struct{})
	rollouts := activeServiceRollouts(deployments)
	scopes := make([]string, 0, len(rollouts))
	for scope := range rollouts {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		rollout := rollouts[scope]
		deployed, err := state.ResolveAppForDeployment(ctx, e.store, app, rollout)
		if err != nil {
			return err
		}
		deployed, err = state.AppForDeploymentRuntime(deployed, rollout)
		if err != nil {
			return err
		}
		if instanceModeForApp(deployed) != string(state.InstanceModeService) {
			continue
		}
		handledScopes[scope] = struct{}{}
		if err := e.reconcileServiceRollout(ctx, deployed, rollout, deployments); err != nil {
			return err
		}
	}
	targets, err := e.serviceReplicaTargets(ctx, app, deployments)
	if err != nil {
		return err
	}
	for _, dep := range deployments {
		if _, handled := handledScopes[serviceRolloutScope(dep)]; handled {
			delete(targets, dep.ID)
		}
	}
	admissions, err := e.serviceAdmissionOrder(ctx, app, deployments)
	if err != nil {
		return err
	}
	// First release capacity from generations above their allocation.
	for _, dep := range deployments {
		target, ok := targets[dep.ID]
		if !ok {
			continue
		}
		if err := e.convergeServiceReplicasToTarget(ctx, dep.ID, target, false); err != nil {
			return err
		}
	}
	// Restore current routing before allocating spare capacity to candidates.
	for _, dep := range admissions {
		target, ok := targets[dep.ID]
		if !ok {
			continue
		}
		if err := e.convergeServiceReplicasToTarget(context.WithValue(ctx, serviceAllocationRecheckKey{}, true), dep.ID, target, true); err != nil {
			return err
		}
	}
	return nil
}

// Current graph recipients and weighted routes outrank temporary staging. A
// failed serving replica must not lose its replacement slot to a newer dark
// candidate after a scheduler restart or infrastructure failure.
func (e *Engine) serviceAdmissionOrder(ctx context.Context, app state.App, deployments []state.Deployment) ([]state.Deployment, error) {
	priority := map[string]int{}
	scopes := map[string]bool{}
	for _, dep := range deployments {
		priority[dep.ID] = 2
		if dep.TrafficPercent > 0 {
			priority[dep.ID] = 1
		}
		scopes[normalizedDeploymentScope(dep.Scope)] = true
	}
	if reader, ok := e.store.(state.ProjectReleaseSetReader); ok && app.ProjectID != "" {
		for scope := range scopes {
			release, err := reader.ActiveProjectReleaseSet(ctx, app.AccountID, app.ProjectID, scope)
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, member := range release.Members {
				if member.AppID == app.ID {
					priority[member.DeploymentID] = 0
				}
			}
		}
	}
	out := append([]state.Deployment(nil), deployments...)
	sort.SliceStable(out, func(i, j int) bool { return priority[out[i].ID] < priority[out[j].ID] })
	return out, nil
}

func (e *Engine) convergeServiceReplicas(ctx context.Context, deploymentID string) {
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service deployment", "deployment", deploymentID, "err", err)
		}
		return
	}
	app, err := e.store.AppByID(ctx, dep.AppID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service app", "app", dep.AppID, "deployment", deploymentID, "err", err)
		}
		return
	}
	if app.Status != state.AppActive {
		return
	}
	deployments, err := e.store.LiveDeployments(ctx, dep.AppID)
	if err != nil {
		e.log.Warn("sched: list live service deployments", "app", dep.AppID, "err", err)
		return
	}
	targets, err := e.serviceReplicaTargets(ctx, app, deployments)
	if err != nil {
		e.log.Warn("sched: allocate service replicas", "app", dep.AppID, "err", err)
		return
	}
	desired, ok := targets[deploymentID]
	if !ok {
		return
	}
	_ = e.convergeServiceReplicasToTarget(ctx, deploymentID, desired, true)
}

func (e *Engine) convergeServiceReplicasToTarget(ctx context.Context, deploymentID string, desired int, admit bool) error {
	if desired < 0 {
		desired = 0
	}
	defer e.lockServiceDeployment(deploymentID)()

	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service deployment", "deployment", deploymentID, "err", err)
			return err
		}
		return nil
	}
	if dep.Status != state.DeployLive {
		return nil
	}
	app, err := e.store.AppByID(ctx, dep.AppID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load service app", "app", dep.AppID, "deployment", deploymentID, "err", err)
			return err
		}
		return nil
	}
	if app.Status != state.AppActive {
		return nil
	}
	allocationApp := app
	app, err = state.ResolveAppForDeployment(ctx, e.store, app, dep)
	if err != nil {
		return err
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		return err
	}
	serviceMode := instanceModeForApp(app) == string(state.InstanceModeService)
	if serviceMode {
		mirror, mirrorErr := e.isMirrorDeployment(ctx, dep.AppID, dep.ID)
		if mirrorErr != nil {
			e.log.Warn("sched: check service mirror deployment", "app", dep.AppID, "deployment", dep.ID, "err", mirrorErr)
			return mirrorErr
		}
		if mirror {
			return nil
		}
	}
	if serviceMode {
		instances, listErr := listLiveDeploymentInstances(ctx, e.store, dep.AppID, dep.ID)
		if listErr != nil {
			e.log.Warn("sched: list incompatible service instances", "deployment", dep.ID, "err", listErr)
			return listErr
		}
		e.drainIncompatibleServiceReplicas(ctx, instances)
	}
	serviceReplicas, err := listServiceReplicas(ctx, e.store, dep.AppID, deploymentID)
	if err != nil {
		e.log.Warn("sched: list service replicas", "deployment", deploymentID, "err", err)
		return err
	}
	status, err := e.classifyServiceReplicas(ctx, dep, serviceReplicas)
	if err != nil {
		return err
	}
	// Never trade away healthy capacity while a replacement is still
	// booting. A deployment can temporarily exceed desired during a
	// scale-down, but it must not temporarily fall below desired because a
	// not-yet-ready replica was counted as equivalent to RUNNING.
	excess := status.ready - desired
	if desired == 0 {
		excess += status.unready
	}
	if excess > 0 {
		parked := e.parkSurplusServiceReplicas(ctx, serviceReplicas, excess)
		status.ready -= parked
	}
	if !admit || desired <= 0 {
		return nil
	}
	// Service capacity is a failure-isolation contract. Do not let the
	// app-level sticky-warm hint place every replica on the same compute node;
	// each admission still uses the normal capacity and ledger gates, but the
	// chooser sees current fleet headroom so replicas spread across the
	// available nodes.
	ctx = withServiceReplicaPlacementSpread(ctx)
	if store, ok := e.store.(state.ProjectReleaseStagingStore); ok {
		readiness, err := store.ServiceReleaseReadinessTargets(ctx, app.ID)
		if err != nil {
			return err
		}
		if readiness[deploymentID] > 0 {
			ctx = context.WithValue(ctx, serviceGraphAdmissionKey{}, true)
		}
	}
	for status.managed() < desired {
		// Re-read before each admission: cancellation, expiry or graph changes
		// during a slow boot cannot authorize another staged replica.
		if serviceMode && ctx.Value(serviceAllocationRecheckKey{}) == true && !state.IsServiceRollout(dep) {
			live, err := e.store.LiveDeployments(ctx, app.ID)
			if err != nil {
				return err
			}
			current, err := e.serviceReplicaTargets(ctx, allocationApp, live)
			if err != nil {
				return err
			}
			if current[deploymentID] < desired {
				desired = current[deploymentID]
			}
			if status.managed() >= desired {
				break
			}
		}
		result, admitErr := e.AdmitInstanceForDeployment(
			ctx, dep.AppID, dep.ID, dep.Scope, TriggerServiceReplica,
		)
		if admitErr != nil {
			e.log.Warn("sched: admit service replica", "app", dep.AppID, "deployment", dep.ID, "err", admitErr)
			var problem *api.Problem
			if errors.Is(admitErr, state.ErrNodeCapacity) || (errors.As(admitErr, &problem) && problem.Code == api.CodeCapacity) {
				return errors.Join(errServiceCapacity, admitErr)
			}
			return errors.Join(errServiceStartup, admitErr)
		}
		if result.AtCapacity {
			e.log.Debug("sched: service replica admission at capacity", "app", dep.AppID, "deployment", dep.ID)
			return errServiceCapacity
		}
		// Admission reserves capacity; continuous probe evidence is re-read
		// before this replica can advance the rollout.
		status.unready++
	}
	return nil
}

// scheduleWorkerReconcile submits an event-driven worker recovery pass.
// Periodic recovery also maintains the configured pool target. Parking the
// app or reducing desired demand, rather than stopping an individual replica,
// changes the target that recovery maintains.
func (e *Engine) scheduleWorkerReconcile(ctx context.Context, deploymentID string) {
	if e == nil || e.store == nil || deploymentID == "" {
		return
	}
	lookupCtx, cancel := context.WithTimeout(detachedServiceContext(ctx), 5*time.Second)
	defer cancel()
	dep, err := e.store.DeploymentByID(lookupCtx, deploymentID)
	if err != nil {
		e.log.Warn("sched: load worker recovery deployment", "deployment", deploymentID, "err", err)
		return
	}
	e.scheduleWorkerAppReconcile(ctx, dep.AppID)
}

// ReconcileWorkerDeployment resolves the app for an instance/deployment
// notification and delegates to the app-scoped singleton reconciler.
func (e *Engine) ReconcileWorkerDeployment(ctx context.Context, deploymentID string) {
	ctx = detachedServiceContext(ctx)
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Warn("sched: load worker deployment for app reconcile", "deployment", deploymentID, "err", err)
		}
		return
	}
	e.ReconcileWorkerApp(ctx, dep.AppID)
}

// workerDeploymentTargets selects one live generation per deployment scope.
// LiveDeployments is newest-first; the explicit sort keeps the selection
// deterministic for alternate Store implementations and equal timestamps.
func workerDeploymentTargets(deployments []state.Deployment) map[string]struct{} {
	ordered := append([]state.Deployment(nil), deployments...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].ID > ordered[j].ID
		}
		return ordered[i].CreatedAt.After(ordered[j].CreatedAt)
	})
	targets := make(map[string]struct{})
	seenScopes := make(map[string]struct{})
	for _, dep := range ordered {
		if dep.Status != state.DeployLive {
			continue
		}
		scope := normalizedDeploymentScope(dep.Scope)
		if _, exists := seenScopes[scope]; exists {
			continue
		}
		seenScopes[scope] = struct{}{}
		targets[dep.ID] = struct{}{}
	}
	return targets
}

func workerStatePreference(ins state.Instance) int {
	switch state.State(ins.State) {
	case state.StateRunning:
		return 0
	case state.StateWaking, state.StateColdBooting:
		return 1
	default:
		return 2
	}
}

// ReconcileWorkerApp converges worker mode to the queue-derived resident count
// for the newest live deployment in each scope. With no queue-depth policy the
// target remains one, preserving the original worker singleton behavior. It
// also drains worker rows after a mode switch, failed activation, or supersede.
// The same app-level mutex used by service allocation serializes mode switches
// without nesting appMu around admission or graceful stop calls.
func (e *Engine) ReconcileWorkerApp(ctx context.Context, appID string) {
	if err := e.ReconcileWorkerPools(detachedServiceContext(ctx), appID, TriggerWorkerSingleton); err != nil {
		e.log.Warn("sched: reconcile worker environments", "app", appID, "err", err)
	}
}

// ReconcileWorkerPool retains the legacy default-environment entry point.
// A caller with environment identity must use ReconcileWorkerPoolForScope.
func (e *Engine) ReconcileWorkerPool(ctx context.Context, appID string, desired int, trigger string) error {
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return err
	}
	return e.ReconcileWorkerPoolForScope(ctx, appID, state.DefaultInvocationDeploymentScope(app), desired, trigger)
}

// parseStopSignal parses a string signal representation (e.g. "SIGTERM", "TERM", "15",
// "SIGINT", "INT", "2", "SIGQUIT", "SIGKILL", etc.) into a syscall.Signal.
// Empty or unrecognised values fall back to SIGTERM.
func parseStopSignal(s string) syscall.Signal {
	s = strings.TrimSpace(strings.ToUpper(s))
	switch s {
	case "":
		return syscall.SIGTERM
	case "SIGTERM", "TERM", "15":
		return syscall.SIGTERM
	case "SIGINT", "INT", "2":
		return syscall.SIGINT
	case "SIGQUIT", "QUIT", "3":
		return syscall.SIGQUIT
	case "SIGHUP", "HUP", "1":
		return syscall.SIGHUP
	case "SIGUSR1", "USR1", "10":
		return syscall.SIGUSR1
	case "SIGUSR2", "USR2", "12":
		return syscall.SIGUSR2
	default:
		return syscall.SIGTERM
	}
}

// workerStopOptions returns StopOptions for a worker instance based on the app manifest.
func (e *Engine) workerStopOptions(app state.App) StopOptions {
	grace := app.Manifest.StopGracePeriodS
	if grace <= 0 {
		grace = 30
	}
	sig := parseStopSignal(app.Manifest.StopSignal)
	return StopOptions{
		Signal:       int32(sig),
		GraceSeconds: int32(grace),
	}
}

// stopManagedWorker removes one reconciler-owned worker without snapshots.
// RUNNING rows take the graceful OCI stop path. In-flight rows are destroyed
// under appMu so a concurrent boot cannot commit after the cleanup decision.
func (e *Engine) stopManagedWorker(ctx context.Context, instanceID string, opts ...StopOptions) error {
	for attempt := 0; attempt < 2; attempt++ {
		ins, err := e.store.InstanceByID(ctx, instanceID)
		if err != nil {
			if errors.Is(err, state.ErrNotFound) {
				return nil
			}
			return err
		}
		if state.State(ins.State) == state.StateRunning {
			var stopOpts StopOptions
			if len(opts) > 0 {
				stopOpts = opts[0]
			}
			_, err = e.StopInstance(ctx, instanceID, stopOpts)
			return err
		}
		if state.State(ins.State) == state.StateDraining {
			// Runtime-config refresh owns this withdrawn row through teardown.
			return nil
		}
		if !state.State(ins.State).CountsForRAM() {
			return nil
		}

		release := e.lockApp(ins.AppID)
		fresh, reloadErr := e.store.InstanceByID(ctx, instanceID)
		if reloadErr != nil {
			release()
			if errors.Is(reloadErr, state.ErrNotFound) {
				return nil
			}
			return reloadErr
		}
		if fresh.State != ins.State {
			release()
			continue
		}
		destroyErr := e.timedDestroy(ctx, fresh.NodeID, fresh.ID, DestroyTimeout)
		if destroyErr == nil {
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
		}
		release()
		return destroyErr
	}
	return nil
}

func (e *Engine) isMirrorDeployment(ctx context.Context, appID, deploymentID string) (bool, error) {
	rules, err := e.store.ListMirrorRules(ctx, appID)
	if err != nil {
		return false, err
	}
	for _, rule := range rules {
		if rule.MirrorDeploymentID == deploymentID {
			return true, nil
		}
	}
	return false, nil
}

// drainIncompatibleServiceReplicas removes request/worker/job instances that
// were already live when the app switched into service mode. They cannot count
// toward the service target and must release their resident admission before a
// service replica can be admitted. In-flight rows are destroyed as well: if a
// request-mode wake were allowed to finish after the mode switch, it could
// consume capacity as an extra RUNNING VM and never trigger a service
// reconciliation because its instance mode is not service.
func (e *Engine) drainIncompatibleServiceReplicas(ctx context.Context, instances []state.Instance) int {
	removed := 0
	for _, ins := range instances {
		// ADR-732: a fork is not a replica of any mode; the fork
		// coordinator owns its lifetime.
		if normalizedInstanceMode(ins.Mode) == string(state.InstanceModeService) ||
			ins.Mode == string(state.InstanceModeMirror) || state.NeverServes(ins.Mode) {
			continue
		}
		fresh, err := e.store.InstanceByID(ctx, ins.ID)
		if err != nil {
			if !errors.Is(err, state.ErrNotFound) {
				e.log.Warn("sched: reload incompatible service instance", "instance", ins.ID, "deployment", ins.DeploymentID, "err", err)
			}
			continue
		}
		switch state.State(fresh.State) {
		case state.StateRunning:
			if err := e.Park(ctx, fresh.ID); err != nil {
				e.log.Warn("sched: park incompatible service instance", "instance", fresh.ID, "deployment", fresh.DeploymentID, "err", err)
				continue
			}
			removed++
		case state.StateWaking, state.StateColdBooting:
			// A mode switch is an explicit lifecycle change. Destroy the
			// in-flight VM and close its reservation so the subsequent
			// service admit cannot be rejected by a stale request wake.
			destroyCtx := context.WithoutCancel(ctx)
			if err := e.timedDestroy(destroyCtx, fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
				e.log.Warn("sched: destroy incompatible service wake", "instance", fresh.ID, "deployment", fresh.DeploymentID, "err", err)
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
			removed++
		}
	}
	return removed
}

// parkSurplusServiceReplicas drains the oldest RUNNING service instances first.
// ListInstancesForApp returns newest rows first, so walking backwards preserves
// the freshest replicas and avoids taking every replacement from the same boot
// generation during a scale-down.
func (e *Engine) parkSurplusServiceReplicas(ctx context.Context, replicas []state.Instance, excess int) int {
	parked := 0
	for i := len(replicas) - 1; i >= 0 && parked < excess; i-- {
		ins := replicas[i]
		if state.State(ins.State) != state.StateRunning {
			continue
		}
		if err := e.Park(ctx, ins.ID); err != nil {
			e.log.Warn("sched: park surplus service replica", "instance", ins.ID, "deployment", ins.DeploymentID, "err", err)
			continue
		}
		parked++
	}
	return parked
}

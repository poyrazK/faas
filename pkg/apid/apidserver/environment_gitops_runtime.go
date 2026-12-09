package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/environmentgitops"
	"github.com/onebox-faas/faas/pkg/environmentsync"
	"github.com/onebox-faas/faas/pkg/state"
)

var _ environmentgitops.RuntimeVerifier = (*environmentGitOpsBackend)(nil)
var _ environmentgitops.RuntimeEffectObserver = (*environmentGitOpsBackend)(nil)

func (b *environmentGitOpsBackend) runtimeStore() (state.EnvironmentGitOpsRuntimeStore, error) {
	store, ok := b.intent.(state.EnvironmentGitOpsRuntimeStore)
	if !ok {
		return nil, state.ErrConflict
	}
	return store, nil
}

// ObserveRuntimeEffects can retire already-fresh bookkeeping in report mode.
// The store observes the original effect scope without invalidation or refresh.
func (b *environmentGitOpsBackend) ObserveRuntimeEffects(ctx context.Context, lease state.EnvironmentGitOpsLease) error {
	if lease.Source.Spec.Mode != "report" {
		return state.ErrConflict
	}
	return b.recoverRuntime(ctx, lease)
}

func (b *environmentGitOpsBackend) recoverRuntime(ctx context.Context, lease state.EnvironmentGitOpsLease) error {
	store, err := b.runtimeStore()
	if err != nil {
		return err
	}
	pending, err := store.PendingEnvironmentGitOpsRuntime(ctx, lease)
	if err != nil {
		return err
	}
	for _, effect := range pending {
		progress, err := store.ReconcileEnvironmentGitOpsRuntime(ctx, lease, effect.ID)
		if err != nil {
			return err
		}
		if progress.Request != nil && lease.Source.Spec.Mode == "enforce" {
			raw, _ := json.Marshal(progress.Request)
			if err := b.server.notif.Notify(ctx, db.NotifyRuntimeConfigRestart, string(raw)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *environmentGitOpsBackend) VerifyRuntime(ctx context.Context, lease state.EnvironmentGitOpsLease, plan environmentsync.Plan) (bool, error) {
	store, err := b.runtimeStore()
	if err != nil {
		return false, err
	}
	workloadReady := true
	workloadServed := false
	var workloadErr error
	if lease.Source.Spec.Mode == "enforce" {
		if retirement, ok := b.intent.(state.EnvironmentGitOpsWorkloadRetirementStore); ok {
			steps, err := retirement.BeginEnvironmentGitOpsWorkloadRetirements(ctx, lease, plan)
			if err != nil {
				return false, fmt.Errorf("begin workload retirements: %w", err)
			}
			if len(steps) > 0 {
				return false, nil
			}
		}
		if err := store.EnsureEnvironmentGitOpsRuntime(ctx, lease, plan); err != nil {
			return false, fmt.Errorf("ensure runtime: %w", err)
		}
		var definition api.EnvironmentDefinition
		if err := json.Unmarshal(lease.Revision.Definition, &definition); err != nil {
			return false, state.ErrInvalidArgument
		}
		if definition.Workloads == nil {
			return false, state.ErrInvalidArgument
		}
		// Both a candidate graph and an empty retirement publish a release.
		// Keep their first cutover held while allowing existing cleanup below.
		if b.server.platformReleasePaused() {
			workloadReady = false
		} else if len(definition.Workloads) == 0 {
			workloadReady, workloadErr = b.activateEmptyWorkloadRetirement(ctx, lease, plan)
		} else {
			workloadReady, workloadErr = b.prepareWorkloadCandidates(ctx, lease, plan)
			workloadServed = workloadReady && workloadErr == nil
		}
		if workloadErr != nil {
			return false, workloadErr
		}
	}
	if err := b.recoverRuntime(ctx, lease); err != nil {
		return false, fmt.Errorf("recover runtime: %w", err)
	}
	targets, err := store.ObserveEnvironmentGitOpsRuntime(ctx, lease)
	if err != nil {
		return false, fmt.Errorf("observe runtime: %w", err)
	}
	for _, target := range targets {
		// The unqualified-workload fence predates graph qualification
		// (ADR-568): it counts every Git-managed workload source. A reviewed
		// graph that qualified, activated and served in this pass has met it,
		// and nothing else ever clears it. Freshness still applies.
		if !target.Fresh() || target.UnqualifiedWorkloads != 0 && !workloadServed {
			return false, nil
		}
	}
	pending, err := store.PendingEnvironmentGitOpsRuntime(ctx, lease)
	if err != nil {
		return false, fmt.Errorf("pending runtime: %w", err)
	}
	if len(pending) != 0 {
		return false, nil
	}
	retired, err := b.reconcileWorkloadRetirements(ctx, lease)
	if err != nil {
		return false, fmt.Errorf("reconcile workload retirements: %w", err)
	}
	effects, err := b.effects.PendingEnvironmentGitOpsEffects(ctx, lease)
	if err != nil {
		return false, fmt.Errorf("pending effects: %w", err)
	}
	return workloadReady && retired && len(effects) == 0, nil
}

func (b *environmentGitOpsBackend) activateEmptyWorkloadRetirement(ctx context.Context, lease state.EnvironmentGitOpsLease, plan environmentsync.Plan) (bool, error) {
	if hold, err := b.gitOpsReleaseHold(ctx, lease, state.EnvironmentWorkloadGraph{}); err != nil || hold != "" {
		return false, err
	}
	if retirement, ok := b.intent.(state.EnvironmentGitOpsWorkloadRetirementStore); ok {
		if _, err := retirement.ActivateEnvironmentGitOpsEmptyRetirement(ctx, lease, plan); err != nil {
			return false, err
		}
	}
	// Empty desired membership cannot discard an existing serving member.
	guard, ok := b.intent.(state.EnvironmentGitOpsEmptyGraphGuard)
	if !ok {
		return false, nil
	}
	managed, err := guard.EnvironmentGitOpsHasServingManagedWorkload(ctx, lease)
	return !managed, err
}

func (b *environmentGitOpsBackend) prepareWorkloadCandidates(ctx context.Context, lease state.EnvironmentGitOpsLease, plan environmentsync.Plan) (bool, error) {
	// The break-glass pause holds new environment releases (ADR
	// 20261022140000): image and artifact candidates need no builder, and
	// activation switches the release set. The sync stays unconverged and
	// continues once the pause is lifted. Gateways route an already
	// activated graph from the release set, so no switch is left halfway.
	if b.server.platformReleasePaused() {
		return false, nil
	}
	preparer, ok := b.intent.(state.EnvironmentGitOpsPreparationStore)
	if !ok {
		return false, nil // without a preparation adapter, the graph is not serving evidence
	}
	requests, err := preparer.EnvironmentGitOpsSourceRequests(ctx, lease, plan)
	if errors.Is(err, state.ErrEnvironmentWorkloadPreparationUnavailable) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("source requests: %w", err)
	}
	artifacts := map[string]state.EnvironmentWorkloadSourceArtifact{}
	for _, request := range requests {
		artifact, err := b.server.prepareEnvironmentGitArchive(ctx, lease, request)
		if err != nil {
			return false, fmt.Errorf("prepare source archive: %w", err)
		}
		artifacts[request.Resource] = artifact
	}
	candidates, err := preparer.PrepareEnvironmentGitOpsCandidates(ctx, lease, plan, artifacts)
	if errors.Is(err, state.ErrEnvironmentWorkloadPreparationUnavailable) {
		return false, nil // unsupported adapters remain partial; never serving proof
	}
	if err != nil {
		return false, fmt.Errorf("prepare candidates: %w", err)
	}
	// PgStore also commits the durable handoff with candidate creation. A
	// repeated pending hint is safe: imaging deduplicates on deployment status.
	for _, candidate := range candidates {
		if candidate.BuildID != "" {
			if candidate.Status == state.DeployBuilding {
				payload, _ := json.Marshal(map[string]string{"build_id": candidate.BuildID, "app_id": candidate.AppID, "deployment_id": candidate.DeploymentID, "kind": "github"})
				if err := b.server.notif.Notify(ctx, db.NotifyBuildQueued, string(payload)); err != nil {
					return false, err
				}
			}
			continue
		}
		if candidate.Status != state.DeployPending {
			continue
		}
		payload, _ := json.Marshal(map[string]string{"app_id": candidate.AppID, "to": candidate.DeploymentID, "deployment_id": candidate.DeploymentID, "kind": "image"})
		if err := b.server.notif.Notify(ctx, db.NotifyEnvironmentWorkloadImage, string(payload)); err != nil {
			return false, err
		}
	}
	graphStore, ok := b.intent.(state.EnvironmentGitOpsGraphPreparationStore)
	if !ok {
		return false, nil
	}
	graph, err := graphStore.ReconcileEnvironmentGitOpsPreparation(ctx, lease, plan)
	if err != nil {
		return false, fmt.Errorf("reconcile preparation: %w", err)
	}
	if graph.Phase == "prepared" {
		if err := b.queueWorkloadQualification(ctx, lease, plan); err != nil {
			if errors.Is(err, state.ErrBindingReleaseRequired) {
				return false, nil
			}
			return false, fmt.Errorf("queue qualification: %w", err)
		}
		if err := b.verifyCandidateCredentials(ctx, graph.ID); err != nil {
			return false, fmt.Errorf("verify candidate credentials: %w", err)
		}
		hold, err := b.gitOpsReleaseHold(ctx, lease, graph)
		if err != nil {
			return false, fmt.Errorf("release hold: %w", err)
		}
		if hold != "" {
			b.server.log.Info("environment gitops: activation held", "source", lease.Source.ID, "graph", graph.ID, "hold", hold)
			return false, nil
		}
		if activator, ok := b.intent.(state.EnvironmentGitOpsGraphActivationStore); ok {
			_, activated, err := activator.ActivateEnvironmentGitOpsWorkloadGraph(ctx, lease, plan)
			if err != nil {
				return false, fmt.Errorf("activate graph: %w", err)
			}
			if activated {
				return b.convergeEnvironmentGitOpsWorkloadServing(ctx, lease, plan)
			}
		}
	}
	// Qualification, activation and serving convergence remain independent
	// receipts. A prepared graph alone cannot complete runtime verification.
	return false, nil
}

func (b *environmentGitOpsBackend) convergeEnvironmentGitOpsWorkloadServing(ctx context.Context, lease state.EnvironmentGitOpsLease,
	plan environmentsync.Plan) (bool, error) {
	store, ok := b.intent.(state.EnvironmentGitOpsWorkloadServingStore)
	if !ok {
		return false, nil
	}
	gateways, err := b.server.edgeRules.ServingEdgeRuleNodes(ctx)
	if err != nil {
		return false, fmt.Errorf("serving gateways: %w", err)
	}
	receipt, serving, err := store.PrepareEnvironmentGitOpsWorkloadServing(ctx, lease, plan, gateways)
	if err != nil {
		return false, fmt.Errorf("prepare serving: %w", err)
	}
	if serving {
		return true, nil
	}
	if receipt.GraphID == "" || len(receipt.Routes) == 0 || len(receipt.ExpectedGateways) == 0 {
		// Scheduled-Job-only graphs have no route acknowledgements. The store
		// retains their pending serving receipt and observes the next scheduled
		// occurrence on a later GitOps reconciliation tick.
		return false, nil
	}
	events, cancel, err := b.server.notif.Subscribe(ctx, []string{db.NotifyDeploymentRouteAck})
	if err != nil {
		return false, err
	}
	defer cancel()
	waitCtx, stop := context.WithTimeout(ctx, edgerules.EdgeRuleConvergenceTimeout)
	defer stop()
	retry := time.NewTicker(edgerules.EdgeRuleNotificationRetry)
	defer retry.Stop()
	routesByGeneration := make(map[int64]state.EnvironmentWorkloadServingRoute, len(receipt.Routes))
	for _, route := range receipt.Routes {
		routesByGeneration[route.Generation] = route
	}
	notifyPending := func() error {
		for _, route := range receipt.Routes {
			if slices.Equal(receipt.Acknowledgements[route.Generation], receipt.ExpectedGateways) {
				continue
			}
			payload, err := json.Marshal(db.DeploymentRouteChangedPayload{AppID: route.AppID, DeploymentID: route.DeploymentID, Generation: route.Generation})
			if err != nil {
				return err
			}
			if err := b.server.notif.Notify(waitCtx, db.NotifyDeploymentRouteChanged, string(payload)); err != nil {
				return err
			}
		}
		return nil
	}
	if err := notifyPending(); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, err
	}
	for {
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return false, nil // durable receipt remains pending for the next lease
		case event, open := <-events:
			if !open {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, nil
			}
			ack, parseErr := db.ParseDeploymentRouteAckPayload(event.Payload)
			if parseErr != nil {
				continue
			}
			route, expectedGeneration := routesByGeneration[ack.Generation]
			if !expectedGeneration || !slices.Contains(receipt.ExpectedGateways, ack.Node) {
				continue
			}
			updated, complete, err := store.AcknowledgeEnvironmentGitOpsWorkloadServing(waitCtx, lease, receipt.GraphID, route.Generation, ack.Node)
			if err != nil {
				if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
					continue
				}
				return false, err
			}
			receipt = updated
			if complete {
				return true, nil
			}
		case <-retry.C:
			if err := notifyPending(); err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, err
			}
		}
	}
}

func (b *environmentGitOpsBackend) queueWorkloadQualification(ctx context.Context, lease state.EnvironmentGitOpsLease, plan environmentsync.Plan) error {
	store, ok := b.intent.(state.EnvironmentGitOpsQualificationStore)
	if !ok {
		return nil
	}
	requests, err := store.QueueEnvironmentGitOpsQualification(ctx, lease, plan)
	if err != nil {
		return err
	}
	for _, request := range requests {
		if request.Phase != "queued" && (request.LeaseUntil == nil || time.Now().Before(*request.LeaseUntil)) {
			continue
		}
		payload, _ := json.Marshal(map[string]string{"qualification_id": request.ID, "graph_id": request.GraphID, "app_id": request.AppID, "deployment_id": request.DeploymentID})
		if err := b.server.notif.Notify(ctx, db.NotifyEnvironmentWorkloadQualify, string(payload)); err != nil {
			return err
		}
	}
	return nil
}

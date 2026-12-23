package apidserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state"
)

// prepareProjectEnvironmentCloneDeployments is the resumable copying-phase
// step. The state store atomically attaches each cold-bootable deployment to
// its capture, and the step marks it live dark: no route weight, no prime. The
// copied artifact is the one already live in the source, so its first request
// cold boots (ADR-005) and the stage then captures its own snapshots. A prime
// would hand imaged a deployment it cannot activate (ADR-590 amendment
// 2026-12-09). A retry reuses the deployment; marking it live is idempotent.
func (s *server) prepareProjectEnvironmentCloneDeployments(ctx context.Context, op state.ProjectEnvironmentCloneOperation) ([]state.ProjectEnvironmentCloneResource, bool, error) {
	store, ok := s.store.(state.ProjectEnvironmentCloneWorkloadStore)
	settings, settingsOK := s.store.(state.ProjectEnvironmentWorkloadSpecReader)
	activator, activatorOK := s.store.(state.ProjectPromotionDeploymentStore)
	if !ok || !settingsOK || !activatorOK {
		return nil, false, errors.New("clone deployment preparation is unavailable")
	}
	if op.Status != state.CloneOperationCopying {
		return nil, false, state.ErrConflict
	}
	views, err := store.ProjectEnvironmentCloneWorkloads(ctx, op.AccountID, op.ProjectID, op.ID)
	if err != nil {
		return nil, false, err
	}
	indices := map[string]int{}
	resources := append([]state.ProjectEnvironmentCloneResource(nil), op.Resources...)
	for i, r := range resources {
		if r.Kind != "workload" {
			continue
		}
		if _, duplicate := indices[r.Name]; duplicate {
			return nil, false, state.ErrConflict
		}
		indices[r.Name] = i
	}
	if len(views) == 0 || len(views) != len(indices) {
		return nil, false, state.ErrConflict
	}
	for _, view := range views {
		i, ok := indices[view.WorkloadSlug]
		if !ok {
			return nil, false, state.ErrConflict
		}
		r := resources[i]
		if r.SourceID != view.SourceDeploymentID || r.SourceVersion != view.SourceHash || (r.TargetID != "" && r.TargetID != view.TargetDeploymentID) {
			return nil, false, state.ErrConflict
		}
	}
	for _, view := range views {
		spec, err := settings.ProjectEnvironmentWorkloadSpec(ctx, op.AccountID, op.ProjectID, op.TargetEnvironment, view.AppID)
		if err != nil {
			return nil, false, err
		}
		if view.TargetSettingsHash != "" && view.TargetSettingsHash != spec.Hash {
			return nil, false, state.ErrConflict
		}
		d, err := store.CreateDeploymentForEnvironmentClone(ctx, op.AccountID, op.ProjectID, op.ID, op.Revision, view.AppID, spec.Hash)
		if err != nil {
			return nil, false, fmt.Errorf("prepare clone workload %q: %w", view.WorkloadSlug, err)
		}
		if err := copyDeploymentAgentCard(ctx, store, view.SourceDeploymentID, d.ID); err != nil {
			return nil, false, err
		}
		if s.durable.ValidatorReleaseGateEnabled && s.durable.Apps[view.AppID] {
			if s.durable.ValidatorArtifacts == nil {
				return nil, false, errors.New("shared validator artifacts are required for cloning")
			}
			if err := s.durable.ValidatorArtifacts.Transfer(ctx, view.AppID, view.SourceDeploymentID, d.ID); err != nil {
				return nil, false, err
			}
		}

		i := indices[view.WorkloadSlug]
		resources[i].TargetID = d.ID
		if d.Status != state.DeployLive && d.Status != state.DeployPending {
			return nil, false, fmt.Errorf("clone workload %q deployment %s: %w", view.WorkloadSlug, d.Status, errCloneTargetDeploymentFailed)
		}
		if d.Status == state.DeployPending {
			// The store already attached the target, so the next pass
			// retries this activation on the same deployment.
			if err := activator.MarkDeploymentLiveDark(ctx, d.ID); err != nil {
				return nil, false, fmt.Errorf("activate clone workload %q: %w", view.WorkloadSlug, err)
			}
		}
		resources[i].Status = "ready"
	}
	return resources, true, nil
}

package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	promotionapi "github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/state"
)

// buildDirectPromotionResumePlan plans a direct promotion that already put
// some services live. The promotion's identity covers the targets it
// replaced, so its own deployments are read as the ones they replaced;
// otherwise every resume after the first service answered "stale".
func (s *server) buildDirectPromotionResumePlan(ctx context.Context, acct state.Account, wire projectEnvironmentPromotionTokenWire, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload) (projectEnvironmentPromotionPlan, *api.Problem) {
	plan, problem := s.buildProjectEnvironmentPromotionSecretPlan(ctx, acct, promotion.ProjectSlug, promotion.FromEnvironment, promotion.ToEnvironment,
		wire.SyncConfig, wire.ReleaseSecrets, wire.Verify, wire.Migrate, wire.Workers)
	if problem != nil || plan.ReleaseGraphMode {
		return plan, problem
	}
	previousIDs := make(map[string]string, len(workloads))
	for _, workload := range workloads {
		previousIDs[workload.WorkloadSlug] = workload.PreviousTargetDeploymentID
	}
	marker := projectEnvironmentPromotionDeploymentReason(promotion.ID)
	replaced := false
	for i, change := range plan.Preview.Changes {
		if plan.Targets[change.WorkloadSlug].Reason != marker {
			continue
		}
		previousID, known := previousIDs[change.WorkloadSlug]
		if !known {
			return plan, promotionResumeConflict("project workloads changed after the promotion started")
		}
		var previous state.Deployment
		if previousID != "" {
			var err error
			if previous, err = s.store.DeploymentByID(ctx, previousID); err != nil {
				return plan, promotionResumeConflict("a previous target deployment is no longer available; inspect the promotion")
			}
		}
		plan.Preview.Changes[i] = projectEnvironmentPromotionChange(plan.Apps[change.WorkloadSlug], plan.Sources[change.WorkloadSlug], true, previous, previousID != "")
		replaced = true
	}
	if !replaced {
		return plan, nil
	}
	hash, err := projectEnvironmentPromotionHash(plan.Preview.ProjectSlug, promotion.FromEnvironment, promotion.ToEnvironment, plan.Preview.ConfigDiff, plan.SyncConfig,
		projectEnvironmentPromotionReleaseSetID(plan.FromReleaseSet), projectEnvironmentPromotionReleaseSetID(plan.ToReleaseSet),
		projectEnvironmentPromotionQualificationID(plan.Qualification), plan.Preview.Changes, plan.SourceFeatureFlagsHash, plan.TargetFeatureFlagsHash)
	if err != nil {
		return plan, api.ErrInternal("could not recreate promotion identity")
	}
	plan.PromotionHashWithoutBackupPolicy = hash
	plan.Preview.PromotionHash = promotionapi.BackupPolicyHash(hash, plan.TargetEnvironment.ID, plan.TargetEnvironment.PromotionBackupPolicyRevision)
	return plan, nil
}

// promotionInterrupted reports a running promotion that nothing will finish.
// Verified promotions are reconciled by the health worker and never are.
func (s *server) promotionInterrupted(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion) (bool, error) {
	if !promotionapi.Interrupted(promotion, time.Now()) {
		return false, nil
	}
	store, ok := s.store.(state.ProjectPromotionHealthStore)
	if !ok {
		return true, nil
	}
	health, err := store.ProjectEnvironmentPromotionHealth(ctx, acct.ID, promotion.ID)
	if err != nil {
		return false, err
	}
	return health == nil, nil
}

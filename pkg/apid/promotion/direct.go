package promotion

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
)

const deploymentReasonPrefix = "environment promotion/"

// DetachRequest returns a context that outlives the request, bounded by
// api.ProjectEnvironmentPromotionTimeout. A direct promotion puts services
// live one by one, so stopping at the request budget or when the client goes
// away left the target half promoted.
func DetachRequest(ctx context.Context) (context.Context, context.CancelFunc) {
	return reqbudget.Detached(ctx, api.ProjectEnvironmentPromotionTimeout)
}

// UsesReleaseGraph decides whether a promotion publishes a release set. A
// target that already has one always does. Without one, the promotion goes to
// the target's serving deployments directly when a graph could not work: the
// source is a full clone whose services keep no revision pins, or production
// still serves from the default scope, whose variables and secrets a
// production-scoped release member would not see.
func UsesReleaseGraph(ctx context.Context, store state.Store, accountID, toEnvironment string, from, to *state.ProjectReleaseSet) (bool, error) {
	if to != nil {
		return true, nil
	}
	if from == nil || from.TTLSeconds <= state.UnpinnedCloneReleaseTTLSeconds {
		return false, nil
	}
	if toEnvironment != "production" {
		return true, nil
	}
	for _, member := range from.Members {
		scope, err := state.EnvironmentDeploymentScope(ctx, store, accountID, member.AppID, toEnvironment)
		if err != nil {
			return false, err
		}
		if scope != toEnvironment {
			return false, nil
		}
	}
	return true, nil
}

// DirectTargetBlock names why a direct promotion may not replace an app's
// target: more than one release takes its traffic, or one is still rolling
// out. The promotion would end that rollout, and its rollback could restore
// only one of the releases, at full traffic.
func DirectTargetBlock(ctx context.Context, store state.Store, app state.App, environment string) (string, error) {
	deployments, err := store.LiveDeployments(ctx, app.ID)
	if err != nil {
		return "", err
	}
	if environment == "production" {
		deployments = state.ProductionRoutingDeployments(deployments)
	}
	for _, deployment := range deployments {
		if deployment.Status != state.DeployLive || deployment.TrafficPercent <= 0 || !state.EnvironmentOwnsScope(environment, deployment.Scope) {
			continue
		}
		if deployment.TrafficPercent != 100 || RolloutActive(deployment) {
			return fmt.Sprintf("workload %q has a rollout in progress in %s; finish or abort it before promoting", app.Slug, environment), nil
		}
	}
	return "", nil
}

// RolloutActive reports a canary that has steps left or a service rollout.
func RolloutActive(deployment state.Deployment) bool {
	return deployment.CanaryTotalSteps > 0 && deployment.CanaryStep < deployment.CanaryTotalSteps || state.IsServiceRollout(deployment)
}

// UnfinishedPromotionBlock names an earlier promotion that put target live
// but did not finish. A new promotion would record target as the release to
// go back to, and the one before it could no longer be restored. A rollback
// that was tried and refused does not block: moving forward is then the way
// out.
func UnfinishedPromotionBlock(ctx context.Context, store state.Store, accountID, projectSlug, environment string, target state.Deployment) (string, error) {
	id, owned := strings.CutPrefix(target.Reason, deploymentReasonPrefix)
	if !owned || id == "" {
		return "", nil
	}
	earlier, _, err := store.ProjectEnvironmentPromotionByID(ctx, accountID, projectSlug, environment, id)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if earlier.Status == "succeeded" || earlier.RollbackStatus == "rolled_back" || earlier.RollbackStatus == "rollback_failed" {
		return "", nil
	}
	if earlier.Status == "running" && !Interrupted(earlier, time.Now()) {
		return fmt.Sprintf("promotion %s into %s is still running; wait for it, then preview again", earlier.ID, environment), nil
	}
	return fmt.Sprintf("promotion %s into %s did not finish; finish it with `gregale environment resume %s %s --to %s`, or roll it back with `gregale environment rollback %s %s --to %s --yes` and promote again",
		earlier.ID, environment, projectSlug, earlier.ID, environment, projectSlug, earlier.ID, environment), nil
}

// SkippedReleaseCommands names the changed workloads whose release command an
// unverified promotion does not run in the target.
func SkippedReleaseCommands(changes []api.ProjectEnvironmentPromotionChange, sources map[string]state.Deployment) []string {
	var skipped []string
	for _, change := range changes {
		if source, ok := sources[change.WorkloadSlug]; ok && change.Kind != "unchanged" && len(source.ReleaseCommand) > 0 {
			skipped = append(skipped, change.WorkloadSlug)
		}
	}
	return skipped
}

// ReleaseCommandProblem refuses a promotion that would skip release commands
// the caller has not accepted skipping.
func ReleaseCommandProblem(skipped []string, accepted bool) *api.Problem {
	if len(skipped) == 0 || accepted {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeValidation, "Release command would not run",
		"this promotion puts "+strings.Join(skipped, ", ")+" live without running its release command in the target environment").
		WithHint("Run the command, such as a database migration, in the target environment first. Then promote with skip_release_command (CLI: --skip-release-command).")
}

// AlreadyRunningProblem refuses a second promotion into an environment.
func AlreadyRunningProblem(environment string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Another promotion is running",
		"another promotion into "+environment+" has not finished; wait for it, then preview again")
}

// RolledBackProblem refuses to resume a promotion whose rollback has started.
func RolledBackProblem(promotion state.ProjectEnvironmentPromotion) *api.Problem {
	if promotion.RollbackStatus == "" || promotion.Status == "succeeded" {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Promotion was rolled back",
		"this promotion was rolled back and cannot be resumed; preview and start a new one")
}

// Interrupted reports a running promotion without a health policy whose
// request can no longer be executing it.
func Interrupted(promotion state.ProjectEnvironmentPromotion, now time.Time) bool {
	return promotion.Status == "running" && now.Sub(promotion.UpdatedAt) > api.ProjectEnvironmentPromotionInterruptedAfter
}

// ResumeProblem names why a promotion cannot be resumed from its record, or
// returns nil for one that stopped part way and has nothing finishing it.
func ResumeProblem(promotion state.ProjectEnvironmentPromotion, verified bool, now time.Time) *api.Problem {
	conflict := func(title, detail string) *api.Problem {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, title, detail)
	}
	switch {
	case promotion.RollbackStatus != "":
		return conflict("Promotion was rolled back", "this promotion was rolled back and cannot be resumed; preview and start a new one")
	case verified:
		return conflict("Promotion is health-verified", "Gregale finishes a promotion with health checks by itself; inspect its status, then abort or recover it there")
	case promotion.Status == "running" && !Interrupted(promotion, now):
		return conflict("Promotion is still running", "wait for the promotion to finish; one without progress for two minutes can be resumed")
	}
	return nil
}

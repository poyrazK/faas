package mcpmanagement

import (
	"context"
	"fmt"
)

const rollbackEffect = "Restore the exact retained release after server-side integrity and binding checks; replace the current serving release."

// rollbackTarget returns the release a plain rollback restores and the traffic
// effect to review. Without a named target it is the release that served
// before the current one. A named target that is not that release is kept, and
// the effect says so: the newest superseded revision is not always the last
// one that served, because an earlier rollback may have moved traffic off it.
func (m *management) rollbackTarget(ctx context.Context, p *releasePlan, args planRollbackArgs) (string, string, error) {
	if args.ExpectedAppID != "" {
		return args.TargetDeploymentID, rollbackEffect, nil
	}
	served, label, err := m.servedBefore(ctx, p)
	if args.TargetDeploymentID != "" {
		// The comparison is advice. A named target stays usable when the
		// serving history cannot be read.
		if err != nil || served == "" || promotionServingMatches(served, args.TargetDeploymentID) {
			return args.TargetDeploymentID, rollbackEffect, ctx.Err()
		}
		return args.TargetDeploymentID, rollbackEffect + fmt.Sprintf(" Warning: this target did not serve just before the current release; %s did. Tell the user before they confirm. To restore that release, plan again without target_deployment_id.", label), nil
	}
	if err != nil {
		return "", "", err
	}
	if served == "" {
		return "", "", invalid("no_rollback_target", "Gregale has no eligible release that served before the current one; list deployments and name a retained target_deployment_id")
	}
	return served, fmt.Sprintf("Restore %s, the release that served before the current one, after server-side integrity and binding checks; replace the current serving release.", label), nil
}

// servedBefore reads the release Gregale's own plain rollback would restore.
// It is empty when there is none, such as on a first release.
func (m *management) servedBefore(ctx context.Context, p *releasePlan) (id, label string, err error) {
	summary, err := m.client.GetAppDeploymentSummary(ctx, p.App, p.ExpectedCurrentID)
	if err != nil {
		return "", "", err
	}
	if summary.Deployment.AppID != p.AppID || !promotionServingMatches(summary.Deployment.ID, p.ExpectedCurrentID) {
		return "", "", invalid("invalid_response", "API returned a summary for a different release")
	}
	id = summary.RollbackTargetID
	if id == "" {
		return "", "", nil
	}
	if err := validateSegment(id, "rollback_target_id"); err != nil {
		return "", "", err
	}
	label = "deployment " + id
	if summary.RollbackTargetRevision > 0 {
		label = fmt.Sprintf("revision %d (deployment %s)", summary.RollbackTargetRevision, id)
	}
	return id, label, nil
}

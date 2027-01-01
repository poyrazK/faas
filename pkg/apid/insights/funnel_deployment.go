package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// CompareFunnelDeployment compares a saved funnel before and after a deploy
// (ADR-20261225220000). After a canary, entrants from the shared-traffic
// period count on neither side: the before period ends where the canary
// starts, and the after period begins at full traffic.
func CompareFunnelDeployment(ctx context.Context, store Store, environmentID string, change api.DeploymentTrafficChange, req api.InsightFunnelPeriodRequest, retentionDays int, now time.Time) (api.InsightFunnelDeploymentComparison, error) {
	leave := change.StartedAt
	if change.RolloutStartedAt != nil && change.RolloutStartedAt.Before(leave) {
		leave = *change.RolloutStartedAt
	}
	comparison, until, err := compareFunnelAround(ctx, store, environmentID, leave, change.StartedAt, req, nil, retentionDays, now)
	if err != nil {
		return api.InsightFunnelDeploymentComparison{}, err
	}
	return api.InsightFunnelDeploymentComparison{Change: change, Comparison: comparison, ObservationUntil: until,
		OverlappingChanges: []api.DeploymentTrafficChange{}}, nil
}

// AddFunnelDeploymentOverlaps fills in what else reached all of an app's
// traffic, or was released, while the comparison was observing.
func AddFunnelDeploymentOverlaps(ctx context.Context, changes state.DeploymentTrafficChangeStore, releases FunnelReleaseHistory, accountID, projectID, environment string, comparison *api.InsightFunnelDeploymentComparison) error {
	observed := Range{From: comparison.Comparison.Previous.From, Until: comparison.ObservationUntil}
	// One more than the cap, because the selected change is in this range.
	rows, err := changes.ListDeploymentTrafficChanges(ctx, accountID, projectID, environment, state.DeploymentTrafficChangeFilter{
		Since: observed.From, Until: observed.Until, Limit: api.FunnelDeploymentOverlapsMax + 1,
	})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ID != comparison.Change.ID && len(comparison.OverlappingChanges) < api.FunnelDeploymentOverlapsMax {
			comparison.OverlappingChanges = append(comparison.OverlappingChanges, row)
		}
	}
	comparison.OverlappingRelease, err = releaseWithin(ctx, releases, accountID, projectID, environment, "", observed)
	return err
}

// FunnelDeploymentCapture is the signed content of a deploy comparison.
type FunnelDeploymentCapture struct {
	api.FunnelDeploymentComparisonEvidence
	Report FunnelReleaseCaptureReport `json:"report"`
}

// deploymentCaptureScope keeps deploy captures apart from release captures,
// whose activation IDs are bare UUIDs.
func deploymentCaptureScope(environmentID, reportID, changeID string) FunnelReleaseCaptureScope {
	return FunnelReleaseCaptureScope{EnvironmentID: environmentID, ReportID: reportID, ActivationID: "deployment:" + changeID}
}

func SignFunnelDeploymentCapture(key []byte, environmentID, reportID string, capture FunnelDeploymentCapture) (string, error) {
	return signCapture(key, deploymentCaptureScope(environmentID, reportID, capture.Change.ID), capture)
}

func VerifyFunnelDeploymentCapture(key []byte, environmentID, reportID, changeID, token string) (FunnelDeploymentCapture, bool) {
	var capture FunnelDeploymentCapture
	ok := verifyCapture(key, deploymentCaptureScope(environmentID, reportID, changeID), token, &capture)
	return capture, ok
}

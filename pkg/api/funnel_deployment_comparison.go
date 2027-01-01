package api

import "time"

// AnalyticsReviewFunnelDeploymentComparison is a saved before-and-after funnel
// around an ordinary deploy (ADR-20261225220000).
const AnalyticsReviewFunnelDeploymentComparison = "funnel_deployment_comparison"

const (
	// DeploymentTrafficChangesMax bounds one list of recent deploys.
	DeploymentTrafficChangesMax = 50
	// FunnelDeploymentOverlapsMax bounds the other deploys a comparison names.
	FunnelDeploymentOverlapsMax = 10
)

// DeploymentTrafficChange is the moment one deployment of a project app took
// all of the environment's traffic from a different deployment.
type DeploymentTrafficChange struct {
	ID                   string `json:"id"`
	App                  string `json:"app"`
	DeploymentID         string `json:"deployment_id"`
	Revision             int    `json:"revision,omitempty"`
	PreviousDeploymentID string `json:"previous_deployment_id"`
	PreviousRevision     int    `json:"previous_revision,omitempty"`
	// RolloutStartedAt is set for a canary: both versions served from then
	// until StartedAt.
	RolloutStartedAt *time.Time `json:"rollout_started_at,omitempty"`
	StartedAt        time.Time  `json:"started_at"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
}

type DeploymentTrafficChangeList struct {
	Changes []DeploymentTrafficChange `json:"changes"`
}

// InsightFunnelDeploymentComparison compares fully observed entry periods
// around a deploy.
type InsightFunnelDeploymentComparison struct {
	Change           DeploymentTrafficChange       `json:"change"`
	Comparison       InsightFunnelPeriodComparison `json:"comparison"`
	ObservationUntil time.Time                     `json:"observation_until"`
	// OverlappingChanges are the newest other deploys in the observed periods,
	// from any app in the project.
	OverlappingChanges []DeploymentTrafficChange `json:"overlapping_changes"`
	OverlappingRelease *ProjectReleaseActivation `json:"overlapping_release,omitempty"`
}

type FunnelDeploymentComparisonEvidence struct {
	InsightFunnelDeploymentComparison
	EvaluatedAt time.Time `json:"evaluated_at"`
}

type FunnelDeploymentComparisonPreview struct {
	FunnelDeploymentComparisonEvidence
	Funnel    InsightFunnelRequest `json:"funnel"`
	SaveToken string               `json:"save_token,omitempty"`
}

// FunnelReleaseComparisonPending says when a comparison can first run.
type FunnelReleaseComparisonPending struct {
	ReadyAt time.Time `json:"ready_at"`
}

// ComparesDeployments reports whether the review names what was deployed,
// which readers without MFA must not see.
func (s AnalyticsReleaseReviewSummary) ComparesDeployments() bool {
	return s.Kind == AnalyticsReviewFunnelReleaseComparison || s.Kind == AnalyticsReviewFunnelDeploymentComparison
}

// FunnelPeriods returns the before-and-after funnel of a saved comparison and
// when it was evaluated.
func (r AnalyticsReleaseReview) FunnelPeriods() (InsightFunnelPeriodComparison, time.Time, bool) {
	switch {
	case r.Kind == AnalyticsReviewFunnelReleaseComparison && r.ReleaseComparison != nil:
		return r.ReleaseComparison.Comparison, r.ReleaseComparison.EvaluatedAt, true
	case r.Kind == AnalyticsReviewFunnelDeploymentComparison && r.DeploymentComparison != nil:
		return r.DeploymentComparison.Comparison, r.DeploymentComparison.EvaluatedAt, true
	}
	return InsightFunnelPeriodComparison{}, time.Time{}, false
}

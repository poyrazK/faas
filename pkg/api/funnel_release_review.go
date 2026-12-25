package api

import "time"

const AnalyticsReviewFunnelReleaseComparison = "funnel_release_comparison"

// FunnelReleaseComparisonEvidence is the comparison shown at a specific time.
type FunnelReleaseComparisonEvidence struct {
	InsightFunnelReleaseComparison
	EvaluatedAt time.Time `json:"evaluated_at"`
}

type FunnelReleaseComparisonPreview struct {
	FunnelReleaseComparisonEvidence
	SaveToken string `json:"save_token,omitempty"`
}

type SaveFunnelReleaseComparisonRequest struct {
	SaveToken string `json:"save_token"`
}

// AnalyticsReleaseReviewRequest captures a saved report against a flag publication.
type AnalyticsReleaseReviewRequest struct {
	Flag          string `json:"flag"`
	ConfigVersion int64  `json:"config_version"`
	ReportKey     string `json:"report_key"`
	Kind          string `json:"kind,omitempty"`
}

type AnalyticsReleaseReviewSummary struct {
	ID            string    `json:"id"`
	Flag          string    `json:"flag"`
	ConfigVersion int64     `json:"config_version"`
	ReportName    string    `json:"report_name"`
	CreatedAt     time.Time `json:"created_at"`
	Kind          string    `json:"kind,omitempty"`
	ReleaseID     string    `json:"release_id,omitempty"`
	// App and ChangeID identify the deploy of a deployment comparison.
	App      string `json:"app,omitempty"`
	ChangeID string `json:"change_id,omitempty"`
}

// AnalyticsReleaseReview holds the captured definition and aggregate evidence. The
// account drill-down still reads the underlying events within the review window.
type AnalyticsReleaseReview struct {
	AnalyticsReleaseReviewSummary
	ReportKey            string                              `json:"report_key"`
	RequestedFrom        time.Time                           `json:"requested_from"`
	Query                *InsightFunnelRequest               `json:"query,omitempty"`
	Funnel               *InsightFunnel                      `json:"funnel,omitempty"`
	Requests             *InsightRequests                    `json:"requests,omitempty"`
	Retention            *RetentionReleaseEvidence           `json:"retention,omitempty"`
	ReleaseComparison    *FunnelReleaseComparisonEvidence    `json:"release_comparison,omitempty"`
	DeploymentComparison *FunnelDeploymentComparisonEvidence `json:"deployment_comparison,omitempty"`
}

type RetentionReleaseEvidence struct {
	Query  InsightRetentionRequest `json:"query"`
	Result InsightRetention        `json:"result"`
}

type RetentionReleaseAccountsRequest struct {
	Breakdown string `json:"breakdown"`
	Outcome   string `json:"outcome"`
	After     string `json:"after,omitempty"`
}

type AnalyticsReleaseReviewList struct {
	Reviews []AnalyticsReleaseReviewSummary `json:"reviews"`
}

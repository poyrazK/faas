package api

const (
	AnalyticsDashboardsMaxPerEnvironment = 50
	AnalyticsDashboardMaxReports         = 12
)

// AnalyticsDashboard holds the ordered analytics cards in one environment.
type AnalyticsDashboard struct {
	ID         string                   `json:"id"`
	Name       string                   `json:"name"`
	ReportKeys []string                 `json:"report_keys"`
	Cards      []AnalyticsDashboardCard `json:"cards,omitempty"`
	Revision   int                      `json:"revision"`
}

type AnalyticsDashboardCard struct {
	ReportKey              string                                    `json:"report_key,omitempty"`
	FixRetention           *AnalyticsDashboardFixRetention           `json:"fix_retention,omitempty"`
	RetentionFollowUp      *AnalyticsDashboardRetentionFollowUp      `json:"retention_follow_up,omitempty"`
	RetentionRecoveryTrend *AnalyticsDashboardRetentionRecoveryTrend `json:"retention_recovery_trend,omitempty"`
}

type AnalyticsDashboardRetentionFollowUp struct {
	ReportKey        string `json:"report_key"`
	AlertID          string `json:"alert_id"`
	CohortID         string `json:"cohort_id"`
	BaselineCohortID string `json:"baseline_cohort_id"`
}

type AnalyticsDashboardRetentionRecoveryTrend struct {
	ReportKey string `json:"report_key"`
	AlertID   string `json:"alert_id"`
	CohortID  string `json:"cohort_id"`
}

type AnalyticsDashboardFixRetention struct {
	Review       string `json:"review"`
	Recovery     string `json:"recovery"`
	Activation   string `json:"activation"`
	Segment      *int   `json:"segment"`
	FollowUpDays int    `json:"follow_up_days"`
}

type AnalyticsDashboardList struct {
	Dashboards []AnalyticsDashboard `json:"dashboards"`
}

type AnalyticsDashboardCreateRequest struct {
	Name string `json:"name"`
}

// AnalyticsDashboardUpdateRequest replaces a dashboard's cards, renames it,
// or both. A rename alone may leave out report_keys and cards.
type AnalyticsDashboardUpdateRequest struct {
	Name       *string                   `json:"name,omitempty"`
	ReportKeys []string                  `json:"report_keys"`
	Cards      *[]AnalyticsDashboardCard `json:"cards,omitempty"`
	Revision   int                       `json:"revision"`
}

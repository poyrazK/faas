package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const PostgresPromotionQueryWindow = 30 * time.Minute

type PostgresPromotionQueryCapturePolicy struct {
	EnvironmentID   string                             `json:"environment_id"`
	BindingID       string                             `json:"binding_id,omitempty"`
	DatabaseID      string                             `json:"database_id,omitempty"`
	AppID           string                             `json:"app_id,omitempty"`
	EnabledAt       *time.Time                         `json:"enabled_at,omitempty"`
	RegressionAlert *PostgresPromotionQueryAlertPolicy `json:"regression_alert,omitempty"`
	Readiness       *PostgresPromotionCaptureReadiness `json:"readiness,omitempty"`
}

type SetPostgresPromotionQueryCapturePolicyRequest struct {
	// An empty binding ID disables capture for subsequent promotions.
	BindingID *string `json:"binding_id"`
	// Omit the alert to preserve an existing selection for the same binding.
	RegressionAlert *SetPostgresPromotionQueryAlertRequest `json:"regression_alert,omitempty"`
}

type PostgresPromotionQueryCaptureMetadata struct {
	PromotionID            string                              `json:"promotion_id"`
	EnvironmentID          string                              `json:"environment_id"`
	DatabaseID             string                              `json:"database_id"`
	AppID                  string                              `json:"app_id"`
	PreviousReleaseID      string                              `json:"previous_release_id"`
	TargetReleaseID        string                              `json:"target_release_id"`
	Status                 string                              `json:"status"`
	ReadyAt                time.Time                           `json:"ready_at"`
	CapturedAt             *time.Time                          `json:"captured_at,omitempty"`
	ExpiresAt              time.Time                           `json:"expires_at"`
	RegressionNotification *PostgresPromotionQueryNotification `json:"regression_notification,omitempty"`
}

type PostgresPromotionQueryCapture struct {
	PostgresPromotionQueryCaptureMetadata
	Result *PostgresPromotionQueryImpact `json:"result,omitempty"`
}

type PostgresObservationWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

type PostgresPromotionQueryImpact struct {
	Scope             string                                 `json:"scope"`
	PromotionID       string                                 `json:"promotion_id,omitempty"`
	Status            string                                 `json:"status"`
	Code              string                                 `json:"code"`
	NextAction        string                                 `json:"next_action,omitempty"`
	PreviousReleaseID string                                 `json:"previous_release_id,omitempty"`
	TargetReleaseID   string                                 `json:"target_release_id,omitempty"`
	CutoverAt         *time.Time                             `json:"cutover_at,omitempty"`
	Before            *PostgresObservationWindow             `json:"before,omitempty"`
	After             *PostgresObservationWindow             `json:"after,omitempty"`
	RetryAt           *time.Time                             `json:"retry_at,omitempty"`
	Comparison        *PostgresQueryComparison               `json:"comparison,omitempty"`
	Capture           *PostgresPromotionQueryCaptureMetadata `json:"capture,omitempty"`
}

type PostgresQueryComparison struct {
	SchemaVersion int                           `json:"schema_version"`
	Verdict       string                        `json:"verdict"`
	Code          string                        `json:"code"`
	NextStep      string                        `json:"next_step,omitempty"`
	Before        PostgresQueryComparisonWindow `json:"before"`
	After         PostgresQueryComparisonWindow `json:"after"`
	Queries       []PostgresQueryComparisonRow  `json:"queries"`
}

type PostgresQueryComparisonWindow struct {
	DatabaseID      string     `json:"database_id"`
	Enabled         bool       `json:"enabled"`
	Since           time.Time  `json:"since"`
	LastSampleAt    *time.Time `json:"last_sample_at,omitempty"`
	ObservedThrough *time.Time `json:"observed_through,omitempty"`
	Until           *time.Time `json:"until,omitempty"`
	ObservedBoots   *int       `json:"observed_boots,omitempty"`
	ObservedSeconds int64      `json:"observed_seconds"`
	CoveragePercent float64    `json:"coverage_percent"`
	BootAt          *time.Time `json:"boot_at,omitempty"`
}

type PostgresQueryComparisonRow struct {
	QueryID           string                          `json:"query_id"`
	Verdict           string                          `json:"verdict"`
	Code              string                          `json:"code"`
	Before            *PostgresQueryComparisonMetrics `json:"before,omitempty"`
	After             *PostgresQueryComparisonMetrics `json:"after,omitempty"`
	LatencyIncreased  bool                            `json:"latency_increased,omitempty"`
	CallRateIncreased bool                            `json:"call_rate_increased,omitempty"`
}

type PostgresQueryComparisonMetrics struct {
	Calls                int64   `json:"calls"`
	CallsPerMinute       float64 `json:"calls_per_minute"`
	MeanExecutionMS      float64 `json:"mean_execution_ms"`
	ExecutionMSPerMinute float64 `json:"execution_ms_per_minute"`
}

func (c *Client) GetPostgresPromotionQueryCapturePolicy(ctx context.Context, project, environment string) (PostgresPromotionQueryCapturePolicy, error) {
	var out PostgresPromotionQueryCapturePolicy
	return out, c.do(ctx, http.MethodGet, postgresPromotionQueryCapturePolicyPath("/v1/projects", project, environment), nil, &out)
}

func (c *Client) SetPostgresPromotionQueryCapturePolicy(ctx context.Context, project, environment string, request SetPostgresPromotionQueryCapturePolicyRequest) (PostgresPromotionQueryCapturePolicy, error) {
	var out PostgresPromotionQueryCapturePolicy
	return out, c.do(ctx, http.MethodPut, postgresPromotionQueryCapturePolicyPath("/v1/projects", project, environment), request, &out)
}

func (c *Client) GetOrgPostgresPromotionQueryCapturePolicy(ctx context.Context, org, project, environment string) (PostgresPromotionQueryCapturePolicy, error) {
	var out PostgresPromotionQueryCapturePolicy
	return out, c.do(ctx, http.MethodGet, postgresPromotionQueryCapturePolicyPath(orgProjectPath(org), project, environment), nil, &out)
}

func (c *Client) SetOrgPostgresPromotionQueryCapturePolicy(ctx context.Context, org, project, environment string, request SetPostgresPromotionQueryCapturePolicyRequest) (PostgresPromotionQueryCapturePolicy, error) {
	var out PostgresPromotionQueryCapturePolicy
	return out, c.do(ctx, http.MethodPut, postgresPromotionQueryCapturePolicyPath(orgProjectPath(org), project, environment), request, &out)
}

func (c *Client) CheckPostgresPromotionQueryCapturePolicy(ctx context.Context, project, environment string) (PostgresPromotionQueryCapturePolicy, error) {
	return c.checkPostgresPromotionQueryCapturePolicy(ctx, "/v1/projects", project, environment)
}

func (c *Client) CheckOrgPostgresPromotionQueryCapturePolicy(ctx context.Context, org, project, environment string) (PostgresPromotionQueryCapturePolicy, error) {
	return c.checkPostgresPromotionQueryCapturePolicy(ctx, orgProjectPath(org), project, environment)
}

func (c *Client) checkPostgresPromotionQueryCapturePolicy(ctx context.Context, prefix, project, environment string) (PostgresPromotionQueryCapturePolicy, error) {
	var out PostgresPromotionQueryCapturePolicy
	return out, c.do(ctx, http.MethodGet, postgresPromotionQueryCapturePolicyPath(prefix, project, environment)+"?check=true", nil, &out)
}

func postgresPromotionQueryCapturePolicyPath(prefix, project, environment string) string {
	return prefix + "/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/postgres-query-capture"
}

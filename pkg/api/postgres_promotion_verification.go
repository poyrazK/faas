package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
)

const (
	PostgresPromotionVerificationPassed       = "passed"
	PostgresPromotionVerificationRegressed    = "regressed"
	PostgresPromotionVerificationPending      = "pending"
	PostgresPromotionVerificationInconclusive = "inconclusive"
	PostgresPromotionVerificationTimedOut     = "timed_out"
)

type PostgresPromotionVerification struct {
	PromotionID       string                                    `json:"promotion_id"`
	ProjectID         string                                    `json:"project_id"`
	Project           string                                    `json:"project"`
	EnvironmentID     string                                    `json:"environment_id"`
	Environment       string                                    `json:"environment"`
	FromEnvironment   string                                    `json:"from_environment"`
	PreviousReleaseID string                                    `json:"previous_release_id,omitempty"`
	TargetReleaseID   string                                    `json:"target_release_id,omitempty"`
	DatabaseID        string                                    `json:"database_id,omitempty"`
	Status            string                                    `json:"status"`
	Code              string                                    `json:"code"`
	Thresholds        PostgresPromotionQueryAlertThresholds     `json:"thresholds"`
	CheckedAt         time.Time                                 `json:"checked_at"`
	RetryAt           *time.Time                                `json:"retry_at,omitempty"`
	CapturedAt        *time.Time                                `json:"captured_at,omitempty"`
	ExpiresAt         *time.Time                                `json:"expires_at,omitempty"`
	FollowUp          *PostgresPromotionQueryIncidentCall       `json:"follow_up,omitempty"`
	Explanation       *PostgresPromotionVerificationExplanation `json:"explanation,omitempty"`
}

const PostgresPromotionVerificationQueryLimit = 5

type PostgresPromotionVerificationExplanation struct {
	Scope                            string                               `json:"scope"`
	BeforeCoveragePercent            float64                              `json:"before_coverage_percent"`
	AfterCoveragePercent             float64                              `json:"after_coverage_percent"`
	MatchingQueryCount               int                                  `json:"matching_query_count"`
	LargestAddedExecutionMSPerMinute float64                              `json:"largest_added_execution_ms_per_minute,omitempty"`
	Queries                          []PostgresPromotionVerificationQuery `json:"queries"`
}

type PostgresPromotionVerificationQuery struct {
	QueryID                   string                         `json:"query_id"`
	Before                    PostgresQueryComparisonMetrics `json:"before"`
	After                     PostgresQueryComparisonMetrics `json:"after"`
	LatencyIncreasePercent    float64                        `json:"latency_increase_percent"`
	AddedExecutionMSPerMinute float64                        `json:"added_execution_ms_per_minute"`
}

func (c *Client) GetPostgresPromotionVerification(ctx context.Context, project, environment, promotion string, thresholds PostgresPromotionQueryAlertThresholds) (PostgresPromotionVerification, error) {
	return c.getPostgresPromotionVerification(ctx, "/v1/projects", project, environment, promotion, thresholds, false)
}

func (c *Client) GetOrgPostgresPromotionVerification(ctx context.Context, org, project, environment, promotion string, thresholds PostgresPromotionQueryAlertThresholds) (PostgresPromotionVerification, error) {
	return c.getPostgresPromotionVerification(ctx, orgProjectPath(org), project, environment, promotion, thresholds, false)
}

func (c *Client) ExplainPostgresPromotionVerification(ctx context.Context, project, environment, promotion string, thresholds PostgresPromotionQueryAlertThresholds) (PostgresPromotionVerification, error) {
	return c.getPostgresPromotionVerification(ctx, "/v1/projects", project, environment, promotion, thresholds, true)
}

func (c *Client) ExplainOrgPostgresPromotionVerification(ctx context.Context, org, project, environment, promotion string, thresholds PostgresPromotionQueryAlertThresholds) (PostgresPromotionVerification, error) {
	return c.getPostgresPromotionVerification(ctx, orgProjectPath(org), project, environment, promotion, thresholds, true)
}

func (c *Client) getPostgresPromotionVerification(ctx context.Context, prefix, project, environment, promotion string, thresholds PostgresPromotionQueryAlertThresholds, explain bool) (PostgresPromotionVerification, error) {
	var out PostgresPromotionVerification
	id, err := uuid.Parse(promotion)
	if err != nil || id == uuid.Nil {
		return out, ErrValidation("provide an exact promotion UUID")
	}
	if _, problem := thresholds.WithOverrides(nil, nil); problem != nil {
		return out, problem
	}
	query := url.Values{
		"min_slowdown_percent":    {strconv.Itoa(thresholds.MinLatencyIncreasePercent)},
		"min_added_ms_per_minute": {strconv.Itoa(thresholds.MinAddedExecutionMSPerMinute)},
	}
	if explain {
		query.Set("explain", "true")
	}
	path := prefix + "/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) +
		"/promotions/" + id.String() + "/postgres-verification?" + query.Encode()
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

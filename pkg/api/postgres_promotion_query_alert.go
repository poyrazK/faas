package api

import "time"

const PostgresPromotionQueryRegressionWebhookEvent = "postgres.promotion.query_regressed"
const PostgresPromotionQueryIncidentTool = "gregale_get_postgres_incident"

const (
	DefaultPostgresPromotionQuerySlowdownPercent  = 30
	DefaultPostgresPromotionQueryAddedMSPerMinute = 1000
)

type PostgresPromotionQueryAlertThresholds struct {
	MinLatencyIncreasePercent    int `json:"min_latency_increase_percent"`
	MinAddedExecutionMSPerMinute int `json:"min_added_execution_ms_per_minute"`
}

func DefaultPostgresPromotionQueryAlertThresholds() PostgresPromotionQueryAlertThresholds {
	return PostgresPromotionQueryAlertThresholds{
		MinLatencyIncreasePercent:    DefaultPostgresPromotionQuerySlowdownPercent,
		MinAddedExecutionMSPerMinute: DefaultPostgresPromotionQueryAddedMSPerMinute,
	}
}

func (t PostgresPromotionQueryAlertThresholds) WithOverrides(percent, addedMS *int) (PostgresPromotionQueryAlertThresholds, *Problem) {
	if percent != nil {
		t.MinLatencyIncreasePercent = *percent
	}
	if addedMS != nil {
		t.MinAddedExecutionMSPerMinute = *addedMS
	}
	if t.MinLatencyIncreasePercent < 20 || t.MinLatencyIncreasePercent > 10000 ||
		t.MinAddedExecutionMSPerMinute < 1 || t.MinAddedExecutionMSPerMinute > 1000000000 {
		return t, ErrValidation("use 20 to 10000 percent slowdown and 1 to 1000000000 added execution ms per minute")
	}
	return t, nil
}

type SetPostgresPromotionQueryAlertRequest struct {
	WebhookID                    *string `json:"webhook_id"`
	MinLatencyIncreasePercent    *int    `json:"min_latency_increase_percent,omitempty"`
	MinAddedExecutionMSPerMinute *int    `json:"min_added_execution_ms_per_minute,omitempty"`
}

type PostgresPromotionQueryAlertPolicy struct {
	WebhookID                    string `json:"webhook_id"`
	MinLatencyIncreasePercent    int    `json:"min_latency_increase_percent"`
	MinAddedExecutionMSPerMinute int    `json:"min_added_execution_ms_per_minute"`
}

func (r SetPostgresPromotionQueryAlertRequest) Policy() (PostgresPromotionQueryAlertPolicy, *Problem) {
	var out PostgresPromotionQueryAlertPolicy
	if r.WebhookID == nil {
		return out, ErrValidation("provide webhook_id or an empty string to disable notifications")
	}
	out.WebhookID = *r.WebhookID
	if out.WebhookID == "" {
		if r.MinLatencyIncreasePercent != nil || r.MinAddedExecutionMSPerMinute != nil {
			return out, ErrValidation("thresholds require a webhook_id")
		}
		return out, nil
	}
	thresholds, problem := DefaultPostgresPromotionQueryAlertThresholds().WithOverrides(r.MinLatencyIncreasePercent, r.MinAddedExecutionMSPerMinute)
	if problem != nil {
		return out, problem
	}
	out.MinLatencyIncreasePercent = thresholds.MinLatencyIncreasePercent
	out.MinAddedExecutionMSPerMinute = thresholds.MinAddedExecutionMSPerMinute
	return out, nil
}

func (p PostgresPromotionQueryAlertPolicy) Thresholds() PostgresPromotionQueryAlertThresholds {
	return PostgresPromotionQueryAlertThresholds{
		MinLatencyIncreasePercent: p.MinLatencyIncreasePercent, MinAddedExecutionMSPerMinute: p.MinAddedExecutionMSPerMinute,
	}
}

type PostgresPromotionQueryNotification struct {
	EventID    string `json:"event_id,omitempty"`
	DeliveryID string `json:"delivery_id,omitempty"`
	Status     string `json:"status"`
	Code       string `json:"code"`
}

type PostgresPromotionQueryRegressionPayload struct {
	SchemaVersion     int                                `json:"schema_version"`
	EventID           string                             `json:"event_id"`
	PromotionID       string                             `json:"promotion_id"`
	DatabaseID        string                             `json:"database_id"`
	Scope             string                             `json:"scope"`
	Code              string                             `json:"code"`
	Organization      string                             `json:"organization,omitempty"`
	FollowUp          PostgresPromotionQueryIncidentCall `json:"follow_up"`
	TimelineFollowUp  *PostgresPromotionTimelineCall     `json:"timeline_follow_up,omitempty"`
	TimelineExpiresAt *time.Time                         `json:"timeline_expires_at,omitempty"`
}

type PostgresPromotionQueryIncidentCall struct {
	Tool      string                                  `json:"tool"`
	Arguments PostgresPromotionQueryIncidentArguments `json:"arguments"`
}

type PostgresPromotionQueryIncidentArguments struct {
	App         string `json:"app"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Database    string `json:"database"`
	PromotionID string `json:"promotion_id"`
}

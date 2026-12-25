package api

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Why a schedule stopped, or skipped its last run (ADR-20261223220000).
const (
	OutboundAIEvaluationPausedTargetChanged    = "target_changed"
	OutboundAIEvaluationPausedJudgeUnavailable = "judge_unavailable"

	OutboundAIEvaluationSkipNoNewCalls  = "no_new_calls"
	OutboundAIEvaluationSkipRunning     = "still_running"
	OutboundAIEvaluationSkipDailyLimit  = "daily_limit"
	OutboundAIEvaluationSkipUnavailable = "account_unavailable"
)

// PutOutboundAIEvaluationScheduleRequest repeats an evaluation of a route
// target every EveryHours on the calls captured since the last run.
type PutOutboundAIEvaluationScheduleRequest struct {
	JudgeIntegrationID string `json:"judge_integration_id"`
	JudgeModel         string `json:"judge_model"`
	SampleSize         *int   `json:"sample_size,omitempty"`
	MaxLossRate        *int   `json:"max_loss_rate,omitempty"`
	EveryHours         *int   `json:"every_hours,omitempty"`
}

// Normalized fills omitted settings with their defaults.
func (r PutOutboundAIEvaluationScheduleRequest) Normalized() PutOutboundAIEvaluationScheduleRequest {
	r.JudgeIntegrationID = strings.TrimSpace(r.JudgeIntegrationID)
	r.JudgeModel = strings.TrimSpace(r.JudgeModel)
	r.SampleSize = intOrDefault(r.SampleSize, OutboundAIEvaluationSampleDefault)
	r.MaxLossRate = intOrDefault(r.MaxLossRate, OutboundAIEvaluationMaxLossRateDefault)
	r.EveryHours = intOrDefault(r.EveryHours, OutboundAIEvaluationEveryHoursDefault)
	return r
}

// Valid checks the ranges for a target; the route and the judge must also
// exist.
func (r PutOutboundAIEvaluationScheduleRequest) Valid(target int) bool {
	r = r.Normalized()
	return CreateOutboundAIEvaluationRequest{Target: target, JudgeIntegrationID: r.JudgeIntegrationID, JudgeModel: r.JudgeModel,
		SampleSize: r.SampleSize, MaxLossRate: r.MaxLossRate}.Valid() &&
		*r.EveryHours >= OutboundAIEvaluationEveryHoursMin && *r.EveryHours <= OutboundAIEvaluationEveryHoursMax
}

// OutboundAIEvaluationSchedule is a repeated evaluation of one route target.
// A paused schedule runs again when it is set again. SkipReason tells why
// the latest due run started no evaluation.
type OutboundAIEvaluationSchedule struct {
	RouteID            string     `json:"route_id"`
	Target             int        `json:"target"`
	JudgeIntegrationID string     `json:"judge_integration_id"`
	JudgeModel         string     `json:"judge_model"`
	SampleSize         int        `json:"sample_size"`
	MaxLossRate        int        `json:"max_loss_rate"`
	EveryHours         int        `json:"every_hours"`
	PausedReason       *string    `json:"paused_reason"`
	SkipReason         *string    `json:"skip_reason"`
	LastEvaluationID   *string    `json:"last_evaluation_id"`
	LastRunAt          *time.Time `json:"last_run_at"`
	// NextRunAt is null while the schedule is paused.
	NextRunAt *time.Time `json:"next_run_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// OutboundAIEvaluationScheduleList is a route's schedules by target.
type OutboundAIEvaluationScheduleList struct {
	Items []OutboundAIEvaluationSchedule `json:"items"`
}

func outboundAIEvaluationSchedulesPath(routeID string) string {
	return "/v1/outbound/ai-routes/" + url.PathEscape(routeID) + "/evaluation-schedules"
}

// ListOutboundAIEvaluationSchedules lists a route's evaluation schedules.
func (c *Client) ListOutboundAIEvaluationSchedules(ctx context.Context, routeID string) (OutboundAIEvaluationScheduleList, error) {
	var out OutboundAIEvaluationScheduleList
	return out, c.do(ctx, "GET", outboundAIEvaluationSchedulesPath(routeID), nil, &out)
}

// PutOutboundAIEvaluationSchedule creates or replaces a target's schedule. A
// new or paused one runs at once.
func (c *Client) PutOutboundAIEvaluationSchedule(ctx context.Context, routeID string, target int, req PutOutboundAIEvaluationScheduleRequest) (OutboundAIEvaluationSchedule, error) {
	var out OutboundAIEvaluationSchedule
	return out, c.do(ctx, "PUT", outboundAIEvaluationSchedulesPath(routeID)+"/"+strconv.Itoa(target), req, &out)
}

// DeleteOutboundAIEvaluationSchedule stops a target's schedule. Its past
// evaluations stay.
func (c *Client) DeleteOutboundAIEvaluationSchedule(ctx context.Context, routeID string, target int) error {
	return c.do(ctx, "DELETE", outboundAIEvaluationSchedulesPath(routeID)+"/"+strconv.Itoa(target), nil, nil)
}

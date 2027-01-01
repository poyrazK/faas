package state

import (
	"context"
	"time"
)

// OutboundAIEvaluationSchedule repeats an evaluation of a route target
// (ADR-20261223220000). apid sets and deletes it; outboundd starts its runs,
// pauses it when its target or judge is gone, and records why a run was
// skipped.
type OutboundAIEvaluationSchedule struct {
	AccountID          string
	RouteID            string
	Position           int
	Candidate          OutboundAIRouteTarget
	JudgeIntegrationID string
	JudgeModel         string
	SampleSize         int
	MaxLossRate        int
	EveryHours         int
	PausedReason       string
	SkipReason         string
	LastEvaluationID   string
	LastRunAt          *time.Time
	NextRunAt          time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// OutboundAIEvaluationScheduleStore keeps one schedule per route target.
type OutboundAIEvaluationScheduleStore interface {
	// PutOutboundAIEvaluationSchedule makes the checks of
	// CreateOutboundAIEvaluation, then creates or replaces the schedule. A
	// new one, a paused one and one whose target changed are due at once;
	// any other keeps its next run unless the new interval is sooner.
	PutOutboundAIEvaluationSchedule(ctx context.Context, schedule OutboundAIEvaluationSchedule) (OutboundAIEvaluationSchedule, error)
	// ListOutboundAIEvaluationSchedules lists a route's schedules by
	// position; ErrNotFound without the route.
	ListOutboundAIEvaluationSchedules(ctx context.Context, accountID, routeID string) ([]OutboundAIEvaluationSchedule, error)
	DeleteOutboundAIEvaluationSchedule(ctx context.Context, accountID, routeID string, position int) error
}

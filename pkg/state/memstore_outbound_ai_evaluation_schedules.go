package state

import (
	"context"
	"sort"
	"time"
)

var _ OutboundAIEvaluationScheduleStore = (*MemStore)(nil)

type outboundAIEvaluationScheduleKey struct {
	routeID  string
	position int
}

// PutOutboundAIEvaluationSchedule mirrors the PgStore. Nothing runs memory
// schedules.
func (m *MemStore) PutOutboundAIEvaluationSchedule(_ context.Context, schedule OutboundAIEvaluationSchedule) (OutboundAIEvaluationSchedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	route, ok := m.outboundAIRoutes[schedule.RouteID]
	if !ok || route.AccountID != schedule.AccountID {
		return OutboundAIEvaluationSchedule{}, ErrNotFound
	}
	judge, ok := m.outboundIntegrationOffers[schedule.JudgeIntegrationID]
	if schedule.Position < 2 || schedule.Position > len(route.Targets) || !ok || judge.AccountID != schedule.AccountID ||
		!judge.Enabled || judge.AIProvider == "" || judge.OwnerKind != "customer" {
		return OutboundAIEvaluationSchedule{}, ErrInvalidArgument
	}
	target := route.Targets[schedule.Position-1]
	now := time.Now().UTC()
	schedule.Candidate = OutboundAIRouteTarget{IntegrationID: target.IntegrationID, Model: target.Model}
	schedule.PausedReason, schedule.SkipReason, schedule.LastEvaluationID, schedule.LastRunAt = "", "", "", nil
	schedule.NextRunAt, schedule.CreatedAt, schedule.UpdatedAt = now, now, now
	key := outboundAIEvaluationScheduleKey{schedule.RouteID, schedule.Position}
	if old, ok := m.outboundAIEvaluationSchedules[key]; ok {
		schedule.CreatedAt, schedule.LastEvaluationID = old.CreatedAt, old.LastEvaluationID
		if old.Candidate == schedule.Candidate {
			schedule.LastRunAt = old.LastRunAt
			if old.PausedReason == "" {
				schedule.NextRunAt = now.Add(time.Duration(schedule.EveryHours) * time.Hour)
				if old.NextRunAt.Before(schedule.NextRunAt) {
					schedule.NextRunAt = old.NextRunAt
				}
			}
		}
	}
	if m.outboundAIEvaluationSchedules == nil {
		m.outboundAIEvaluationSchedules = make(map[outboundAIEvaluationScheduleKey]OutboundAIEvaluationSchedule)
	}
	m.outboundAIEvaluationSchedules[key] = schedule
	return schedule, nil
}

func (m *MemStore) ListOutboundAIEvaluationSchedules(_ context.Context, accountID, routeID string) ([]OutboundAIEvaluationSchedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if route, ok := m.outboundAIRoutes[routeID]; !ok || route.AccountID != accountID {
		return nil, ErrNotFound
	}
	out := make([]OutboundAIEvaluationSchedule, 0)
	for key, schedule := range m.outboundAIEvaluationSchedules {
		if key.routeID == routeID {
			out = append(out, schedule)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out, nil
}

func (m *MemStore) DeleteOutboundAIEvaluationSchedule(_ context.Context, accountID, routeID string, position int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := outboundAIEvaluationScheduleKey{routeID, position}
	if schedule, ok := m.outboundAIEvaluationSchedules[key]; !ok || schedule.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.outboundAIEvaluationSchedules, key)
	return nil
}

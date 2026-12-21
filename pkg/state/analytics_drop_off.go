package state

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsAccountEventAnchor struct {
	CustomerID string
	After      time.Time
}

type AnalyticsFollowingEvent struct {
	Name string
	At   time.Time
}

// AnalyticsFirstCustomerEventsAfter returns the earliest tracked event per
// account in (anchor.After, until] in the given environment.
func (s *PgStore) AnalyticsFirstCustomerEventsAfter(ctx context.Context, environmentID string, anchors []AnalyticsAccountEventAnchor, until time.Time) (map[string]AnalyticsFollowingEvent, error) {
	out := make(map[string]AnalyticsFollowingEvent, len(anchors))
	if len(anchors) == 0 {
		return out, nil
	}
	ids := make([]pgtype.UUID, 0, len(anchors))
	afters := make([]pgtype.Timestamptz, 0, len(anchors))
	for _, anchor := range anchors {
		ids = append(ids, uuidToPgtype(anchor.CustomerID))
		afters = append(afters, pgTimestamptzUTC(anchor.After))
	}
	rows, err := sqlc.New().AnalyticsFirstCustomerEventsAfter(ctx, s.pool, sqlc.AnalyticsFirstCustomerEventsAfterParams{
		CustomerIds: ids, AfterAts: afters, EnvironmentID: uuidToPgtype(environmentID),
		UntilAt: pgTimestamptzUTC(until),
	})
	if err != nil {
		return nil, fmt.Errorf("analytics first event after funnel step: %w", err)
	}
	for _, row := range rows {
		out[pgUUIDString(row.CustomerID)] = AnalyticsFollowingEvent{Name: row.Name, At: row.At.Time.UTC()}
	}
	return out, nil
}

func (m *MemStore) AnalyticsFirstCustomerEventsAfter(_ context.Context, environmentID string, anchors []AnalyticsAccountEventAnchor, until time.Time) (map[string]AnalyticsFollowingEvent, error) {
	out := make(map[string]AnalyticsFollowingEvent, len(anchors))
	if len(anchors) == 0 {
		return out, nil
	}
	afters := make(map[string]time.Time, len(anchors))
	firstIDs := make(map[string]int64, len(anchors))
	for _, anchor := range anchors {
		afters[anchor.CustomerID] = anchor.After
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, event := range m.flagEventsLocked().analytics {
		after, wanted := afters[event.customerID]
		if !wanted || event.environmentID != environmentID || !event.at.After(after) || event.at.After(until) {
			continue
		}
		current, found := out[event.customerID]
		if !found || event.at.Before(current.At) || (event.at.Equal(current.At) && event.id < firstIDs[event.customerID]) {
			out[event.customerID] = AnalyticsFollowingEvent{Name: event.name, At: event.at}
			firstIDs[event.customerID] = event.id
		}
	}
	return out, nil
}

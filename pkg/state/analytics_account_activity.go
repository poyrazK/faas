package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsAccountActivityQuery struct {
	AccountID, EnvironmentID, CustomerID string
	Event                                string
	From, Until                          time.Time
	BeforeAt                             time.Time
	BeforeID                             int64
	Limit                                int
}

type AnalyticsAccountActivityEvent struct {
	ID         int64
	Event      string
	At         time.Time
	Properties map[string]string
}

type AnalyticsAccountActivityStore interface {
	AnalyticsAccountActivityPage(context.Context, AnalyticsAccountActivityQuery) ([]AnalyticsAccountActivityEvent, error)
}

func (s *PgStore) AnalyticsAccountActivityPage(ctx context.Context, q AnalyticsAccountActivityQuery) ([]AnalyticsAccountActivityEvent, error) {
	var beforeAt pgtype.Timestamptz
	if !q.BeforeAt.IsZero() {
		beforeAt = pgTimestamptzUTC(q.BeforeAt)
	}
	rows, err := sqlc.New().AnalyticsAccountActivityPage(ctx, s.pool, sqlc.AnalyticsAccountActivityPageParams{
		AccountID: uuidToPgtype(q.AccountID), EnvironmentID: uuidToPgtype(q.EnvironmentID), CustomerID: uuidToPgtype(q.CustomerID),
		RangeFrom: pgTimestamptzUTC(q.From), RangeUntil: pgTimestamptzUTC(q.Until), EventName: q.Event,
		BeforeAt: beforeAt, BeforeID: q.BeforeID, MaxRows: int32(q.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("analytics account activity: %w", err)
	}
	out := make([]AnalyticsAccountActivityEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, AnalyticsAccountActivityEvent{ID: row.ID, Event: row.Name, At: row.At.Time.UTC(), Properties: decodeStringMap(row.Properties)})
	}
	return out, nil
}

func (m *MemStore) AnalyticsAccountActivityPage(_ context.Context, q AnalyticsAccountActivityQuery) ([]AnalyticsAccountActivityEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matched []memAnalyticsEvent
	for _, event := range m.flagEventsLocked().analytics {
		if event.accountID != q.AccountID || event.environmentID != q.EnvironmentID || event.customerID != q.CustomerID ||
			event.at.Before(q.From) || !event.at.Before(q.Until) || (q.Event != "" && event.name != q.Event) {
			continue
		}
		if !q.BeforeAt.IsZero() && (event.at.After(q.BeforeAt) || (event.at.Equal(q.BeforeAt) && event.id >= q.BeforeID)) {
			continue
		}
		matched = append(matched, event)
	}
	slices.SortFunc(matched, func(a, b memAnalyticsEvent) int {
		if order := b.at.Compare(a.at); order != 0 {
			return order
		}
		return cmp.Compare(b.id, a.id)
	})
	matched = matched[:min(q.Limit, len(matched))]
	out := make([]AnalyticsAccountActivityEvent, 0, len(matched))
	for _, event := range matched {
		out = append(out, AnalyticsAccountActivityEvent{ID: event.id, Event: event.name, At: event.at.UTC(), Properties: maps.Clone(event.properties)})
	}
	return out, nil
}

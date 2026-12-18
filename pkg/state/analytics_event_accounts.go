package state

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsEventAccount struct {
	CustomerID      string
	Events          int64
	FirstAt, LastAt time.Time
}

type AnalyticsEventAccounts struct {
	Accounts              []AnalyticsEventAccount
	TotalAccounts, Events int64
}

type AnalyticsEventAccountsStore interface {
	AnalyticsEventAccountsPage(ctx context.Context, match AnalyticsMatch, after string, limit int) (AnalyticsEventAccounts, error)
}

func (s *PgStore) AnalyticsEventAccountsPage(ctx context.Context, match AnalyticsMatch, after string, limit int) (AnalyticsEventAccounts, error) {
	filter, err := analyticsFilter(match.Properties)
	if err != nil {
		return AnalyticsEventAccounts{}, err
	}
	rows, err := sqlc.New().AnalyticsEventAccountsPage(ctx, s.pool, sqlc.AnalyticsEventAccountsPageParams{
		EnvironmentID: uuidToPgtype(match.EnvironmentID), Name: match.Name,
		RangeFrom: pgTimestamptzUTC(match.From), RangeUntil: pgTimestamptzUTC(match.Until), Filter: filter,
		AfterID: uuidToPgtype(after), MaxRows: int32(limit), CohortID: uuidToPgtype(match.LiveCohortID),
	})
	if err != nil {
		return AnalyticsEventAccounts{}, fmt.Errorf("analytics event accounts: %w", err)
	}
	out := AnalyticsEventAccounts{Accounts: make([]AnalyticsEventAccount, 0, len(rows))}
	if len(rows) > 0 {
		out.TotalAccounts, out.Events = rows[0].TotalAccounts, rows[0].TotalEvents
	}
	for _, row := range rows {
		if row.CustomerID.Valid {
			out.Accounts = append(out.Accounts, AnalyticsEventAccount{
				CustomerID: pgUUIDString(row.CustomerID), Events: row.Events,
				FirstAt: row.FirstAt.Time.UTC(), LastAt: row.LastAt.Time.UTC(),
			})
		}
	}
	return out, nil
}

func (m *MemStore) AnalyticsEventAccountsPage(_ context.Context, match AnalyticsMatch, after string, limit int) (AnalyticsEventAccounts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	groups := map[string]AnalyticsEventAccount{}
	out := AnalyticsEventAccounts{Accounts: []AnalyticsEventAccount{}}
	for _, event := range m.analyticsTrendEventsLocked(match.LiveCohortID) {
		if !event.matches(match, false) {
			continue
		}
		row := groups[event.customerID]
		at := event.at.UTC()
		if row.Events == 0 {
			row = AnalyticsEventAccount{CustomerID: event.customerID, FirstAt: at, LastAt: at}
		}
		if at.Before(row.FirstAt) {
			row.FirstAt = at
		}
		if at.After(row.LastAt) {
			row.LastAt = at
		}
		row.Events++
		groups[event.customerID] = row
		out.Events++
	}
	out.TotalAccounts = int64(len(groups))
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		if id <= after {
			continue
		}
		if len(out.Accounts) == limit {
			break
		}
		out.Accounts = append(out.Accounts, groups[id])
	}
	return out, nil
}

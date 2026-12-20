package state

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsLiveCohortEntryStore interface {
	AnalyticsEntriesFromLiveCohorts(ctx context.Context, match AnalyticsMatch, cohortIDs []string, maxUnits int) (map[string][]AnalyticsEntry, error)
}

func (s *PgStore) AnalyticsEntriesFromLiveCohorts(ctx context.Context, match AnalyticsMatch, cohortIDs []string, maxUnits int) (map[string][]AnalyticsEntry, error) {
	filter, err := analyticsFilter(match.Properties)
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(cohortIDs))
	for _, id := range cohortIDs {
		ids = append(ids, uuidToPgtype(id))
	}
	rows, err := sqlc.New().AnalyticsEntriesFromLiveCohorts(ctx, s.pool, sqlc.AnalyticsEntriesFromLiveCohortsParams{
		EnvironmentID: uuidToPgtype(match.EnvironmentID), CohortIds: ids, Name: match.Name,
		RangeFrom: pgTimestamptzUTC(match.From), RangeUntil: pgTimestamptzUTC(match.Until),
		Filter: filter, MaxRows: int32(maxUnits),
	})
	if err != nil {
		return nil, fmt.Errorf("analytics entries from live cohorts: %w", err)
	}
	result := make(map[string][]AnalyticsEntry, len(ids))
	for _, row := range rows {
		id := pgUUIDString(row.CohortID)
		result[id] = append(result[id], AnalyticsEntry{Unit: AnalyticsUnitRef{CustomerID: pgUUIDString(row.CustomerID)}, At: row.At.Time.UTC()})
	}
	return result, nil
}

func (m *MemStore) AnalyticsEntriesFromLiveCohorts(_ context.Context, match AnalyticsMatch, cohortIDs []string, maxUnits int) (map[string][]AnalyticsEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make(map[string][]AnalyticsEntry, len(cohortIDs))
	events := m.flagEventsLocked()
	for _, id := range cohortIDs {
		if cohort := events.cohorts[id]; cohort == nil || cohort.EnvironmentID != match.EnvironmentID {
			continue
		}
		members := events.cohortMembers[id]
		selected := make(map[string]struct{}, len(members))
		for _, member := range members {
			selected[member] = struct{}{}
		}
		result[id] = m.analyticsEntriesLocked(match, AnalyticsUnitCustomer, maxUnits, selected)
	}
	return result, nil
}

package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AnalyticsTrendComparisonStore reads both series from one event snapshot.
type AnalyticsTrendComparisonStore interface {
	CompareAnalyticsTrendCohorts(ctx context.Context, query AnalyticsSeriesQuery, primaryID, comparisonID string) (map[string][]AnalyticsSeriesRow, error)
}

func (s *PgStore) CompareAnalyticsTrendCohorts(ctx context.Context, q AnalyticsSeriesQuery, primaryID, comparisonID string) (map[string][]AnalyticsSeriesRow, error) {
	filter, err := analyticsFilter(q.Properties)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().CompareAnalyticsTrendCohorts(ctx, s.pool, sqlc.CompareAnalyticsTrendCohortsParams{
		BucketSeconds: q.Bucket.Seconds(), Origin: pgTimestamptzUTC(q.bucketOrigin()),
		PrimaryID: uuidToPgtype(primaryID), ComparisonID: uuidToPgtype(comparisonID),
		EnvironmentID: uuidToPgtype(q.EnvironmentID), Name: q.Name,
		RangeFrom: pgTimestamptzUTC(q.From), RangeUntil: pgTimestamptzUTC(q.Until), Filter: filter,
	})
	if err != nil {
		return nil, fmt.Errorf("compare analytics trend cohorts: %w", err)
	}
	out := make(map[string][]AnalyticsSeriesRow, 2)
	for _, row := range rows {
		id := pgUUIDString(row.CohortID)
		out[id] = append(out[id], AnalyticsSeriesRow{
			BucketStart: row.BucketStart.Time.UTC(), Events: row.Events, Units: row.Units, ValueSum: row.ValueSum,
		})
	}
	return out, nil
}

func (m *MemStore) CompareAnalyticsTrendCohorts(_ context.Context, q AnalyticsSeriesQuery, primaryID, comparisonID string) (map[string][]AnalyticsSeriesRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return map[string][]AnalyticsSeriesRow{
		primaryID:    memAnalyticsSeries(q, m.analyticsTrendEventsLocked(primaryID)),
		comparisonID: memAnalyticsSeries(q, m.analyticsTrendEventsLocked(comparisonID)),
	}, nil
}

// AnalyticsTrendEventPairStore reads both event series from one event snapshot.
type AnalyticsTrendEventPairStore interface {
	CompareAnalyticsTrendEvents(ctx context.Context, query AnalyticsSeriesQuery, otherEvent string) (map[string][]AnalyticsSeriesRow, error)
}

func (s *PgStore) CompareAnalyticsTrendEvents(ctx context.Context, q AnalyticsSeriesQuery, otherEvent string) (map[string][]AnalyticsSeriesRow, error) {
	filter, err := analyticsFilter(q.Properties)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().CompareAnalyticsTrendEvents(ctx, s.pool, sqlc.CompareAnalyticsTrendEventsParams{
		BucketSeconds: q.Bucket.Seconds(), Origin: pgTimestamptzUTC(q.bucketOrigin()),
		EnvironmentID: uuidToPgtype(q.EnvironmentID), Name: q.Name, ComparisonEvent: otherEvent,
		RangeFrom: pgTimestamptzUTC(q.From), RangeUntil: pgTimestamptzUTC(q.Until), Filter: filter, CohortID: uuidToPgtype(q.LiveCohortID),
	})
	if err != nil {
		return nil, fmt.Errorf("compare analytics trend events: %w", err)
	}
	out := make(map[string][]AnalyticsSeriesRow, 2)
	for _, row := range rows {
		out[row.Name] = append(out[row.Name], AnalyticsSeriesRow{
			BucketStart: row.BucketStart.Time.UTC(), Events: row.Events, Units: row.Units, ValueSum: row.ValueSum,
		})
	}
	return out, nil
}

func (m *MemStore) CompareAnalyticsTrendEvents(_ context.Context, q AnalyticsSeriesQuery, otherEvent string) (map[string][]AnalyticsSeriesRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.analyticsTrendEventsLocked(q.LiveCohortID)
	primary := q.Name
	first := memAnalyticsSeries(q, events)
	q.Name = otherEvent
	return map[string][]AnalyticsSeriesRow{primary: first, otherEvent: memAnalyticsSeries(q, events)}, nil
}

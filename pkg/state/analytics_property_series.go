package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AnalyticsPropertySeriesRow struct {
	AnalyticsSeriesRow
	Overall bool
}

type AnalyticsPropertySeriesStore interface {
	AnalyticsEventPropertyKeys(ctx context.Context, query AnalyticsSeriesQuery) ([]string, error)
	AnalyticsEventPropertySeries(ctx context.Context, query AnalyticsSeriesQuery, key string, selectedValues []string, maxValues int) ([]AnalyticsPropertySeriesRow, error)
}

func (s *PgStore) AnalyticsEventPropertyKeys(ctx context.Context, q AnalyticsSeriesQuery) ([]string, error) {
	filter, profile, err := analyticsFilters(q.Properties)
	if err != nil {
		return nil, err
	}
	keys, err := sqlc.New().AnalyticsEventPropertyKeys(ctx, s.pool, sqlc.AnalyticsEventPropertyKeysParams{
		EnvironmentID: uuidToPgtype(q.EnvironmentID), Name: q.Name, RangeFrom: pgTimestamptzUTC(q.From),
		RangeUntil: pgTimestamptzUTC(q.Until), Filter: filter, ProfileFilter: profile, Unit: q.Unit, CohortID: uuidToPgtype(q.LiveCohortID),
	})
	if err != nil {
		return nil, fmt.Errorf("analytics event property keys: %w", err)
	}
	return keys, nil
}

func (s *PgStore) AnalyticsEventPropertySeries(ctx context.Context, q AnalyticsSeriesQuery, key string, selectedValues []string, maxValues int) ([]AnalyticsPropertySeriesRow, error) {
	filter, profile, err := analyticsFilters(q.Properties)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().AnalyticsEventPropertySeries(ctx, s.pool, sqlc.AnalyticsEventPropertySeriesParams{
		PropertyKey: key, EnvironmentID: uuidToPgtype(q.EnvironmentID), Name: q.Name, RangeFrom: pgTimestamptzUTC(q.From),
		RangeUntil: pgTimestamptzUTC(q.Until), Filter: filter, ProfileFilter: profile, Unit: q.Unit, MaxValues: int32(maxValues),
		SelectedValues: selectedValues, BucketSeconds: q.Bucket.Seconds(), Origin: pgTimestamptzUTC(q.bucketOrigin()),
		CohortID: uuidToPgtype(q.LiveCohortID),
	})
	if err != nil {
		return nil, fmt.Errorf("analytics event property series: %w", err)
	}
	out := make([]AnalyticsPropertySeriesRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, AnalyticsPropertySeriesRow{
			AnalyticsSeriesRow: AnalyticsSeriesRow{
				BucketStart: r.BucketStart.Time.UTC(), Breakdown: r.PropertyValue, Events: r.Events, Units: r.Units, ValueSum: r.ValueSum,
			},
			Overall: r.Overall,
		})
	}
	return out, nil
}

func (m *MemStore) AnalyticsEventPropertyKeys(_ context.Context, q AnalyticsSeriesQuery) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := map[string]struct{}{}
	for _, event := range m.unitEventsLocked(m.analyticsTrendEventsLocked(q.LiveCohortID), q.Unit) {
		if _, ok := event.unit(q.Unit); !ok || !event.matches(q.AnalyticsMatch, false) {
			continue
		}
		for key := range event.properties {
			if !strings.HasPrefix(key, AnalyticsProfilePrefix) {
				keys[key] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(keys)), nil
}

func (m *MemStore) AnalyticsEventPropertySeries(_ context.Context, q AnalyticsSeriesQuery, key string, selectedValues []string, maxValues int) ([]AnalyticsPropertySeriesRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.unitEventsLocked(m.analyticsTrendEventsLocked(q.LiveCohortID), q.Unit)
	grouped := map[string][]memAnalyticsEvent{}
	for _, event := range events {
		if _, ok := event.unit(q.Unit); !ok || !event.matches(q.AnalyticsMatch, false) {
			continue
		}
		if value, found := event.properties[key]; found {
			grouped[value] = append(grouped[value], event)
		}
	}
	values := slices.SortedFunc(maps.Keys(grouped), func(a, b string) int {
		aSelected, bSelected := slices.Contains(selectedValues, a), slices.Contains(selectedValues, b)
		switch {
		case aSelected && !bSelected:
			return -1
		case bSelected && !aSelected:
			return 1
		}
		if order := cmp.Compare(len(grouped[b]), len(grouped[a])); order != 0 {
			return order
		}
		return cmp.Compare(a, b)
	})

	q.ByKind = ""
	out := []AnalyticsPropertySeriesRow{}
	for _, row := range memAnalyticsSeries(q, events) {
		out = append(out, AnalyticsPropertySeriesRow{AnalyticsSeriesRow: row, Overall: true})
	}
	for _, value := range values[:min(maxValues, len(values))] {
		for _, row := range memAnalyticsSeries(q, grouped[value]) {
			row.Breakdown = value
			out = append(out, AnalyticsPropertySeriesRow{AnalyticsSeriesRow: row})
		}
	}
	return out, nil
}

package state

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// APIStatusMaintenance is a span of an app's readiness maintenance
// (ADR-20261209184217 §2): [Start, End), cut short where the window was
// cancelled.
type APIStatusMaintenance struct {
	Start time.Time
	End   time.Time
}

// APIStatusMaintenanceStore lists the maintenance that status leaves out of
// availability. Optional: without it every hour counts.
type APIStatusMaintenanceStore interface {
	// ListAPIStatusMaintenance lists an app's readiness maintenance windows
	// of any scope that overlap [since, until), oldest first.
	ListAPIStatusMaintenance(ctx context.Context, appID string, since, until time.Time) ([]APIStatusMaintenance, error)
}

// maintenanceSpan is a window's effective span; false when it was cancelled
// before it began.
func maintenanceSpan(start, end time.Time, cancelled *time.Time) (APIStatusMaintenance, bool) {
	if cancelled != nil && cancelled.Before(end) {
		end = *cancelled
	}
	return APIStatusMaintenance{Start: start.UTC(), End: end.UTC()}, end.After(start)
}

func (m *MemStore) ListAPIStatusMaintenance(_ context.Context, appID string, since, until time.Time) ([]APIStatusMaintenance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []APIStatusMaintenance
	for _, r := range m.readinessMaintenance {
		if r.AppID != appID {
			continue
		}
		s, ok := maintenanceSpan(r.Window.StartsAt, r.Window.EndsAt, r.Window.CancelledAt)
		if ok && s.Start.Before(until) && s.End.After(since) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

func (s *PgStore) ListAPIStatusMaintenance(ctx context.Context, appID string, since, until time.Time) ([]APIStatusMaintenance, error) {
	rows, err := s.pool.Query(ctx, `
		select starts_at, ends_at, cancelled_at
		  from mcp_readiness_maintenance_windows
		 where app_id = $1::uuid and starts_at < $3 and least(ends_at, coalesce(cancelled_at, ends_at)) > $2
		 order by starts_at`, appID, since.UTC(), until.UTC())
	if err != nil {
		return nil, fmt.Errorf("state: list api status maintenance: %w", err)
	}
	defer rows.Close()
	var out []APIStatusMaintenance
	for rows.Next() {
		var start, end time.Time
		var cancelled *time.Time
		if err := rows.Scan(&start, &end, &cancelled); err != nil {
			return nil, fmt.Errorf("state: scan api status maintenance: %w", err)
		}
		if span, ok := maintenanceSpan(start, end, cancelled); ok {
			out = append(out, span)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: list api status maintenance: %w", err)
	}
	return out, nil
}

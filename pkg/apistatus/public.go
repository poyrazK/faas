package apistatus

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ReadPublic returns an app's public status block (ADR-20261209184217 §3):
// the last api.MCPListingStatusWindowDays of availability and latency and
// a api.MCPListingStatusStripDays daily strip, without call counts.
func ReadPublic(ctx context.Context, store state.APIStatusStore, appID string, now time.Time) (api.MCPListingStatus, error) {
	now = now.UTC()
	today := now.Truncate(24 * time.Hour)
	stripSince := today.AddDate(0, 0, -(api.MCPListingStatusStripDays - 1))
	hours, err := store.ListAPIStatusHours(ctx, appID, stripSince, now)
	if err != nil {
		return api.MCPListingStatus{}, fmt.Errorf("list status hours: %w", err)
	}
	maint, err := listMaintenance(ctx, store, appID, stripSince, now)
	if err != nil {
		return api.MCPListingStatus{}, err
	}
	return Public(hours, maint, now), nil
}

// Public builds the public status block from an app's hours and
// maintenance.
func Public(hours []state.APIStatusHour, maint []state.APIStatusMaintenance, now time.Time) api.MCPListingStatus {
	now = now.UTC()
	today := now.Truncate(24 * time.Hour)
	strip := Summarize(hours, maint, today.AddDate(0, 0, -(api.MCPListingStatusStripDays-1)), now)
	window := Summarize(hours, maint, today.AddDate(0, 0, -(api.MCPListingStatusWindowDays-1)), now)
	out := api.MCPListingStatus{
		Window: api.MCPListingStatusSpan{Days: api.MCPListingStatusWindowDays, EnoughCalls: window.Enough,
			MaintenanceHours: window.MaintenanceHours},
		Days:   make([]api.MCPListingStatusDay, len(strip.Days)),
	}
	if window.Enough {
		out.Window.AvailabilityPercent = window.AvailabilityPercent
		out.Window.ErrorPercent = window.ErrorPercent
		out.Window.P50MS, out.Window.P95MS = window.P50MS, window.P95MS
	}
	for i, d := range strip.Days {
		day := api.MCPListingStatusDay{Date: d.Start.Format(time.DateOnly), EnoughCalls: d.Enough,
			MaintenanceHours: d.MaintenanceHours}
		if d.Enough {
			day.AvailabilityPercent = d.AvailabilityPercent
		}
		out.Days[i] = day
	}
	return out
}

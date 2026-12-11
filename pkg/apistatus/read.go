package apistatus

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Read returns app's status over the last days UTC days, today to now
// included (ADR-20261209184217 §4). days must be 1 to
// api.APIStatusRetentionDays.
func Read(ctx context.Context, store state.APIStatusStore, appSlug, appID string, days int, now time.Time) (api.MCPServerStatusResponse, error) {
	if days < 1 || days > api.APIStatusRetentionDays {
		return api.MCPServerStatusResponse{}, fmt.Errorf("status days %d outside 1..%d", days, api.APIStatusRetentionDays)
	}
	now = now.UTC()
	since := now.Truncate(24*time.Hour).AddDate(0, 0, -(days - 1))
	hours, err := store.ListAPIStatusHours(ctx, appID, since, now)
	if err != nil {
		return api.MCPServerStatusResponse{}, fmt.Errorf("list status hours: %w", err)
	}
	maint, err := listMaintenance(ctx, store, appID, since, now)
	if err != nil {
		return api.MCPServerStatusResponse{}, err
	}
	sum := Summarize(hours, maint, since, now)
	out := api.MCPServerStatusResponse{
		App: appSlug, GeneratedAt: now, Days: days,
		Window: wireWindow(sum.Window),
		ByDay:  make([]api.MCPServerStatusWindow, len(sum.Days)),
	}
	for i, d := range sum.Days {
		out.ByDay[i] = wireWindow(d)
	}
	return out, nil
}

// listMaintenance lists appID's maintenance in [since, until) when store
// keeps it.
func listMaintenance(ctx context.Context, store state.APIStatusStore, appID string, since, until time.Time) ([]state.APIStatusMaintenance, error) {
	ms, ok := store.(state.APIStatusMaintenanceStore)
	if !ok {
		return nil, nil
	}
	maint, err := ms.ListAPIStatusMaintenance(ctx, appID, since, until)
	if err != nil {
		return nil, fmt.Errorf("list status maintenance: %w", err)
	}
	return maint, nil
}

func wireWindow(w Window) api.MCPServerStatusWindow {
	return api.MCPServerStatusWindow{
		Start: w.Start, End: w.End,
		Calls: w.Calls, Counted: w.Counted,
		AppErrors: w.AppErrors, PlatformErrors: w.PlatformErrors, Refusals: w.Refusals,
		EnoughCalls: w.Enough, MaintenanceHours: w.MaintenanceHours,
		AvailabilityPercent: w.AvailabilityPercent, ErrorPercent: w.ErrorPercent,
		P50MS: w.P50MS, P95MS: w.P95MS, LatencyMaxMS: w.LatencyMaxMS,
	}
}

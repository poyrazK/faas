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
	sum := Summarize(hours, since, now)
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

func wireWindow(w Window) api.MCPServerStatusWindow {
	return api.MCPServerStatusWindow{
		Start: w.Start, End: w.End,
		Calls: w.Calls, Counted: w.Counted,
		AppErrors: w.AppErrors, PlatformErrors: w.PlatformErrors, Refusals: w.Refusals,
		EnoughCalls:         w.Enough,
		AvailabilityPercent: w.AvailabilityPercent, ErrorPercent: w.ErrorPercent,
		P50MS: w.P50MS, P95MS: w.P95MS, LatencyMaxMS: w.LatencyMaxMS,
	}
}

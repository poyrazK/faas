package apistatus_test

import (
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apistatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — the public block shows a 30-day window and a 90-day
// strip, percentages only where a day (or the window) had enough calls.
func TestPublicStatusBlock(t *testing.T) {
	now := t0.Add(30 * time.Minute)
	today := now.Truncate(24 * time.Hour)
	hours := []state.APIStatusHour{
		// 40 days ago: in the strip, outside the window.
		{AppID: appA, HourStart: today.AddDate(0, 0, -40), Calls: 100, PlatformErrors: 50},
		// Today: enough calls on its own day.
		{AppID: appA, HourStart: today.Add(time.Hour), Calls: 600, PlatformErrors: 6, AppErrors: 6},
	}
	got := apistatus.Public(hours, nil, now)
	if len(got.Days) != api.MCPListingStatusStripDays || got.Window.Days != api.MCPListingStatusWindowDays {
		t.Fatalf("days=%d window=%+v", len(got.Days), got.Window)
	}
	if first, last := got.Days[0], got.Days[len(got.Days)-1]; first.Date != today.AddDate(0, 0, -89).Format(time.DateOnly) || last.Date != today.Format(time.DateOnly) {
		t.Fatalf("strip %s..%s", first.Date, last.Date)
	}
	old := got.Days[len(got.Days)-41]
	if !old.EnoughCalls || math.Abs(old.AvailabilityPercent-50) > 1e-9 {
		t.Fatalf("day -40 = %+v", old)
	}
	if quiet := got.Days[len(got.Days)-2]; quiet.EnoughCalls || quiet.AvailabilityPercent != 0 {
		t.Fatalf("a day without calls = %+v, want not enough calls and no percentage", quiet)
	}
	// 600 calls in 30 days is exactly 20 a day: enough; the 40-day-old
	// outage stays out of the window.
	if w := got.Window; !w.EnoughCalls || math.Abs(w.AvailabilityPercent-99) > 1e-9 || math.Abs(w.ErrorPercent-2) > 1e-9 {
		t.Fatalf("window = %+v", w)
	}
	if quiet := apistatus.Public([]state.APIStatusHour{{AppID: appA, HourStart: today, Calls: 5}}, nil, now); quiet.Window.EnoughCalls || quiet.Window.AvailabilityPercent != 0 {
		t.Fatalf("quiet window = %+v, want not enough calls", quiet.Window)
	}
}

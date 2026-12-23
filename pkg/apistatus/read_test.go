package apistatus_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apistatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217
func TestReadWindowsDaysEndingNow(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	agg := apistatus.NewAggregator(0)
	day := t0.Truncate(24 * time.Hour)
	for _, c := range []apistatus.Call{
		call(appA, day.Add(-3*24*time.Hour), api.APICallOutcomeOK, 10), // before a 3-day window
		call(appA, day.Add(-2*24*time.Hour), api.APICallOutcomeOK, 10),
		call(appA, day.Add(-24*time.Hour), api.APICallOutcomePlatformError, 0),
		call(appA, t0.Add(-time.Hour), api.APICallOutcomeAppError, 50),
		call(appB, t0.Add(-time.Hour), api.APICallOutcomeOK, 10), // another app
	} {
		agg.Add(c)
	}
	if err := mem.AddAPIStatusHours(ctx, agg.Take()); err != nil {
		t.Fatal(err)
	}
	now := t0.Add(30 * time.Minute)
	got, err := apistatus.Read(ctx, mem, "shop", appA, 3, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.App != "shop" || got.Days != 3 || len(got.ByDay) != 3 || !got.GeneratedAt.Equal(now) {
		t.Fatalf("got %+v", got)
	}
	if !got.Window.Start.Equal(day.Add(-2*24*time.Hour)) || !got.Window.End.Equal(now) {
		t.Fatalf("window = %v..%v", got.Window.Start, got.Window.End)
	}
	if w := got.Window; w.Calls != 3 || w.PlatformErrors != 1 || w.AppErrors != 1 || w.EnoughCalls {
		t.Fatalf("window = %+v", w)
	}
	if d := got.ByDay[2]; d.Calls != 1 || d.AppErrors != 1 || d.P50MS == 0 || !d.End.Equal(now) {
		t.Fatalf("today = %+v", d)
	}
	for _, days := range []int{0, api.APIStatusRetentionDays + 1} {
		if _, err := apistatus.Read(ctx, mem, "shop", appA, days, now); err == nil {
			t.Fatalf("days %d accepted", days)
		}
	}
}

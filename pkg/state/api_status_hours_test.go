package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func statusHist(bucket int, n int64) []int64 {
	h := make([]int64, api.RequestAnalyticsLatencyBuckets)
	h[bucket] = n
	return h
}

// checkAPIStatusHours is the APIStatusStore contract (ADR-20261209184217).
func checkAPIStatusHours(t *testing.T, ctx context.Context, st state.APIStatusStore, accountID, appID string) {
	t.Helper()
	hour := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	row := func(h time.Time, calls, appErr, platErr, refused int64, bucket int, maxMS int32) state.APIStatusHour {
		return state.APIStatusHour{AppID: appID, AccountID: accountID, HourStart: h, Calls: calls, AppErrors: appErr,
			PlatformErrors: platErr, Refusals: refused, LatencyHist: statusHist(bucket, calls-platErr-refused), LatencyMaxMS: maxMS}
	}
	bad := row(hour.Add(time.Minute), 1, 0, 0, 0, 0, 1)
	if err := st.AddAPIStatusHours(ctx, []state.APIStatusHour{bad}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("hour not on the hour: %v", err)
	}
	inconsistent := row(hour, 1, 1, 1, 0, 0, 1)
	if err := st.AddAPIStatusHours(ctx, []state.APIStatusHour{inconsistent}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("errors above calls: %v", err)
	}
	// Two rows for one hour in one batch, then a second batch: all add.
	if err := st.AddAPIStatusHours(ctx, []state.APIStatusHour{
		row(hour, 10, 1, 1, 2, 3, 40), row(hour, 5, 0, 0, 0, 3, 35), row(hour.Add(time.Hour), 4, 0, 0, 0, 10, 100),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIStatusHours(ctx, []state.APIStatusHour{row(hour, 3, 0, 1, 0, 20, 500)}); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListAPIStatusHours(ctx, appID, hour, hour.Add(2*time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("list = %+v, %v", got, err)
	}
	first := got[0]
	if !first.HourStart.Equal(hour) || first.Calls != 18 || first.AppErrors != 1 || first.PlatformErrors != 2 || first.Refusals != 2 || first.LatencyMaxMS != 500 {
		t.Fatalf("first hour = %+v", first)
	}
	if first.LatencyHist[3] != 12 || first.LatencyHist[20] != 2 || len(first.LatencyHist) != api.RequestAnalyticsLatencyBuckets {
		t.Fatalf("first hour histogram = %v", first.LatencyHist)
	}
	if got[1].Calls != 4 || got[1].LatencyHist[10] != 4 {
		t.Fatalf("second hour = %+v", got[1])
	}
	if only, err := st.ListAPIStatusHours(ctx, appID, hour.Add(time.Hour), hour.Add(2*time.Hour)); err != nil || len(only) != 1 {
		t.Fatalf("window list = %d, %v", len(only), err)
	}
	n, err := st.DeleteAPIStatusHoursBefore(ctx, hour.Add(time.Hour))
	if err != nil || n < 1 {
		t.Fatalf("delete = %d, %v", n, err)
	}
	if left, err := st.ListAPIStatusHours(ctx, appID, hour, hour.Add(2*time.Hour)); err != nil || len(left) != 1 || !left[0].HourStart.Equal(hour.Add(time.Hour)) {
		t.Fatalf("after delete = %+v, %v", left, err)
	}
}

// adr: 20261209184217
func TestMemStoreAPIStatusHours(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIStatusHours(t, ctx, store, accountID, appID)
}

// adr: 20261209184217
func TestPgStoreAPIStatusHours(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIStatusHours(t, ctx, store, accountID, appID)
}

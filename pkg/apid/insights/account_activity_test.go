package insights_test

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAccountActivityPagesByTimeAndID(t *testing.T) {
	f := newFixture(t)
	account, other := f.customer(t, "selected"), f.customer(t, "another")
	var events []state.FlagConversionEvent
	for i := range 53 {
		event := f.ev(account, "export_changed", time.Hour, nil)
		event.Properties = map[string]string{"version": strconv.Itoa(i)}
		events = append(events, event)
	}
	events = append(events,
		f.ev(account, "export_failed", 2*time.Hour, nil), f.ev(account, "report_viewed", 30*time.Minute, nil),
		f.ev(account, "at_range_start", 7*24*time.Hour, nil), f.ev(account, "at_range_end", 0, nil),
		f.ev(other, "other_account", time.Hour, nil),
	)
	f.track(t, events...)
	staging := f
	staging.scope.EnvironmentID = "22222222-2222-2222-2222-222222222222"
	staging.track(t, f.ev(account, "other_environment", time.Hour, nil))

	read := func(event, cursor string) api.InsightAccountActivityPage {
		t.Helper()
		out, err := insights.AccountActivity(f.ctx, f.store, f.scope.AccountID, f.scope.EnvironmentID, account, event, cursor, f.week())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := read("", "")
	if len(first.Events) != 50 || first.NextCursor == "" || first.Events[0].Event != "report_viewed" ||
		first.Events[1].Properties["version"] != "52" || first.Events[49].Properties["version"] != "4" {
		t.Fatalf("first page = %+v", first)
	}
	second := read("", first.NextCursor)
	if len(second.Events) != 6 || second.NextCursor != "" || second.Events[0].Properties["version"] != "3" ||
		second.Events[3].Properties["version"] != "0" || second.Events[4].Event != "export_failed" || second.Events[5].Event != "at_range_start" {
		t.Fatalf("second page = %+v", second)
	}
	filtered := read("export_failed", "")
	if len(filtered.Events) != 1 || filtered.Events[0].Event != "export_failed" {
		t.Fatalf("filtered page = %+v", filtered)
	}
	missing, err := insights.AccountActivity(f.ctx, f.store, "ffffffff-ffff-ffff-ffff-ffffffffffff", f.scope.EnvironmentID, account, "", "", f.week())
	if err != nil || len(missing.Events) != 0 {
		t.Fatalf("account from another workspace = %+v, %v", missing, err)
	}
	if _, err := insights.AccountActivity(f.ctx, f.store, f.scope.AccountID, f.scope.EnvironmentID, account, "", "invalid-cursor", f.week()); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("invalid cursor = %v", err)
	}
}

func TestAccountActivityRangeClampsRetainedHistory(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	from, until := now.AddDate(0, 0, -5), now.Add(time.Hour)
	got, err := insights.AccountActivityRange(&from, &until, now, 3, false)
	if err != nil || !got.From.Equal(now.AddDate(0, 0, -3)) || !got.Until.Equal(now) {
		t.Fatalf("plan bounds = %+v, %v", got, err)
	}
	hot := api.AnalyticsHotStart(now)
	cold := hot.Add(-time.Hour)
	partialUntil := hot.Add(24 * time.Hour)
	got, err = insights.AccountActivityRange(&cold, &partialUntil, now, api.AnalyticsHotDays+2, true)
	if err != nil || !got.From.Equal(hot) {
		t.Fatalf("hot history bounds = %+v, %v", got, err)
	}
	if _, err := insights.AccountActivityRange(&cold, &hot, now, api.AnalyticsHotDays+2, true); !errors.Is(err, insights.ErrArchived) {
		t.Fatalf("archived range = %v", err)
	}
}

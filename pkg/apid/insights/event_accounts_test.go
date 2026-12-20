package insights_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEventAccountsPagesKeepTheExactBucketAndProperty(t *testing.T) {
	f := newFixture(t)
	from := f.now.Add(-3*time.Hour + 123456*time.Nanosecond)
	until := f.now.Add(-time.Hour + 654321*time.Nanosecond)
	last := until.Add(-time.Microsecond)
	var ids []string
	for index := range 27 {
		ids = append(ids, f.customer(t, fmt.Sprintf("matches-%d", index)))
	}
	slices.Sort(ids)
	other := f.customer(t, "missing-format")
	match := func(customer string, at time.Time) state.FlagConversionEvent {
		return state.FlagConversionEvent{
			CustomerID: customer, Name: "export_completed", At: at, Properties: map[string]string{"format": ""},
		}
	}
	events := []state.FlagConversionEvent{
		match(ids[0], last), match(ids[0], from.Add(-time.Microsecond)), match(ids[0], until),
		{CustomerID: other, Name: "export_completed", At: from},
		{CustomerID: other, Name: "export_completed", At: from, Properties: map[string]string{"format": "csv"}},
		{CustomerID: other, Name: "export_started", At: from, Properties: map[string]string{"format": ""}},
	}
	for _, id := range ids {
		events = append(events, match(id, from))
	}
	f.track(t, events...)
	otherEnv := f
	otherEnv.scope.EnvironmentID = "22222222-2222-2222-2222-222222222222"
	otherEnv.track(t, match(other, from))

	req := api.InsightEventAccountsRequest{
		Event: "export_completed", From: from, Until: until, Where: map[string]string{"format": ""},
	}
	r, err := insights.EventAccountsRange(req, f.now, 30)
	if err != nil {
		t.Fatal(err)
	}
	page, err := insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, r)
	if err != nil || !page.From.Equal(from) || !page.Until.Equal(until) ||
		page.Total != 27 || page.Events != 28 || len(page.Accounts) != 25 || page.NextCursor != ids[24] {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	first := page.Accounts[0]
	if first.CustomerID != ids[0] || first.Events != 2 || !first.FirstAt.Equal(from) || !first.LastAt.Equal(last) {
		t.Fatalf("first account = %+v", first)
	}

	req.After = page.NextCursor
	page, err = insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, r)
	if err != nil || page.Total != 27 || page.Events != 28 || len(page.Accounts) != 2 ||
		page.NextCursor != "" || page.Accounts[0].CustomerID != ids[25] || page.Accounts[1].CustomerID != ids[26] {
		t.Fatalf("second page = %+v, %v", page, err)
	}
	req.After = ids[26]
	page, err = insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, r)
	if err != nil || len(page.Accounts) != 0 || page.Total != 27 || page.Events != 28 {
		t.Fatalf("empty page = %+v, %v", page, err)
	}
	req.After, req.Where = "", nil
	page, err = insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, r)
	if err != nil || page.Total != 28 || page.Events != 30 {
		t.Fatalf("overall accounts = %+v, %v", page, err)
	}
}

func TestEventAccountsRangeRejectsAnExpiredBoundary(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	req := api.InsightEventAccountsRequest{
		From:  now.AddDate(0, 0, -30).Add(-time.Microsecond),
		Until: now.AddDate(0, 0, -29),
	}
	if _, err := insights.EventAccountsRange(req, now, 30); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("expected an error when the plan would change the chart's period, got %v", err)
	}
}
